package rag

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	rankRoutes         func() []rankRoute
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
	courseID         string
	TrialAlias       func(string) string
	LocalOnly        bool
	TeachingOnly     bool
	EmbeddingKey     string
	EmbeddingBaseURL string
	EmbeddingModel   string
	DeepSeekKey      string
	CheckCredential  func() error // optional credential check for cloud expansion and vector queries
	QueryVector      []float32    // optional precomputed vector for deterministic tests/evals
}

type HybridHit struct {
	RerankScore *float64 `json:"rerank_score,omitempty"`
	repo.KnowledgeHit
	FTSRank       int     `json:"fts_rank,omitempty"`
	VectorScore   float64 `json:"vector_score,omitempty"`
	RRFScore      float64 `json:"rrf_score"`
	RetrievalMode string  `json:"retrieval_mode"`
}

type SearchResult struct {
	RetrievalMeta   RetrievalMeta `json:"retrieval_meta"`
	Query           string        `json:"query"`
	ExpandedQueries []string      `json:"expanded_queries,omitempty"`
	Mode            string        `json:"mode"` // hybrid_rrf | bilingual_fts | fts_only
	LocalOnly       bool          `json:"local_only"`
	Hits            []HybridHit   `json:"hits"`
}

// Built-in bilingual STEM/CS/Quant academic dictionary for zero-cost offline Chinese->English query expansion.
var bilingualSTEMGlossary = []struct {
	zh string
	en string
}{
	{"梯度下降", "gradient descent"},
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
	{"链式法则", "chain rule"},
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
	res := SearchResult{Query: q, Mode: "fts_only", LocalOnly: opts.LocalOnly, Hits: []HybridHit{}}
	if q == "" {
		return res, nil
	}

	const rrfK = 60.0
	type acc struct {
		hit           HybridHit
		expansionRank int
	}
	fused := make(map[string]*acc)
	upsert := func(h repo.KnowledgeHit, ftsRank int, vecScore float64, mode string) *acc {
		key := h.Kind + ":" + h.SourceID
		item, ok := fused[key]
		if !ok {
			item = &acc{hit: HybridHit{KnowledgeHit: h, RetrievalMode: mode}}
			fused[key] = item
		}
		if ftsRank > 0 {
			if item.hit.FTSRank == 0 || ftsRank < item.hit.FTSRank {
				item.hit.FTSRank = ftsRank
			}
			if mode == "bilingual_fts" {
				if item.expansionRank == 0 || ftsRank < item.expansionRank {
					item.expansionRank = ftsRank
				}
			} else {
				item.hit.RRFScore += 1 / (rrfK + float64(ftsRank))
			}
		}
		if vecScore > 0 {
			if vecScore > item.hit.VectorScore {
				item.hit.VectorScore = math.Round(vecScore*1000) / 1000
			}
		}
		if mode == "hybrid_rrf" || item.hit.RetrievalMode == "fts_only" {
			item.hit.RetrievalMode = mode
		}
		return item
	}

	// 1. Primary FTS5 lexical search (over-fetch candidate pool so demoting repeated Beamer Overview slides surfaces substantive pages).
	search := e.repo.SearchCourseKnowledge
	if opts.TeachingOnly {
		search = e.repo.SearchCourseTeachingKnowledge
	}
	ftsHits, err := search(ctx, courseID, q, max(40, limit*6))
	if err != nil {
		return res, err
	}
	for i, h := range ftsHits {
		upsert(h, i+1, 0, "fts_only")
	}

	// 2. Bilingual query expansion (zero-cost STEM dictionary + optional DeepSeek expansion when query has CJK).
	expanded := e.expandBilingualQuery(ctx, courseID, q, opts, !opts.LocalOnly && len(ftsHits) < 3)
	expanded = append(expanded, e.graphNeighbors(ctx, courseID, strings.Join(append([]string{q}, expanded...), " "))...)
	if len(expanded) > 0 {
		res.ExpandedQueries = expanded
		res.Mode = "bilingual_fts"
		for _, eq := range expanded {
			ehits, err := search(ctx, courseID, eq, 24)
			if err != nil {
				return res, err
			}
			for i, h := range ehits {
				upsert(h, i+1, 0, "bilingual_fts")
			}
		}
	}

	// 3. Dense Vector Cosine Search (Cloud Embedding API with automatic failover or precomputed vector) + RRF fusion.
	var vecMatches []vecMatch
	if !opts.LocalOnly {
		vecMatches = e.courseVectorMatches(ctx, courseID, q, max(24, limit*2), opts)
	}
	if len(vecMatches) > 0 {
		res.Mode = "hybrid_rrf"
		for rank, vm := range vecMatches {
			item := upsert(vm.hit, 0, vm.score, "hybrid_rrf")
			// A broad lexical hit near the top of the page should not hide the
			// passage selected by the dense search. Keep an exact query match.
			if vm.passageIndex > 0 && !strings.Contains(strings.ToLower(item.hit.Snippet), strings.ToLower(q)) {
				item.hit.KnowledgeHit = vm.hit
			}
			item.hit.RRFScore += 1 / (rrfK + float64(rank+1))
		}
	}

	out := make([]HybridHit, 0, len(fused))
	for _, a := range fused {
		score := a.hit.RRFScore
		// Synonyms and translations describe the same query. Repeated aliases
		// should not create extra votes against an exact hit.
		if a.expansionRank > 0 {
			score += 1 / (rrfK + float64(a.expansionRank))
		}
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
		if (out[i].FTSRank > 0) != (out[j].FTSRank > 0) {
			return out[i].FTSRank > 0
		}
		if out[i].VectorScore != out[j].VectorScore {
			return out[i].VectorScore > out[j].VectorScore
		}
		if out[i].FTSRank != out[j].FTSRank {
			return out[i].FTSRank < out[j].FTSRank
		}
		return out[i].SourceID < out[j].SourceID
	})
	opts.courseID = courseID
	out, res.RetrievalMeta = e.rerank(ctx, q, out[:min(24, len(out))], opts)
	if len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		if out[i].Citation == "" {
			label, err := e.repo.KnowledgeCitation(ctx, courseID, out[i].KnowledgeHit)
			if err != nil {
				return res, err
			}
			out[i].Citation = label
		}
	}
	res.Hits = out
	return res, nil
}

