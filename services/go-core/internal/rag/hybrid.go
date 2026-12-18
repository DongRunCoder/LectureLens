package rag

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type Engine struct {
	store              *db.Store
	repo               *repo.Repository
	deepseek           *llm.DeepSeekClient
	embedder           *EmbeddingClient
	embedChainResolver EmbeddingChainResolver
}

func (e *Engine) SetEmbeddingChainResolver(fn EmbeddingChainResolver) {
	e.embedChainResolver = fn
}

func (e *Engine) Embedder() *EmbeddingClient {
	return e.embedder
}

func NewEngine(store *db.Store, r *repo.Repository, ds *llm.DeepSeekClient) *Engine {
	return &Engine{
		store:    store,
		repo:     r,
		deepseek: ds,
		embedder: NewEmbeddingClient(r),
	}
}

type SearchOptions struct {
	EmbeddingKey     string
	EmbeddingBaseURL string
	EmbeddingModel   string
	DeepSeekKey      string
	QueryVector      []float32 // optional precomputed vector for deterministic tests/evals
}

type HybridHit struct {
	repo.KnowledgeHit
	SourceID      string  `json:"source_id,omitempty"`
	FTSRank       int     `json:"fts_rank,omitempty"`
	VectorScore   float64 `json:"vector_score,omitempty"`
	RRFScore      float64 `json:"rrf_score"`
	RetrievalMode string  `json:"retrieval_mode"`
}

type SearchResult struct {
	Query           string      `json:"query"`
	ExpandedQueries []string    `json:"expanded_queries,omitempty"`
	Mode            string      `json:"mode"` // hybrid_rrf | bilingual_fts | fts_only
	Hits            []HybridHit `json:"hits"`
}

// Built-in bilingual STEM/CS/Quant academic dictionary for zero-cost offline Chinese->English query expansion.
var bilingualSTEMGlossary = []struct {
	zh string
	en string
}{
	{"梯度消失", "vanishing gradient backpropagation"},
	{"梯度爆炸", "exploding gradient norm clipping"},
	{"特征值", "eigenvalue eigenvector spectral decomposition"},
	{"奇异值", "SVD singular value decomposition"},
	{"海森矩阵", "Hessian matrix second derivative convexity"},
	{"拉格朗日", "Lagrange multiplier KKT constrained optimization"},
	{"凸优化", "convex optimization gradient descent"},
	{"动态规划", "dynamic programming Bellman optimal substructure memoization"},
	{"贪心", "greedy algorithm matroid optimal choice"},
	{"复杂度", "time complexity space complexity Big-O amortized"},
	{"最短路径", "Dijkstra Bellman-Ford shortest path graph"},
	{"死锁", "deadlock mutex circular wait concurrency"},
	{"一致性", "linearizability consensus Raft Paxos"},
	{"贝叶斯", "Bayes theorem posterior likelihood prior"},
	{"中心极限定理", "Central Limit Theorem CLT normal convergence"},
	{"异方差", "heteroskedasticity White robust standard error OLS"},
	{"内生性", "endogeneity instrumental variable IV 2SLS omitted variable"},
	{"双重差分", "difference-in-differences DID parallel trends"},
	{"期权定价", "Black-Scholes option pricing Delta hedge no-arbitrage"},
	{"无套利", "no-arbitrage martingale risk-neutral pricing"},
	{"夏普比率", "Sharpe ratio portfolio variance CAPM efficient frontier"},
	{"净现值", "NPV IRR discounted cash flow DCF WACC"},
	{"回归", "OLS regression estimator Gauss-Markov"},
	{"微积分", "derivative integral Taylor series L'Hopital"},
	{"矩阵求逆", "matrix inverse determinant singular rank"},
	{"强化学习", "reinforcement learning agent environment reward policy"},
	{"马尔可夫决策过程", "Markov decision process MDP transition kernel"},
	{"马尔可夫", "Markov decision process transition probability"},
	{"折扣因子", "discount factor gamma discounted return"},
	{"贝尔曼", "Bellman optimality expectation equation backup"},
	{"值迭代", "value iteration contraction mapping Bellman"},
	{"策略迭代", "policy iteration policy evaluation improvement"},
	{"蒙特卡洛", "Monte Carlo first-visit every-visit episode return"},
	{"时序差分", "temporal difference TD learning SARSA Q-learning"},
	{"策略梯度", "policy gradient REINFORCE baseline actor-critic"},
	{"函数逼近", "value function approximation linear feature weight"},
	{"多臂老虎机", "multi-armed bandits UCB exploration exploitation regret"},
	{"探索与利用", "exploration exploitation epsilon-greedy UCB"},
	{"状态价值", "state-value function expected return"},
	{"动作价值", "action-value function Q-value"},
	{"最优策略", "optimal policy Bellman optimality"},
	{"异策略", "off-policy Q-learning importance sampling"},
	{"同策略", "on-policy SARSA"},
}

