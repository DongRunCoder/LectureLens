from __future__ import annotations

import httpx
import json
import zipfile
from pathlib import Path
from typing import Any

import pymupdf
import pytest
from fastapi.testclient import TestClient
from pptx import Presentation

from app.documents import extract_keywords
from app.main import create_app
from app.vision import VisionEnhancer


class _StubVision(VisionEnhancer):
    def enhance_image(
        self,
        image_bytes: bytes,
        mime_type: str = "image/png",
        vision_api_key: str = "",
        vision_base_url: str = "",
        vision_model: str = "",
    ) -> tuple[str, str, dict[str, Any] | None]:
        if vision_api_key:
            return (
                "$$\\nabla J(\\theta) = 0$$",
                "vision_api",
                {"provider": "qwen", "model": "qwen-vl-plus", "prompt_tokens": 500, "completion_tokens": 80},
            )
        return "", "text_only", None


def test_parse_real_pptx_and_zip_slip_guard(tmp_path: Path) -> None:
    pptx_path = tmp_path / "lecture3.pptx"
    prs = Presentation()
    slide1 = prs.slides.add_slide(prs.slide_layouts[1])
    slide1.shapes.title.text = "Gradient Descent & Hessian Matrix"
    slide1.placeholders[1].text = "Convex optimization guarantees global minimum."
    slide1.notes_slide.notes_text_frame.text = "Emphasize second-order condition for midterm."
    prs.save(str(pptx_path))

    client = TestClient(create_app(token="tok-doc", vision_enhancer=_StubVision()))
    headers = {"Authorization": "Bearer tok-doc"}
    resp = client.post("/v1/documents/parse", json={"file_path": str(pptx_path)}, headers=headers)
    assert resp.status_code == 200
    body = resp.json()
    assert body["doc_kind"] == "pptx"
    assert body["page_count"] == 1
    assert "Hessian Matrix" in body["pages"][0]["raw_text"]
    assert "Speaker Notes" in body["pages"][0]["raw_text"]
    assert "hessian" in [k.lower() for k in body["pages"][0]["keywords"]]

    # Malicious Zip-Slip archive must be rejected cleanly.
    bad_zip = tmp_path / "evil.pptx"
    with zipfile.ZipFile(bad_zip, "w") as zf:
        zf.writestr("../escape.txt", "boom")
    bad_resp = client.post("/v1/documents/parse", json={"file_path": str(bad_zip)}, headers=headers)
    assert bad_resp.status_code == 400
    assert bad_resp.json()["detail"]["code"] == "zip_slip_detected"


def test_parse_real_pdf_stratified_vision_and_usage(tmp_path: Path) -> None:
    pdf_path = tmp_path / "slides.pdf"
    doc = pymupdf.open()
    page1 = doc.new_page()
    page1.insert_text((72, 72), "Backpropagation applies the chain rule across neural network layers for gradient computation.")
    doc.new_page()  # Page 2 has no text -> triggers needs_vision heuristic!
    doc.save(str(pdf_path))
    doc.close()

    client = TestClient(create_app(token="tok-doc", vision_enhancer=_StubVision()))
    resp = client.post(
        "/v1/documents/parse",
        json={"file_path": str(pdf_path)},
        headers={"Authorization": "Bearer tok-doc", "X-Vision-Api-Key": "sk-qwen-test"},
    )
    assert resp.status_code == 200
    body = resp.json()
    assert body["page_count"] == 2
    assert body["pages"][0]["needs_vision"] is False
    assert body["pages"][1]["needs_vision"] is True
    assert body["pages"][1]["vision_status"] == "vision_api"
    assert "\\nabla J" in body["pages"][1]["enhanced_markdown"]
    assert len(body["vision_usages"]) == 1
    assert body["vision_usages"][0]["provider"] == "qwen"


