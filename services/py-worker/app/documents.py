from __future__ import annotations

import re
import zipfile
from collections import Counter
from pathlib import Path
from typing import Any

from app.vision import VisionEnhancer

MAX_DOC_BYTES = 60 * 1024 * 1024
MAX_PPTX_UNCOMPRESSED_BYTES = 180 * 1024 * 1024
MAX_PAGES = 300
MAX_VISION_PAGES_PER_DOC = 25

_STOPWORDS = {
    "the", "and", "for", "that", "this", "with", "from", "are", "was", "were",
    "have", "has", "had", "not", "but", "can", "will", "into", "each", "when",
    "where", "what", "which", "their", "there", "these", "those", "about",
    "slide", "page", "lecture", "chapter", "section", "example", "figure",
}
_TOKEN_RE = re.compile(r"[A-Za-z][A-Za-z0-9_\-]{2,}|[A-Za-z]+(?:[0-9]+)?")


class DocumentValidationError(ValueError):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message


def extract_keywords(text: str, limit: int = 12) -> list[str]:
    counts: Counter[str] = Counter()
    for match in _TOKEN_RE.findall(text):
        lower = match.lower()
        if len(lower) < 3 or lower in _STOPWORDS:
            continue
        counts[match if any(c.isupper() for c in match[1:]) else lower] += 1
    return [word for word, _ in counts.most_common(limit)]


def detect_doc_kind(path: Path) -> str:
    if not path.is_file():
        raise DocumentValidationError("file_not_found", "文档文件不存在。")
    size = path.stat().st_size
    if size < 4 or size > MAX_DOC_BYTES:
        raise DocumentValidationError("invalid_file_size", "文档为空或超出 60MB 上限。")
    with path.open("rb") as f:
        head = f.read(8)
    if head.startswith(b"%PDF-"):
        return "pdf"
    if head.startswith(b"PK\x03\x04"):
        _validate_pptx_zip(path)
        return "pptx"
    raise DocumentValidationError("unsupported_document", "仅支持标准 .pptx 幻灯片或 .pdf 文档。")


def _validate_pptx_zip(path: Path) -> None:
    try:
        with zipfile.ZipFile(path, "r") as zf:
            total_uncompressed = 0
            has_ppt = False
            for info in zf.infolist():
                name = info.filename
                if name.startswith("/") or name.startswith("\\") or ".." in Path(name).parts:
                    raise DocumentValidationError("zip_slip_detected", "检测到不安全的压缩包路径，已拒绝解析。")
                total_uncompressed += info.file_size
                if total_uncompressed > MAX_PPTX_UNCOMPRESSED_BYTES:
                    raise DocumentValidationError("zip_bomb_detected", "PPTX 解压体积异常过大，已拒绝解析。")
                if name.startswith("ppt/"):
                    has_ppt = True
            if not has_ppt:
                raise DocumentValidationError("invalid_pptx", "该 ZIP 文件不是有效的 PPTX 演示文稿。")
    except zipfile.BadZipFile as exc:
        raise DocumentValidationError("corrupt_pptx", "PPTX 文件损坏，无法解压。") from exc


def _looks_like_math_corruption(text: str) -> bool:
    if "\ufffd" in text or "(cid:" in text.lower():
        return True
    non_ascii_symbols = sum(1 for ch in text if 0x2200 <= ord(ch) <= 0x22FF or 0x0370 <= ord(ch) <= 0x03FF)
    return non_ascii_symbols >= 6


def parse_document(
    file_path: str,
    enhancer: VisionEnhancer | None = None,
    vision_api_key: str = "",
    vision_base_url: str = "",
    vision_model: str = "",
) -> dict[str, Any]:
    path = Path(file_path)
    kind = detect_doc_kind(path)
    vision = enhancer or VisionEnhancer()
    if kind == "pdf":
        return _parse_pdf(path, vision, vision_api_key, vision_base_url, vision_model)
    return _parse_pptx(path, vision, vision_api_key, vision_base_url, vision_model)


