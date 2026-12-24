from __future__ import annotations

import base64
import importlib.util
import os
import threading
from pathlib import Path
from typing import Any

# Load native NumPy extensions on the main thread before the Windows stdin
# watcher blocks on Core's pipe. Lazy imports from OCR/ASR threads can stall.
import numpy as np

MAX_AUDIO_BYTES = 100 * 1024 * 1024


def audio_duration_ms(audio_path: str) -> int:
    """Probe a local recording's audio stream, including WebM without a duration header."""
    import av

    path = Path(audio_path)
    size = path.stat().st_size
    if size == 0 or size > MAX_AUDIO_BYTES:
        raise ValueError("invalid audio size")
    container_type = {".wav": "wav", ".webm": "matroska", ".mp3": "mp3", ".m4a": "mov", ".ogg": "ogg", ".flac": "flac"}.get(path.suffix.lower())
    if container_type is None:
        raise ValueError("unsupported audio container")

    with path.open("rb") as audio, av.open(audio, mode="r", format=container_type) as container:
        if not container.streams.audio:
            raise ValueError("no audio stream")
        stream = container.streams.audio[0]
        packets = container.demux(stream)
        first = next((p for p in packets if p.size > 0 and p.pts is not None), None)
        if first is None:
            raise ValueError("empty audio stream")
        # A stream's duration takes precedence over a possibly longer video track.
        if stream.duration and stream.duration > 0 and stream.time_base:
            return max(1, round(stream.duration * stream.time_base * 1000))
        if container.duration and container.duration > 0 and not container.streams.video:
            return max(1, round(container.duration * 1000 / av.time_base))

        start = stream.start_time if stream.start_time is not None else first.pts
        end = first.pts + (first.duration or 0)
        prev = first.pts
        interval = first.duration or 0
        for packet in packets:
            if packet.size == 0 or packet.pts is None:
                continue
            if packet.pts > prev:
                interval = packet.pts - prev
            end = max(end, packet.pts + (packet.duration or interval))
            prev = packet.pts
        if end <= start or not stream.time_base:
            raise ValueError("no readable audio duration")
        return max(1, round((end - start) * stream.time_base * 1000))