def test_long_pdf_can_defer_ocr_and_request_only_the_last_page(tmp_path: Path) -> None:
    pdf_path = tmp_path / "scanned-26.pdf"
    with pymupdf.open() as doc:
        for _ in range(26):
            doc.new_page(width=150, height=100)
        doc.save(str(pdf_path))

    client = TestClient(create_app(token="tok-doc", vision_enhancer=_StubVision()))
    headers = {"Authorization": "Bearer tok-doc", "X-Vision-Api-Key": "sk-qwen-test"}
    initial = client.post("/v1/documents/parse", json={"file_path": str(pdf_path), "text_only": True}, headers=headers)
    assert initial.status_code == 200
    assert initial.json()["page_count"] == 26
    assert initial.json()["vision_usages"] == []
    assert all(page["vision_status"] == "pending" for page in initial.json()["pages"])

    tail = client.post("/v1/documents/parse", json={"file_path": str(pdf_path), "page_numbers": [26]}, headers=headers)
    assert tail.status_code == 200
    assert tail.json()["page_count"] == 26
    assert [page["page_no"] for page in tail.json()["pages"]] == [26]
    assert tail.json()["pages"][0]["vision_status"] == "vision_api"
    assert len(tail.json()["vision_usages"]) == 1


def test_ocr_image_endpoint_validates_magic_bytes_and_returns_markdown(tmp_path: Path) -> None:
    img = tmp_path / "board.png"
    img.write_bytes(b"\x89PNG\r\n\x1a\n" + b"\x00" * 32)
    bad = tmp_path / "fake.png"
    bad.write_bytes(b"not-an-image-bytes")

    client = TestClient(create_app(token="tok-ocr", vision_enhancer=_StubVision()))
    headers = {"Authorization": "Bearer tok-ocr", "X-Vision-Api-Key": "sk-qwen"}

    res = client.post("/v1/ocr/image", json={"image_path": str(img)}, headers=headers)
    assert res.status_code == 200
    body = res.json()
    assert body["parse_source"] == "vision_api"
    assert "\\nabla J" in body["ocr_markdown"]
    assert body["usage"]["provider"] == "qwen"

    bad_res = client.post("/v1/ocr/image", json={"image_path": str(bad)}, headers=headers)
    assert bad_res.status_code == 400
    assert bad_res.json()["detail"]["code"] == "unsupported_image"


def test_pdf_strips_repeated_footer_email_and_course_code_noise(tmp_path: Path) -> None:
    pdf_path = tmp_path / "DSC6007_3_MDPs_print.pdf"
    doc = pymupdf.open()
    topics = [
        ("Markov Decision Process and Bellman Optimality Equation", "Policy Iteration converges to optimal state-value function."),
        ("Value Iteration and Contraction Mapping", "Bellman operator is a gamma-contraction in max norm."),
        ("First-Visit Monte Carlo Evaluation", "Estimate state-value function from sampled returns."),
        ("Temporal Difference Learning and SARSA", "Bootstrapping updates action-value estimates online."),
        ("Policy Gradient and REINFORCE Baseline", "Reduce gradient variance with state-value baseline."),
    ]
    for i, (title, body) in enumerate(topics):
        p = doc.new_page()
        p.insert_text(
            (50, 60),
            f"{title}\n"
            f"{body}\n"
            f"Clint Chin clint.chin@cityu-dg.edu.cn\n"
            f"DSC6007 — 3. MDPs — This content is protected and may not be shared. {i + 1}\n"
            f"SDSC6007_3_MDPs_print.pdf",
        )
    doc.save(str(pdf_path))
    doc.close()

    client = TestClient(create_app(token="tok-doc", vision_enhancer=_StubVision()))
    resp = client.post(
        "/v1/documents/parse",
        json={"file_path": str(pdf_path)},
        headers={"Authorization": "Bearer tok-doc"},
    )
    assert resp.status_code == 200
    kws = [k.lower() for k in resp.json()["pages"][0]["keywords"]]
    assert any("markov decision process" in k or "bellman optimality" in k for k in kws), f"got {kws}"
    for noise in ("clint", "chin", "cityu-dg", "edu", "dsc6007", "sdsc6007", "print"):
        assert noise not in kws, f"noise {noise!r} leaked into keywords: {kws}"


