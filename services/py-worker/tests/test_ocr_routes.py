from app.vision import VisionEnhancer


def test_request_scoped_ocr_overrides():
    base = VisionEnhancer()
    scoped = base.with_models("ds-vision", "sf-vision")
    args = dict(deepseek_api_key="a", siliconflow_api_key="b", vision_api_key="c")
    assert [r[2] for r in scoped.build_provider_chain(**args, vision_model="vl")] == [
        "ds-vision", "sf-vision", "vl"
    ]
    assert base.build_provider_chain(**args)[0][2] != "ds-vision"


def test_ocr_reports_only_attempted_models_and_status(tmp_path, monkeypatch):
    import urllib.error

    from fastapi.testclient import TestClient

    from app.main import create_app

    image = tmp_path / "page.png"
    image.write_bytes(b"\x89PNG\r\n\x1a\nfixture")
    enhancer = VisionEnhancer()

    def call(**args):
        if args["provider_override"] == "deepseek":
            raise urllib.error.HTTPError(args["base_url"], 402, "test-private-token", {}, None)
        return "Lecture notes", {"model": "second"}

    monkeypatch.setattr(enhancer, "_call_vision_api", call)
    client = TestClient(create_app(token="session", vision_enhancer=enhancer))
    response = client.post("/v1/ocr/image", json={"image_path": str(image)}, headers={
        "Authorization": "Bearer session", "X-DeepSeek-Api-Key": "test-private-token",
        "X-DeepSeek-Ocr-Model": "first", "X-SiliconFlow-Api-Key": "secondary",
        "X-SiliconFlow-Ocr-Model": "second", "X-Vision-Api-Key": "unused",
    })
    assert response.json()["ocr_attempts"] == {"deepseek:first": 402, "siliconflow:second": 200}
    assert "test-private-token" not in response.text
