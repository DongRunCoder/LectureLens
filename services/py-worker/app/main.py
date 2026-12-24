from __future__ import annotations

import argparse
import hmac
import importlib.util
import json
import os
import secrets
import socket
import sys
import threading
from typing import Callable

import uvicorn
from fastapi import Depends, FastAPI, Header, HTTPException, status
from pydantic import BaseModel, Field

from app.asr import ASREngineNotInstalledError, WhisperEngine, audio_duration_ms, split_media
from app.documents import DocumentValidationError, parse_document
from app.sandbox import run_sandboxed_python
from app.vision import VisionEnhancer


class TranscribePayload(BaseModel):
    audio_path: str = Field(min_length=1, max_length=1024)
    language: str = Field(default="en", max_length=16)
    model_id: str = Field(default="", max_length=64)
    initial_prompt: str = Field(default="", max_length=2000)


class VadPayload(TranscribePayload):
    audio_path: str = Field(default="", max_length=4096)
    pcm: str = Field(default="", max_length=341336)


class AudioProbePayload(BaseModel):
    audio_path: str = Field(min_length=1, max_length=4096)


class SplitMediaPayload(AudioProbePayload):
    generation: int = Field(ge=1)


class ParseDocumentPayload(BaseModel):
    file_path: str = Field(min_length=1, max_length=1024)
    vision_base_url: str = Field(default="", max_length=512)
    vision_model: str = Field(default="", max_length=128)
    text_only: bool = False
    page_numbers: list[int] | None = Field(default=None, min_length=1, max_length=8)
    page_start: int | None = Field(default=None, ge=1, le=100000)
    high_resolution: bool = False
    page_from: int = Field(default=1, ge=1, le=100000)
    page_to: int = Field(default=0, ge=0, le=100000)
    page_limit: int = Field(default=16, ge=1, le=16)


class PreviewPayload(BaseModel):
    file_path: str = Field(min_length=1, max_length=4096)
    page_no: int = Field(ge=1, le=100000)
    thumbnail: bool = False
    image_no: int | None = Field(default=None, ge=1, le=1000)


def decode_heic(raw: bytes) -> bytes:
    from io import BytesIO
    from PIL import ImageOps
    import pillow_heif

    image = pillow_heif.open_heif(BytesIO(raw), convert_hdr_to_8bit=True)
    if min(image.size) <= 0 or image.size[0] * image.size[1] > 50_000_000:
        raise ValueError("oversized")
    rgb = ImageOps.exif_transpose(image.to_pillow()).convert("RGB")
    rgb.thumbnail((2048, 2048))
    buf = BytesIO()
    rgb.save(buf, format="PNG")
    return buf.getvalue()


class OCRImagePayload(BaseModel):
    image_path: str = Field(min_length=1, max_length=1024)
    vision_base_url: str = Field(default="", max_length=512)
    vision_model: str = Field(default="", max_length=128)


class SandboxExecPayload(BaseModel):
    code: str = Field(min_length=1, max_length=8192)
    timeout_sec: float = Field(default=5.0, ge=0.5, le=8.0)


def detect_capabilities() -> dict[str, bool]:
    return {
        "pptx": importlib.util.find_spec("pptx") is not None,
        "pdf": importlib.util.find_spec("fitz") is not None,
        "rapidocr": importlib.util.find_spec("rapidocr_onnxruntime") is not None,
        "faster_whisper": importlib.util.find_spec("faster_whisper") is not None,
        "local_vad": all(importlib.util.find_spec(name) is not None for name in ("faster_whisper", "onnxruntime")),
        "sympy": importlib.util.find_spec("sympy") is not None,
        "numpy": importlib.util.find_spec("numpy") is not None,
        "codeact_sandbox": True,
    }