def test_vision_ocr_hosted_failover_order() -> None:
    calls: list[tuple[str, str]] = []

    class _FailoverVision(VisionEnhancer):
        def _call_vision_api(
            self,
            image_bytes: bytes,
            mime_type: str,
            api_key: str,
            base_url: str,
            model: str,
            provider_override: str = "",
        ) -> tuple[str, dict[str, Any]]:
            calls.append((provider_override, model))
            if provider_override in ("deepseek", "siliconflow"):
                raise RuntimeError(f"simulated {provider_override} outage")
            return "$$v^*(s) = \\max_a Q^*(s,a)$$", {
                "provider": "qwen",
                "model": model,
                "prompt_tokens": 300,
                "completion_tokens": 50,
            }

    enhancer = _FailoverVision()
    md, status_str, usage = enhancer.enhance_image(
        image_bytes=b"\x89PNG\r\n\x1a\n" + b"\x00" * 24,
        deepseek_api_key="sk-ds",
        siliconflow_api_key="sk-sf",
        vision_api_key="sk-qwen",
    )
    assert status_str == "vision_api"
    assert "v^*(s)" in md
    assert usage and usage["provider"] == "qwen"
    assert calls == [
        ("siliconflow", "Qwen/Qwen3-VL-8B-Instruct"),
        ("siliconflow", "deepseek-ai/DeepSeek-OCR"),
        ("qwen", "qwen-vl-plus"),
    ]


def test_extract_keywords_strips_course_underscore_filenames() -> None:
    text = "Refer to SDSC6007_3_MDPs and DSC6007_9_Bandits for Bellman Optimality Equation and Monte Carlo Prediction."
    kws = [k.lower() for k in extract_keywords(text)]
    assert not any("sdsc" in k for k in kws), f"SDSC filename prefix leaked into keywords: {kws}"
    assert any("bellman optimality" in k or "monte carlo" in k for k in kws), f"expected academic phrase in {kws}"


def test_vision_ocr_rejects_degenerate_html_hallucination_and_fails_over() -> None:
    calls: list[tuple[str, str]] = []

    class _HallucinatingTier1Vision(VisionEnhancer):
        def _call_vision_api(
            self,
            image_bytes: bytes,
            mime_type: str,
            api_key: str,
            base_url: str,
            model: str,
            provider_override: str = "",
        ) -> tuple[str, dict[str, Any]]:
            calls.append((provider_override, model))
            if len(calls) == 1:
                return ';"></b ##### 1. Introduction ' + ('hallucinated loop text ' * 120), {
                    "provider": provider_override,
                    "model": model,
                    "prompt_tokens": 200,
                    "completion_tokens": 800,
                }
            return "**Problem 2 MAP for Exponential distribution [35 marks]**", {
                "provider": provider_override,
                "model": model,
                "prompt_tokens": 250,
                "completion_tokens": 60,
            }

    md, status_str, usage = _HallucinatingTier1Vision().enhance_image(
        image_bytes=b"\x89PNG\r\n\x1a\n" + b"\x00" * 24,
        deepseek_api_key="sk-ds",
        siliconflow_api_key="sk-sf",
    )
    assert status_str == "vision_api"
    assert "Problem 2 MAP" in md
    assert usage and usage["provider"] == "siliconflow"
    assert len(calls) == 2


