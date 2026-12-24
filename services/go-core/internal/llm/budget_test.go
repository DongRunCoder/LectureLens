package llm

import (
	"errors"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestBudgetDoesNotBlockLiveOrInteractive(t *testing.T) {
	ctx := t.Context()
	store, err := db.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	if err = r.SetBudget(ctx, repo.BudgetConfig{MonthlyHardCNY: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err = r.RecordUsage(ctx, repo.UsageLog{Currency: "CNY", EstimatedCost: 1}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":10}}`))
	}))
	defer srv.Close()
	c := NewDeepSeekClient(srv.URL, r)
	for _, feature := range []string{"ppt_repair", "exam_predict_chat", "exam_predict_reasoner", "sprint_author", "live_translate", "live_catchup", "grounded_qa"} {
		_, err := c.ChatComplete(ctx, "k", ChatRequest{Model: "deepseek-chat", MaxTokens: 10, FeatureTag: feature, Messages: []ChatMessage{{Role: "user", Content: "hello"}}})
		blocked := feature == "ppt_repair" || feature == "exam_predict_chat" || feature == "exam_predict_reasoner" || feature == "sprint_author"
		if blocked != errors.Is(err, repo.ErrMonthlyLimit) || !blocked && err != nil {
			t.Error(feature, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}