type vecMatch struct {
	hit          repo.KnowledgeHit
	score        float64
	passageIndex int
	sourceHash   string
	passageCount int
}

func (e *Engine) courseVectorMatches(ctx context.Context, courseID, query string, limit int, opts SearchOptions) []vecMatch {
	model := strings.TrimSpace(opts.EmbeddingModel)
	if model == "" {
		model = "text-embedding-v3"
	}
	if len(opts.QueryVector) > 0 {
		return e.vectorSearch(ctx, courseID, precomputedSpace(model), opts.QueryVector, query, limit, embeddingPassageLimit(model), opts.TeachingOnly, nil)
	}

	targets := e.buildEmbeddingTargets(opts.EmbeddingKey, opts.EmbeddingBaseURL, model)
	for range 2 {
		publication, err := readEmbeddingPublication(ctx, e.store.DB(), courseID)
		if err != nil {
			return nil
		}
		matches := e.searchCloudIndex(ctx, courseID, query, limit, opts, targets, publication)
		current, err := readEmbeddingPublication(ctx, e.store.DB(), courseID)
		if err != nil {
			return nil
		}
		if current == publication {
			return matches
		}
	}
	return nil
}

func (e *Engine) searchCloudIndex(ctx context.Context, courseID, query string, limit int, opts SearchOptions, targets []EmbeddingRouteTarget, publication embeddingPublication) []vecMatch {
	type indexedTarget struct {
		EmbeddingRouteTarget
		space    string
		count    int
		complete int
	}
	var ready []indexedTarget
	for _, target := range targets {
		space := target.spaceKey()
		if publication.space != "" && publication.space != space {
			// A completed manual rebuild defines which cloud space is searchable.
			continue
		}
		var count, complete int
		// The old writer stored up to 800 runes from a single prefix vector.
		// Current complete sources have a bounded first passage.
		err := e.store.DB().QueryRowContext(ctx, `SELECT COUNT(*), COUNT(CASE WHEN length(content_text) <= ? THEN 1 END)
			FROM knowledge_embeddings WHERE course_id = ? AND embedding_space = ?`, embeddingPassageLimit(target.Model), courseID, space).Scan(&count, &complete)
		if err == nil && count > 0 {
			ready = append(ready, indexedTarget{EmbeddingRouteTarget: target, space: space, count: count, complete: complete})
		}
	}
	// Prefer the most complete index. Equal coverage preserves the configured provider order.
	sort.SliceStable(ready, func(i, j int) bool {
		if ready[i].complete != ready[j].complete {
			return ready[i].complete > ready[j].complete
		}
		return ready[i].count > ready[j].count
	})
	for _, target := range ready {
		if opts.CheckCredential != nil && opts.CheckCredential() != nil {
			return nil
		}
		res, err := e.embedder.EmbedTexts(ctx, target.APIKey, target.BaseURL, target.Model, courseID, []string{query})
		if err == nil {
			if matches := e.vectorSearch(ctx, courseID, target.space, res.Vectors[0], query, limit, embeddingPassageLimit(target.Model), opts.TeachingOnly, &publication); len(matches) > 0 {
				return matches
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil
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
	firstLine := strings.TrimSpace(hit.SourceHeading)
	if firstLine == "" {
		firstLine = strings.TrimSpace(strings.SplitN(trimmed, "\n", 2)[0])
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

func (e *Engine) vectorSearch(ctx context.Context, courseID, space string, qVec []float32, query string, limit, passageLimit int, teachingOnly bool, expected *embeddingPublication) []vecMatch {
	tx, err := e.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil
	}
	defer tx.Rollback()
	if expected != nil {
		publication, err := readEmbeddingPublication(ctx, tx, courseID)
		if err != nil || publication != *expected {
			return nil
		}
	}
	rows, err := tx.QueryContext(ctx, `
		WITH eligible AS (
			SELECT e.*, COALESCE(p.document_id, '') AS document_id, 1 + (
				SELECT CASE WHEN COUNT(*) = COALESCE(MAX(child.passage_index), 0) THEN COUNT(*) ELSE -1 END
				FROM knowledge_embedding_passages child
				WHERE child.source_type = e.source_type AND child.source_id = e.source_id
				  AND child.embedding_space = e.embedding_space AND length(child.vector_blob) = e.dimensions * 4
			) AS passage_count
			FROM knowledge_embeddings e
			LEFT JOIN searchable_pages p ON e.source_type = 'slide' AND p.id = e.source_id
			LEFT JOIN documents d ON d.is_active=1 AND d.id = p.document_id AND d.course_id = e.course_id
			LEFT JOIN transcript_segments s ON e.source_type = 'transcript' AND s.id = e.source_id
			LEFT JOIN snapshots b ON e.source_type='snapshot' AND b.id=e.source_id AND b.lecture_id=e.lecture_id AND b.timestamp_ms=e.timestamp_ms
 LEFT JOIN lectures l ON l.id = coalesce(s.lecture_id,b.lecture_id) AND l.course_id = e.course_id
			WHERE e.course_id = ? AND e.embedding_space = ? AND e.dimensions = ?
			AND ((d.id IS NOT NULL AND (NOT ? OR d.doc_type NOT IN ('past_exam', 'homework'))) OR l.id IS NOT NULL)
		)
		SELECT e.source_type, e.source_id, e.title, e.vector_blob, e.page_no, e.lecture_id, e.timestamp_ms, e.document_id,e.segment_ids, 0, e.content_sha256, e.passage_count,
			CASE WHEN EXISTS (
				SELECT 1 FROM knowledge_embedding_passages p
				WHERE p.source_type = e.source_type AND p.source_id = e.source_id AND p.embedding_space = e.embedding_space
			) THEN e.content_text ELSE '' END
		FROM eligible e
		UNION ALL
		SELECT e.source_type, e.source_id, e.title, p.vector_blob, e.page_no, e.lecture_id, e.timestamp_ms, e.document_id,e.segment_ids, p.passage_index,
			e.content_sha256, e.passage_count, p.content_text
		FROM eligible e JOIN knowledge_embedding_passages p
		ON p.source_type = e.source_type AND p.source_id = e.source_id AND p.embedding_space = e.embedding_space`, courseID, space, len(qVec), teachingOnly)
	if err != nil {
		return nil
	}
	defer rows.Close()
	best := make(map[string]vecMatch)
	for rows.Next() {
		var st, sid, title, lid, did, hash, passage, ids string
		var blob []byte
		var pageNo, passageIndex, passages int
		var tsMS int64
		if rows.Scan(&st, &sid, &title, &blob, &pageNo, &lid, &tsMS, &did, &ids, &passageIndex, &hash, &passages, &passage) != nil {
			return nil
		}
		sim := CosineSimilarity(qVec, DecodeVector(blob))
		if !(sim > 0.15) {
			continue
		}
		key := st + ":" + sid
		if previous, exists := best[key]; exists && (sim < previous.score || sim == previous.score && previous.passageIndex <= passageIndex) {
			continue
		}
		best[key] = vecMatch{
			score:        sim,
			passageIndex: passageIndex,
			sourceHash:   hash,
			passageCount: passages,
			hit: repo.KnowledgeHit{
				Kind: st, SegmentIDs: ids,
				SourceID:    sid,
				DocumentID:  did,
				Title:       title,
				Snippet:     passage,
				PageNo:      pageNo,
				LectureID:   lid,
				TimestampMS: tsMS,
			},
		}
	}
	if err := rows.Err(); err != nil {
		return nil
	}
	// Release the vector scan before fetching evidence from the same database.
	_ = rows.Close()
	matches := make([]vecMatch, 0, len(best))
	for _, match := range best {
		matches = append(matches, match)
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].hit.SourceID < matches[j].hit.SourceID
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return loadVectorEvidence(ctx, tx, courseID, query, matches, passageLimit, expected != nil)
}

func loadVectorEvidence(ctx context.Context, tx *sql.Tx, courseID, query string, matches []vecMatch, passageLimit int, requireComplete bool) []vecMatch {
	if len(matches) == 0 {
		return nil
	}
	sources := make([]string, len(matches))
	for i, match := range matches {
		sources[i] = match.hit.Kind + ":" + match.hit.SourceID
	}
	encoded, _ := json.Marshal(sources)
	// Rehydrate citation metadata and legacy/precomputed evidence from the same
	// source snapshot. Chunked indexes already identify the winning passage.
	rows, err := tx.QueryContext(ctx, `
		WITH candidates AS (
			SELECT value AS key, substr(value, 1, instr(value, ':') - 1) AS kind,
				substr(value, instr(value, ':') + 1) AS id
			FROM json_each(?)
		)
		SELECT candidates.key, p.study_text, '', '', d.doc_type
		FROM candidates
		JOIN searchable_pages p ON p.id = candidates.id
		JOIN documents d ON d.is_active=1 AND d.id = p.document_id
		WHERE candidates.kind = 'slide' AND d.course_id = ?
		UNION ALL
		SELECT candidates.key, s.raw_text, s.repaired_text, s.zh_translation, ''
		FROM candidates
		JOIN transcript_knowledge s ON s.id = candidates.id
		JOIN lectures l ON l.id = s.lecture_id
		WHERE candidates.kind = 'transcript' AND l.course_id = ?
	UNION ALL
 SELECT candidates.key,b.ocr_markdown,'','','' FROM candidates JOIN snapshots b ON b.id=candidates.id JOIN lectures l ON b.lecture_id=l.id
 WHERE candidates.kind='snapshot' AND l.course_id=?
 `, string(encoded), courseID, courseID, courseID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	type source struct{ body, docType, raw, alternate, translation string }
	bodies := make(map[string]source, len(matches))
	for rows.Next() {
		var key string
		var material source
		if err := rows.Scan(&key, &material.raw, &material.alternate, &material.translation, &material.docType); err != nil {
			return nil
		}
		kind, _, _ := strings.Cut(key, ":")
		material.body = embeddingSourceText(kind, material.raw, material.alternate, material.translation)
		bodies[key] = material
	}
	if err := rows.Err(); err != nil {
		return nil
	}
	hydrated := matches[:0]
	for i, match := range matches {
		if material := bodies[sources[i]]; material.body != "" {
			if match.hit.Kind == "transcript" {
				if match.hit.SegmentIDs != "[]" && match.hit.SegmentIDs != "" {
					body, err := match.hit.ReadWindow(ctx, tx)
					if err != nil || body == "" {
						continue
					}
					material.body = body
				} else {
					match.hit.SegmentIDs = ""
					match.hit.StartMS = match.hit.TimestampMS
					if tx.QueryRowContext(ctx, "SELECT COALESCE(chunk_id,''),end_ms FROM transcript_segments WHERE id=?", match.hit.SourceID).Scan(&match.hit.ChunkID, &match.hit.EndMS) != nil {
						continue
					}
				}
			}
			if requireComplete && (match.sourceHash != contentHash(material.body) ||
				match.passageCount != len(splitEmbeddingPassages(material.body, passageLimit))) {
				continue
			}
			match.hit.DocType = material.docType
			if match.hit.Kind != "transcript" || match.hit.SegmentIDs == "" {
				match.hit.BindSourceText(material.raw, material.alternate, material.translation)
			}
			if prefix := sectionTitle(material.body); prefix != "" && match.passageIndex > 0 {
				match.hit.Snippet = strings.TrimPrefix(match.hit.Snippet, prefix+"\n")
			}
			if match.hit.Snippet == "" || !strings.Contains(material.body, strings.TrimSpace(match.hit.Snippet)) {
				match.hit.Snippet = repo.KnowledgeExcerpt(material.body, query)
			} else {
				match.hit.Snippet = embeddingEvidenceExcerpt(material.body, match.hit.Snippet, match.passageIndex, passageLimit)
			}
			match.hit.SourceHeading = truncateRunes(strings.SplitN(material.body, "\n", 2)[0], 120)
			hydrated = append(hydrated, match)
		}
	}
	return hydrated
}

// A short final passage may rank best even when its first sentence begins in
// the preceding passage. Fill the evidence window backwards using source text.
func embeddingEvidenceExcerpt(body, passage string, index, limit int) string {
	letters := []rune(body)
	if !strings.HasSuffix(body, passage) || utf8.RuneCountInString(passage) >= limit {
		return strings.TrimSpace(passage)
	}
	end := len(letters)
	start := end - utf8.RuneCountInString(passage)
	left := max(0, end-limit)
	// Prefer a nearby sentence or paragraph boundary if it leaves the entire
	// matched passage intact.
	for pos := left; pos < min(start, left+embeddingOverlap); pos++ {
		if strings.ContainsRune("\n。！？.!?", letters[pos]) {
			left = pos + 1
			break
		}
	}
	return strings.TrimSpace(string(letters[left:end]))
}

// LocalQueryAliases returns glossary and built-in expansions without a provider call.
func (e *Engine) LocalQueryAliases(ctx context.Context, courseID, query string) []string {
	return e.expandBilingualQuery(ctx, courseID, query, SearchOptions{}, false)
}

func (e *Engine) expandBilingualQuery(ctx context.Context, courseID, query string, opts SearchOptions, needLLM bool) []string {
	expanded := make([]string, 0, 4)
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || strings.EqualFold(query, s) || seen[strings.ToLower(s)] {
			return
		}
		seen[strings.ToLower(s)] = true
		expanded = append(expanded, s)
	}

	if rows, err := e.store.DB().QueryContext(ctx, "SELECT original,correction FROM accent_corrections WHERE course_id=? AND status IN ('active','confirmed') AND frequency>0 ORDER BY frequency DESC,id", courseID); err == nil {
		for rows.Next() {
			var a, b string
			if rows.Scan(&a, &b) == nil {
				if strings.Contains(strings.ToLower(query), strings.ToLower(a)) {
					add(b)
				}
				if strings.Contains(strings.ToLower(query), strings.ToLower(b)) {
					add(a)
				}
			}
		}
		rows.Close()
	}
	if opts.TrialAlias != nil {
		add(opts.TrialAlias(query))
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
	if rows, err := e.store.DB().QueryContext(ctx, `
		SELECT payload_json FROM rsi_learned_rules WHERE rule_type = 'bilingual_alias' AND active = 1 AND scope_key = ?
		ORDER BY created_at, id`, courseID); err == nil {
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
	if needLLM && hasCJK(query) && strings.TrimSpace(opts.DeepSeekKey) != "" && e.deepseek != nil {
		available, err := e.repo.HasCourseSearchMaterial(ctx, courseID, opts.TeachingOnly)
		if err != nil || !available {
			return expanded[:min(len(expanded), 4)]
		}
		// Query translation should not consume the whole cloud reply budget.
		// Keep the parent context alive for local evidence and citations.
		expandCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		temp := 0.1
		resp, err := e.deepseek.ChatComplete(expandCtx, opts.DeepSeekKey, llm.ChatRequest{
			Model: "deepseek-chat", FeatureTag: "rag_query_expand", CourseID: courseID,
			Temperature: &temp, MaxTokens: 160, JSONMode: true,
			CheckCredential: opts.CheckCredential,
			Messages: []llm.ChatMessage{
				{
					Role:    "system",
					Content: `Translate the student's Chinese academic question into 2 concise English search keyword queries for university slides/transcripts. Return strict JSON: {"queries":["...","..."]}`,
				},
				{Role: "user", Content: query},
			},
		})
		cancel()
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
