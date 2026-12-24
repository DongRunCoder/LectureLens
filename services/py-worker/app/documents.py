from __future__ import annotations

import re
import zipfile
from collections import Counter
from collections import OrderedDict
import hashlib
import math
import threading
import time
from pathlib import Path
from typing import Any

from app.vision import VisionEnhancer

MAX_DOC_BYTES = 60 * 1024 * 1024
MAX_PPTX_UNCOMPRESSED_BYTES = 180 * 1024 * 1024
MAX_PAGES = 300
MAX_VISION_PAGES_PER_DOC = 25
MAX_SOURCE_PAGES = 100_000

_STOPWORDS = {
    "the", "and", "for", "that", "this", "with", "from", "are", "was", "were",
    "have", "has", "had", "not", "but", "can", "will", "into", "each", "when",
    "where", "what", "which", "their", "there", "these", "those", "about",
    "such", "only", "also", "then", "than", "other", "some", "many", "more",
    "most", "very", "just", "over", "under", "between", "through", "after",
    "before", "during", "while", "since", "because", "however", "therefore",
    "thus", "hence", "here", "does", "did", "been", "being", "may", "might",
    "must", "should", "would", "could", "all", "any", "both", "one", "two",
    "three", "four", "five", "first", "second", "third", "last", "next", "new",
    "use", "used", "using", "let", "given", "consider", "suppose", "assume",
    "show", "steps", "following", "case", "cases", "note", "notes", "find",
    "compute", "calculate", "estimate", "prove", "derive", "explain", "define",
    "defined", "called", "known", "represents", "represents", "represents",
    "slide", "slides", "page", "pages", "lecture", "chapter", "section",
    "example", "examples", "figure", "table", "overview", "outline", "agenda",
    "summary", "introduction", "intro", "basics", "review", "recap", "content",
    "protected", "shared", "uploaded", "distributed", "copyright", "reserved",
    "rights", "print", "pdf", "pptx", "doc", "docx", "course", "week", "term",
    "fall", "spring", "summer", "winter", "final", "midterm", "exam", "quiz",
    "homework", "assignment", "practice", "set", "question", "questions",
    "problem", "problems", "part", "solution", "answer", "university", "city",
    "hong", "kong", "college", "school", "department", "faculty", "institute",
    "professor", "instructor", "lecturer", "email", "edu", "org", "com", "net",
    "www", "http", "https", "speaker", "hint", "remark", "acknowledgement",
    "acknowledgements", "dong", "guan", "dongguan", "principles", "practice",
}
# Generic standalone words blocked as solo unigram keywords, while preserved inside multi-word academic phrases
# (e.g. "Reinforcement Learning", "Value Function Approximation", "Support Vector Machine").
_GENERIC_UNIGRAMS = {
    "learning", "prediction", "method", "methods", "model", "models", "data",
    "value", "values", "state", "states", "function", "functions", "system",
    "systems", "control", "algorithm", "algorithms", "analysis", "approach",
    "theory", "concept", "concepts", "result", "results", "variable", "variables",
}
_INSTRUCTOR_OR_CAMPUS_LINE_RE = re.compile(
    r"(?:^\s*(?:assistant|associate|adjunct|visiting)?\s*prof(?:essor)?\.?\b"
    r"|course\s+developer\b"
    r"|course\s+instructor\b"
    r"|^\s*instructor\s*:"
    r"|^\s*lecturer\s*:"
    r"|^\s*acknowledgements?\s*$"
    r"|city\s+university(?:\s+of)?\s+hong\s+kong"
    r"|\bdong\s*guan\b)",
    re.IGNORECASE,
)
_COURSE_CODE_RE = re.compile(r"^[A-Za-z]{2,6}[-_]?\d{3,4}[A-Za-z]?$")
_EMAIL_OR_URL_RE = re.compile(r"(?:https?://\S+|www\.\S+|\b[\w.\-+]+@[\w.\-]+\.[A-Za-z]{2,}\b)", re.IGNORECASE)
_COPYRIGHT_LINE_RE = re.compile(r"(?:all rights reserved|protected and may not be|copyright\s*©|©\s*\d{4})", re.IGNORECASE)
_FILENAME_NOISE_RE = re.compile(
    r"\b[A-Za-z]{2,6}\d{3,4}[A-Za-z0-9_\-]*\.(?:pdf|pptx)\b"
    r"|\b[A-Za-z0-9]+_[A-Za-z0-9_]+_print\b"
    r"|\b[A-Za-z]{2,6}\d{3,4}_[A-Za-z0-9_\-]+\b",
    re.IGNORECASE,
)
_TOKEN_RE = re.compile(r"[A-Za-z][A-Za-z0-9\-]{2,}")
_PHRASE_WORD_RE = re.compile(r"[A-Za-z][A-Za-z\-]{1,}")


