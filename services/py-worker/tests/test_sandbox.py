from __future__ import annotations

import importlib.util
import subprocess
from unittest.mock import patch

from fastapi.testclient import TestClient

from app.main import create_app
from app.sandbox import run_sandboxed_python, validate_code_ast


def test_sandbox_blocks_security_escapes() -> None:
    malicious_cases = [
        ("import os\nprint(os.listdir('.'))", "forbidden_import"),
        ("from subprocess import Popen", "forbidden_import"),
        ("open('/etc/passwd').read()", "forbidden_builtin"),
        ("eval('1+1')", "forbidden_builtin"),
        ("().__class__.__base__.__subclasses__()", "forbidden_dunder"),
        ("getattr(int, '__class__')", "forbidden_builtin"),
    ]
    for code, expected_err in malicious_cases:
        ok, err_code, _ = validate_code_ast(code)
        assert not ok, f"expected blocked: {code}"
        assert err_code == expected_err


def test_sandbox_enforces_timeout() -> None:
    res = run_sandboxed_python("x = 0\nwhile True:\n    x += 1\n", timeout_sec=0.6)
    assert not res.passed
    assert res.error_code == "timeout"


def test_sandbox_caps_legacy_timeout_and_kills_child() -> None:
    with patch("app.sandbox.subprocess.Popen") as launch:
        child = launch.return_value
        child.stdout.read.return_value = child.stderr.read.return_value = b""
        child.wait.side_effect = [subprocess.TimeoutExpired("python", 5), -1]
        result = run_sandboxed_python("print(1)", timeout_sec=8)
        assert child.wait.call_args_list[0].kwargs["timeout"] == 5.0
        child.kill.assert_called_once_with()
        assert child.wait.call_count == 2
        assert result.error_code == "timeout"


def test_sandbox_math_and_quantitative_verification() -> None:
    code = (
        "import math\n"
        "cf = [-100, 40, 50, 60]\n"
        "r = 0.10\n"
        "npv = sum(c / ((1 + r) ** t) for t, c in enumerate(cf))\n"
        "assert abs(npv - 22.7648384673) < 1e-4\n"
        "print(f'NPV={npv:.4f}')\n"
    )
    res = run_sandboxed_python(code)
    assert res.passed, res.stderr
    assert "NPV=22.7648" in res.stdout


def test_sandbox_sympy_and_numpy_if_installed() -> None:
    if importlib.util.find_spec("sympy") is not None:
        res = run_sandboxed_python(
            "import sympy as sp\n"
            "x = sp.Symbol('x')\n"
            "d = sp.diff(x**3 + 2*x, x)\n"
            "assert sp.simplify(d - (3*x**2 + 2)) == 0\n"
            "print(d)\n"
        )
        assert res.passed, res.stderr
        assert "3*x**2 + 2" in res.stdout

    if importlib.util.find_spec("numpy") is not None:
        res = run_sandboxed_python(
            "import numpy as np\n"
            "A = np.array([[2.0, 0.0], [0.0, 5.0]])\n"
            "eigs = sorted(np.linalg.eigvals(A).real.tolist())\n"
            "assert eigs == [2.0, 5.0]\n"
            "print(eigs)\n"
        )
        assert res.passed, res.stderr
        assert "[2.0, 5.0]" in res.stdout


def test_sandbox_http_endpoint_requires_auth_and_runs() -> None:
    app = create_app(token="sbx-secret")
    client = TestClient(app)

    unauth = client.post("/v1/sandbox/exec", json={"code": "print(1+1)"})
    assert unauth.status_code == 401

    resp = client.post(
        "/v1/sandbox/exec",
        headers={"Authorization": "Bearer sbx-secret"},
        json={"code": "import math\nprint(math.factorial(6))"},
    )
    assert resp.status_code == 200
    body = resp.json()
    assert body["passed"] is True
    assert body["stdout"] == "720"


def test_sandbox_exposes_only_math_capabilities() -> None:
    for source in (
        "import numpy as np\nnp.load('fixture', allow_pickle=True)",
        "from numpy import save",
        "import numpy as np\nnp.fromfile('fixture')",
        "import numpy as np\nnp.array([1]).tofile('fixture')",
        "import numpy.lib",
        "from sympy import *",
        "import numpy as np\nnp.array([1], allow_pickle=True)",
    ):
        assert not validate_code_ast(source)[0]