def create_app(
    token: str,
    on_shutdown: Callable[[], None] | None = None,
    asr_engine: WhisperEngine | None = None,
    vision_enhancer: VisionEnhancer | None = None,
) -> FastAPI:
    from contextlib import asynccontextmanager

    @asynccontextmanager
    async def lifespan(_app):
        try:
            yield
        finally:
            enhancer.close()

    app = FastAPI(lifespan=lifespan, title="LectureLens Python Worker", version=os.environ.get("LECTURE_LENS_VERSION", "dev"), docs_url=None, redoc_url=None)
    capabilities = detect_capabilities()
    engine = asr_engine or WhisperEngine()
    enhancer = vision_enhancer or VisionEnhancer()

    async def verify_bearer(authorization: str | None = Header(default=None)) -> None:
        prefix = "Bearer "
        if not authorization or not authorization.startswith(prefix):
            raise HTTPException(status_code=status.HTTP_401_UNAUTHORIZED, detail="missing_bearer_token")
        provided = authorization[len(prefix) :]
        if not token or not hmac.compare_digest(provided.encode("utf-8"), token.encode("utf-8")):
            raise HTTPException(status_code=status.HTTP_401_UNAUTHORIZED, detail="invalid_bearer_token")

    @app.get("/healthz", dependencies=[Depends(verify_bearer)])
    async def healthz() -> dict[str, object]:
        return {"status": "ok", "version": app.version, "capabilities": capabilities}

    @app.post("/v1/asr/split", dependencies=[Depends(verify_bearer)])
    def split_audio(payload: SplitMediaPayload):
        try:
            return split_media(payload.audio_path, payload.generation)
        except OSError as exc:
            if exc.errno == 28 or str(exc) == "storage reserve":
                raise HTTPException(status_code=507, detail={"code": "insufficient_storage"}) from None
            raise HTTPException(status_code=400, detail={"code": "invalid_media"}) from None
        except Exception:
            raise HTTPException(status_code=400, detail={"code": "invalid_media"}) from None

    @app.post("/v1/asr/duration", dependencies=[Depends(verify_bearer)])
    def probe_audio(payload: AudioProbePayload) -> dict[str, int]:
        try:
            return {"duration_ms": audio_duration_ms(payload.audio_path)}
        except Exception as exc:
            raise HTTPException(
                status_code=status.HTTP_400_BAD_REQUEST,
                detail={"code": "invalid_audio", "message": "无法读取音频时长。"},
            ) from exc

    @app.post("/v1/asr/transcribe", dependencies=[Depends(verify_bearer)])
    def transcribe_audio(payload: TranscribePayload) -> dict[str, object]:
        try:
            segments = engine.transcribe(
                audio_path=payload.audio_path,
                language=payload.language,
                initial_prompt=payload.initial_prompt,
                **({"model_id": payload.model_id} if payload.model_id else {}),
            )
            return {"segments": segments}
        except FileNotFoundError:
            raise HTTPException(
                status_code=status.HTTP_404_NOT_FOUND,
                detail={"code": "audio_file_not_found", "message": "音频分片文件不存在。"},
            )
        except ValueError:
            raise HTTPException(
                status_code=status.HTTP_400_BAD_REQUEST,
                detail={"code": "audio_file_too_large", "message": "音频文件超出单次处理上限。"},
            )
        except ASREngineNotInstalledError as exc:
            raise HTTPException(
                status_code=status.HTTP_503_SERVICE_UNAVAILABLE,
                detail={"code": "asr_engine_not_installed", "message": str(exc)},
            )
        except Exception:
            raise HTTPException(
                status_code=status.HTTP_500_INTERNAL_SERVER_ERROR,
                detail={"code": "asr_failed", "message": "本地 Whisper 转写失败。"},
            )

    @app.post("/v1/asr/vad-transcribe", dependencies=[Depends(verify_bearer)])
    def vad_transcribe(payload: VadPayload) -> dict[str, object]:
        if payload.audio_path and not payload.pcm:
            return transcribe_audio(payload)
        if not payload.pcm or payload.audio_path:
            raise HTTPException(status_code=400, detail="invalid_audio")
        try:
            return {"segments": engine.transcribe_pcm(payload.pcm, payload.language, payload.initial_prompt, payload.model_id)}
        except ValueError:
            raise HTTPException(status_code=400, detail="invalid_audio") from None
        except ASREngineNotInstalledError:
            raise HTTPException(status_code=503, detail={"code": "asr_engine_not_installed"}) from None
        except Exception:
            raise HTTPException(status_code=500, detail="asr_failed") from None

    @app.post("/v1/preview", dependencies=[Depends(verify_bearer)])
    @app.post("/v1/documents/preview", dependencies=[Depends(verify_bearer)])
    def preview_endpoint(payload: PreviewPayload) -> dict[str, object]:
        from app.preview import preview
        try:
            return preview(payload.file_path, payload.page_no, payload.image_no, payload.thumbnail)
        except Exception:
            raise HTTPException(status_code=400, detail="invalid_preview") from None

    @app.post("/v1/documents/parse", dependencies=[Depends(verify_bearer)])
    def parse_doc_endpoint(
        payload: ParseDocumentPayload,
        x_proxy_url: str = Header(default=""),
        x_ocr_single: str = Header(default=""),
        x_deepseek_ocr_model: str = Header(default=""),
        x_siliconflow_ocr_model: str = Header(default=""),
        x_dashscope_ocr_model: str = Header(default=""),
        x_vision_api_key: str | None = Header(default=None),
        x_deepseek_api_key: str | None = Header(default=None),
        x_siliconflow_api_key: str | None = Header(default=None),
    ) -> dict[str, object]:
        try:
            scoped = enhancer.with_models(x_deepseek_ocr_model, x_siliconflow_ocr_model, proxy=x_proxy_url, single=x_ocr_single == "1")
            result = parse_document(
                file_path=payload.file_path,
                enhancer=scoped,
                vision_api_key=x_vision_api_key or "",
                vision_base_url=payload.vision_base_url,
                vision_model=x_dashscope_ocr_model or payload.vision_model,
                deepseek_api_key=x_deepseek_api_key or "",
                siliconflow_api_key=x_siliconflow_api_key or "",
                text_only=payload.text_only, high_resolution=payload.high_resolution,
                page_numbers=payload.page_numbers,
                page_start=payload.page_start,
                page_limit=payload.page_limit, page_from=payload.page_from, page_to=payload.page_to,
            )
            return {**result, "ocr_attempts": scoped.attempts,
                "ocr_route_errors": scoped.route_errors, "attempts_usage": scoped.attempts_usage}
        except DocumentValidationError as exc:
            raise HTTPException(
                status_code=status.HTTP_400_BAD_REQUEST,
                detail={"code": exc.code, "message": exc.message},
            )
        except Exception:
            raise HTTPException(
                status_code=status.HTTP_500_INTERNAL_SERVER_ERROR,
                detail={"code": "document_parse_failed", "message": "文档解析失败，请确认文件未加密且未损坏。"},
            )

    @app.post("/v1/ocr/image", dependencies=[Depends(verify_bearer)])
    def ocr_image_endpoint(
        payload: OCRImagePayload,
        x_proxy_url: str = Header(default=""),
        x_ocr_single: str = Header(default=""),
        x_deepseek_ocr_model: str = Header(default=""),
        x_siliconflow_ocr_model: str = Header(default=""),
        x_dashscope_ocr_model: str = Header(default=""),
        x_vision_api_key: str | None = Header(default=None),
        x_deepseek_api_key: str | None = Header(default=None),
        x_siliconflow_api_key: str | None = Header(default=None),
    ) -> dict[str, object]:
        from pathlib import Path

        path = Path(payload.image_path)
        if not path.is_file():
            raise HTTPException(
                status_code=status.HTTP_404_NOT_FOUND,
                detail={"code": "image_not_found", "message": "截图文件不存在。"},
            )
        raw = path.read_bytes()
        if len(raw) < 12 or len(raw) > 15 * 1024 * 1024:
            raise HTTPException(
                status_code=status.HTTP_400_BAD_REQUEST,
                detail={"code": "invalid_image_size", "message": "图片为空或超出 15MB 限制。"},
            )
        if raw.startswith(b"\x89PNG\r\n\x1a\n"):
            mime = "image/png"
        elif raw.startswith(b"\xff\xd8\xff"):
            mime = "image/jpeg"
        elif raw.startswith(b"RIFF") and raw[8:12] == b"WEBP":
            mime = "image/webp"
        elif raw[4:8] == b"ftyp" and raw[8:12] in {b"heic", b"heix", b"mif1", b"hevc", b"hevx"}:
            try:
                raw = decode_heic(raw)
            except ImportError:
                raise HTTPException(status_code=422, detail={"code": "heic_decoder_unavailable"}) from None
            except Exception:
                raise HTTPException(status_code=400, detail={"code": "invalid_heic"}) from None
            mime = "image/png"
        else:
            raise HTTPException(
                status_code=status.HTTP_400_BAD_REQUEST,
                detail={"code": "unsupported_image", "message": "仅支持 PNG / JPEG / WebP / HEIC 图片。"},
            )
        kwargs: dict[str, object] = {
            "image_bytes": raw,
            "mime_type": mime,
            "vision_api_key": x_vision_api_key or "",
            "vision_base_url": payload.vision_base_url,
            "vision_model": x_dashscope_ocr_model or payload.vision_model,
        }
        if x_deepseek_api_key:
            kwargs["deepseek_api_key"] = x_deepseek_api_key
        if x_siliconflow_api_key:
            kwargs["siliconflow_api_key"] = x_siliconflow_api_key
        scoped = enhancer.with_models(x_deepseek_ocr_model, x_siliconflow_ocr_model, proxy=x_proxy_url, single=x_ocr_single == "1")
        md, parse_source, usage = scoped.enhance_image(**kwargs)  # type: ignore[arg-type]
        return {"ocr_markdown": md, "parse_source": parse_source, "usage": usage, "ocr_attempts": scoped.attempts,
                "ocr_route_errors": scoped.route_errors, "attempts_usage": scoped.attempts_usage}

    @app.post("/v1/sandbox/exec", dependencies=[Depends(verify_bearer)])
    def sandbox_exec_endpoint(payload: SandboxExecPayload) -> dict[str, object]:
        result = run_sandboxed_python(payload.code, timeout_sec=payload.timeout_sec)
        return result.to_dict()

    @app.post("/shutdown", dependencies=[Depends(verify_bearer)])
    async def shutdown() -> dict[str, str]:
        if on_shutdown is not None:
            threading.Timer(0.05, on_shutdown).start()
        return {"status": "shutting_down"}

    return app


