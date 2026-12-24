"""Local page previews. The Worker never accepts an output path."""
import base64
from pathlib import Path

from app.documents import detect_doc_kind, MAX_SOURCE_PAGES, render_page, _pdf_lock


def _png(data):
    if len(data) > 5 * 1024 * 1024:
        raise ValueError("oversized image")
    return {"png": base64.b64encode(data).decode("ascii")}


def preview(path: str, page_no: int, image_no: int | None, thumbnail: bool = False):
    if detect_doc_kind(Path(path)) == "pdf":
        import pymupdf
        with _pdf_lock, pymupdf.open(path) as doc:
            if doc.needs_pass or image_no or not 1 <= page_no <= len(doc) <= MAX_SOURCE_PAGES:
                raise ValueError("invalid page")
            page = doc[page_no - 1]
            if thumbnail:
                return _png(render_page(page, 240))
            zoom = min(2.5, 2600 / max(page.rect.width, page.rect.height))
            for factor in (1, 0.7, 0.45):
                scale = zoom * factor
                data = page.get_pixmap(matrix=pymupdf.Matrix(scale, scale), alpha=False).tobytes("png")
                if len(data) <= 5 * 1024 * 1024:
                    return _png(data)
            raise ValueError("oversized page")

    from pptx import Presentation
    from app.pptx_content import slide_content, normalized_image, _png as to_png
    slides = Presentation(path).slides
    if not 1 <= page_no <= len(slides) <= MAX_SOURCE_PAGES:
        raise ValueError("invalid slide")
    result, pictures = slide_content(slides[page_no - 1])
    if image_no is not None:
        if not 1 <= image_no <= len(pictures):
            raise ValueError("invalid picture")
        return _png(to_png(normalized_image(pictures[image_no-1], 1200)))
    return result
