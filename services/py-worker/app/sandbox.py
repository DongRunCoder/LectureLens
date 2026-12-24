from __future__ import annotations

import ast
import builtins
import gc
import importlib
import math
import cmath
import threading
import weakref
from types import SimpleNamespace
import os
import subprocess
import sys
import tempfile
import time
from dataclasses import dataclass

# Only these names are copied into the restricted module views.
EXPORTS = {
    "math": [n for n in dir(math) if not n.startswith("_")],
    "cmath": [n for n in dir(cmath) if not n.startswith("_")],
    "fractions": ["Fraction"],
    "decimal": ["Decimal"],
    "statistics": "mean fmean median mode stdev variance pstdev pvariance".split(),
    "itertools": "chain combinations permutations product accumulate islice repeat".split(),
    "functools": ["reduce"],
    "collections": ["Counter", "defaultdict", "deque"],
    "random": "random seed choice sample randint uniform gauss".split(),
    "json": ["dumps", "loads"],
    "sympy": (
        "Symbol symbols Integer Rational Float pi E oo zoo nan sqrt sin cos tan exp log "
        "diff integrate limit simplify expand factor solve Eq Matrix N Abs summation factorial"
    ).split(),
    "numpy": (
        "array asarray arange zeros ones full eye linspace dot matmul sum mean max min "
        "std var median sqrt exp log sin cos tan pi abs all any allclose isclose transpose "
        "reshape diag outer inner cross cov corrcoef concatenate stack float64 int64"
    ).split(),
    "numpy.linalg": "eig eigvals eigvalsh eigh solve det inv norm svd matrix_rank lstsq".split(),
}
ATTRIBUTES = frozenset().union(*EXPORTS.values(), (
    "linalg real imag T shape ndim size tolist item sum mean max min dot reshape transpose "
    "subs has is_number evalf simplify expand diff det inv numerator denominator append extend "
    "items keys values get count index join split strip conjugate"
).split())
MEMORY_LIMIT = 512 * 1024 * 1024
LIMIT_UNAVAILABLE, MEMORY_EXCEEDED = 71, 72

BANNED_NAMES: frozenset[str] = frozenset(
    {
        "open",
        "exec",
        "eval",
        "compile",
        "input",
        "__import__",
        "getattr",
        "setattr",
        "delattr",
        "vars",
        "globals",
        "locals",
        "dir",
        "breakpoint",
        "help",
        "memoryview",
        "type",
        "object",
        "super",
        "classmethod",
        "staticmethod",
        "property",
    }
)

MAX_CODE_BYTES = 8192
MAX_CODE_LINES = 140
MAX_OUTPUT_CHARS = 16384


@dataclass(frozen=True)
class SandboxExecResult:
    passed: bool
    stdout: str
    stderr: str
    error_code: str
    latency_ms: int

    def to_dict(self) -> dict[str, object]:
        return {
            "passed": self.passed,
            "stdout": self.stdout,
            "stderr": self.stderr,
            "error_code": self.error_code,
            "latency_ms": self.latency_ms,
        }


