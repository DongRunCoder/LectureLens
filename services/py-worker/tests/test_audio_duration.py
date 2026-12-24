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


@pytest.mark.parametrize("rate,minutes", [(44100, 45), (48000, 60)])
def test_split_long_media_by_actual_samples(tmp_path, monkeypatch, rate, minutes):
    import wave
    monkeypatch.setenv("LECTURE_LENS_DATA_DIR", str(tmp_path))
    directory = tmp_path / "media" / "lecture"
    directory.mkdir(parents=True)
    source = directory / "source-fixture.wav"
    count = minutes * 60
    with wave.open(str(source), "wb") as w:
        w.setparams((1, 2, rate, 0, "NONE", "NONE"))
        quiet = bytes(rate * 2)
        marker = (np.sin(np.arange(rate) * .05) * 5000).astype("<i2").tobytes()
        for second in range(count):
            w.writeframesraw(marker if second in (0, count // 2, count - 1) else quiet)
        w.writeframesraw(marker[:rate])
    with TestClient(create_app(token="fixture")) as client:
        payload = {"audio_path": str(source), "generation": 1}
        assert client.post("/v1/asr/split", json=payload).status_code == 401
        response = client.post("/v1/asr/split", json=payload, headers={"Authorization": "Bearer fixture"})
        assert response.status_code == 200, response.text
    out = response.json()
    cursor = 0
    markers = []
    for i, part in enumerate(out["slices"]):
        assert part["start_sample"] == cursor
        with wave.open(str(directory / f"source-fixture-1-{i}.wav"), "rb") as audio:
            assert audio.getframerate() == 16000 and audio.getnframes() <= 30 * 16000
            pcm = np.frombuffer(audio.readframes(audio.getnframes()), "<i2")
            for goal in (0, count * 8000, (count - 1) * 16000, out["sample_count"] - 1000):
                if cursor <= goal < part["end_sample"]:
                    pos = goal - cursor
                    assert np.max(np.abs(pcm[pos:pos + 16])) > 500
                    markers.append(goal)
            cursor += len(pcm)
        assert cursor == part["end_sample"]
    assert cursor == out["sample_count"] == count * 16000 + 8000
    assert len(markers) == 4


@pytest.mark.parametrize("suffix", [".mp4", ".mov", ".mkv"])
def test_split_vbr_with_nonzero_origin(tmp_path, monkeypatch, suffix):
    from app.asr import split_media
    monkeypatch.setenv("LECTURE_LENS_DATA_DIR", str(tmp_path))
    folder = tmp_path / "media" / "lecture"
    folder.mkdir(parents=True)
    path = folder / ("source-sample" + suffix)
    with av.open(str(path), "w") as c:
        stream = c.add_stream("aac", rate=48000)
        stream.codec_context.layout = "mono"
        for i in range(120):
            data = (np.sin(np.arange(960) * .09) * (1000 + i * 20)).astype("<i2")
            frame = av.AudioFrame.from_ndarray(data[None, :], format="s16", layout="mono")
            frame.sample_rate = 48000
            frame.time_base = Fraction(1, 48000)
            frame.pts = 96000 + 960 * i
            for packet in stream.encode(frame):
                c.mux(packet)
        for packet in stream.encode(None):
            c.mux(packet)
    with av.open(str(path)) as c:
        decoded = sum(f.samples for f in c.decode(audio=0))
    out = split_media(str(path), 2)
    assert out["slices"][0]["start_sample"] == 0
    assert abs(out["sample_count"] - decoded / 3) <= 1


def test_split_rejects_video_without_audio(tmp_path, monkeypatch):
    from app.asr import split_media
    monkeypatch.setenv("LECTURE_LENS_DATA_DIR", str(tmp_path))
    folder = tmp_path / "media" / "lecture"
    folder.mkdir(parents=True)
    path = folder / "source-sample.mp4"
    with av.open(str(path), "w") as c:
        stream = c.add_stream("mpeg4", rate=24)
        stream.codec_context.width, stream.codec_context.height = 64, 64
        for packet in stream.encode(av.VideoFrame(64, 64, "yuv420p")) + stream.encode(None):
            c.mux(packet)
    with pytest.raises(ValueError, match="no audio"):
        split_media(str(path), 1)
