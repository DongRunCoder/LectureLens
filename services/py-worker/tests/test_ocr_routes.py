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


def test_single_route_keeps_rejected_usage_and_isolates_proxies(monkeypatch):
    import httpx

    pool = VisionEnhancer()
    connections = []
    sent = []
    real_init = httpx.Client.__init__

    def connect(self, *args, **kwargs):
        assert kwargs["trust_env"] is False
        connections.append(kwargs["proxy"])
        real_init(self, *args, **kwargs)

    def send(self, request, **kwargs):
        sent.append(request.headers["Authorization"])
        assert "cookie" not in request.headers
        if len(sent) == 2:
            return httpx.Response(429, headers={"retry-after": "9"}, text="private error")
        return httpx.Response(200, json={
            "choices": [{"message": {"content": "}" if len(sent) == 1 else "Valid notes on calculus"}}],
            "usage": {"prompt_tokens": 31, "completion_tokens": 7,
                      "prompt_tokens_details": {"cached_tokens": 12}},
        })

    monkeypatch.setattr(httpx.Client, "__init__", connect)
    monkeypatch.setattr(httpx.Client, "send", send)
    monkeypatch.setattr(pool._ocr, "available", lambda: True)
    monkeypatch.setattr(pool._ocr, "ocr_bytes", lambda _: "must not run")
    reports = []
    for proxy, key in [("http://127.0.0.1:8765", "one"), ("", "two"), ("http://127.0.0.1:8765", "three")]:
        scoped = pool.with_models("", "fixture", proxy=proxy, single=True)
        text, _, _ = scoped.enhance_image(b"bytes", siliconflow_api_key=key, vision_api_key="unused")
        assert text == ("Valid notes on calculus" if key == "three" else "")
        assert len(scoped.attempts_usage) == 1
        reports.append(scoped.attempts_usage[0])
    assert sent == ["Bearer one", "Bearer two", "Bearer three"]
    assert connections == ["http://127.0.0.1:8765", None]
    assert reports[0]["status"] == "invalid_response"
    assert reports[0]["cache_hit_tokens"] == 12
    assert reports[1]["usage_missing"] and reports[1]["retry_after"] == "9"
    assert reports[2]["status"] == "ok"
    assert all(r["latency_ms"] >= 0 for r in reports)
    assert "private error" not in str(reports)
    pool.close()
