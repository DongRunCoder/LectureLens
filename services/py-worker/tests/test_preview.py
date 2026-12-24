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


def test_preview_nested_shapes_keep_picture_order(tmp_path):
    from PIL import Image
    import pytest
    from app.preview import preview

    prs = Presentation()
    slide = prs.slides.add_slide(prs.slide_layouts[5])
    slide.shapes.title.text = "Groups"
    outer = slide.shapes.add_group_shape()
    inner = outer.shapes.add_group_shape()
    inner.shapes.add_textbox(0, 0, 10000, 10000).text = "Lemma"
    table = slide.shapes.add_table(1, 1, 0, 0, 10000, 10000)
    table.table.cell(0, 0).text = "Proof"
    inner.element.append(table.element)
    for parent, color in [(inner, "red"), (outer, "green"), (slide, "blue")]:
        buf = BytesIO()
        Image.new("RGB", (8, 8), color).save(buf, "PNG")
        parent.shapes.add_picture(buf, 0, 0)
    path = tmp_path / "group.pptx"
    prs.save(path)
    result = preview(str(path), 1, None)
    assert result["image_count"] == 3 and result["title"] == "Groups"
    assert result["bullets"] == [{"level": 0, "text": "Lemma"}]
    assert result["tables"] == [[["Proof"]]]
    for i, rgb in enumerate([(255, 0, 0), (0, 128, 0), (0, 0, 255)], 1):
        data = preview(str(path), 1, i)
        with Image.open(BytesIO(base64.b64decode(data["png"]))) as image:
            assert image.getpixel((0, 0))[:3] == rgb
    for index in [0, 4]:
        with pytest.raises(ValueError):
            preview(str(path), 1, index)


def test_structured_slide_is_shared_and_uses_one_normalized_image(tmp_path):
    from PIL import Image
    from lxml import etree
    from pptx.chart.data import ChartData
    from pptx.enum.chart import XL_CHART_TYPE
    from app.documents import parse_document
    from app.preview import preview

    deck = Presentation()
    slide = deck.slides.add_slide(deck.slide_layouts[5])
    slide.shapes.title.text = "Calculation"
    group = slide.shapes.add_group_shape()
    group.shapes.add_textbox(0, 0, 10000, 10000).text = "Convergence"
    for color in ("red", "red", "green"):
        data = BytesIO()
        Image.new("RGB", (3000, 200), color).save(data, "BMP")
        group.shapes.add_picture(data, 0, 0)
    xml = b"""<mc:AlternateContent xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"
        xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math"
        xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"
        xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
        <mc:Choice Requires="a14"><m:oMath><m:f>
        <m:num><m:r><m:t>x</m:t></m:r></m:num><m:den><m:r><m:t>y</m:t></m:r></m:den>
        </m:f></m:oMath></mc:Choice><mc:Fallback><a:blip r:embed="bad"/></mc:Fallback></mc:AlternateContent>"""
    group.element.append(etree.fromstring(xml))
    chart = ChartData()
    chart.categories = ["Measure"]
    chart.add_series("Probability", [0.75])
    slide.shapes.add_chart(XL_CHART_TYPE.COLUMN_CLUSTERED, 0, 0, 10000, 10000, chart)
    path = tmp_path / "structured.pptx"
    deck.save(path)
    meta = preview(str(path), 1, None)
    assert meta["formulas"] == [r"\frac{x}{y}"] and meta["image_count"] == 2
    assert not meta["missing_reasons"] and "Probability" in meta["charts"][0]
    seen = []
    class Vision:
        def enhance_image(self, image_bytes, mime_type, **kw):
            with Image.open(BytesIO(image_bytes)) as img:
                assert mime_type == "image/png" and max(img.size) <= 2048
                assert {p for _, p in img.getcolors(5000)} >= {(255, 0, 0), (0, 128, 0)}
            seen.append(1)
            return "graph labels", "vision_api", None
    page = parse_document(str(path), enhancer=Vision())["pages"][0]
    assert seen == [1] and "Convergence" in page["raw_text"]
    assert "Probability" in page["raw_text"] and page["raw_text"].count(r"\frac{x}{y}") == 1
    client = TestClient(create_app("test"))
    res = client.post("/v1/preview", headers={"Authorization":"Bearer test"},
                      json={"file_path":str(path),"page_no":1})
    assert res.status_code == 200 and res.json() == meta


def test_invalid_metafile_and_relationship_preserve_siblings(tmp_path):
    from lxml import etree
    from app.pptx_content import normalized_image, slide_content
    import pytest
    for image in [b"\xd7\xcd\xc6\x9aInvalid", bytes(40)+b" EMF"]:
        with pytest.raises(ValueError):
            normalized_image(image)
    deck = Presentation()
    slide = deck.slides.add_slide(deck.slide_layouts[5])
    slide.shapes.title.text = "Keep"
    slide.shapes.add_textbox(0, 0, 10000, 10000).text = "Siblings"
    slide.shapes._spTree.append(etree.fromstring(b"""<a:blip
        xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"
        xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" r:embed="unknown"/>"""))
    data, pics = slide_content(slide)
    assert data["missing_reasons"] and not pics
    assert data["title"] == "Keep" and data["bullets"][0]["text"] == "Siblings"


def test_smart_art_text_from_local_relationship():
    from app.pptx_content import slide_content
    from pptx.opc.package import Part
    from pptx.opc.packuri import PackURI
    from pptx.opc.constants import RELATIONSHIP_TYPE as RT
    from lxml import etree
    prs = Presentation()
    slide = prs.slides.add_slide(prs.slide_layouts[6])
    part = Part(PackURI("/ppt/diagrams/data1.xml"),
                "application/vnd.openxmlformats-officedocument.drawingml.diagramData+xml",
                slide.part.package, b'<root><t>Alpha</t><t>Beta</t></root>')
    rid = slide.part.relate_to(part, RT.DIAGRAM_DATA)
    xml = f"""<dgm:relIds xmlns:dgm="http://schemas.openxmlformats.org/drawingml/2006/diagram"
        xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" r:dm="{rid}"/>"""
    slide.shapes._spTree.append(etree.fromstring(xml.encode()))
    meta, _ = slide_content(slide)
    assert meta["smart_art"] == ["Alpha Beta"]
