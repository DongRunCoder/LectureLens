package llm

import (
	"net/http"
	"net/url"
	"testing"
)

func TestIsBuiltinEmbeddingURL(t *testing.T) {
	allow := []string{
		"https://dashscope.aliyuncs.com/api/v1",
		"https://dashscope.aliyuncs.com/compatible-mode/v1/embeddings",
		"https://dashscope.aliyuncs.com:443/api/v1/services/rerank/text-rerank/text-rerank",
		"https://api.siliconflow.cn/v1/embeddings",
		"https://API.SILICONFLOW.CN./v1/rerank",
	}
	for _, raw := range allow {
		if !IsBuiltinEmbeddingURL(raw) {
			t.Errorf("IsBuiltinEmbeddingURL(%q) = false, want true", raw)
		}
	}
	deny := []string{
		"",
		"http://dashscope.aliyuncs.com/api/v1",
		"https://user:pass@dashscope.aliyuncs.com/api/v1",
		"https://dashscope.aliyuncs.com:8443/api/v1",
		"https://evil-dashscope.aliyuncs.com/api/v1",
		"https://dashscope.aliyuncs.com.evil.com/api/v1",
		"https://api.siliconflow.cn.evil.com/v1",
		"https://127.0.0.1/v1/embeddings",
		"https://198.18.0.1/v1/embeddings",
		"https://vector.example/v1/embeddings",
	}
	for _, raw := range deny {
		if IsBuiltinEmbeddingURL(raw) {
			t.Errorf("IsBuiltinEmbeddingURL(%q) = true, want false", raw)
		}
	}
}

func TestEmbeddingTransportStillBlocksNonBuiltinPrivateEndpoints(t *testing.T) {
	tr := EmbeddingTransport{Base: &http.Transport{}}
	for _, raw := range []string{
		"http://127.0.0.1:8080/v1/embeddings",
		"https://127.0.0.1/v1/embeddings",
		"https://198.18.0.1/v1/embeddings",
		"https://localhost/v1/embeddings",
	} {
		u, _ := url.Parse(raw)
		req := &http.Request{Method: http.MethodPost, URL: u}
		if _, err := tr.RoundTrip(req); err == nil {
			t.Errorf("EmbeddingTransport allowed private/non-builtin endpoint %q", raw)
		}
	}
}