def validate_code_ast(code: str) -> tuple[bool, str, str]:
    """Statically verify Python code against strict pure-math AST allowlist."""
    if not isinstance(code, str) or not code.strip():
        return False, "empty_code", "验算代码不能为空。"
    if len(code.encode("utf-8")) > MAX_CODE_BYTES:
        return False, "code_too_large", "验算代码超出 8KB 上限。"
    if code.count("\n") > MAX_CODE_LINES:
        return False, "code_too_long", "验算代码超出最大行数限制。"

    try:
        tree = ast.parse(code, mode="exec")
    except (RecursionError, ValueError):
        return False, "syntax_error", "验算表达式无法解析。"
    except SyntaxError as exc:
        return False, "syntax_error", f"Python 语法错误：{exc.msg} (line {exc.lineno})"

    nodes = list(ast.walk(tree))
    for node in nodes:
        if isinstance(node, ast.Name) and (node.id in BANNED_NAMES or node.id.startswith("_")):
            return False, "forbidden_builtin", "沙盒禁止使用受限标识符。"
        if isinstance(node, ast.Attribute) and node.attr.startswith("_"):
            return False, "forbidden_dunder", "沙盒禁止使用内部属性。"

    for node in nodes:
        if isinstance(node, (ast.Import, ast.ImportFrom)):
            for alias in node.names:
                if alias.asname and alias.asname.startswith("_"):
                    return False, "forbidden_import", "沙盒禁止该别名。"
                if isinstance(node, ast.Import):
                    allowed = alias.name in EXPORTS and "." not in alias.name
                else:
                    allowed = not node.level and alias.name in EXPORTS.get(node.module, ())
                if not allowed:
                    return False, "forbidden_import", "仅允许导入受支持的数学功能。"
        elif isinstance(node, ast.Attribute):
            if not isinstance(node.ctx, ast.Load) or node.attr not in ATTRIBUTES:
                return False, "forbidden_attribute", "仅允许读取受支持的数学属性。"
        elif isinstance(node, ast.keyword):
            if not node.arg or node.arg.startswith("_") or node.arg == "allow_pickle":
                return False, "forbidden_argument", "不支持该调用参数。"
        elif isinstance(node, (ast.Global, ast.Nonlocal, ast.AsyncFunctionDef, ast.Await,
                               ast.ClassDef, ast.Match, ast.With, ast.Try, ast.TryStar)):
            return False, "forbidden_construct", "沙盒不支持此语句。"
    return True, "", ""


_DARWIN_PROC_RUSAGE = None
_LIVE_NUMPY_BYTES = [0]
_LIVE_NUMPY_REFS: dict[int, tuple[weakref.ref, int]] = {}


def _darwin_proc_rusage_fn():
    global _DARWIN_PROC_RUSAGE
    if _DARWIN_PROC_RUSAGE is not None:
        return _DARWIN_PROC_RUSAGE
    import ctypes as ct

    for path in ("/usr/lib/libproc.dylib", "/usr/lib/libSystem.B.dylib", None):
        try:
            lib = ct.CDLL(path)
            fn = lib.proc_pid_rusage
            fn.argtypes = [ct.c_int, ct.c_int, ct.c_void_p]
            fn.restype = ct.c_int
            _DARWIN_PROC_RUSAGE = fn
            return fn
        except (OSError, AttributeError):
            continue
    raise OSError("darwin proc_pid_rusage unavailable")


def _darwin_proc_memory_bytes(pid: int) -> int:
    import ctypes as ct

    class _RUsageInfoV0(ct.Structure):
        _fields_ = [
            ("ri_uuid", ct.c_uint8 * 16),
            ("ri_user_time", ct.c_uint64),
            ("ri_system_time", ct.c_uint64),
            ("ri_pkg_idle_wkups", ct.c_uint64),
            ("ri_interrupt_wkups", ct.c_uint64),
            ("ri_pageins", ct.c_uint64),
            ("ri_wired_size", ct.c_uint64),
            ("ri_resident_size", ct.c_uint64),
            ("ri_phys_footprint", ct.c_uint64),
            ("ri_proc_start_abstime", ct.c_uint64),
            ("ri_proc_exit_abstime", ct.c_uint64),
            ("_pad", ct.c_uint8 * 64),
        ]

    fn = _darwin_proc_rusage_fn()
    info = _RUsageInfoV0()
    if fn(pid, 0, ct.byref(info)) != 0:  # RUSAGE_INFO_V0 = 0
        raise OSError(f"proc_pid_rusage failed for pid {pid}")
    return max(int(info.ri_phys_footprint), int(info.ri_resident_size))


def _cap_rlimit(res_id: int, limit: int) -> None:
    import resource

    _, hard = resource.getrlimit(res_id)
    target = limit if hard == resource.RLIM_INFINITY else min(limit, hard)
    resource.setrlimit(res_id, (target, target))


