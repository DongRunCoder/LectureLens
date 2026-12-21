from fractions import Fraction

import av
import numpy as np
import pytest
from fastapi.testclient import TestClient

from app.main import create_app


@pytest.mark.parametrize(
    ("suffix", "encoder", "options"),
    [
        (".wav", "pcm_s16le", {}),
        (".mp3", "libmp3lame", {}),
        (".m4a", "aac", {}),
        (".flac", "flac", {}),
        (".ogg", "libopus", {}),
        (".webm", "libopus", {"live": "1"}),
    ],
)
def test_probe_recording_without_whisper(tmp_path, suffix, encoder, options):
    path = tmp_path / ("recording" + suffix)
    rate = 48000
    duration = 2400
    samples = (np.sin(np.arange(rate * duration // 1000) * 0.1) * 4000).astype(np.int16)
    with av.open(str(path), "w", options=options) as container:
        stream = container.add_stream(encoder, rate=rate)
        stream.codec_context.layout = "mono"
        for start in range(0, samples.size, 960):
            frame = av.AudioFrame.from_ndarray(samples[None, start : start + 960], format="s16", layout="mono")
            frame.sample_rate = rate
            frame.time_base = Fraction(1, rate)
            frame.pts = start
            for packet in stream.encode(frame):
                container.mux(packet)
        for packet in stream.encode(None):
            container.mux(packet)

    with TestClient(create_app(token="fixture")) as client:
        payload = {"audio_path": str(path)}
        assert client.post("/v1/asr/duration", json=payload).status_code == 401
        response = client.post("/v1/asr/duration", json=payload, headers={"Authorization": "Bearer fixture"})
    assert response.status_code == 200, response.text
    assert abs(response.json()["duration_ms"] - duration) <= 70


def test_probe_rejects_unreadable_audio(tmp_path):
    path = tmp_path / "corrupt.webm"
    path.write_bytes(b"\x1a\x45\xdf\xa3" + bytes(21))
    with TestClient(create_app(token="fixture")) as client:
        response = client.post("/v1/asr/duration", json={"audio_path": str(path)}, headers={"Authorization": "Bearer fixture"})
    assert response.status_code == 400