class DocumentValidationError(ValueError):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message


def _normalize_line_pattern(line: str) -> str:
    collapsed = re.sub(r"\d+", "#", line.strip().lower())
    return re.sub(r"\s+", " ", collapsed)


def _detect_boilerplate_lines(raw_pages: list[str]) -> set[str]:
    if len(raw_pages) < 5:
        return set()
    edge_freq: Counter[str] = Counter()
    for text in raw_pages:
        lines = [ln.strip() for ln in text.splitlines() if ln.strip()]
        if not lines:
            continue
        # Only inspect top/bottom header & footer zones so repeated Beamer slide titles/content aren't stripped.
        edge_lines = lines[:2] + lines[-3:]
        seen_on_page: set[str] = set()
        for stripped in edge_lines:
            if len(stripped) > 160:
                continue
            pat = _normalize_line_pattern(stripped)
            if pat and pat not in seen_on_page:
                seen_on_page.add(pat)
                edge_freq[pat] += 1
    threshold = max(4, int(len(raw_pages) * 0.45))
    return {pat for pat, cnt in edge_freq.items() if cnt >= threshold}


def _clean_text_for_keywords(text: str, boilerplate: set[str] | None = None) -> str:
    raw_lines = [ln.strip() for ln in text.splitlines() if ln.strip()]
    skip_idx: set[int] = set()
    for i, stripped in enumerate(raw_lines):
        if "@" in stripped and _EMAIL_OR_URL_RE.search(stripped):
            skip_idx.add(i)
            # Also skip a short author-name line immediately above an email line on slide title pages.
            if i > 0 and len(raw_lines[i - 1]) <= 40:
                prev_words = raw_lines[i - 1].split()
                if 2 <= len(prev_words) <= 4 and all(w[0].isupper() and w.isalpha() for w in prev_words):
                    skip_idx.add(i - 1)

    kept_lines: list[str] = []
    for i, stripped in enumerate(raw_lines):
        if i in skip_idx:
            continue
        if _COPYRIGHT_LINE_RE.search(stripped):
            continue
        if _INSTRUCTOR_OR_CAMPUS_LINE_RE.search(stripped):
            continue
        if boilerplate and _normalize_line_pattern(stripped) in boilerplate:
            continue
        cleaned = _EMAIL_OR_URL_RE.sub(" ", stripped)
        cleaned = _FILENAME_NOISE_RE.sub(" ", cleaned)
        kept_lines.append(cleaned)
    return "\n".join(kept_lines)


def _is_valid_keyword_token(token: str) -> bool:
    lower = token.lower().strip("-")
    if len(lower) < 3 or lower in _STOPWORDS:
        return False
    if _COURSE_CODE_RE.match(token):
        return False
    if all(ch.isdigit() or ch == "-" for ch in lower):
        return False
    if lower.endswith("-print") or lower.startswith("cityu") or lower in {"dg", "cn", "hk"}:
        return False
    return True