def _apply_limits() -> None:
    if sys.platform == "darwin":
        import resource

        # macOS XNU rejects or ignores RLIMIT_AS for modern processes. Apply
        # supported kernel limits, require live proc_pid_rusage telemetry (fail
        # closed if unavailable), and combine with parent footprint watching,
        # post-exec peak RSS checks, and NumPy allocation guards.
        _cap_rlimit(resource.RLIMIT_CORE, 0)
        _cap_rlimit(resource.RLIMIT_CPU, 10)
        if _darwin_proc_memory_bytes(os.getpid()) <= 0:
            raise OSError("darwin memory telemetry unavailable")
        return
    if os.name == "posix":
        import resource
        resource.setrlimit(resource.RLIMIT_AS, (MEMORY_LIMIT, MEMORY_LIMIT))
        if resource.getrlimit(resource.RLIMIT_AS)[0] != MEMORY_LIMIT:
            raise OSError("resource limit unavailable")
        return
    if os.name != "nt":
        raise OSError("unsupported platform")

    import ctypes as ct
    from ctypes.wintypes import DWORD, HANDLE

    class Basic(ct.Structure):
        _fields_ = [
            ("times", ct.c_int64 * 2), ("flags", DWORD),
            ("min_ws", ct.c_size_t), ("max_ws", ct.c_size_t),
            ("active", DWORD), ("affinity", ct.c_size_t),
            ("priority", DWORD), ("scheduling", DWORD),
        ]

    class Extended(ct.Structure):
        _fields_ = [
            ("basic", Basic), ("io", ct.c_uint64 * 6), ("process_memory", ct.c_size_t),
            ("job_memory", ct.c_size_t), ("peak_process", ct.c_size_t), ("peak_job", ct.c_size_t),
        ]

    kernel = ct.WinDLL("kernel32", use_last_error=True)
    kernel.CreateJobObjectW.restype = HANDLE
    kernel.GetCurrentProcess.restype = HANDLE
    kernel.SetInformationJobObject.argtypes = [HANDLE, ct.c_int, ct.c_void_p, DWORD]
    kernel.AssignProcessToJobObject.argtypes = [HANDLE, HANDLE]
    limits = Extended()
    limits.basic.flags = 0x100 | 0x08  # PROCESS_MEMORY | ACTIVE_PROCESS
    limits.basic.active = 1
    limits.process_memory = MEMORY_LIMIT
    # Keep this handle alive for the lifetime of the isolated interpreter.
    job = kernel.CreateJobObjectW(None, None)
    if not (job and kernel.SetInformationJobObject(job, 9, ct.byref(limits), ct.sizeof(limits))
            and kernel.AssignProcessToJobObject(job, kernel.GetCurrentProcess())):
        raise ct.WinError(ct.get_last_error())


def _shape_elements(shape: object) -> int | None:
    if isinstance(shape, int) and not isinstance(shape, bool):
        return shape if shape >= 0 else None
    if isinstance(shape, (tuple, list)) and all(isinstance(d, int) and not isinstance(d, bool) for d in shape):
        total = 1
        for d in shape:
            if d < 0:
                return None
            total *= d
        return total
    return None


def _dtype_itemsize(np_mod: object, dtype: object) -> int:
    try:
        return int(np_mod.dtype(float if dtype is None else dtype).itemsize)
    except Exception:
        return 8


