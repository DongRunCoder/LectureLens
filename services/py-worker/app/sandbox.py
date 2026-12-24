from __future__ import annotations

import ast
import builtins
import importlib
import math
import cmath
import threading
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


def _apply_limits() -> None:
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


def _module(name: str) -> SimpleNamespace:
    source = importlib.import_module(name)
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

        threads = [
            threading.Thread(target=drain, args=(proc.stdout, stdout)),
            threading.Thread(target=drain, args=(proc.stderr, stderr)),
            threading.Thread(target=feed),
        ]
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
            for thread in threads:
                thread.join()

    failure, reason = "", ""
    if timed_out:
        failure, reason = "timeout", "验算超时，已终止计算。"
    elif overflow.is_set():
        failure, reason = "output_limit", "验算输出过长。"
    elif proc.returncode == LIMIT_UNAVAILABLE:
        failure, reason = "limit_unavailable", "无法设置资源限制，已拒绝执行。"
    elif proc.returncode == MEMORY_EXCEEDED:
        failure, reason = "memory_limit", "验算超出内存上限。"
    elif proc.returncode:
        failure = "runtime_error"
        reason = stderr.decode("utf-8", "replace").strip() or "验算异常终止。"
    return SandboxExecResult(not failure, stdout.decode("utf-8", "replace").strip(), reason,
                             failure, int((time.perf_counter() - start) * 1000))


if __name__ == "__main__":
    sys.exit(_child())