@pytest.mark.parametrize(("first_content", "finish_reason"), [
    ("前半页 Partial OCR text with a missing ending", "length"),
    ("}", "stop"),
])
def test_vision_ocr_rejects_missing_transcription_and_preserves_formula(monkeypatch, first_content, finish_reason) -> None:
    requests: list[dict[str, Any]] = []
    formula = r"定积分 Definite integral: \(\int_0^1 3x^2\,dx=1\)"

    def reply(self, request, **kwargs):
        payload = json.loads(request.content)
        requests.append(payload)
        incomplete = len(requests) == 1
        content = first_content if incomplete else f"```markdown\n{formula}\n```"
        return httpx.Response(200, json={"choices": [{
            "message": {"content": content}, "finish_reason": finish_reason if incomplete else "stop",
        }]})

    monkeypatch.delenv("LECTURE_LENS_SILICONFLOW_OCR_MODEL", raising=False)
    monkeypatch.setattr("app.vision.httpx.Client.send", reply)
    text, status_str, usage = VisionEnhancer().enhance_image(
        image_bytes=b"isolated fixture image", siliconflow_api_key="fixture"
    )
    assert text == formula and status_str == "vision_api"
    assert usage and usage["model"] == requests[1]["model"]
    assert len(requests) == 2
    assert all("upper and lower bounds" in req["messages"][0]["content"] for req in requests)


def test_extract_keywords_strips_instructor_campus_and_generic_unigrams() -> None:
    text = (
        "CS5487\nMachine Learning: Principles and Practice\n"
        "Assistant Professor Yuantian Miao\n"
        "Course Developer: Prof. Antoni Chan\n"
        "City University Hong Kong (Dong Guan)\n"
        "Support Vector Machine maximizes margin using KKT conditions.\n"
        "Support Vector Machine and Kernel Density Estimation are key learning methods.\n"
    )
    kws = [k.lower() for k in extract_keywords(text)]
    for noise in ("yuantian", "miao", "antoni", "chan", "dong", "guan", "dong guan", "learning", "methods"):
        assert noise not in kws, f"noise {noise!r} leaked into keywords: {kws}"
    assert any("support vector" in k or "kernel density" in k for k in kws), f"expected ML phrase in {kws}"


def test_global_index_batched_selection_and_graphics(tmp_path, monkeypatch):
    from app.documents import parse_document, _looks_like_math_corruption
    path = tmp_path / "builds.pdf"
    with pymupdf.open() as doc:
        for n in range(19):
            page = doc.new_page()
            title = str(chr(65 + n)) + " basic algorithm"
            if n >= 15:
                title = "Sorting with swaps\nfirst rule" + ("\nsecond rule" if n >= 16 else "")
            page.insert_text((50, 40), "Dept of CS\n" + title + f"\nPage {n + 1} of 19")
            if n >= 17:
                page.draw_rect((50, 200, 100, 300), fill=(n-17, 0, 0))
        doc.save(path)
    old_open, calls = pymupdf.open, []
    def counted(*args, **kwargs):
        calls.append(1)
        return old_open(*args, **kwargs)
    monkeypatch.setattr(pymupdf, "open", counted)
    def read(start):
        return parse_document(str(path), text_only=True, page_start=start,
                              page_limit=16, page_from=1, page_to=19)["pages"]
    first, last = read(1), read(17)
    assert len(calls) == 1
    assert first[15]["is_overlay_frame"] and first[15]["representative_page_no"] == 17
    assert first[15]["needs_vision"] is False
    assert last[0]["slide_title"] == "Sorting with swaps"
    assert "Dept" in last[0]["raw_text"] and "Dept" not in last[0]["clean_text"]
    assert "Page " not in last[0]["clean_text"]
    assert not any(p["is_overlay_frame"] for p in last)
    assert not _looks_like_math_corruption("αβγδεζπΩ ≥ ∫")
    assert _looks_like_math_corruption("x (cid:42)")