def extract_keywords(text: str, limit: int = 12, boilerplate: set[str] | None = None) -> list[str]:
    cleaned = _clean_text_for_keywords(text, boilerplate)
    if not cleaned.strip():
        return []

    phrase_counts: Counter[str] = Counter()
    phrase_display: dict[str, str] = {}
    for raw_line in cleaned.splitlines():
        line = raw_line.strip()
        if not line:
            continue
        is_heading_line = len(line) <= 72 and not line.endswith(".")
        words = _PHRASE_WORD_RE.findall(line)
        for n in (3, 2):
            for idx in range(0, len(words) - n + 1):
                span = words[idx : idx + n]
                if not all(_is_valid_keyword_token(w) for w in span):
                    continue
                cap_count = sum(1 for w in span if w[0].isupper())
                has_hyphen = any("-" in w for w in span)
                if not (cap_count >= n or (is_heading_line and cap_count >= 1) or has_hyphen):
                    continue
                key = " ".join(w.lower() for w in span)
                weight = 2 if is_heading_line or cap_count == n else 1
                phrase_counts[key] += weight
                if key not in phrase_display:
                    phrase_display[key] = " ".join(w if any(c.isupper() for c in w[1:]) else w.title() for w in span)

    token_counts: Counter[str] = Counter()
    token_display: dict[str, str] = {}
    for match in _TOKEN_RE.findall(cleaned):
        if not _is_valid_keyword_token(match):
            continue
        lower = match.lower()
        if lower in _GENERIC_UNIGRAMS:
            continue
        token_counts[lower] += 1
        if lower not in token_display:
            token_display[lower] = match if any(c.isupper() for c in match[1:]) else lower

    results: list[str] = []
    seen_lower: set[str] = set()
    # Promote top academic multi-word phrases first (up to half of limit), then top clean unigrams.
    phrase_budget = max(2, limit // 2)
    for key, cnt in phrase_counts.most_common(limit * 2):
        if len(results) >= phrase_budget:
            break
        if cnt < 2 and len(phrase_counts) > phrase_budget:
            continue
        disp = phrase_display[key]
        if key not in seen_lower:
            seen_lower.add(key)
            results.append(disp)

    for lower, _ in token_counts.most_common(limit * 2):
        if len(results) >= limit:
            break
        if lower not in seen_lower:
            seen_lower.add(lower)
            results.append(token_display[lower])

    return results[:limit]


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
    return any(0xE000 <= ord(ch) <= 0xF8FF for ch in text)


# Only immutable-by-convention text/metadata survive a request. No Page or
# Document crosses a thread boundary. The network path never holds this lock.
_pdf_lock = threading.RLock()
_index_lock = threading.Lock()
_indexes = OrderedDict()
_MAX_INDEX = 16 * 1024 * 1024


def _check_page(page):
    w, h = page.rect.width, page.rect.height
    if not (1 <= min(w, h) and max(w, h) <= 100000 and math.isfinite(w*h)):
        raise DocumentValidationError("oversized_page", "页面尺寸超出安全渲染范围。")
    return w, h


def render_page(page, edge=2048):
    import pymupdf
    w, h = _check_page(page)
    scale = min(3, (edge - 1) / max(w, h), math.sqrt(4_000_000 / (w*h)))
    pix = page.get_pixmap(matrix=pymupdf.Matrix(scale, scale), alpha=False)
    return pix.tobytes("png")


def _clean_pages(pages):
    # Keep repeated concepts and equations inside the body. Normalize digits
    # only for pagination, not for mathematical statements or slide numbers.
    edges = Counter()
    for page in pages:
        lines = page["raw_text"].splitlines()
        if len(lines) >= 3:
            edges.update({lines[0].strip(), lines[-1].strip()})
    boilerplate = {k for k, v in edges.items() if len(k) <= 160 and v >= max(4, len(pages) * .6)}
    for page in pages:
        lines = [s.strip() for s in page["raw_text"].splitlines() if s.strip()]
        cleaned = []
        for n, line in enumerate(lines):
            if n in (0, len(lines)-1) and line in boilerplate:
                continue
            if n < 2 or n >= len(lines)-3:
                if re.fullmatch(r"(?i)(?:page\s*)?\d+\s*(?:of|/)\s*\d+|page\s+\d+", line):
                    continue
                if re.search(r"(?i)copyright|©|all rights reserved|content is protected", line):
                    continue
            cleaned.append(line)
        text = "\n".join(cleaned)
        page.update(clean_text=text, slide_title=page.get("slide_title") or text.partition("\n")[0][:120],
                    is_overlay_frame=False, representative_page_no=page["page_no"])
        page["keywords"] = extract_keywords(text + "\n" + page["enhanced_markdown"], boilerplate=boilerplate)


def _mark_builds(pages):
    for a, b in reversed(list(zip(pages, pages[1:]))):
        if a["page_no"] + 1 != b["page_no"] or a["_graphics"] != b["_graphics"]:
            continue
        left, right = a["clean_text"], b["clean_text"]
        prefix = len(left) >= 8 and right.startswith(left + "\n")
        same_scan = not left and not right and a["_has_images"] and a["_graphics"][-1]
        if prefix or same_scan:
            a.update(is_overlay_frame=True, representative_page_no=b["representative_page_no"],
                     needs_vision=False, vision_status="overlay")
    for page in pages:
        page.pop("_graphics")
        page.pop("_has_images")


def _base_index(path, kind, start, end):
    stat = path.stat()
    key = (str(path.resolve()), stat.st_size, stat.st_mtime_ns, start, end)
    with _index_lock:
        now = time.monotonic()
        for k in list(_indexes):
            if now - _indexes[k][0] > 120:
                del _indexes[k]
        if key in _indexes:
            _indexes.move_to_end(key)
            return _indexes[key][2]
        parser = _parse_pdf if kind == "pdf" else _parse_pptx
        result = parser(path, None, "", "", "", text_only=True, page_start=start, page_limit=MAX_PAGES,
                        selection_end=end)
        weight = sum(len(x["raw_text"].encode()) * 2 + 1024 for x in result["pages"])
        while _indexes and (len(_indexes) >= 4 or sum(v[1] for v in _indexes.values())+weight > _MAX_INDEX):
            _indexes.popitem(last=False)
        if weight <= _MAX_INDEX:
            _indexes[key] = (now, weight, result)
        return result


def parse_document(
    file_path: str,
    enhancer: VisionEnhancer | None = None,
    vision_api_key: str = "",
    vision_base_url: str = "",
    vision_model: str = "",
    deepseek_api_key: str = "",
    siliconflow_api_key: str = "",
    *,
    text_only: bool = False,
    page_numbers: list[int] | None = None,
    page_start: int | None = None,
    page_limit: int = 16,
    page_from: int = 1,
    page_to: int = 0,
) -> dict[str, Any]:
    path = Path(file_path)
    kind = detect_doc_kind(path)
    if page_start is not None and (page_numbers is not None or not text_only):
        raise DocumentValidationError("invalid_page_selection", "仅本地基础解析支持按范围读取。")
    if text_only and page_numbers is None and (page_start is not None or page_from != 1 or page_to):
        page_start = page_start or page_from
        result = _base_index(path, kind, page_from, page_to)
        offset = page_start - page_from
        if offset < 0 or offset >= len(result["pages"]):
            raise DocumentValidationError("invalid_page_number", "请求的页码超出选定范围。")
        return {**result, "pages": result["pages"][offset:offset+page_limit]}
    vision = enhancer or VisionEnhancer()
    if kind == "pdf":
        return _parse_pdf(
            path, vision, vision_api_key, vision_base_url, vision_model,
            deepseek_api_key=deepseek_api_key, siliconflow_api_key=siliconflow_api_key,
            text_only=text_only, page_numbers=page_numbers,
            page_start=page_start, page_limit=page_limit,
        )
    return _parse_pptx(
        path, vision, vision_api_key, vision_base_url, vision_model,
        deepseek_api_key=deepseek_api_key, siliconflow_api_key=siliconflow_api_key,
        text_only=text_only, page_numbers=page_numbers,
        page_start=page_start, page_limit=page_limit,
    )


def _selected_pages(total, page_numbers, page_start, page_limit, selection_end=0):
    if total > MAX_SOURCE_PAGES:
        raise DocumentValidationError("page_limit_exceeded", "原件页数超出安全上限。")
    if page_numbers is None:
        start, end = page_start or 1, selection_end or total
        if not 1 <= start <= end <= total:
            raise DocumentValidationError("invalid_page_number", "请求的页码超出文档范围。")
        if end-start+1 > MAX_PAGES:
            raise DocumentValidationError("page_limit_exceeded", "请指定不超过 300 页的导入范围。")
        return list(range(start, end+1))
    if not page_numbers or any(number < 1 or number > total for number in page_numbers):
        raise DocumentValidationError("invalid_page_number", "请求的页码超出文档范围。")
    if len(set(page_numbers)) != len(page_numbers):
        raise DocumentValidationError("duplicate_page_number", "OCR 批次包含重复页码。")
    return sorted(page_numbers)


def _call_enhancer(
    vision: VisionEnhancer,
    image_bytes: bytes,
    mime_type: str,
    vision_api_key: str,
    vision_base_url: str,
    vision_model: str,
    deepseek_api_key: str,
    siliconflow_api_key: str,
) -> tuple[str, str, dict[str, Any] | None]:
    kwargs: dict[str, Any] = {
        "image_bytes": image_bytes,
        "mime_type": mime_type,
        "vision_api_key": vision_api_key,
        "vision_base_url": vision_base_url,
        "vision_model": vision_model,
    }
    if deepseek_api_key:
        kwargs["deepseek_api_key"] = deepseek_api_key
    if siliconflow_api_key:
        kwargs["siliconflow_api_key"] = siliconflow_api_key
    return vision.enhance_image(**kwargs)


def _parse_pdf(
    path: Path,
    vision: VisionEnhancer,
    vision_api_key: str,
    vision_base_url: str,
    vision_model: str,
    deepseek_api_key: str = "",
    siliconflow_api_key: str = "",
    *,
    text_only: bool = False,
    page_numbers: list[int] | None = None,
    page_start: int | None = None,
    page_limit: int = 16,
    selection_end: int = 0,
) -> dict[str, Any]:
    import pymupdf  # type: ignore[import-not-found]

    pages, usage_events, vision_jobs = [], [], []
    with _pdf_lock, pymupdf.open(str(path)) as doc:
        if doc.needs_pass:
            raise DocumentValidationError("encrypted_pdf", "PDF 已加密，请解锁后重新导入。")
        total = len(doc)
        if not total:
            raise DocumentValidationError("empty_pdf", "PDF 文档不包含任何页面。")
        selected = _selected_pages(total, page_numbers, page_start, page_limit, selection_end)
        size = 0
        for idx in selected:
            page = doc[idx - 1]
            dims = _check_page(page)
            raw = (page.get_text("text") or "").strip()
            size += len(raw.encode())
            if size > _MAX_INDEX or len(raw.encode()) > 128 * 1024:
                raise DocumentValidationError("oversized_page", "页面文本过大，请先拆分文档。")
            images = page.get_images(full=False)
            if any(w*h > 64_000_000 for _, _, w, h, *_ in images):
                raise DocumentValidationError("oversized_page", "页面内嵌图像尺寸过大，请先压缩。")
            # A drawing or a moved image can be the only difference between
            # slides. Compare resources, placement and vector content as well.
            drawings = hashlib.sha256(repr(page.get_drawings()).encode()).digest()
            info = page.get_image_info(hashes=len(images) != 1)
            placement = (tuple((i[0], i[1]) for i in images),
                         tuple((i["transform"], i.get("digest")) for i in info)) if info else ()
            pages.append(dict(page_no=idx, raw_text=raw, enhanced_markdown="",
                              section_heading=raw.partition("\n")[0][:120],
                              _graphics=(dims, drawings, placement), _has_images=bool(info)))
        _clean_pages(pages)
        for entry in pages:
            text = entry["clean_text"]
            needs = (not text or (len(text) < 60 and entry["_has_images"]) or
                     _looks_like_math_corruption(text) or bool(page_numbers))
            entry.update(needs_vision=needs, vision_status="pending" if needs else "none")
        _mark_builds(pages)
        if not text_only:
            for entry in pages:
                if entry["needs_vision"] and len(vision_jobs) < MAX_VISION_PAGES_PER_DOC:
                    vision_jobs.append((entry, render_page(doc[entry["page_no"]-1])))
    for entry, data in vision_jobs:
        md, status, usage = _call_enhancer(vision, data, "image/png", vision_api_key,
                                           vision_base_url, vision_model, deepseek_api_key, siliconflow_api_key)
        entry.update(enhanced_markdown=md, vision_status=status, keywords=extract_keywords(md))
        if usage:
            usage_events.append(usage)
    return {"doc_kind": "pdf", "page_count": total, "pages": pages, "vision_usages": usage_events}


def _parse_pptx(
    path: Path,
    vision: VisionEnhancer,
    vision_api_key: str,
    vision_base_url: str,
    vision_model: str,
    deepseek_api_key: str = "",
    siliconflow_api_key: str = "",
    *,
    text_only: bool = False,
    page_numbers: list[int] | None = None,
    page_start: int | None = None,
    page_limit: int = 16,
    selection_end: int = 0,
) -> dict[str, Any]:
    from pptx import Presentation  # type: ignore[import-not-found]
    from pptx.enum.shapes import MSO_SHAPE_TYPE  # type: ignore[import-not-found]

    prs = Presentation(str(path))
    slides = list(prs.slides)
    if len(slides) == 0:
        raise DocumentValidationError("empty_pptx", "PPTX 不包含任何幻灯片页面。")
    pages: list[dict[str, Any]] = []
    usage_events: list[dict[str, Any]] = []
    selected = _selected_pages(len(slides), page_numbers, page_start, page_limit, selection_end)
    vision_budget = 0 if text_only else min(len(selected), MAX_VISION_PAGES_PER_DOC)

    for idx in selected:
        slide = slides[idx - 1]
        lines: list[str] = []
        pictures = []
        for shape in slide.shapes:
            if getattr(shape, "has_text_frame", False):
                txt = (shape.text_frame.text or "").strip()
                if txt:
                    lines.append(txt)
            if getattr(shape, "has_table", False):
                for index, row in enumerate(shape.table.rows):
                    cells = [c.text.strip().replace("|", "\\|").replace("\n", "<br>") for c in row.cells]
                    lines.append("| " + " | ".join(cells) + " |")
                    if index == 0:
                        lines.append("|" + "---|" * len(cells))
            if shape.shape_type == MSO_SHAPE_TYPE.PICTURE:
                pictures.append(shape)

        if getattr(slide, "has_notes_slide", False) and slide.notes_slide and slide.notes_slide.notes_text_frame:
            notes = (slide.notes_slide.notes_text_frame.text or "").strip()
            if notes:
                lines.append(f"[Speaker Notes] {notes}")

        raw_text = "\n".join(lines).strip()
        needs_vision = bool(pictures) and len(raw_text) < 50
        enhanced = ""
        vision_status = "pending" if needs_vision else "none"

        if needs_vision and vision_budget > 0:
            vision_status = "text_only"
            for shape in pictures:
                try:
                    img = shape.image
                    blob, mime = bytes(img.blob), img.content_type or "image/png"
                except Exception:
                    continue
                vision_budget -= 1
                enhanced, vision_status, usage = _call_enhancer(
                    vision=vision,
                    image_bytes=blob,
                    mime_type=mime,
                    vision_api_key=vision_api_key,
                    vision_base_url=vision_base_url,
                    vision_model=vision_model,
                    deepseek_api_key=deepseek_api_key,
                    siliconflow_api_key=siliconflow_api_key,
                )
                if usage:
                    usage_events.append(usage)
                break

        combined = f"{raw_text}\n{enhanced}".strip()
        pages.append({
            "page_no": idx,
            "slide_title": (slide.shapes.title.text if slide.shapes.title is not None else ""),
            "raw_text": raw_text,
            "enhanced_markdown": enhanced,
            "needs_vision": needs_vision,
            "vision_status": vision_status,
            "keywords": extract_keywords(combined),
        })

    _clean_pages(pages)
    return {"doc_kind": "pptx", "page_count": len(slides), "pages": pages, "vision_usages": usage_events}
