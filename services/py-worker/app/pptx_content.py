"""Shared, relationship-local slide reader for preview and extraction."""
import hashlib
import math
from io import BytesIO

from lxml import etree
from PIL import Image

_REL = "{http://schemas.openxmlformats.org/officeDocument/2006/relationships}"
_MATH = "{http://schemas.openxmlformats.org/officeDocument/2006/math}"
_MAX_PIXELS = 32_000_000


def _tag(node):
    return node.tag.split("}")[-1] if isinstance(node.tag, str) else ""


def _math(node):
    name = _tag(node)
    if name.endswith("Pr"):
        return ""
    if name == "t":
        return (node.text or "").replace("−", "-")
    parts = {_tag(c): _math(c) for c in node} if name in (
        "f", "rad", "sSub", "sSup", "sSubSup", "limLow", "limUpp", "nary") else {}
    if name == "f":
        return r"\frac{%s}{%s}" % (parts.get("num", ""), parts.get("den", ""))
    if name == "rad":
        degree = "[" + parts["deg"] + "]" if parts.get("deg") else ""
        return r"\sqrt%s{%s}" % (degree, parts.get("e", ""))
    if name in ("sSub", "sSup", "sSubSup", "limLow", "limUpp", "nary"):
        sub = parts.get("sub") or (parts.get("lim") if name == "limLow" else None)
        sup = parts.get("sup") or (parts.get("lim") if name == "limUpp" else None)
        limits = ("_{%s}" % sub if sub else "") + ("^{%s}" % sup if sup else "")
        if name == "nary":
            symbol = next((x.get(_MATH+"val") for x in node.iter(_MATH+"chr")), "∫")
            op = {"∑":r"\sum", "∫":r"\int", "∏":r"\prod"}.get(symbol, symbol)
            return op + limits + " " + parts.get("e", "")
        return "{%s}" % parts.get("e", "") + limits
    if name == "m":
        return r"\begin{matrix}" + r"\\".join(_math(c) for c in node if _tag(c) == "mr") + r"\end{matrix}"
    if name == "mr":
        return " & ".join(_math(c) for c in node if _tag(c) == "e")
    if name == "d":
        return "(" + ",".join(_math(c) for c in node if _tag(c) == "e") + ")"
    return "".join(_math(c) for c in node)


def normalized_image(blob, edge=2048):
    # Use only installed Pillow decoders. WMF/EMF are available on some
    # Windows builds. No shell, external converter or original vector upload.
    try:
        with Image.open(BytesIO(blob), formats=["BMP", "PNG", "JPEG", "WEBP", "GIF", "TIFF", "WMF"]) as image:
            if image.width * image.height > _MAX_PIXELS or min(image.size) <= 0:
                raise ValueError("oversized")
            image.thumbnail((edge, edge))
            rgba = image.convert("RGBA")
            rgb = Image.new("RGB", rgba.size, "white")
            rgb.paste(rgba, mask=rgba.getchannel("A"))
            return rgb
    except (ValueError, OSError, KeyError, SyntaxError, OverflowError, Image.DecompressionBombError) as exc:
        raise ValueError("unsupported_image") from exc


def _png(image):
    buf = BytesIO()
    image.save(buf, format="PNG")
    return buf.getvalue()


def picture_sheet(blobs):
    # One normalized page, one attempt under the page's price reservation.
    columns = math.ceil(math.sqrt(len(blobs)))
    rows = math.ceil(len(blobs) / columns)
    size = 2048 // columns
    if len(blobs) == 1:
        return _png(normalized_image(blobs[0]))
    sheet = Image.new("RGB", (columns*size, rows*size), "white")
    for i, blob in enumerate(blobs):
        pic = normalized_image(blob, size)
        sheet.paste(pic, (i % columns*size, i // columns*size))
    return _png(sheet)


def _related(slide, rid):
    rel = slide.part.rels[rid]
    if rel.is_external:
        raise ValueError("external")
    return rel.target_part.blob


def _diagram(slide, rid):
    parser = etree.XMLParser(resolve_entities=False, no_network=True, load_dtd=False)
    root = etree.fromstring(_related(slide, rid), parser)
    return " ".join(x.text.strip() for x in root.iter() if _tag(x) in ("t", "v") and x.text and x.text.strip())


def slide_content(slide):
    bullets, tables, formulas, charts, art, pictures, missing = [], [], [], [], [], [], []
    seen = set()
    title = slide.shapes.title
    def visit(node):
        name = _tag(node)
        if name == "AlternateContent":
            choices = [c for c in node if _tag(c) == "Choice"]
            chosen = next((c for c in choices if any(_tag(n) in ("oMath", "chart", "relIds", "blip", "t")
                                                     for n in c.iter())), None)
            if chosen is None:
                chosen = next((c for c in node if _tag(c) == "Fallback"), None)
            if chosen is not None:
                visit(chosen)
            return
        if name == "oMath":
            formula = _math(node).strip()
            if formula:
                formulas.append(formula)
            return
        if name == "tbl":
            tables.append([[" ".join(x.text for x in cell.iter() if _tag(x) == "t" and x.text)
                            for cell in row if _tag(cell) == "tc"] for row in node if _tag(row) == "tr"])
        if name == "p" and (title is None or title.element not in node.iterancestors()):
            if not any(_tag(x) == "tbl" for x in node.iterancestors()):
                text = "".join(x.text for run in node if _tag(run) in ("r", "fld")
                               for x in run if _tag(x) == "t" and x.text)
                if text.strip():
                    level = next((int(x.get("lvl", 0)) for x in node if _tag(x) == "pPr"), 0)
                    bullets.append({"text": text, "level": level})
        if name in ("chart", "relIds"):
            attr = "id" if name == "chart" else "dm"
            value = _diagram(slide, node.get(_REL+attr))
            if value:
                (charts if name == "chart" else art).append(value)
            return
        if name == "blip":
            blob = _related(slide, node.get(_REL+"embed"))
            digest = hashlib.sha256(blob).digest()
            if digest not in seen:
                seen.add(digest)
                if len(pictures) >= 64:
                    missing.append("image_limit")
                    return
                try:
                    normalized_image(blob, 64)
                except ValueError:
                    missing.append("unsupported_image")
                else:
                    pictures.append(blob)
            return
        for child in node:
            try:
                visit(child)
            except (KeyError, AttributeError, ValueError, IndexError, TypeError, etree.Error):
                missing.append("invalid_relationship_or_shape")
    visit(slide.shapes._spTree)
    notes = slide.notes_slide.notes_text_frame if slide.has_notes_slide else None
    return {"title": title.text if title is not None else "", "notes": notes.text if notes else "",
            "bullets": bullets, "tables": tables, "formulas": formulas, "charts": charts,
            "smart_art": art, "image_count": len(pictures), "missing_reasons": missing}, pictures


def slide_text(meta):
    lines = [meta["title"], *(p["text"] for p in meta["bullets"])]
    lines.extend("$$" + formula + "$$" for formula in meta["formulas"])
    lines.extend(meta["charts"])
    lines.extend(meta["smart_art"])
    for table in meta["tables"]:
        for i, row in enumerate(table):
            cells = [cell.replace("|", "\\|").replace("\n", "<br>") for cell in row]
            lines.append("| " + " | ".join(cells) + " |")
            if i == 0:
                lines.append("|" + "---|" * len(cells))
    if meta["notes"]:
        lines.append("[Speaker Notes] " + meta["notes"])
    return "\n".join(lines).strip()
