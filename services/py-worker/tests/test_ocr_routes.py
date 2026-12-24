from app.vision import VisionEnhancer


def test_request_scoped_ocr_overrides():
    base = VisionEnhancer()
    scoped = base.with_models("ds-vision", "sf-vision")
    args = dict(deepseek_api_key="a", siliconflow_api_key="b", vision_api_key="c")
    assert [r[2] for r in scoped.build_provider_chain(**args, vision_model="vl")] == [
        "sf-vision", "vl"
    ]
    assert base.build_provider_chain(**args)[0][2] == "Qwen/Qwen3-VL-8B-Instruct"
    assert scoped.build_provider_chain(deepseek_api_key="legacy") == []


def test_ocr_reports_only_attempted_models_and_status(tmp_path, monkeypatch):
    import urllib.error

    from fastapi.testclient import TestClient

    from app.main import create_app

    image = tmp_path / "page.png"
    image.write_bytes(b"\x89PNG\r\n\x1a\nfixture")
    enhancer = VisionEnhancer()

    def call(**args):
        if args["provider_override"] == "siliconflow":
            raise urllib.error.HTTPError(args["base_url"], 402, "test-private-token", {}, None)
        return "Lecture notes", {"model": "second"}

    monkeypatch.setattr(enhancer, "_call_vision_api", call)
    client = TestClient(create_app(token="session", vision_enhancer=enhancer))
    response = client.post("/v1/ocr/image", json={"image_path": str(image)}, headers={
        "Authorization": "Bearer session", "X-DeepSeek-Api-Key": "test-private-token",
        "X-DeepSeek-Ocr-Model": "first", "X-SiliconFlow-Api-Key": "secondary",
        "X-SiliconFlow-Ocr-Model": "second", "X-Vision-Api-Key": "third", "X-DashScope-Ocr-Model": "qwen-vl-plus",
    })
    assert response.json()["ocr_attempts"] == {"siliconflow:second": 402, "qwen:qwen-vl-plus": 200}
    assert "test-private-token" not in response.text


def test_ocr_separates_route_errors_from_page_errors(monkeypatch):
    import io
    import urllib.error

    base = VisionEnhancer()
    for status, body, route_error in (
        (404, b'{"error":{"code":"model_not_found"}}', True),
        (400, b'{"error":{"message":"The model does not support image input"}}', True),
        (400, b'{"error":{"code":"invalid_image"}}', False),
        (404, b'{"error":{"message":"image not found"}}', False),
        (400, b"invalid", False),
    ):
        scoped = base.with_models("", "fixture")
        def reject(**kwargs):
            raise urllib.error.HTTPError("fixture", status, "private", {}, io.BytesIO(body))
        monkeypatch.setattr(scoped, "_call_vision_api", reject)
        monkeypatch.setattr(scoped._ocr, "available", lambda: False)
        scoped.enhance_image(b"fixture", siliconflow_api_key="test")
        assert scoped.attempts == {"siliconflow:fixture": status}
        assert bool(scoped.route_errors.get("siliconflow:fixture")) == route_error
