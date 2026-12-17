from __future__ import annotations

import importlib.util
import os
import threading
from pathlib import Path
from typing import Any

MAX_AUDIO_BYTES = 100 * 1024 * 1024


class ASREngineNotInstalledError(RuntimeError):
    """Raised when optional faster-whisper dependency is not installed."""


class WhisperEngine:
    def __init__(self, model_name: str | None = None) -> None:
        self._model_name = model_name or os.environ.get("LECTURE_LENS_WHISPER_MODEL", "base.en")
        self._lock = threading.Lock()
        self._model: Any = None

    def _ensure_model(self) -> Any:
        if importlib.util.find_spec("faster_whisper") is None:
            raise ASREngineNotInstalledError(
                "本地 faster-whisper 离线引擎未安装，可运行 uv sync --extra asr 启用离线转写。"
            )
        with self._lock:
            if self._model is None:
                from faster_whisper import WhisperModel  # type: ignore[import-not-found]

                self._model = WhisperModel(self._model_name, device="cpu", compute_type="int8")
            return self._model

    def transcribe(
        self,
        audio_path: str,
        language: str = "en",
        initial_prompt: str = "",
    ) -> list[dict[str, int | str]]:
        path = Path(audio_path)
        if not path.is_file():
            raise FileNotFoundError("audio_file_not_found")
        if path.stat().st_size > MAX_AUDIO_BYTES:
            raise ValueError("audio_file_too_large")

        model = self._ensure_model()
        segments, _info = model.transcribe(
            str(path),
            language=language or "en",
            vad_filter=True,
            initial_prompt=initial_prompt.strip() or None,
        )
        out: list[dict[str, int | str]] = []
        for seg in segments:
            text = (seg.text or "").strip()
            if not text:
                continue
            start_ms = max(0, int(round(float(seg.start) * 1000)))
            end_ms = max(start_ms, int(round(float(seg.end) * 1000)))
            out.append({"start_ms": start_ms, "end_ms": end_ms, "text": text})
        return out
