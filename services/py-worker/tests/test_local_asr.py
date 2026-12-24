import sys
from types import SimpleNamespace

from app import asr


def test_whisper_never_downloads_implicitly(monkeypatch, tmp_path):
    calls = []
    monkeypatch.setenv("LECTURE_LENS_DATA_DIR", str(tmp_path))
    monkeypatch.setattr(asr.importlib.util, "find_spec", lambda _: True)
    monkeypatch.setitem(sys.modules, "faster_whisper", SimpleNamespace(
        WhisperModel=lambda name, **options: calls.append(options) or object()
    ))
    engine = asr.WhisperEngine("base.en")
    assert engine._ensure_model() is engine._ensure_model()
    assert calls[0]["local_files_only"] is True
    assert calls[0]["download_root"] == str(tmp_path / "models")


def test_whisper_retries_lazy_cuda_failure_on_cpu_once(monkeypatch, tmp_path):
    loaded = []

    def load(name, *, device, **options):
        loaded.append(device)
        assert options["local_files_only"] and options["compute_type"] == "int8"

        def decode():
            if device == "cuda":
                raise RuntimeError("missing CUDA runtime")
            yield SimpleNamespace(start=0.0, end=0.2, text="Local")

        return SimpleNamespace(transcribe=lambda *_args, **_kwargs: (decode(), None))

    monkeypatch.setenv("LECTURE_LENS_DATA_DIR", str(tmp_path))
    monkeypatch.setattr(asr.importlib.util, "find_spec", lambda _: True)
    monkeypatch.setitem(sys.modules, "ctranslate2", SimpleNamespace(get_cuda_device_count=lambda: 1))
    monkeypatch.setitem(sys.modules, "faster_whisper", SimpleNamespace(WhisperModel=load))
    engine = asr.WhisperEngine("base.en")
    for _ in range(2):
        assert engine._recognize("fixture", "en", "")[0]["text"] == "Local"
    assert loaded == ["cuda", "cpu"]

def test_model_selection_rejects_path_and_english_only_for_mixed():
    import pytest
    for requested, language in [("../model", "en"), ("whisper-small.en-int8", "auto")]:
        with pytest.raises(ValueError):
            asr.WhisperEngine.selected_model(requested, language)
    assert asr.WhisperEngine.selected_model("whisper-large-v3-turbo-int8", "auto") == "whisper-large-v3-turbo-int8"
