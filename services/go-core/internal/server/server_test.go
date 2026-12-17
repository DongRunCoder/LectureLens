package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
)

func newTestHandler(t *testing.T) (http.Handler, *secrets.Vault) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	vault := secrets.NewVault()
	srv := New(Dependencies{
		Store:  store,
		Vault:  vault,
		Worker: worker.NewSupervisor(worker.Config{Enabled: false}),
		Token:  "test-secret-session-token-123456",
	})
	return srv.Handler(), vault
}

func TestAuthAndOriginGuards(t *testing.T) {
	h, _ := newTestHandler(t)

	// Missing token -> 401
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/status", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// Wrong token -> 401
	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/status", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d", rec.Code)
	}

	// Malicious Origin -> 403
	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/status", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted origin, got %d", rec.Code)
	}

	// Valid loopback origin + valid token -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/status", nil)
	req.Header.Set("Origin", "http://127.0.0.1:5173")
	req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSecretsSyncNeverEchoesKey(t *testing.T) {
	h, vault := newTestHandler(t)
	secretVal := "sk-deepseek-super-secret-value-9999"

	body := bytes.NewBufferString(`{"deepseek":"` + secretVal + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/secrets/sync", body)
	req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("response leaked raw secret key")
	}

	got, ok := vault.Get(secrets.ProviderDeepSeek)
	if !ok || got != secretVal {
		t.Fatalf("vault did not store key")
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/status", nil)
	req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("status response leaked raw secret key")
	}
	var parsed struct {
		Providers secrets.Status `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !parsed.Providers.DeepSeek || parsed.Providers.Vision {
		t.Fatalf("unexpected provider status: %+v", parsed.Providers)
	}
}

func TestCourseLectureBookmarkAndUsageRoutes(t *testing.T) {
	mockDS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user/balance" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"is_available": true,
				"balance_infos": []map[string]string{
					{"currency": "USD", "total_balance": "18.75", "granted_balance": "0.00", "topped_up_balance": "18.75"},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockDS.Close()

	store, err := db.Open(filepath.Join(t.TempDir(), "routes.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()
	repository := repo.New(store)
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderDeepSeek, "sk-ds-live-test")
	vault.Set(secrets.ProviderVision, "sk-qwen-test")

	srv := New(Dependencies{
		Store:    store,
		Repo:     repository,
		DeepSeek: llm.NewDeepSeekClient(mockDS.URL, repository),
		Vault:    vault,
		Worker:   worker.NewSupervisor(worker.Config{Enabled: false}),
		Token:    "tok-123",
	})
	h := srv.Handler()
	auth := "Bearer tok-123"

	// Create course
	req := httptest.NewRequest(http.MethodPost, "/api/v1/courses", bytes.NewBufferString(`{"code":"ECON 101","title":"Microeconomics","term":"2026 Fall"}`))
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create course failed: %d %s", rec.Code, rec.Body.String())
	}
	var course repo.Course
	_ = json.Unmarshal(rec.Body.Bytes(), &course)

	// Create lecture
	req = httptest.NewRequest(http.MethodPost, "/api/v1/courses/"+course.ID+"/lectures", bytes.NewBufferString(`{"title":"Week 1 Supply & Demand"}`))
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create lecture failed: %d %s", rec.Code, rec.Body.String())
	}
	var lec repo.Lecture
	_ = json.Unmarshal(rec.Body.Bytes(), &lec)

	// Create bookmark
	req = httptest.NewRequest(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/bookmarks", bytes.NewBufferString(`{"tag":"confused","timestamp_ms":42000,"note":"elasticity formula"}`))
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create bookmark failed: %d %s", rec.Code, rec.Body.String())
	}

	// Query balance (DeepSeek official + Qwen honest metadata)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/usage/balance", nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("balance route failed: %d %s", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	if strings.Contains(bodyStr, "sk-ds-live-test") || strings.Contains(bodyStr, "sk-qwen-test") {
		t.Fatalf("balance response leaked API key")
	}
	if !strings.Contains(bodyStr, `"total_balance":"18.75"`) || !strings.Contains(bodyStr, `"live_balance_supported":false`) {
		t.Fatalf("unexpected balance payload: %s", bodyStr)
	}
}