def _estimate_numpy_bytes(np_mod: object, name: str, args: tuple, kwargs: dict) -> int:
    if name in ("zeros", "ones"):
        shape = args[0] if args else kwargs.get("shape")
        dtype = args[1] if len(args) > 1 else kwargs.get("dtype")
        elems = _shape_elements(shape)
        return elems * _dtype_itemsize(np_mod, dtype) if elems is not None else 0
    if name == "full":
        shape = args[0] if args else kwargs.get("shape")
        fill = args[1] if len(args) > 1 else kwargs.get("fill_value")
        dtype = args[2] if len(args) > 2 else kwargs.get("dtype")
        elems = _shape_elements(shape)
        if elems is None:
            return 0
        if dtype is None and fill is not None:
            try:
                itemsize = int(np_mod.asarray(fill).dtype.itemsize)
            except Exception:
                itemsize = 8
        else:
            itemsize = _dtype_itemsize(np_mod, dtype)
        return elems * itemsize
    if name == "eye":
        n = args[0] if args else kwargs.get("N")
        m = args[1] if len(args) > 1 else kwargs.get("M")
        dtype = args[3] if len(args) > 3 else kwargs.get("dtype")
        if isinstance(n, int) and not isinstance(n, bool) and n > 0:
            cols = m if isinstance(m, int) and not isinstance(m, bool) and m > 0 else n
            return n * cols * _dtype_itemsize(np_mod, dtype)
        return 0
    if name == "linspace":
        num = args[2] if len(args) > 2 else kwargs.get("num", 50)
        dtype = kwargs.get("dtype")
        if isinstance(num, int) and not isinstance(num, bool) and num > 0:
            return num * _dtype_itemsize(np_mod, dtype)
        return 0
    if name == "arange":
        dtype = kwargs.get("dtype")
        start, stop, step = kwargs.get("start"), kwargs.get("stop"), kwargs.get("step", 1)
        if len(args) == 1:
            start, stop = 0, args[0]
        elif len(args) == 2:
            start, stop = args[0], args[1]
        elif len(args) >= 3:
            start, stop, step = args[0], args[1], args[2]
            if len(args) >= 4 and dtype is None:
                dtype = args[3]
        if (isinstance(start, (int, float)) and isinstance(stop, (int, float))
                and isinstance(step, (int, float)) and step != 0
                and math.isfinite(start) and math.isfinite(stop) and math.isfinite(step)):
            count = max(0, math.ceil((stop - start) / step))
            return count * _dtype_itemsize(np_mod, dtype)
        return 0
    if name == "outer":
        a = args[0] if len(args) > 0 else kwargs.get("a")
        b = args[1] if len(args) > 1 else kwargs.get("b")
        size_a = getattr(a, "size", len(a) if isinstance(a, (list, tuple)) else None)
        size_b = getattr(b, "size", len(b) if isinstance(b, (list, tuple)) else None)
        if isinstance(size_a, int) and isinstance(size_b, int) and size_a > 0 and size_b > 0:
            item_a = getattr(getattr(a, "dtype", None), "itemsize", 8)
            item_b = getattr(getattr(b, "dtype", None), "itemsize", 8)
            return size_a * size_b * max(int(item_a), int(item_b))
    return 0


def _reserve_numpy_bytes(requested: int) -> None:
    if requested <= 0:
        return
    if requested > MEMORY_LIMIT:
        raise MemoryError("array exceeds memory limit")
    if _LIVE_NUMPY_BYTES[0] + requested > MEMORY_LIMIT:
        gc.collect()
        if _LIVE_NUMPY_BYTES[0] + requested > MEMORY_LIMIT:
            raise MemoryError("array exceeds memory limit")


def _track_numpy_value(value: object) -> None:
    if isinstance(value, tuple):
        for item in value:
            _track_numpy_value(item)
        return
    nbytes = getattr(value, "nbytes", None)
    if not isinstance(nbytes, int) or nbytes <= 0:
        return
    if nbytes > MEMORY_LIMIT:
        raise MemoryError("array exceeds memory limit")
    if getattr(value, "base", None) is not None:
        return
    obj_id = id(value)
    if obj_id in _LIVE_NUMPY_REFS:
        return
    if _LIVE_NUMPY_BYTES[0] + nbytes > MEMORY_LIMIT:
        gc.collect()
        if _LIVE_NUMPY_BYTES[0] + nbytes > MEMORY_LIMIT:
            raise MemoryError("array exceeds memory limit")
    try:
        def _release(_ref: weakref.ref, key: int = obj_id) -> None:
            entry = _LIVE_NUMPY_REFS.pop(key, None)
            if entry is not None:
                _LIVE_NUMPY_BYTES[0] = max(0, _LIVE_NUMPY_BYTES[0] - entry[1])
        ref = weakref.ref(value, _release)
    except TypeError:
        return
    _LIVE_NUMPY_REFS[obj_id] = (ref, nbytes)
    _LIVE_NUMPY_BYTES[0] += nbytes


