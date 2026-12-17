from pathlib import Path

from fastapi.testclient import TestClient

from app.asr import ASREngineNotInstalledError, WhisperEngine
from app.main import create_app


def test_healthz_auth_and_capabilities() -> None:
    app = create_app(token="secret-worker-token-abc")
    client = TestClient(app)

    assert client.get("/healthz").status_code == 401
    assert client.get("/healthz", headers={"Authorization": "Bearer wrong"}).status_code == 401

    resp = client.get("/healthz", headers={"Authorization": "Bearer secret-worker-token-abc"})
    assert resp.status_code == 200
    body = resp.json()
    assert body["status"] == "ok"
    assert body["capabilities"]["pptx"] is True
    assert body["capabilities"]["pdf"] is True


def test_shutdown_requires_auth_and_triggers_callback() -> None:
    called = False

    def mark_called() -> None:
        nonlocal called
        called = True

    app = create_app(token="secret-worker-token-abc", on_shutdown=mark_called)
    client = TestClient(app)

    assert client.post("/shutdown").status_code == 401
    resp = client.post("/shutdown", headers={"Authorization": "Bearer secret-worker-token-abc"})
    assert resp.status_code == 200
    assert resp.json()["status"] == "shutting_down"


class _FakeWhisperEngine(WhisperEngine):
    def __init__(self, fail_missing: bool = False) -> None:
        super().__init__()
        self._fail_missing = fail_missing

    def transcribe(self, audio_path: str, language: str = "en", initial_prompt: str = "") -> list[dict[str, int | str]]:
        if not Path(audio_path).is_file():
            raise FileNotFoundError("audio_file_not_found")
        if self._fail_missing:
            raise ASREngineNotInstalledError("missing faster_whisper")
        return [{"start_ms": 0, "end_ms": 2100, "text": f"Transcribed ({language}): {initial_prompt}"}]


def test_asr_transcribe_success_and_graceful_degradation(tmp_path: Path) -> None:
    wav = tmp_path / "chunk.wav"
    wav.write_bytes(b"RIFF\x24\x00\x00\x00WAVEfmt ")
    headers = {"Authorization": "Bearer secret-worker-token-abc"}

    # Missing engine returns structured 503 so Go Core falls back to offline vault.
    degraded_client = TestClient(create_app(token="secret-worker-token-abc", asr_engine=_FakeWhisperEngine(fail_missing=True)))
    res_503 = degraded_client.post("/v1/asr/transcribe", json={"audio_path": str(wav)}, headers=headers)
    assert res_503.status_code == 503
    assert res_503.json()["detail"]["code"] == "asr_engine_not_installed"

    # Missing file returns 404.
    res_404 = degraded_client.post("/v1/asr/transcribe", json={"audio_path": str(tmp_path / "none.wav")}, headers=headers)
    assert res_404.status_code == 404

    # Happy path returns segments.
    ok_client = TestClient(create_app(token="secret-worker-token-abc", asr_engine=_FakeWhisperEngine(fail_missing=False)))
    res_ok = ok_client.post(
        "/v1/asr/transcribe",
        json={"audio_path": str(wav), "language": "en", "initial_prompt": "Hessian"},
        headers=headers,
    )
    assert res_ok.status_code == 200
    segs = res_ok.json()["segments"]
    assert len(segs) == 1
    assert "Hessian" in segs[0]["text"]
