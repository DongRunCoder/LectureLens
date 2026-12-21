package secrets

import "testing"

func TestEmbeddingEndpointSafety(t *testing.T) {
	for _, s := range []string{"http://example.org", "https://localhost", "https://169.254.169.254", "https://10.1.1.9", "https://user@example.org", "https://example.org/?key=unsafe"} {
		if (Patch{EmbeddingBaseURL: &s}).Validate() == nil {
			t.Error("unsafe destination accepted", s)
		}
	}
	v := NewVault()
	v.Set(ProviderSiliconFlow, "sf")
	v.Set(ProviderVision, "vision")
	url := "https://siliconflow.other.example/dashscope"
	v.Apply(Patch{EmbeddingBaseURL: &url})
	for _, route := range v.ResolveEmbeddingChain() {
		if route.BaseURL == url {
			t.Fatal("third party gets vendor credential")
		}
	}
}
