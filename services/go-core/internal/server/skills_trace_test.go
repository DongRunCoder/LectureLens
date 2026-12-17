package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestSkillsCourseBindingTracesAndExtendedSecrets(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	vault := secrets.NewVault()
	srv := New(Dependencies{
		Store:   store,
		Vault:   vault,
		DataDir: dir,
		Token:   "tok-phase4",
	})

	doJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer tok-phase4")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 1. Extended secrets sync (Vision reused for DashScope Embedding + Canvas PAT).
	rec := doJSON(http.MethodPost, "/api/v1/secrets/sync", map[string]any{
		"vision":          "sk-qwen-demo",
		"canvas_token":    "canvas-pat-demo",
		"canvas_base_url": "https://canvas.example.edu",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("secrets sync failed: %d %s", rec.Code, rec.Body.String())
	}
	var secResp struct {
		Providers secrets.Status `json:"providers"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &secResp)
	if !secResp.Providers.Embedding || !secResp.Providers.EmbeddingViaQwen || !secResp.Providers.CanvasToken {
		t.Fatalf("unexpected provider status: %+v", secResp.Providers)
	}

	// 2. List skills & create course bound to STEM skill.
	rec = doJSON(http.MethodGet, "/api/v1/skills", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list skills failed: %d", rec.Code)
	}
	rec = doJSON(http.MethodPost, "/api/v1/courses", map[string]any{
		"code": "CS320", "title": "Algorithms", "term": "Fall 2026", "skill_id": "cs-algorithms-systems",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create course failed: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID      string `json:"id"`
		SkillID string `json:"skill_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.SkillID != "cs-algorithms-systems" {
		t.Fatalf("expected skill_id cs-algorithms-systems, got %q", created.SkillID)
	}

	// 3. Rebind course skill.
	rec = doJSON(http.MethodPatch, "/api/v1/courses/"+created.ID+"/skill", map[string]any{"skill_id": "math-proof-calculus"})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch skill failed: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Record trace run and read via API.
	ar := srv.deps.Tracer.StartRun(context.Background(), "agentic_rag", created.ID, "math-proof-calculus", "Check eigenvalue theorem")
	sp := ar.StartSpan("plan", "decompose_query", "", map[string]string{"q": "eigenvalue"})
	sp.End(context.Background(), "ok", map[string]int{"subqueries": 2}, 42)
	ar.Finish(context.Background(), "ok", "Done")

	rec = doJSON(http.MethodGet, "/api/v1/agent/traces/"+ar.ID(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get trace detail failed: %d %s", rec.Code, rec.Body.String())
	}
}
