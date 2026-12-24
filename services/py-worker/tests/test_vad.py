import base64
from types import SimpleNamespace
from fastapi.testclient import TestClient
from app.asr import WhisperEngine
from app.main import create_app


def test_vad_pcm_is_bounded_and_filters_on_worker(monkeypatch):
    engine = WhisperEngine()
    def transcribe(audio, **kw):
        assert len(audio) == 24000
        assert kw["vad_filter"] and kw["vad_parameters"]["max_speech_duration_s"] == 8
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

def test_two_minutes_noise_and_mixed_speech(monkeypatch):
    import pytest
    engine = WhisperEngine()
    def transcribe(audio, **kw):
        assert kw["language"] is None and not kw["condition_on_previous_text"]
        segments = [SimpleNamespace(start=0, end=7, no_speech_prob=.91, avg_logprob=-1.3, text="Thank you for watching")]
        if max(audio) > .2:
            segments.append(SimpleNamespace(start=7, end=8, no_speech_prob=.08, avg_logprob=-.12, text="梯度 descent"))
        return segments, None
    monkeypatch.setattr(engine, "_ensure_model", lambda: SimpleNamespace(transcribe=transcribe))
    noise = bytes([48, 0, 225, 255]) * 64000
    for _ in range(15):
        assert engine.transcribe_pcm(base64.b64encode(noise), "auto", "") == []
    voice = noise[:-32000] + bytes([0, 80]) * 16000
    assert engine.transcribe_pcm(base64.b64encode(voice), "auto", "")[0]["text"] == "梯度 descent"
    with pytest.raises(ValueError):
        engine.transcribe_pcm(base64.b64encode(voice + bytes(2)), "auto", "")