func (e *Engine) HybridSearch(ctx context.Context, courseID, query string, limit int, opts SearchOptions) (SearchResult, error) {
	q := strings.TrimSpace(query)
	if limit <= 0 || limit > 20 {
		limit = 8
	}
	res := SearchResult{Query: q, Mode: "fts_only", Hits: []HybridHit{}}
	if q == "" {
		return res, nil
	}

	const rrfK = 60.0
	type acc struct {
		hit HybridHit
	}
	fused := make(map[string]*acc)
	upsert := func(h repo.KnowledgeHit, sourceID string, ftsRank int, vecScore float64, mode string) {
		key := h.Citation
		if key == "" {
			key = h.Kind + ":" + sourceID
		}
		item, ok := fused[key]
		if !ok {
			item = &acc{hit: HybridHit{KnowledgeHit: h, SourceID: sourceID, RetrievalMode: mode}}
			fused[key] = item
		}
		if ftsRank > 0 {
			if item.hit.FTSRank == 0 || ftsRank < item.hit.FTSRank {
				item.hit.FTSRank = ftsRank
			}
			item.hit.RRFScore += 1.0 / (rrfK + float64(ftsRank))
		}
		if vecScore > 0 {
			if vecScore > item.hit.VectorScore {
				item.hit.VectorScore = math.Round(vecScore*1000) / 1000
			}
		}
		if mode == "hybrid_rrf" || item.hit.RetrievalMode == "fts_only" {
			item.hit.RetrievalMode = mode
		}
	}

	// 1. Primary FTS5 lexical search (over-fetch candidate pool so demoting repeated Beamer Overview slides surfaces substantive pages).
	ftsHits, _ := e.repo.SearchCourseKnowledge(ctx, courseID, q, max(40, limit*6))
	for i, h := range ftsHits {
		upsert(h, "", i+1, 0, "fts_only")
	}

	// 2. Bilingual query expansion (zero-cost STEM dictionary + optional DeepSeek expansion when query has CJK).
	expanded := e.expandBilingualQuery(ctx, courseID, q, opts.DeepSeekKey, len(ftsHits) < 3)
	if len(expanded) > 0 {
		res.ExpandedQueries = expanded
		res.Mode = "bilingual_fts"
		for _, eq := range expanded {
			ehits, _ := e.repo.SearchCourseKnowledge(ctx, courseID, eq, limit)
			for i, h := range ehits {
				upsert(h, "", i+1, 0, "bilingual_fts")
			}
		}
	}

	// 3. Dense Vector Cosine Search (Cloud Embedding API with automatic failover or precomputed vector) + RRF fusion.
	qVec := opts.QueryVector
	model := opts.EmbeddingModel
	if strings.TrimSpace(model) == "" {
		model = "text-embedding-v3"
	}
	if len(qVec) == 0 {
		for _, target := range e.buildEmbeddingTargets(opts.EmbeddingKey, opts.EmbeddingBaseURL, model) {
			if !e.hasCourseEmbeddings(ctx, courseID, target.Model) {
				continue
			}
			if embRes, err := e.embedder.EmbedTexts(ctx, target.APIKey, target.BaseURL, target.Model, courseID, []string{q}); err == nil && len(embRes.Vectors) > 0 {
				qVec = embRes.Vectors[0]
				model = target.Model
				break
			}
		}
	}
	if len(qVec) > 0 {
		vecMatches := e.vectorSearch(ctx, courseID, model, qVec, limit*2)
		if len(vecMatches) > 0 {
			res.Mode = "hybrid_rrf"
			for rank, vm := range vecMatches {
				upsert(vm.hit, vm.sourceID, 0, vm.score, "hybrid_rrf")
				fused[vm.hit.Citation].hit.RRFScore += 1.25 / (rrfK + float64(rank+1))
			}
		}
	}

	out := make([]HybridHit, 0, len(fused))
	for _, a := range fused {
		score := a.hit.RRFScore
		if isLowValueOverviewSlide(a.hit) {
			score *= 0.38
		}
		a.hit.RRFScore = math.Round(score*10000) / 10000
		out = append(out, a.hit)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RRFScore != out[j].RRFScore {
			return out[i].RRFScore > out[j].RRFScore
		}
		return out[i].VectorScore > out[j].VectorScore
	})
	if len(out) > limit {
		out = out[:limit]
	}
	res.Hits = out
	return res, nil
}

type vecMatch struct {
	hit      repo.KnowledgeHit
	sourceID string
	score    float64
}

func (e *Engine) hasCourseEmbeddings(ctx context.Context, courseID, model string) bool {
	var cnt int
	err := e.store.DB().QueryRowContext(ctx,
		`SELECT COUNT(1) FROM knowledge_embeddings WHERE course_id = ? AND model = ?`, courseID, model).Scan(&cnt)
	return err == nil && cnt > 0
}

