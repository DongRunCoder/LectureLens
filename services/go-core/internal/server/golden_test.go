package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/eval"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rsi"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestGoldenPromotionGate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "gate.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	v := secrets.NewVault()
	v.Set(secrets.ProviderDeepSeek, "sk-testSecretABC001")
	regression := true
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Messages []llm.ChatMessage }
		json.NewDecoder(r.Body).Decode(&in)
		sys, text := in.Messages[0].Content, in.Messages[1].Content
		output := "A matrix is singular"
		switch {
		case strings.Contains(sys, "Propose one concise"):
			output = `{"hypothesis_zh":"核验","added_rule":"核对定义给出的边界。"}`
		case strings.Contains(text, "three synthetic"):
			boundary := "yes"
			if strings.Contains(sys, "核对定义给出的边界") {
				boundary = "no"
			}
			output = `{"boundary":{"answer":"` + boundary + `","citation":"[Slide 1]"},"derivative":{"answer":"2","citation":"[Slide 2]"},"missing":{"answer":"unsupported","citation":""}}`
		case strings.Contains(sys, "Judge"):
			if strings.Contains(text, "wrong answer") {
				output = `{"passed":false}`
			} else {
				output = `{"passed":true}`
			}
		case strings.Contains(sys, "核对定义给出的边界") && regression:
			output = "wrong answer"
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": output}}}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 25}})
	}))
	defer model.Close()
	s := New(Dependencies{Store: store, Vault: v, DataDir: dir, DeepSeek: llm.NewDeepSeekClient(model.URL, nil), Token: "fixture"})
	send := func(method, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != status || strings.Contains(rec.Body.String(), "sk-testSecretABC001") {
			t.Fatalf("%s %d %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	_, err = store.DB().Exec(`INSERT INTO courses(id,code,title,skill_id,created_at,updated_at) VALUES('course','A','Math','general-academic','a','a');
 INSERT INTO lectures(id,course_id,title,created_at,updated_at) VALUES('lecture','course','Matrices','a','a');
 INSERT INTO bookmarks(id,lecture_id,tag,timestamp_ms,created_at) VALUES('a','lecture','confused',1000,'a'),('b','lecture','confused',2000,'a'),('c','lecture','confused',3000,'a')`)
	if err != nil {
		t.Fatal(err)
	}
	cycle, err := s.deps.RSI.Evolve(ctx, rsi.EvolveRequest{TargetType: "skill", TargetID: "general-academic", Mode: "live", DeepSeekKey: "fixture", MaxGenerations: 1})
	if err != nil || cycle.Status != "pending_approval" {
		t.Fatal(err, cycle)
	}
	path := "rsi/cycles/" + cycle.ID + "/promote"
	send("POST", path, "", 409)
	entry := send("POST", "evals/golden", `{"course_id":"course","input_context":{"question":"Zero determinant? sk-testSecretABC001"},"expected_scalar_or_rubric":"A matrix is singular"}`, 201)
	var g eval.GoldenCase
	if json.Unmarshal([]byte(entry), &g) != nil || g.ID == "" {
		t.Fatal(entry)
	}
	if !strings.Contains(send("GET", "evals/golden?course_id=course", "", 200), g.ID) {
		t.Fatal("not listed")
	}
	var preview eval.EvalComparison
	rawPreview := send("POST", "evals/run", `{"mode":"golden_ab","cycle_id":"`+cycle.ID+`"}`, 200)
	if json.Unmarshal([]byte(rawPreview), &preview) != nil || len(preview.Changes) != 1 || !preview.Changes[0].Regression {
		t.Fatalf("expected an A/B regression report before approval")
	}
	diff := send("POST", path, "", 409)
	var blocked struct {
		Comparison eval.EvalComparison `json:"comparison"`
	}
	if json.Unmarshal([]byte(diff), &blocked) != nil || len(blocked.Comparison.Changes) != 1 || !blocked.Comparison.Changes[0].Regression {
		t.Fatal(diff)
	}
	if got, _ := s.deps.RSI.GetCycle(ctx, cycle.ID); got.Status != "pending_approval" {
		t.Fatal(got)
	}
	send("GET", "agent/traces/"+cycle.TraceRunID+"/otel", "", 200)
	send("GET", "evals/runs/"+blocked.Comparison.RunB.ID+"/otel", "", 200)
	regression = false
	send("POST", path, "", 200)
	send("DELETE", "evals/golden?id="+g.ID, "", 200)
	var qa struct {
		ID     string `json:"trace_run_id"`
		Answer string `json:"answer_zh"`
	}
	raw := send("POST", "courses/course/qa", `{"question":"Zero determinant?"}`, 200)
	if json.Unmarshal([]byte(raw), &qa) != nil || qa.ID == "" {
		t.Fatal(raw)
	}
	capture := send("POST", "evals/golden", `{"trace_run_id":"`+qa.ID+`"}`, 201)
	if !strings.Contains(capture, qa.Answer) || !strings.Contains(capture, "hybrid_search") {
		t.Fatal(capture)
	}

}
