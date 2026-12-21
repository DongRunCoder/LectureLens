package rag

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestCloudQueryExpansionRequiresSearchableCourseMaterial(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"queries\":[\"thermal insulation\"]}"},"finish_reason":"stop"}]}`))
	}))
	defer provider.Close()
	engine.deepseek = llm.NewDeepSeekClient(provider.URL, nil)
	opts := SearchOptions{TeachingOnly: true, DeepSeekKey: "fixture"}
	for i, kind := range []string{"", "past_exam", "slides"} {
		if kind != "" {
			_, _, err := repository.CreateDocumentWithPages(ctx, repo.Document{
				CourseID: courseID, DocType: kind, Title: kind, SHA256: kind, FilePath: kind + ".pdf",
			}, []repo.DocumentPage{{PageNo: 1, RawText: "Thermal insulation minimizes heat loss."}})
			if err != nil {
				t.Fatal(err)
			}
		}
		result, err := engine.HybridSearch(ctx, courseID, "什么是保温？", 5, opts)
		want := max(0, i-1)
		if err != nil || int(calls.Load()) != want || len(result.Hits) != want || len(result.ExpandedQueries) != want {
			t.Fatalf("search with %q: calls=%d, hits=%+v, err=%v", kind, calls.Load(), result, err)
		}
	}
}

func TestHybridSearchBilingualFallbackAndCloudEmbeddings(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "rag.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()
	r := repo.New(store)
	ctx := context.Background()

	course, _ := r.CreateCourseWithSkill(ctx, "CS320", "Deep Learning", "Fall 2026", "cs-algorithms-systems")
	_, _, _ = r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Week4_Backprop.pdf", FilePath: "week4.pdf", SHA256: "sha-w4",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: "Vanishing gradient occurs when repeated sigmoid derivatives shrink near zero during backpropagation.", Keywords: []string{"Vanishing Gradient", "Backpropagation"}},
		{PageNo: 2, RawText: "Eigenvalue decomposition of the Hessian matrix reveals saddle points in loss landscapes.", Keywords: []string{"Eigenvalue", "Hessian Matrix"}},
	})

	eng := NewEngine(store, r, nil)

	// 1. Without Embedding API key: Chinese query hits English slide via built-in STEM bilingual expansion!
	resNoKey, err := eng.HybridSearch(ctx, course.ID, "为什么会出现梯度消失？", 5, SearchOptions{})
	if err != nil {
		t.Fatalf("HybridSearch no-key failed: %v", err)
	}
	if resNoKey.Mode != "bilingual_fts" || len(resNoKey.Hits) == 0 {
		t.Fatalf("expected bilingual_fts hits for Chinese query, got mode=%s hits=%d", resNoKey.Mode, len(resNoKey.Hits))
	}
	if !strings.Contains(resNoKey.Hits[0].Citation, "Slide 1") {
		t.Fatalf("expected Slide 1 top hit, got %+v", resNoKey.Hits[0])
	}

	// 2. With mock OpenAI-compatible Cloud Embedding server: indexes & fuses Vector + FTS via RRF!
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		data := make([]map[string]any, 0, len(body.Input))
		for i, text := range body.Input {
			lower := strings.ToLower(text)
			vec := []float32{0.1, 0.1, 0.1}
			if strings.Contains(lower, "vanishing") || strings.Contains(text, "梯度消失") {
				vec = []float32{0.98, 0.05, 0.05}
			} else if strings.Contains(lower, "eigenvalue") || strings.Contains(lower, "hessian") || strings.Contains(text, "特征值") {
				vec = []float32{0.05, 0.98, 0.05}
			}
			data = append(data, map[string]any{"index": i, "embedding": vec})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": body.Model,
			"data":  data,
			"usage": map[string]int64{"prompt_tokens": 24},
		})
	}))
	defer embedSrv.Close()

	idxRep, err := eng.IndexCourse(ctx, course.ID, "sk-test-embed", embedSrv.URL, "text-embedding-v3")
	if err != nil {
		t.Fatalf("IndexCourse failed: %v", err)
	}
	if idxRep.EmbeddedNew != 2 || idxRep.SkippedCached != 0 {
		t.Fatalf("unexpected index report: %+v", idxRep)
	}
	// Re-index immediately -> SHA-256 cache skips both!
	idxRep2, _ := eng.IndexCourse(ctx, course.ID, "sk-test-embed", embedSrv.URL, "text-embedding-v3")
	if idxRep2.EmbeddedNew != 0 || idxRep2.SkippedCached != 2 {
		t.Fatalf("expected cached skip on 2nd index, got %+v", idxRep2)
	}

	resHybrid, err := eng.HybridSearch(ctx, course.ID, "特征值怎么看鞍点", 5, SearchOptions{
		EmbeddingKey:     "sk-test-embed",
		EmbeddingBaseURL: embedSrv.URL,
		EmbeddingModel:   "text-embedding-v3",
	})
	if err != nil {
		t.Fatalf("HybridSearch vector failed: %v", err)
	}
	if resHybrid.Mode != "hybrid_rrf" || len(resHybrid.Hits) == 0 || !strings.Contains(resHybrid.Hits[0].Citation, "Slide 2") {
		t.Fatalf("expected hybrid_rrf Slide 2 top hit, got %+v", resHybrid)
	}
}

func TestConceptGraphAndPrerequisiteRootTracing(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()
	r := repo.New(store)
	ctx := context.Background()

	course, _ := r.CreateCourseWithSkill(ctx, "MATH240", "Linear Algebra", "Fall 2026", "math-proof-calculus")
	_, _ = r.UpdateTopicManualOverride(ctx, course.ID, "Eigenvalues", "force_weak")

	eng := NewEngine(store, r, nil)
	_ = eng.UpsertConceptEdge(ctx, course.ID, "Matrix Determinant", "Eigenvalues", "prerequisite", "Characteristic polynomial det(A - lambda I) = 0", 0.95)
	_ = eng.UpsertConceptEdge(ctx, course.ID, "Eigenvalues", "PCA", "prerequisite", "Principal components are eigenvectors of covariance matrix", 0.92)

	chain, err := eng.TracePrerequisites(ctx, course.ID, "PCA", 3)
	if err != nil {
		t.Fatalf("TracePrerequisites failed: %v", err)
	}
	if len(chain.Prerequisites) != 2 {
		t.Fatalf("expected 2 transitive prerequisites, got %+v", chain)
	}
	if chain.Prerequisites[0].Concept != "Eigenvalues" || !chain.Prerequisites[0].WeakRoot {
		t.Fatalf("expected Eigenvalues flagged as WeakRoot, got %+v", chain.Prerequisites[0])
	}
}

func TestBeamerOverviewDemotionAndRLBilingualExpansion(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "rl_rag.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()
	r := repo.New(store)
	ctx := context.Background()

	course, _ := r.CreateCourseWithSkill(ctx, "DSC6007", "Reinforcement Learning", "2026-S1", "cs-algorithms-systems")
	_, _, _ = r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "MDPs.pdf", FilePath: "mdp.pdf", SHA256: "mdp1",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: "Overview\n1. Markov Decision Process\n2. Bellman Optimality\n3. Value Iteration"},
		{PageNo: 2, RawText: "Bellman Optimality Equation\nFor a Markov decision process with discount factor gamma in [0,1), v*(s) = max_a (R(s,a) + gamma * sum P(s'|s,a) v*(s')). Value Iteration applies Bellman backup iteratively."},
	})

	eng := NewEngine(store, r, nil)
	res, err := eng.HybridSearch(ctx, course.ID, "Bellman optimality value iteration", 5, SearchOptions{})
	if err != nil || len(res.Hits) < 2 {
		t.Fatalf("expected >=2 hits, got err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Hits[0].Citation, "Slide 2") {
		t.Fatalf("expected substantive Slide 2 to outrank Overview Slide 1, got %+v", res.Hits)
	}

	zhRes, err := eng.HybridSearch(ctx, course.ID, "马尔可夫决策过程 折扣因子", 5, SearchOptions{})
	if err != nil || len(zhRes.Hits) == 0 || zhRes.Mode != "bilingual_fts" {
		t.Fatalf("expected offline RL Chinese query to hit via bilingual_fts, got err=%v res=%+v", err, zhRes)
	}
}

func TestEmbeddingFailoverSiliconFlowToDashScopeWithUpstreamError(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "embed_failover.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()
	r := repo.New(store)
	ctx := context.Background()

	course, _ := r.CreateCourseWithSkill(ctx, "DSC6007", "Reinforcement Learning", "2026-S1", "cs-algorithms-systems")
	_, _, _ = r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "MDPs.pdf", FilePath: "m.pdf", SHA256: "m1",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: "Bellman optimality equation for Markov Decision Process."},
	})

	sfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":20015,"message":"Input length exceeds max token limit on siliconflow"}`))
	}))
	defer sfSrv.Close()

	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "text-embedding-v3",
			"data":  []map[string]any{{"index": 0, "embedding": []float32{0.8, 0.6, 0.0}}},
			"usage": map[string]any{"prompt_tokens": 18},
		})
	}))
	defer dsSrv.Close()

	eng := NewEngine(store, r, nil)
	eng.SetEmbeddingChainResolver(func() []EmbeddingRouteTarget {
		return []EmbeddingRouteTarget{
			{Provider: "siliconflow", Label: "硅基流动", BaseURL: sfSrv.URL, APIKey: "sk-sf", Model: "BAAI/bge-m3"},
			{Provider: "qwen", Label: "阿里云百炼", BaseURL: dsSrv.URL, APIKey: "sk-qwen", Model: "text-embedding-v3"},
		}
	})

	rep, err := eng.IndexCourse(ctx, course.ID, "sk-sf", sfSrv.URL, "BAAI/bge-m3")
	if err != nil {
		t.Fatalf("IndexCourse failed: %v", err)
	}
	if rep.Provider != "qwen" || rep.Model != "text-embedding-v3" || rep.EmbeddedNew != 1 {
		t.Fatalf("expected failover to DashScope text-embedding-v3 with 1 embedded item, got %+v", rep)
	}
	if len(rep.FailoverLog) != 1 || !strings.Contains(rep.FailoverLog[0], "Input length exceeds max token limit") {
		t.Fatalf("expected SiliconFlow upstream error captured in FailoverLog, got %+v", rep.FailoverLog)
	}
}
