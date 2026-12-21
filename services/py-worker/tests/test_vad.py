import base64
from types import SimpleNamespace
from fastapi.testclient import TestClient
from app.asr import WhisperEngine
from app.main import create_app


def test_vad_pcm_is_bounded_and_filters_on_worker(monkeypatch):
    engine = WhisperEngine()
    def transcribe(audio, **kw):
        assert len(audio) == 24000
        assert kw["vad_filter"] and kw["vad_parameters"]["max_speech_duration_s"] == 3
        assert kw["initial_prompt"] == "Eigenvalue"
        return [SimpleNamespace(start=0.1, end=0.6, text="Hello")], None

    monkeypatch.setattr(engine, "_ensure_model", lambda: SimpleNamespace(transcribe=transcribe))
    client = TestClient(create_app("token", asr_engine=engine))
    url = "/v1/asr/vad-transcribe"
    payload = {"pcm": base64.b64encode(bytes(48000)).decode(), "initial_prompt": "Eigenvalue"}
    assert client.post(url, json=payload).status_code == 401
    client.headers["Authorization"] = "Bearer token"
    assert client.post(url, json=payload).json()["segments"][0]["end_ms"] == 600
    assert client.post(url, json={"pcm": "!"}).status_code == 400
