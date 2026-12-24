"""Exercise the bundled CPU runtime and a real scanned PDF, without network or weights."""
import importlib.util
from pathlib import Path
import sys
import tempfile

assert importlib.util.find_spec("torch") is None, "PyTorch must not be bundled"
import httpx
import socksio
import pillow_heif

assert pillow_heif.libheif_info()["decoders"], "HEIC decoder missing"

assert importlib.util.find_spec("pytest") is None, "Development packages must not be bundled"
with httpx.Client(trust_env=False, proxy="socks5://127.0.0.1:1080"):
    pass
import rapidocr_onnxruntime
import faster_whisper
import ctranslate2
import onnxruntime
import numpy as np
import pymupdf
from faster_whisper.vad import get_speech_timestamps

assert "int8" in ctranslate2.get_supported_compute_types("cpu"), "CPU int8 is required"
runtime = Path(ctranslate2.__file__).parent
assert not list(runtime.glob("cudnn*.dll")), "Do not ship cuDNN with the CPU runtime"
assert get_speech_timestamps(np.zeros(24000, dtype=np.float32)) == []
sys.path.insert(0, str(Path(sys.argv[1]).resolve()))
from app.documents import parse_document

with tempfile.TemporaryDirectory() as temp:
    path = Path(temp) / "scan.pdf"
    with pymupdf.open() as original:
        page = original.new_page(width=460, height=140)
        page.insert_text((24, 78), "LINEAR ALGEBRA", fontsize=35)
        raster = page.get_pixmap(dpi=144).tobytes("png")
    with pymupdf.open() as scan:
        page = scan.new_page(width=460, height=140)
        page.insert_image(page.rect, stream=raster)
        scan.save(path)
    result = parse_document(str(path))["pages"][0]
    assert result["vision_status"] == "rapidocr", result["vision_status"]
    assert "ALGEBRA" in result["enhanced_markdown"].upper()

    # Hand off disposable inputs to the installed renderer smoke test.
    if len(sys.argv) == 3:
        from io import BytesIO
        from pptx import Presentation
        from pptx.util import Inches

        folder = Path(sys.argv[2])
        (folder / "scan.pdf").write_bytes(path.read_bytes())
        deck = Presentation()
        slide = deck.slides.add_slide(deck.slide_layouts[1])
        slide.shapes.title.text = "Matrix algebra"
        body = slide.placeholders[1].text_frame.paragraphs[0]
        body.text = "$$A v = x v$$"
        body.level = 1
        table = slide.shapes.add_table(1, 2, Inches(1), Inches(4), Inches(4), Inches(1)).table
        table.cell(0, 0).text = "Vector"
        table.cell(0, 1).text = "Value"
        slide.notes_slide.notes_text_frame.text = "Check the eigenvector."
        slide.shapes.add_picture(BytesIO(raster), Inches(1), Inches(5), width=Inches(3))
        deck.save(folder / "matrix.pptx")

print("Verified offline RapidOCR scanned PDF, ONNX Silero VAD, CPU int8 faster-whisper, no bundled cuDNN or torch.")
