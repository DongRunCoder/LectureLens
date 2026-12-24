"""Local page previews. The Worker never accepts an output path."""
import base64
from io import BytesIO
from pathlib import Path

from app.documents import detect_doc_kind, MAX_SOURCE_PAGES, render_page, _pdf_lock


def _png(data):
    if len(data) > 5 * 1024 * 1024:
        raise ValueError("oversized image")
    return {"png": base64.b64encode(data).decode("ascii")}


def _shapes(group):
    for shape in group.shapes:
        if hasattr(shape, "shapes"):
            yield from _shapes(shape)
        else:
            yield shape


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
    from pptx.enum.shapes import MSO_SHAPE_TYPE
    slides = Presentation(path).slides
    if not 1 <= page_no <= len(slides) <= MAX_SOURCE_PAGES:
        raise ValueError("invalid slide")
    slide = slides[page_no - 1]
    title = slide.shapes.title
    bullets, tables, pictures = [], [], []
    for shape in _shapes(slide):
        try:
            if title is not None and shape.shape_id == title.shape_id:
                continue
            if shape.has_text_frame:
                bullets.extend({"level": p.level, "text": p.text} for p in shape.text_frame.paragraphs if p.text.strip())
            if shape.has_table:
                tables.append([[c.text for c in row.cells] for row in shape.table.rows])
            if shape.shape_type == MSO_SHAPE_TYPE.PICTURE:
                pictures.append(shape)
        except (AttributeError, KeyError, ValueError, IndexError):
            # A damaged shape must not hide its siblings.
            continue
    if image_no is not None:
        from PIL import Image
        if not 1 <= image_no <= len(pictures):
            raise ValueError("invalid picture")
        try:
            blob = pictures[image_no - 1].image.blob
        except (AttributeError, KeyError, ValueError, IndexError) as exc:
            raise ValueError("missing picture") from exc
        with Image.open(BytesIO(blob)) as image:
            if image.width * image.height > 32_000_000:
                raise ValueError("oversized picture")
            image.thumbnail((1200, 1200))
            buffer = BytesIO()
            image.convert("RGBA").save(buffer, format="PNG")
            return _png(buffer.getvalue())
    notes = slide.notes_slide.notes_text_frame if slide.has_notes_slide else None
    return {"title": title.text if title is not None else "", "notes": notes.text if notes else "",
            "tables": tables, "bullets": bullets, "image_count": len(pictures)}
