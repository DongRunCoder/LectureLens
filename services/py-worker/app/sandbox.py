from __future__ import annotations

import ast
import os
import subprocess
import sys
import tempfile
import time
from dataclasses import dataclass

ALLOWED_MODULES: frozenset[str] = frozenset(
    {
        "math",
        "cmath",
        "fractions",
        "decimal",
        "statistics",
        "itertools",
        "functools",
        "collections",
        "random",
        "json",
        "sympy",
        "numpy",
    }
)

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
    except SyntaxError as exc:
        return False, "syntax_error", f"Python 语法错误：{exc.msg} (line {exc.lineno})"

    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                root = alias.name.split(".", 1)[0]
                if root not in ALLOWED_MODULES:
                    return False, "forbidden_import", f"沙盒禁止导入模块：{alias.name}"
        elif isinstance(node, ast.ImportFrom):
            if node.level and node.level > 0:
                return False, "forbidden_import", "沙盒禁止相对导入。"
            root = (node.module or "").split(".", 1)[0]
            if root not in ALLOWED_MODULES:
                return False, "forbidden_import", f"沙盒禁止导入模块：{node.module}"
        elif isinstance(node, ast.Attribute):
            if node.attr.startswith("__") or node.attr.endswith("__"):
                return False, "forbidden_dunder", f"沙盒禁止访问受限属性：{node.attr}"
        elif isinstance(node, ast.Name):
            if node.id in BANNED_NAMES or node.id.startswith("__"):
                return False, "forbidden_builtin", f"沙盒禁止调用受限标识符：{node.id}"
        elif isinstance(node, (ast.Global, ast.Nonlocal, ast.AsyncFunctionDef, ast.Await)):
            return False, "forbidden_construct", "沙盒禁止使用异步或全局作用域指令。"

    return True, "", ""


_HARNESS_SCRIPT = r"""
import builtins
import importlib
import sys

ALLOWED = frozenset({
    "math", "cmath", "fractions", "decimal", "statistics",
    "itertools", "functools", "collections", "random", "json",
    "sympy", "numpy",
})

def _safe_import(name, globals=None, locals=None, fromlist=(), level=0):
    if level != 0:
        raise ImportError("Relative imports are forbidden")
    root = name.split(".", 1)[0]
    if root not in ALLOWED:
        raise ImportError(f"Module {name!r} is not allowed in sandbox")
    return importlib.import_module(name)

SAFE_BUILTINS = {
    "__import__": _safe_import,
    "abs": builtins.abs,
    "all": builtins.all,
    "any": builtins.any,
    "bool": builtins.bool,
    "complex": builtins.complex,
    "dict": builtins.dict,
    "divmod": builtins.divmod,
    "enumerate": builtins.enumerate,
    "filter": builtins.filter,
    "float": builtins.float,
    "frozenset": builtins.frozenset,
    "int": builtins.int,
    "isinstance": builtins.isinstance,
    "len": builtins.len,
    "list": builtins.list,
    "map": builtins.map,
    "max": builtins.max,
    "min": builtins.min,
    "pow": builtins.pow,
    "print": builtins.print,
    "range": builtins.range,
    "repr": builtins.repr,
    "reversed": builtins.reversed,
    "round": builtins.round,
    "set": builtins.set,
    "slice": builtins.slice,
    "sorted": builtins.sorted,
    "str": builtins.str,
    "sum": builtins.sum,
    "tuple": builtins.tuple,
    "zip": builtins.zip,
    "Exception": builtins.Exception,
    "ValueError": builtins.ValueError,
    "ZeroDivisionError": builtins.ZeroDivisionError,
    "AssertionError": builtins.AssertionError,
    "TypeError": builtins.TypeError,
    "ArithmeticError": builtins.ArithmeticError,
}

code = sys.stdin.read()
env = {"__builtins__": SAFE_BUILTINS}
exec(compile(code, "<lecturelens-sandbox>", "exec"), env, env)
"""


def _clip(text: str) -> str:
    if len(text) <= MAX_OUTPUT_CHARS:
        return text
    return text[:MAX_OUTPUT_CHARS] + "\n...[truncated]"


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
            [sys.executable, "-c", _HARNESS_SCRIPT],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            cwd=tmpdir,
            env=minimal_env,
            text=True,
            encoding="utf-8",
            errors="replace",
        )
        try:
            stdout, stderr = proc.communicate(input=code, timeout=clamped_timeout)
        except subprocess.TimeoutExpired:
            proc.kill()
            stdout, stderr = proc.communicate()
            return SandboxExecResult(
                passed=False,
                stdout=_clip(stdout),
                stderr=f"验算超时（>{clamped_timeout:.1f}s），已强制终止沙盒进程。",
                error_code="timeout",
                latency_ms=int((time.perf_counter() - start) * 1000),
            )

    latency = int((time.perf_counter() - start) * 1000)
    if proc.returncode != 0:
        return SandboxExecResult(
            passed=False,
            stdout=_clip(stdout.strip()),
            stderr=_clip(stderr.strip() or f"Exited with code {proc.returncode}"),
            error_code="runtime_error",
            latency_ms=latency,
        )
    return SandboxExecResult(
        passed=True,
        stdout=_clip(stdout.strip()),
        stderr=_clip(stderr.strip()),
        error_code="",
        latency_ms=latency,
    )