def _parse_pdf(
    path: Path,
    vision: VisionEnhancer,
    vision_api_key: str,
    vision_base_url: str,
    vision_model: str,
) -> dict[str, Any]:
    import fitz  # type: ignore[import-not-found]

    doc = fitz.open(str(path))
    try:
        if len(doc) == 0:
            raise DocumentValidationError("empty_pdf", "PDF 文档不包含任何页面。")
        if len(doc) > MAX_PAGES:
            raise DocumentValidationError("page_limit_exceeded", f"文档页数超过 {MAX_PAGES} 页上限，请拆分后上传。")

        pages: list[dict[str, Any]] = []
        usage_events: list[dict[str, Any]] = []
        vision_budget = MAX_VISION_PAGES_PER_DOC

        for idx, page in enumerate(doc, start=1):
            raw_text = (page.get_text("text") or "").strip()
            images = page.get_images(full=False)
            needs_vision = (len(raw_text) < 60 and len(images) > 0) or (len(raw_text) < 25) or _looks_like_math_corruption(raw_text)
            enhanced = ""
            vision_status = "none"

            if needs_vision and vision_budget > 0:
                vision_budget -= 1
                pix = page.get_pixmap(dpi=144)
                img_bytes = pix.tobytes("png")
                enhanced, vision_status, usage = vision.enhance_image(
                    image_bytes=img_bytes,
                    mime_type="image/png",
                    vision_api_key=vision_api_key,
                    vision_base_url=vision_base_url,
                    vision_model=vision_model,
                )
                if usage:
                    usage_events.append(usage)

            combined = f"{raw_text}\n{enhanced}".strip()
            pages.append({
                "page_no": idx,
                "raw_text": raw_text,
                "enhanced_markdown": enhanced,
                "needs_vision": needs_vision,
                "vision_status": vision_status,
                "keywords": extract_keywords(combined),
            })

        return {"doc_kind": "pdf", "page_count": len(pages), "pages": pages, "vision_usages": usage_events}
    finally:
        doc.close()


def _parse_pptx(
    path: Path,
    vision: VisionEnhancer,
    vision_api_key: str,
    vision_base_url: str,
    vision_model: str,
) -> dict[str, Any]:
    from pptx import Presentation  # type: ignore[import-not-found]
    from pptx.enum.shapes import MSO_SHAPE_TYPE  # type: ignore[import-not-found]

    prs = Presentation(str(path))
    slides = list(prs.slides)
    if len(slides) == 0:
        raise DocumentValidationError("empty_pptx", "PPTX 不包含任何幻灯片页面。")
    if len(slides) > MAX_PAGES:
        raise DocumentValidationError("page_limit_exceeded", f"幻灯片页数超过 {MAX_PAGES} 页上限。")

    pages: list[dict[str, Any]] = []
    usage_events: list[dict[str, Any]] = []
    vision_budget = MAX_VISION_PAGES_PER_DOC

    for idx, slide in enumerate(slides, start=1):
        lines: list[str] = []
        picture_blobs: list[tuple[bytes, str]] = []
        for shape in slide.shapes:
            if getattr(shape, "has_text_frame", False):
                txt = (shape.text_frame.text or "").strip()
                if txt:
                    lines.append(txt)
            if getattr(shape, "has_table", False):
                for row in shape.table.rows:
                    cells = [c.text.strip() for c in row.cells if c.text.strip()]
                    if cells:
                        lines.append(" | ".join(cells))
            if shape.shape_type == MSO_SHAPE_TYPE.PICTURE:
                try:
                    img = shape.image
                    picture_blobs.append((bytes(img.blob), img.content_type or "image/png"))
                except Exception:
                    pass

        if getattr(slide, "has_notes_slide", False) and slide.notes_slide and slide.notes_slide.notes_text_frame:
            notes = (slide.notes_slide.notes_text_frame.text or "").strip()
            if notes:
                lines.append(f"[Speaker Notes] {notes}")

        raw_text = "\n".join(lines).strip()
        needs_vision = len(picture_blobs) > 0 and len(raw_text) < 50
        enhanced = ""
        vision_status = "none"

        if needs_vision and vision_budget > 0 and picture_blobs:
            vision_budget -= 1
            blob, mime = picture_blobs[0]
            enhanced, vision_status, usage = vision.enhance_image(
                image_bytes=blob,
                mime_type=mime,
                vision_api_key=vision_api_key,
                vision_base_url=vision_base_url,
                vision_model=vision_model,
            )
            if usage:
                usage_events.append(usage)

        combined = f"{raw_text}\n{enhanced}".strip()
        pages.append({
            "page_no": idx,
            "raw_text": raw_text,
            "enhanced_markdown": enhanced,
            "needs_vision": needs_vision,
            "vision_status": vision_status,
            "keywords": extract_keywords(combined),
        })

    return {"doc_kind": "pptx", "page_count": len(pages), "pages": pages, "vision_usages": usage_events}
