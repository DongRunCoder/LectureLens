package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
)

func TestSkillBindingAndPinnedTutorRevision(t *testing.T) {
	const (
		id      = "course-filters"
		first   = "Check the original filter domain."
		second  = "Start with the newer transfer behavior."
		apiPath = "/api/v1/skills"
		token   = "local-skill-fixture"
	)
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	open := func() *db.Store {
		t.Helper()
		store, err := db.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	prompts := make(chan string, 5)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []llm.ChatMessage `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || len(request.Messages) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		prompts <- request.Messages[0].Content
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": llm.ChatMessage{Role: "assistant", Content: "你能说出它依赖哪项前提？"}, "finish_reason": "stop",
		}}})
	}))
	t.Cleanup(model.Close)
	newServer := func(store *db.Store) *Server {
		vault := secrets.NewVault()
		vault.Set(secrets.ProviderDeepSeek, "synthetic-skill-key")
		return New(Dependencies{Store: store, Vault: vault, DeepSeek: llm.NewDeepSeekClient(model.URL, nil), DataDir: dir, Token: token})
	}
	store := open()
	srv := newServer(store)
	call := func(method, target string, body any) *httptest.ResponseRecorder {
		var raw bytes.Buffer
		if err := json.NewEncoder(&raw).Encode(body); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, target, &raw)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	check := func(rec *httptest.ResponseRecorder, status int, into any) {
		t.Helper()
		if rec.Code != status {
			t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
		}
		if into != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
				t.Fatal(err)
			}
		}
	}
	check(call(http.MethodPost, apiPath, skills.Skill{ID: "general-academic", Name: "Shadow", Instructions: "Overwrite"}),
		http.StatusBadRequest, nil)
	check(call(http.MethodPost, apiPath, skills.Skill{ID: id, Name: "Course filters", Version: "1.0", Instructions: first}),
		http.StatusCreated, nil)
	var course repo.Course
	check(call(http.MethodPost, "/api/v1/courses", map[string]string{"code": "FILTERS", "title": "Filters", "skill_id": id}),
		http.StatusCreated, &course)
	coursePath := "/api/v1/courses/" + course.ID
	create := func() agent.TutorSession {
		t.Helper()
		var session agent.TutorSession
		check(call(http.MethodPost, coursePath+"/tutor/sessions", map[string]string{"topic": "Filter design"}),
			http.StatusCreated, &session)
		return session
	}
	old := create()
	check(call(http.MethodPost, apiPath, skills.Skill{ID: id, Name: "Course filters revised", Version: "2.0", Instructions: second}),
		http.StatusCreated, nil)
	newer := create()
	if old.SkillRevision == "" || old.SkillRevision == newer.SkillRevision || old.SkillVersion != "1.0" || newer.SkillVersion != "2.0" {
		t.Fatalf("incorrect session skill provenance: old=%+v newer=%+v", old, newer)
	}
	check(call(http.MethodDelete, apiPath+"/"+id, nil), http.StatusConflict, nil)
	legacy := create()
	if _, err := store.DB().Exec("UPDATE tutor_sessions SET skill_snapshot_json = '' WHERE id = ?", legacy.ID); err != nil {
		t.Fatal(err)
	}
	check(call(http.MethodPatch, coursePath+"/skill", map[string]string{"skill_id": "general-academic"}), http.StatusOK, nil)
	check(call(http.MethodDelete, apiPath+"/"+id, nil), http.StatusConflict, nil)

	send := func(session agent.TutorSession, instructions, version string) {
		t.Helper()
		var turn agent.TutorTurnResponse
		check(call(http.MethodPost, "/api/v1/tutor/sessions/"+session.ID+"/messages", map[string]string{"message": "How does a filter start?"}),
			http.StatusOK, &turn)
		if !turn.GeneratedAI || turn.Session.SkillVersion != version || !strings.Contains(<-prompts, instructions) {
			t.Fatalf("session failed to apply revision %q: %+v", version, turn)
		}
	}
	send(legacy, second, "2.0")
	check(call(http.MethodDelete, apiPath+"/"+id, nil), http.StatusOK, nil)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = open()
	srv = newServer(store)
	check(call(http.MethodGet, apiPath+"/"+id, nil), http.StatusNotFound, nil)
	send(old, first, "1.0")
	send(newer, second, "2.0")
}

func TestSkillBindingRacesDeletionWithoutDanglingCourse(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const id, token = "concurrent-skill", "skill-fixture"
	srv := New(Dependencies{Store: store, DataDir: dir, Token: token})
	if _, err := srv.deps.Skills.SaveCustom(skills.Skill{ID: id, Name: "Concurrent", Instructions: "Use a baseline."}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/courses", strings.NewReader(`{"code":"RACE","title":"Concurrency"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	created := httptest.NewRecorder()
	srv.Handler().ServeHTTP(created, req)
	var course repo.Course
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &course) != nil {
		t.Fatalf("create fixture course: %d %s", created.Code, created.Body.String())
	}
	start := make(chan struct{})
	bound, deleted := make(chan int, 1), make(chan int, 1)
	for _, operation := range []struct {
		method, path, body string
		result             chan int
	}{
		{http.MethodPatch, "/api/v1/courses/" + course.ID + "/skill", `{"skill_id":"concurrent-skill"}`, bound},
		{http.MethodDelete, "/api/v1/skills/" + id, "", deleted},
	} {
		go func() {
			req := httptest.NewRequest(operation.method, operation.path, strings.NewReader(operation.body))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			<-start
			srv.Handler().ServeHTTP(rec, req)
			operation.result <- rec.Code
		}()
	}
	close(start)
	bindCode, deleteCode := <-bound, <-deleted
	_, exists := srv.deps.Skills.Get(id)
	updated, err := srv.deps.Repo.GetCourse(req.Context(), course.ID)
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case bindCode == http.StatusOK && deleteCode == http.StatusConflict && exists && updated.SkillID == id:
	case bindCode == http.StatusBadRequest && deleteCode == http.StatusOK && !exists && updated.SkillID == "general-academic":
	default:
		t.Fatalf("bind=%d delete=%d exists=%t final Skill=%q", bindCode, deleteCode, exists, updated.SkillID)
	}
}
