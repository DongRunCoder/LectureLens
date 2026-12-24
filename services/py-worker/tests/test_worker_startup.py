"""Exercise a real supervised Worker with its stdin pipe held open by Core."""

import json
import os
from pathlib import Path
import subprocess
import sys
import tomllib
from urllib.error import HTTPError
from urllib.request import Request, urlopen


def test_distribution_version_matches_desktop():
    root = Path(__file__).resolve().parents[1]
    manifest = json.loads((root.parents[1] / "package.json").read_text(encoding="utf-8"))
    project = tomllib.loads((root / "pyproject.toml").read_text(encoding="utf-8"))
    assert project["project"]["version"] == manifest["version"]


def test_worker_can_load_numpy_while_stdin_is_monitored(tmp_path):
    token = "local-worker-fixture"
    env = dict(os.environ, PY_WORKER_TOKEN=token, LECTURE_LENS_DATA_DIR=str(tmp_path),
               LECTURE_LENS_WHISPER_MODEL="", LECTURE_LENS_VERSION="1.2.3")
    with subprocess.Popen(
        [sys.executable, "-B", "-m", "app.main", "--port", "0", "--watch-stdin"],
        cwd=Path(__file__).resolve().parents[1], env=env,
        stdin=subprocess.PIPE, stdout=subprocess.PIPE,
    ) as worker:
        try:
            ready = json.loads(worker.stdout.readline())
            assert ready["event"] == "ready"
            assert ready["version"] == "1.2.3"
            # PCM decoding needs NumPy even with no optional packages or weights.
            req = Request(
                f"http://127.0.0.1:{ready['port']}/v1/asr/vad-transcribe",
                data=b'{"pcm":"AAA="}',
                headers={"Authorization": f"Bearer {token}", "Content-Type": "application/json"},
            )
            try:
                with urlopen(req, timeout=6):
                    raise AssertionError("an empty profile should have no ASR weights")
            except HTTPError as error:
                with error:
                    assert error.code == 503
                    assert json.load(error)["detail"]["code"] == "asr_engine_not_installed"
        finally:
            worker.stdin.close()
            try:
                worker.wait(timeout=10)
            except subprocess.TimeoutExpired:
                worker.kill()
                raise
        assert worker.returncode == 0

def test_httpx_in_runtime_dependencies():
    import tomllib
    from pathlib import Path

    root = Path(__file__).resolve().parents[1]
    project = tomllib.loads((root / "pyproject.toml").read_text("utf-8"))["project"]
    assert any(req.startswith("httpx>=") for req in project["dependencies"])
    lock = tomllib.loads((root / "uv.lock").read_text("utf-8"))
    package = next(p for p in lock["package"] if p["name"] == project["name"])
    assert "httpx" in {req["name"] for req in package["dependencies"]}
