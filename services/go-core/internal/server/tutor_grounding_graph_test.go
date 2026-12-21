package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestTutorGroundingAndGraphRebuildRoutes(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "grounding.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "MATH", "Linear algebra", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Matrices", FilePath: "matrices.pdf", SHA256: "fixture",
	}, []repo.DocumentPage{{PageNo: 10, RawText: "A matrix represents a linear transformation."}})
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := r.CreateLecture(ctx, course.ID, "Matrices recap", "live")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.InsertTranscriptSegments(ctx, lecture.ID, []repo.TranscriptSegment{{
		StartMS: 6_100_000, EndMS: 6_103_000, RawText: "The determinant describes signed volume scaling.",
	}}); err != nil {
		t.Fatal(err)
	}

	replies := make(chan map[string]any, 4)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case reply := <-replies:
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": reply}}})
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer model.Close()
	text := func(reply string) { replies <- map[string]any{"content": reply} }
	tool := func(name, args string) {
		replies <- map[string]any{"tool_calls": []map[string]any{{
			"id": "fixture", "type": "function",
			"function": map[string]string{"name": name, "arguments": args},
		}}}
	}
	client := llm.NewDeepSeekClient(model.URL, r)
	engine := rag.NewEngine(store, r, client)
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderDeepSeek, "synthetic-key")
	api := New(Dependencies{Store: store, Repo: r, RAG: engine, DeepSeek: client, Vault: vault, Token: "fixture-token", DataDir: dir})
	h := api.Handler()
	request := func(method, path, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/courses/"+course.ID+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s returned %d: %s", method, path, rec.Code, rec.Body)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}

	tool("hybrid_search", `{"query":"matrix","limit":3}`)
	text("矩阵可用于表示线性变换。")
	var answer agent.AskResponse
	request(http.MethodPost, "/agent/ask", `{"question":"What is a matrix?"}`, http.StatusOK, &answer)
	if answer.GeneratedAI || len(answer.Citations) != 1 || strings.Contains(answer.AnswerZh, "矩阵可用于表示线性变换。") ||
		!strings.Contains(answer.AnswerZh, "模型回答未通过课程证据核对") {
		t.Fatalf("retrieved evidence must not verify an uncited answer: %+v", answer)
	}

	tool("hybrid_search", `{"query":"matrix","limit":3}`)
	args, err := json.Marshal(map[string]any{"lecture_id": lecture.ID, "timestamp_ms": 6_100_000})
	if err != nil {
		t.Fatal(err)
	}
	// The synthesis turn uses evidence from both tools.
	replies <- map[string]any{"tool_calls": []map[string]any{{
		"id": "clip", "type": "function",
		"function": map[string]string{"name": "get_lecture_window", "arguments": string(args)},
	}}}
	text("矩阵表示线性变换 [Slide 10 · Matrices]。行列式描述有向体积缩放 [录音 101:40 · Matrices recap]。")
	text(`{"checks":[
		{"id":1,"supported":true,"quotes":{"[Slide 10 · Matrices]":"A matrix represents a linear transformation."}},
		{"id":2,"supported":true,"quotes":{"[录音 101:40 · Matrices recap]":"The determinant describes signed volume scaling."}}
	]}`)
	request(http.MethodPost, "/agent/ask", `{"question":"What is matrix scaling?"}`, http.StatusOK, &answer)
	if !answer.GeneratedAI || len(answer.Citations) != 2 || len(answer.CitationAudit.VerifiedCitations) != 2 ||
		len(answer.CitationAudit.UnverifiedCitations) != 0 {
		t.Fatalf("expected separately supported slide and audio claims: %+v", answer)
	}

	if err := engine.UpsertConceptEdge(ctx, course.ID, "Matrices", "Determinant", "prerequisite", "foundation", 0.9); err != nil {
		t.Fatal(err)
	}
	text(`{"nodes":[{"name":"Matrices"}]}`)
	request(http.MethodPost, "/graph/build", "", http.StatusBadGateway, nil)
	var graph rag.CourseGraph
	request(http.MethodGet, "/graph", "", http.StatusOK, &graph)
	if len(graph.Edges) != 1 {
		t.Fatalf("failed generation replaced graph: %+v", graph)
	}
	text(`{"nodes":[{"name":"Matrices"}],"edges":[]}`)
	request(http.MethodPost, "/graph/build", "", http.StatusOK, &graph)
	request(http.MethodGet, "/graph", "", http.StatusOK, &graph)
	if len(graph.Nodes) != 1 || len(graph.Edges) != 0 {
		t.Fatalf("valid rebuild retained old graph: %+v", graph)
	}
}