def test_sandbox_stops_excessive_output() -> None:
    res = run_sandboxed_python("for i in range(200):\n    print('x' * 1024)")
    assert not res.passed and res.error_code == "output_limit"
    assert len(res.stdout) <= 16384


def test_sandbox_grading_protocol() -> None:
    res = run_sandboxed_python(
        "from fractions import Fraction\nimport json\n"
        "print(json.dumps({'matched': Fraction('0.5') == Fraction(1, 2)}))"
    )
    assert res.passed and res.stdout == '{"matched": true}'


def test_sandbox_refuses_to_run_without_limits() -> None:
    from app import sandbox
    with patch.object(sandbox, "_apply_limits", side_effect=OSError), \
            patch("sys.stdin") as stdin:
        assert sandbox._child() == sandbox.LIMIT_UNAVAILABLE
        stdin.read.assert_not_called()


def test_sandbox_enforces_process_memory_limit() -> None:
    from app.sandbox import MEMORY_LIMIT
    result = run_sandboxed_python(f"print(len([0] * {MEMORY_LIMIT // 4}))")
    assert not result.passed and result.error_code == "memory_limit"
    assert run_sandboxed_python("print(2)").stdout == "2"


def test_sandbox_caps_numpy_allocations() -> None:
    result = run_sandboxed_python("import numpy as np\nprint(np.zeros((100000, 100000)).size)")
    assert not result.passed and result.error_code == "memory_limit"
    for expr in (
        "import numpy as np\nprint(np.ones((100000, 100000)).size)",
        "import numpy as np\nprint(np.full((100000, 100000), 1).size)",
        "import numpy as np\nprint(np.eye(100000).size)",
    ):
        blocked = run_sandboxed_python(expr)
        assert not blocked.passed and blocked.error_code == "memory_limit"
    ok = run_sandboxed_python("import numpy as np\na = np.array([1, 2], dtype=np.float64)\nprint(int(np.sum(a)))")
    assert ok.passed and ok.stdout == "3"


def test_sandbox_darwin_limits_and_watchdog() -> None:
    import sys
    import types
    from app import sandbox

    set_calls: list[tuple[int, tuple[int, int]]] = []
    fake_resource = types.SimpleNamespace(
        RLIMIT_CORE=4,
        RLIMIT_CPU=0,
        RLIM_INFINITY=(1 << 63) - 1,
        getrlimit=lambda _res: (0, (1 << 63) - 1),
        setrlimit=lambda res, lim: set_calls.append((res, lim)),
    )
    with patch.object(sys, "platform", "darwin"), \
            patch.dict(sys.modules, {"resource": fake_resource}), \
            patch.object(sandbox, "_darwin_proc_memory_bytes", return_value=32 * 1024 * 1024):
        sandbox._apply_limits()
    assert (4, (0, 0)) in set_calls
    assert (0, (10, 10)) in set_calls

    with patch.object(sys, "platform", "darwin"), \
            patch.dict(sys.modules, {"resource": fake_resource}), \
            patch.object(sandbox, "_darwin_proc_memory_bytes", side_effect=OSError("unavailable")):
        try:
            sandbox._apply_limits()
            assert False, "expected OSError when darwin memory telemetry is unavailable"
        except OSError:
            pass

    killed = False

    def fake_kill() -> None:
        nonlocal killed
        killed = True

    with patch.object(sys, "platform", "darwin"), \
            patch("app.sandbox.subprocess.Popen") as launch, \
            patch.object(sandbox, "_darwin_proc_memory_bytes", return_value=sandbox.MEMORY_LIMIT + 1):
        child = launch.return_value
        child.pid = 424242
        child.stdout.read.return_value = child.stderr.read.return_value = b""
        child.poll.side_effect = lambda: -9 if killed else None
        child.kill.side_effect = fake_kill

        def wait_until_killed(*_args, **_kwargs):
            import time
            deadline = time.monotonic() + 1.0
            while not killed and time.monotonic() < deadline:
                time.sleep(0.002)
            child.returncode = -9
            return -9

        child.wait.side_effect = wait_until_killed
        result = run_sandboxed_python("print(1)")
        assert not result.passed and result.error_code == "memory_limit"
        child.kill.assert_called_once_with()