def split_media(audio_path: str, generation: int) -> dict:
    """Decode only the selected audio track, retaining a single bounded PCM window."""
    import re
    import shutil
    import wave
    import av

    base = os.environ.get("LECTURE_LENS_DATA_DIR")
    source = Path(audio_path)
    formats = {".mp4": "mov", ".mov": "mov", ".m4a": "mov", ".webm": "matroska", ".mkv": "matroska",
               ".wav": "wav", ".flac": "flac", ".mp3": "mp3", ".ogg": "ogg"}
    if (not base or source.is_symlink() or generation < 1 or
            source.resolve().parent.parent != (Path(base) / "media").resolve() or
            not re.fullmatch(r"source-[a-zA-Z0-9-]{1,64}", source.stem) or
            source.suffix not in formats or not 0 < source.stat().st_size <= 2 * 1024**3):
        raise ValueError("invalid media")
    rate = 16000
    maximum = 30 * rate
    pending = bytearray()
    written = 0
    parts = []
    created = []

    def emit(n):
        nonlocal written
        if shutil.disk_usage(source.parent).free < 512 * 1024**2 + n * 2:
            raise OSError("storage reserve")
        target = source.with_name(f"{source.stem}-{generation}-{len(parts)}.wav")
        with target.open("xb") as file:
            created.append(target)
            with wave.open(file, "wb") as wav:
                wav.setparams((1, 2, rate, n, "NONE", "NONE"))
                wav.writeframes(pending[:n * 2])
            file.flush()
            os.fsync(file.fileno())
        del pending[:n * 2]
        parts.append({"start_sample": written, "end_sample": written + n})
        written += n

    def consume(frame):
        pending.extend(frame.to_ndarray().astype("<i2", copy=False).tobytes())
        if written + len(pending) // 2 > 6 * 3600 * rate:
            raise ValueError("decoded duration limit")
        while len(pending) >= 2 * (maximum + rate):
            # Last quiet 200 ms boundary in the last five seconds, otherwise the hard limit.
            block = np.frombuffer(pending, "<i2", rate * 5, (maximum - rate * 5) * 2).astype("float32")
            energy = np.mean(block.reshape(-1, rate // 5) ** 2, axis=1)
            quiet = np.flatnonzero(energy < 180 ** 2)
            emit(maximum - (24 - int(quiet[-1])) * (rate // 5) if quiet.size else maximum)

    try:
        with source.open("rb") as file, av.open(file, mode="r", format=formats[source.suffix]) as container:
            if not container.streams.audio:
                raise ValueError("no audio stream")
            resampler = av.AudioResampler(format="s16", layout="mono", rate=rate)
            for frame in container.decode(audio=0):
                frame.pts = None
                for decoded in resampler.resample(frame):
                    consume(decoded)
            for decoded in resampler.resample(None):
                consume(decoded)
        if len(pending) // 2 > maximum:
            emit(maximum - rate)
        if pending:
            emit(len(pending) // 2)
        if written < 16:
            raise ValueError("empty audio stream")
        return {"sample_rate": rate, "sample_count": written, "slices": parts}
    except Exception:
        for file in created:
            file.unlink(missing_ok=True)
        raise


class ASREngineNotInstalledError(RuntimeError):
    """Raised when optional faster-whisper dependency is not installed."""


class WhisperEngine:
    def __init__(self, model_name: str | None = None) -> None:
        self._model_name = model_name or os.environ.get("LECTURE_LENS_WHISPER_MODEL", "base.en")
        self._lock = threading.Lock()
        self._model: Any = None
        self._loaded_name = ""
        self._cuda_disabled = False
        self._using_cuda = False
        self._explicit = model_name or os.environ.get("LECTURE_LENS_WHISPER_MODEL")

    @staticmethod
    def selected_model(requested: str, language: str) -> str:
        if requested not in ("", "whisper-small.en-int8", "whisper-large-v3-turbo-int8"):
            raise ValueError("invalid_model")
        if language not in ("en", "zh", "auto") or (requested == "whisper-small.en-int8" and language != "en"):
            raise ValueError("unsupported_language")
        return requested

    def _ensure_model(self, selected: str = "") -> Any:
        if importlib.util.find_spec("faster_whisper") is None:
            raise ASREngineNotInstalledError(
                "本地 faster-whisper 离线引擎未安装，可运行 uv sync --extra asr 启用离线转写。"
            )
        with self._lock:
            root = Path(os.environ.get("LECTURE_LENS_DATA_DIR") or Path.home() / ".lecture-lens") / "models"
            name = self._model_name
            if selected or not self._explicit:
                for model_id in ("whisper-small.en-int8", "whisper-large-v3-turbo-int8"):
                    if selected and selected != model_id:
                        continue
                    folder = root / model_id
                    if not folder.is_symlink() and not folder.is_junction() and all(
                        (folder / f).is_file() and not (folder / f).is_symlink()
                        for f in ("model.bin", "config.json", "tokenizer.json", "vocabulary.json", "preprocessor_config.json")
                    ):
                        name = str(folder)
                        break
                else:
                    self._model = None
                    raise ASREngineNotInstalledError("请先在本地模型中心安装语音模型。")
            if self._model is None or name != self._loaded_name:
                from faster_whisper import WhisperModel
                options = dict(download_root=str(root), local_files_only=True, compute_type="int8")
                if not self._cuda_disabled:
                    try:
                        import ctranslate2
                        if ctranslate2.get_cuda_device_count():
                            self._model = WhisperModel(name, device="cuda", **options)
                            self._using_cuda = True
                            self._loaded_name = name
                            return self._model
                    except (ImportError, RuntimeError, ValueError, OSError):
                        self._cuda_disabled = True
                self._model = WhisperModel(name, device="cpu", **options)
                self._using_cuda = False
                self._loaded_name = name
            return self._model

    def transcribe(
        self,
        audio_path: str,
        language: str = "en",
        initial_prompt: str = "",
        model_id: str = "",
    ) -> list[dict[str, int | str]]:
        path = Path(audio_path)
        if not path.is_file():
            raise FileNotFoundError("audio_file_not_found")
        if path.stat().st_size > MAX_AUDIO_BYTES:
            raise ValueError("audio_file_too_large")

        return self._recognize(str(path), language, initial_prompt, model_id)

    def transcribe_pcm(self, encoded: str, language: str, initial_prompt: str, model_id: str = ""):
        pcm = base64.b64decode(encoded, validate=True)
        if not pcm or len(pcm) > 256000 or len(pcm) % 2:
            raise ValueError("invalid PCM")
        samples = np.frombuffer(pcm, dtype="<i2").astype("float32") / 32768
        return self._recognize(samples, language, initial_prompt, model_id)

    def _recognize(self, audio, language: str, initial_prompt: str, model_id: str = ""):
        selected = self.selected_model(model_id, language)
        def load():
            return self._ensure_model(selected) if selected else self._ensure_model()
        model = load()
        try:
            return self._decode(model, audio, language, initial_prompt)
        except (RuntimeError, OSError):
            # CTranslate2 can discover a GPU but fail to load its libraries only
            # when we consume the first segment. Retry the whole clip locally.
            with self._lock:
                if model is self._model:
                    if not self._using_cuda:
                        raise
                    self._cuda_disabled = True
                    self._model = None
            return self._decode(load(), audio, language, initial_prompt)

    @staticmethod
    def _decode(model, audio, language: str, initial_prompt: str):
        segments, _info = model.transcribe(
            audio,
            language=None if language == "auto" else language,
            condition_on_previous_text=False,
            vad_filter=True,
            vad_parameters={"max_speech_duration_s": 8, "min_silence_duration_ms": 350, "speech_pad_ms": 120},
            beam_size=1,
            initial_prompt=initial_prompt.strip() or None,
        )
        out: list[dict[str, int | str]] = []
        for seg in segments:
            text = (seg.text or "").strip()
            silence = getattr(seg, "no_speech_prob", 0.0)
            low_confidence = getattr(seg, "avg_logprob", 0.0) < -0.8
            boilerplate = text.lower().rstrip("。.!！") in {
                "thank you for watching", "thanks for watching", "谢谢观看", "感谢收看", "字幕由amara.org社区提供"
            }
            if silence >= 0.85 and low_confidence or silence >= 0.6 and boilerplate:
                continue
            if not text:
                continue
            start_ms = max(0, int(round(float(seg.start) * 1000)))
            end_ms = max(start_ms, int(round(float(seg.end) * 1000)))
            out.append({"start_ms": start_ms, "end_ms": end_ms, "text": text})
        return out