def test_encrypted_and_large_pdf_pages(tmp_path):
    from app.documents import parse_document, DocumentValidationError
    path = tmp_path / "wide.pdf"
    with pymupdf.open() as doc:
        doc.new_page(width=12000, height=1400)
        doc.save(path)
        locked = tmp_path / "locked.pdf"
        doc.save(locked, encryption=pymupdf.PDF_ENCRYPT_AES_256, user_pw="test", owner_pw="test")
    with pytest.raises(DocumentValidationError) as err:
        parse_document(str(locked), text_only=True)
    assert err.value.code == "encrypted_pdf"
    class Capture(_StubVision):
        def enhance_image(self, image_bytes, **kwargs):
            img = pymupdf.Pixmap(image_bytes)
            assert max(img.width, img.height) <= 2048
            return "formula", "vision_api", None
    assert parse_document(str(path), enhancer=Capture())["pages"][0]["enhanced_markdown"] == "formula"

def test_oversized_book_accepts_only_bounded_slice(tmp_path):
    from app.documents import parse_document, DocumentValidationError
    path = tmp_path / "book.pdf"
    with pymupdf.open() as doc:
        for _ in range(302):
            doc.new_page()
        doc.save(path)
    with pytest.raises(DocumentValidationError):
        parse_document(str(path), text_only=True)
    result = parse_document(str(path), text_only=True, page_start=301, page_from=301, page_to=302)
    assert [p["page_no"] for p in result["pages"]] == [301, 302]


def test_only_matching_scans_can_share_a_representative(tmp_path):
    from app.documents import parse_document
    path = tmp_path / "scans.pdf"
    with pymupdf.open() as doc:
        for color in (0, 0, 220):
            page = doc.new_page()
            pix = pymupdf.Pixmap(pymupdf.csRGB, (0, 0, 100, 100), False)
            pix.clear_with(color)
            page.insert_image(page.rect, stream=pix.tobytes())
        doc.save(path)
    pages = parse_document(str(path), text_only=True)["pages"]
    assert [p["representative_page_no"] for p in pages] == [2, 2, 3]
    assert [p["needs_vision"] for p in pages] == [False, True, True]


def test_page_rescan_uses_larger_bounded_raster(tmp_path):
    path = tmp_path / "rescan.pdf"
    with pymupdf.open() as doc:
        doc.new_page(width=600, height=800)
        doc.save(path)
    sizes = []
    class Vision(_StubVision):
        def enhance_image(self, image_bytes, **kwargs):
            pix = pymupdf.Pixmap(image_bytes)
            sizes.append(max(pix.width, pix.height))
            return "captured", "vision_api", None
    client = TestClient(create_app(token="fixture", vision_enhancer=Vision()))
    for high in (False, True):
        res = client.post("/v1/documents/parse", headers={"Authorization":"Bearer fixture"},
                          json={"file_path":str(path),"page_numbers":[1],"high_resolution":high})
        assert res.status_code == 200
    assert 0 < sizes[0] < sizes[1] <= 2048


def test_heic_decoded_locally_before_ocr(tmp_path, monkeypatch):
    import pillow_heif
    from PIL import Image
    from io import BytesIO
    pillow_heif.register_heif_opener()
    path = tmp_path / "capture.heic"
    Image.new("RGB", (2560, 1440), "green").save(path, "HEIF")
    calls = []
    class Check(_StubVision):
        def enhance_image(self, image_bytes, mime_type, **kw):
            with Image.open(BytesIO(image_bytes)) as im:
                assert mime_type == "image/png" and max(im.size) <= 2048
            calls.append(True)
            return "decoded", "vision_api", None
    client = TestClient(create_app("test", vision_enhancer=Check()))
    def send():
        return client.post("/v1/ocr/image", headers={"Authorization":"Bearer test"},
                           json={"image_path":str(path)})
    res = send()
    assert res.status_code == 200 and calls == [True]
    monkeypatch.setattr("app.main.decode_heic", lambda *_: (_ for _ in ()).throw(ImportError()))
    assert send().json()["detail"]["code"] == "heic_decoder_unavailable"
    assert calls == [True]
