package workflow

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestMissingWorkerPausesBeforeSpendingRewrites(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	course, _ := repo.New(store).CreateCourse(ctx, "MA", "Math", "")
	p := Plan{Topics: []string{"arithmetic"}, Types: map[string]int{"calculation": 1}, Count: 1, Days: 1}
	_, err = store.DB().Exec(`INSERT INTO workflow_runs(id,course_id,status,request_json,approval_json,max_cost_usd,max_llm_calls)VALUES('r',?,'running',?,?,0.15,25);
 INSERT INTO workflow_steps(run_id,step,question_index,attempt,input_summary,output_json,latency_ms,tokens,cost_usd,trace_id)
 VALUES('r','retriever',0,0,'input','{}',0,0,0,'t'),
 ('r','author',1,0,'input','{"question":{"prompt_en":"Calculate 2+2","glossary_hints":["sum = 和"]},"rubric":{"answer_summary":"4","steps_bilingual":["add 相加"]}}',0,0,0,'u');`, course.ID, marshal(p), marshal(p))
	if err != nil {
		t.Fatal(err)
	}
	e := New(store, nil, secrets.NewVault(), nil)
	e.run("r", 1)
	r := waitRun(t, e, "r", "paused")
	if r.Reason != "sandbox_unavailable" || len(r.Steps) != 2 {
		t.Fatal("worker outage counted as an incorrect answer", r.Reason, len(r.Steps))
	}
}

// Recovery never skips approval or changes terminal work.
func TestRecoverDoesNotRunOrBypassHITL(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "checkpoint.db")
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	course, err := repo.New(store).CreateCourse(ctx, "MA", "Math", "")
	if err != nil {
		t.Fatal(err)
	}
	plan := Plan{Topics: []string{"derivatives"}, Types: map[string]int{"calculation": 1}, Days: 1, Count: 1}
	for _, status := range []string{"running", "waiting_approval", "completed"} {
		if _, err := store.DB().Exec(`INSERT INTO workflow_runs(id,course_id,status,request_json,max_cost_usd,max_llm_calls,cost_usd,llm_calls) VALUES(?,?,?, ?,0.15,25,0.01,1)`, status, course.ID, status, marshal(plan)); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()
	store, err = db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	e := New(store, nil, secrets.NewVault(), nil)
	for range 2 {
		if err := Recover(ctx, store); err != nil {
			t.Fatal(err)
		}
	}
	for _, status := range []string{"waiting_approval", "completed"} {
		if r, err := e.Get(ctx, status); err != nil || r.Status != status {
			t.Fatal(r, err)
		}
	}
	r := waitRun(t, e, "running", "paused_recovered")
	if r.Calls != 1 || r.Cost != .01 || len(r.Steps) != 0 {
		t.Fatal(r)
	}
	if err = e.Resume(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	r = waitRun(t, e, r.ID, "waiting_approval")
	if len(r.Steps) != 1 || r.Steps[0].Name != "planner" || r.Calls != 1 {
		t.Fatal(r)
	}
}
