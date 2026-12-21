from io import BytesIO
import base64

import pymupdf
from fastapi.testclient import TestClient
from pptx import Presentation
from app.main import create_app


def test_bearer_pdf_and_pptx_preview(tmp_path):
    client = TestClient(create_app("token"))
    url = "/v1/documents/preview"
    pdf = tmp_path / "slides.pdf"
    with pymupdf.open() as doc:
        doc.new_page().insert_text((20, 20), "Eigenvalues")
        doc.save(pdf)
    payload = {"file_path": str(pdf), "page_no": 1}
    assert client.post(url, json=payload).status_code == 401
    client.headers["Authorization"] = "Bearer token"
    png = base64.b64decode(client.post(url, json=payload).json()["png"])
    assert png.startswith(b"\x89PNG")
    pptx = tmp_path / "slides.pptx"
    prs = Presentation()
    slide = prs.slides.add_slide(prs.slide_layouts[1])
    slide.shapes.title.text = "Matrices"
    point = slide.placeholders[1].text_frame.paragraphs[0]
    point.text = "Ranks"
    point.level = 2
    slide.notes_slide.notes_text_frame.text = "Quiz"
    slide.shapes.add_table(1, 1, 0, 0, 10000, 10000).table.cell(0, 0).text = "A"
    slide.shapes.add_picture(BytesIO(png), 0, 0)
    prs.save(pptx)
    payload["file_path"] = str(pptx)
    result = client.post(url, json=payload).json()
    assert result["title"] == "Matrices" and result["notes"] == "Quiz"
    assert result["bullets"] == [{"level": 2, "text": "Ranks"}]
    assert result["tables"] == [[["A"]]] and result["image_count"] == 1
    assert client.post(url, json=dict(payload, image_no=1)).json()["png"]
    assert client.post(url, json=dict(payload, page_no=2)).status_code == 400
