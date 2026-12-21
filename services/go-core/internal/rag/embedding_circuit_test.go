package rag

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEmbeddingUpstreamCannotEchoKeyIntoModelOrError(t *testing.T) {
	const key = "private-token-fixture"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/bad") {
			http.Error(w, key, 401)
			return
		}
		w.Write([]byte(`{"model":"private-token-fixture","data":[{"embedding":[1]}]}`))
	}))
	defer up.Close()
	client := NewEmbeddingClient(nil)
	res, err := client.EmbedTexts(t.Context(), key, up.URL, "requested", "", []string{"x"})
	if err != nil || res.Model != "requested" {
		t.Fatal("unsanitized model")
	}
	_, err = client.EmbedTexts(t.Context(), key, up.URL+"/bad", "requested", "", []string{"x"})
	if err == nil || strings.Contains(err.Error(), key) {
		t.Fatal("unsanitized error")
	}
}

func TestEmbeddingCircuitIsPerModel(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer up.Close()
	client := NewEmbeddingClient(nil)
	for _, model := range []string{"a", "a", "a", "b"} {
		if _, err := client.EmbedTexts(t.Context(), "key", up.URL, model, "", []string{"sample"}); err == nil {
			t.Fatal("accepted 502")
		}
	}
	if n := calls.Load(); n != 3 {
		t.Fatalf("sent %d requests", n)
	}
}