// isLowValueOverviewSlide gently demotes repeated Beamer Table-of-Contents / Overview divider slides
// so substantive formula and derivation slides rank ahead of short outline pages in BM25/RRF search.
func isLowValueOverviewSlide(hit HybridHit) bool {
	if hit.Kind != "slide" {
		return false
	}
	trimmed := strings.TrimSpace(hit.Snippet)
	if trimmed == "" {
		return false
	}
	firstLine := trimmed
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		firstLine = strings.TrimSpace(trimmed[:idx])
	}
	lowerHead := strings.ToLower(firstLine)
	isToCHead := lowerHead == "overview" || lowerHead == "outline" || lowerHead == "agenda" ||
		lowerHead == "contents" || lowerHead == "table of contents" ||
		strings.HasPrefix(lowerHead, "overview ") || strings.HasPrefix(lowerHead, "outline ")
	if !isToCHead {
		return false
	}
	// If the slide somehow contains real equations, keep its full rank.
	if strings.ContainsAny(trimmed, "=∑∫∇") {
		return false
	}
	return true
}

func (e *Engine) vectorSearch(ctx context.Context, courseID, model string, qVec []float32, limit int) []vecMatch {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT source_type, source_id, citation, title, content_text, vector_blob, page_no, lecture_id, timestamp_ms
		FROM knowledge_embeddings WHERE course_id = ? AND model = ?`, courseID, model)
	if err != nil {
		return nil
	}
	defer rows.Close()
	matches := make([]vecMatch, 0)
	for rows.Next() {
		var st, sid, cit, title, text, lid string
		var blob []byte
		var pageNo int
		var tsMS int64
		if rows.Scan(&st, &sid, &cit, &title, &text, &blob, &pageNo, &lid, &tsMS) != nil {
			continue
		}
		sim := CosineSimilarity(qVec, DecodeVector(blob))
		if sim <= 0.15 {
			continue
		}
		matches = append(matches, vecMatch{
			sourceID: sid,
			score:    sim,
			hit: repo.KnowledgeHit{
				Kind:        st,
				Citation:    cit,
				Title:       title,
				Snippet:     truncateRunes(text, 360),
				PageNo:      pageNo,
				LectureID:   lid,
				TimestampMS: tsMS,
			},
		})
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return matches
}

func (e *Engine) expandBilingualQuery(ctx context.Context, courseID, query, deepseekKey string, needLLM bool) []string {
	expanded := make([]string, 0, 4)
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[strings.ToLower(s)] {
			return
		}
		seen[strings.ToLower(s)] = true
		expanded = append(expanded, s)
	}

	// 1. Course glossary Chinese -> English term lookup.
	if terms, err := e.repo.ListCourseGlossary(ctx, courseID); err == nil {
		for _, g := range terms {
			if g.TermZh != "" && strings.Contains(query, g.TermZh) && g.TermEn != "" {
				add(g.TermEn)
			}
		}
	}
	// 2. Built-in STEM/CS/Quant bilingual dictionary.
	for _, pair := range bilingualSTEMGlossary {
		if strings.Contains(query, pair.zh) {
			add(pair.en)
		}
	}
	// 2b. RSI-evolved active bilingual alias rules (0-Token self-improvement effect).
	if rows, err := e.store.DB().QueryContext(ctx, `SELECT payload_json FROM rsi_learned_rules WHERE rule_type = 'bilingual_alias' AND active = 1`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var pJSON string
			if rows.Scan(&pJSON) == nil {
				var pair struct {
					TermZh string `json:"term_zh"`
					TermEn string `json:"term_en"`
				}
				if json.Unmarshal([]byte(pJSON), &pair) == nil && pair.TermZh != "" && pair.TermEn != "" && strings.Contains(query, pair.TermZh) {
					add(pair.TermEn)
				}
			}
		}
	}
	// 3. Optional DeepSeek query translation/expansion when query contains CJK and lexical hits are scarce.
	if needLLM && hasCJK(query) && strings.TrimSpace(deepseekKey) != "" && e.deepseek != nil {
		temp := 0.1
		resp, err := e.deepseek.ChatComplete(ctx, deepseekKey, llm.ChatRequest{
			Model: "deepseek-chat", FeatureTag: "rag_query_expand", CourseID: courseID,
			Temperature: &temp, MaxTokens: 160, JSONMode: true,
			Messages: []llm.ChatMessage{
				{
					Role:    "system",
					Content: `Translate the student's Chinese academic question into 2 concise English search keyword queries for university slides/transcripts. Return strict JSON: {"queries":["...","..."]}`,
				},
				{Role: "user", Content: query},
			},
		})
		if err == nil {
			var parsed struct {
				Queries []string `json:"queries"`
			}
			if json.Unmarshal([]byte(stripCodeFence(resp.Content)), &parsed) == nil {
				for _, q2 := range parsed.Queries {
					add(q2)
				}
			}
		}
	}
	if len(expanded) > 4 {
		expanded = expanded[:4]
	}
	return expanded
}

func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func stripCodeFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}