def _wrap_numpy(np_mod: object, name: str, attr: object) -> object:
    if not callable(attr) or isinstance(attr, type):
        return attr

    def wrapped(*args, **kwargs):
        est = _estimate_numpy_bytes(np_mod, name, args, kwargs)
        if est:
            _reserve_numpy_bytes(est)
        result = attr(*args, **kwargs)
        _track_numpy_value(result)
        return result

    return wrapped


def _module(name: str) -> SimpleNamespace:
    source = importlib.import_module(name)
    if name in ("numpy", "numpy.linalg"):
        np_root = source if name == "numpy" else importlib.import_module("numpy")
        view = SimpleNamespace(**{n: _wrap_numpy(np_root, n, getattr(source, n)) for n in EXPORTS[name]})
    else:
        view = SimpleNamespace(**{n: getattr(source, n) for n in EXPORTS[name]})
    if name == "numpy":
        view.linalg = _module("numpy.linalg")
    return view


def _audit(event: str, args: tuple) -> None:
    roots = (sys.base_prefix + os.sep, sys.prefix + os.sep)
    if event == "os.listdir" and isinstance(args[0], str) and os.path.abspath(args[0]).startswith(roots):
        return
    if event == "open":
        path, mode, flags = args
        # Permit read-only lazy imports from the isolated Python installation.
        if (isinstance(path, str) and mode in ("r", "rb") and not flags & (os.O_WRONLY | os.O_RDWR)
                and path.endswith((".py", ".pyc")) and os.path.abspath(path).startswith(roots)):
            return
        raise PermissionError("file access denied")
    if event.startswith(("socket.", "subprocess.", "ctypes.", "os.", "winreg.")):
        raise PermissionError("system access denied")
    if event == "exec" and args[0].co_filename == "<string>":
        raise PermissionError("dynamic evaluation denied")


def _child() -> int:
    try:
        _apply_limits()
    except Exception:
        return LIMIT_UNAVAILABLE
    peak_mem = None
    if sys.platform == "darwin":
        import resource

        getrusage, rusage_self = resource.getrusage, resource.RUSAGE_SELF
        peak_mem = lambda: int(getrusage(rusage_self).ru_maxrss)
    try:
        code = sys.stdin.read(MAX_CODE_BYTES + 1)
        if not validate_code_ast(code)[0]:
            return 1
        modules = {}
        for node in ast.walk(ast.parse(code)):
            if isinstance(node, ast.ImportFrom):
                modules[node.module] = None
            elif isinstance(node, ast.Import):
                modules.update((a.name, None) for a in node.names)
        views = {name: _module(name) for name in modules}

        def safe_import(name, globals=None, locals=None, fromlist=(), level=0):
            if level or name not in views:
                raise ImportError("unsupported module")
            return views[name]

        names = (
            "abs all any bool complex dict divmod enumerate filter float frozenset int isinstance "
            "len list map max min pow print range repr reversed round set slice sorted str sum tuple "
            "zip Exception ValueError ZeroDivisionError AssertionError TypeError ArithmeticError"
        )
        allowed = {n: getattr(builtins, n) for n in names.split()}
        allowed["__import__"] = safe_import
        env = {"__builtins__": allowed}
        compiled = compile(code, "<lecturelens-sandbox>", "exec")
        sys.addaudithook(_audit)
        exec(compiled, env, env)
        if peak_mem is not None and peak_mem() > MEMORY_LIMIT:
            return MEMORY_EXCEEDED
        return 0
    except MemoryError:
        return MEMORY_EXCEEDED
    except BaseException as exc:
        print(type(exc).__name__, file=sys.stderr)
        return 1