def _watch_stdin(trigger_exit: Callable[[], None]) -> None:
    def _runner() -> None:
        try:
            sys.stdin.buffer.read()
        except Exception:
            pass
        trigger_exit()

    thread = threading.Thread(target=_runner, name="stdin-watcher", daemon=True)
    thread.start()


def main() -> None:
    parser = argparse.ArgumentParser(description="LectureLens Python Worker")
    parser.add_argument("--port", type=int, default=0, help="Loopback port (0 selects a free port)")
    parser.add_argument("--watch-stdin", action="store_true", help="Exit gracefully when stdin reaches EOF")
    args = parser.parse_args()

    token = os.environ.get("PY_WORKER_TOKEN") or secrets.token_hex(32)
    capabilities = detect_capabilities()

    server_ref: dict[str, uvicorn.Server | None] = {"server": None}

    def request_exit() -> None:
        srv = server_ref["server"]
        if srv is not None:
            srv.should_exit = True

    app = create_app(token=token, on_shutdown=request_exit)

    sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    sock.bind(("127.0.0.1", args.port))
    sock.listen(64)
    actual_port = sock.getsockname()[1]

    config = uvicorn.Config(
        app=app,
        host="127.0.0.1",
        port=actual_port,
        log_level="warning",
        access_log=False,
    )
    server = uvicorn.Server(config)
    server_ref["server"] = server

    if args.watch_stdin:
        _watch_stdin(request_exit)

    orig_startup = server.startup

    async def startup_with_banner(sockets=None):  # type: ignore[no-untyped-def]
        await orig_startup(sockets=sockets)
        banner = {
            "event": "ready",
            "version": app.version,
            "host": "127.0.0.1",
            "port": actual_port,
            "pid": os.getpid(),
            "capabilities": capabilities,
        }
        sys.stdout.write(json.dumps(banner) + "\n")
        sys.stdout.flush()

    server.startup = startup_with_banner  # type: ignore[method-assign]
    try:
        server.run(sockets=[sock])
    finally:
        sock.close()


if __name__ == "__main__":
    main()
