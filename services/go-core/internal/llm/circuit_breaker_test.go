package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBreakerBackoffAndOnlyOneProbe(t *testing.T) {
	var b Breaker
	now := time.Unix(10000, 0)
	b.now = func() time.Time { return now }
	key := Route{"chat", "custom", "https://example.com", "x"}
	finish := b.Begin(key, "key")
	finish(402)
	if b.Health(key).State != "degraded" {
		t.Fatal("first failure")
	}
	b.Begin(key, "key")(401)
	if b.Begin(key, "key") != nil || b.Health(key).State != "open" {
		t.Fatal("not open")
	}
	now = now.Add(5 * time.Minute)
	probe := b.Begin(key, "key")
	if probe == nil || b.Begin(key, "key") != nil {
		t.Fatal("probe not exclusive")
	}
	probe(401)
	now = now.Add(5 * time.Minute)
	if b.Begin(key, "key") != nil {
		t.Fatal("no backoff")
	}
	now = now.Add(5 * time.Minute)
	b.Begin(key, "key")(200)
	if b.Health(key).State != "healthy" {
		t.Fatal("not recovered")
	}
	for range 2 {
		b.Begin(key, "key")(503)
	}
	if b.Begin(key, "key") != nil || b.Begin(key, "new-key") == nil {
		t.Fatal("key rotation")
	}
}

func TestChatSkipsOpenRoute(t *testing.T) {
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(402) }))
	defer up.Close()
	c := NewDeepSeekClient(up.URL, nil)
	for range 4 {
		if _, err := c.ChatComplete(context.Background(), "a", ChatRequest{}); err == nil {
			t.Fatal("accepted 402")
		}
	}
	if calls != 2 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestOCRRouteErrorImmediateCooldown(t *testing.T) {
	for _, status := range []int{400, 404} {
		b := Breaker{}
		key := Route{"ocr", "test", "fixture", "model"}
		b.Begin(key, "first")(status)
		if b.Health(key).State != "open" {
			t.Fatal("expected immediate cooldown")
		}
		b.RequestProbe(key)
		probe := b.Begin(key, "first")
		if probe == nil || b.Begin(key, "first") != nil {
			t.Fatal("probe not exclusive")
		}
		probe(200)
		if b.Health(key).State != "healthy" {
			t.Fatal("probe failed")
		}
		b.Begin(key, "first")(status)
		if b.Begin(key, "second") == nil {
			t.Fatal("key rotation")
		}
	}
}