def run_sandboxed_python(code: str, timeout_sec: float = 5.0) -> SandboxExecResult:
    """Validate and execute pure STEM/Quant Python code inside an isolated subprocess."""
    start = time.perf_counter()
    ok, err_code, err_msg = validate_code_ast(code)
    if not ok:
        return SandboxExecResult(
            passed=False,
            stdout="",
            stderr=err_msg,
            error_code=err_code,
            latency_ms=int((time.perf_counter() - start) * 1000),
        )

    # Legacy Worker clients can request up to 8s. Enforce the same hard
    # execution cap here even when the caller did not go through Go Core.
    clamped_timeout = max(0.5, min(float(timeout_sec), 5.0))
    minimal_env = {
        "PYTHONIOENCODING": "utf-8",
        "PYTHONUTF8": "1",
        "PYTHONDONTWRITEBYTECODE": "1",
        "OPENBLAS_NUM_THREADS": "1",
        "OMP_NUM_THREADS": "1",
    }
    if os.name == "nt" and "SYSTEMROOT" in os.environ:
        minimal_env["SYSTEMROOT"] = os.environ["SYSTEMROOT"]

    with tempfile.TemporaryDirectory(prefix="ll-sbx-") as tmpdir:
        proc = subprocess.Popen(
            [sys.executable, "-I", "-B", "-X", "utf8", os.path.abspath(__file__)],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            cwd=tmpdir, env=minimal_env,
        )
        overflow = threading.Event()
        memory_exceeded = threading.Event()
        done = threading.Event()
        stdout, stderr = bytearray(), bytearray()

        def drain(stream, sink):
            with stream:
                while chunk := stream.read(4096):
                    remaining = MAX_OUTPUT_CHARS - len(sink)
                    sink.extend(chunk[:remaining])
                    if len(chunk) > remaining:
                        overflow.set()
                        proc.kill()
                        break

        def feed():
            try:
                with proc.stdin:
                    proc.stdin.write(code.encode("utf-8"))
            except BrokenPipeError:
                pass

        def watch_memory():
            pid = getattr(proc, "pid", None)
            if not isinstance(pid, int) or pid <= 0:
                return
            while not done.is_set() and proc.poll() is None:
                try:
                    if _darwin_proc_memory_bytes(pid) > MEMORY_LIMIT:
                        memory_exceeded.set()
                        proc.kill()
                        break
                except OSError:
                    if proc.poll() is not None:
                        break
                done.wait(0.005)

        threads = [
            threading.Thread(target=drain, args=(proc.stdout, stdout)),
            threading.Thread(target=drain, args=(proc.stderr, stderr)),
            threading.Thread(target=feed),
        ]
        if sys.platform == "darwin":
            threads.append(threading.Thread(target=watch_memory))
        timed_out = False
        for thread in threads:
            thread.start()
        try:
            proc.wait(timeout=clamped_timeout)
        except subprocess.TimeoutExpired:
            timed_out = True
            proc.kill()
            proc.wait()
        finally:
            done.set()
            for thread in threads:
                thread.join()

    failure, reason = "", ""
    if timed_out:
        failure, reason = "timeout", "验算超时，已终止计算。"
    elif memory_exceeded.is_set():
        failure, reason = "memory_limit", "验算超出内存上限。"
    elif overflow.is_set():
        failure, reason = "output_limit", "验算输出过长。"
    elif proc.returncode == LIMIT_UNAVAILABLE:
        failure, reason = "limit_unavailable", "无法设置资源限制，已拒绝执行。"
    elif proc.returncode == MEMORY_EXCEEDED:
        failure, reason = "memory_limit", "验算超出内存上限。"
    elif proc.returncode:
        failure = "runtime_error"
        reason = stderr.decode("utf-8", "replace").strip() or "验算异常终止。"
    out_text = "" if failure in ("memory_limit", "limit_unavailable") else stdout.decode("utf-8", "replace").strip()
    return SandboxExecResult(not failure, out_text, reason,
                             failure, int((time.perf_counter() - start) * 1000))


if __name__ == "__main__":
    sys.exit(_child())
