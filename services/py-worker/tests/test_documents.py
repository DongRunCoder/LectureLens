from __future__ import annotations

import zipfile
from pathlib import Path
from typing import Any

import fitz
from fastapi.testclient import TestClient
from pptx import Presentation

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
    doc = fitz.open()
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
