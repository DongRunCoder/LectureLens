package rag

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type EmbeddingClient struct {
	quota             *llm.Quota
	breaker           llm.Breaker
	httpClient        *http.Client
	repo              *repo.Repository
	credentialCurrent func(key, endpoint, model string) bool
}

func embeddingRoute(baseURL, model string) llm.Route {
	endpoint := embeddingEndpoint(baseURL)
	provider, _ := detectEmbedProvider(endpoint)
	return llm.Route{Capability: "embedding", Provider: provider, BaseURL: endpoint, Model: model}
}
func (c *EmbeddingClient) Health(baseURL, model string) llm.RouteHealth {
	return c.breaker.Health(embeddingRoute(baseURL, model))
}
func (c *EmbeddingClient) ResetCircuit(provider string) { c.breaker.Reset(provider) }

func (c *EmbeddingClient) SetQuota(q *llm.Quota)             { c.quota = q }
func (c *EmbeddingClient) SetTransport(tr http.RoundTripper) { c.httpClient.Transport = tr }

func (c *EmbeddingClient) SetCredentialCheck(fn func(key, endpoint, model string) bool) {
	c.credentialCurrent = fn
}

func NewEmbeddingClient(r *repo.Repository) *EmbeddingClient {
	return &EmbeddingClient{
		httpClient: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		repo:       r,
	}
}

type EmbedResult struct {
	Vectors      [][]float32
	PromptTokens int64
	Model        string
}

type EmbeddingRouteTarget struct {
	Provider string
	Label    string
	BaseURL  string
	APIKey   string
	Model    string
}

type EmbeddingChainResolver func() []EmbeddingRouteTarget

var (
	errEmbeddingSourcesChanged  = errors.New("课程资料在索引期间发生变化，请重新构建索引。")
	errEmbeddingDimensionChange = errors.New("向量维数与已缓存索引不一致")
)

func embeddingEndpoint(baseURL string) string {
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if endpoint == "" {
		endpoint = "https://dashscope.aliyuncs.com/compatible-mode/v1"
	}
	if !strings.HasSuffix(endpoint, "/embeddings") {
		endpoint += "/embeddings"
	}
	return endpoint
}

func (t EmbeddingRouteTarget) spaceKey() string {
	return "cloud:" + contentHash(embeddingEndpoint(t.BaseURL)+"\x00"+t.Model)
}

func precomputedSpace(model string) string {
	return "local:" + contentHash(model)
}

func detectEmbedProvider(baseURL string) (string, string) {
	low := strings.ToLower(baseURL)
	if u, err := url.Parse(low); err == nil && u.Hostname() != "" {
		low = u.Hostname()
	}
	switch {
	case strings.Contains(low, "siliconflow"):
		return "siliconflow", "硅基流动"
	case strings.Contains(low, "dashscope"):
		return "qwen", "阿里云百炼"
	default:
		return "embedding", "自定义 Embedding"
	}
}

func maxEmbeddingRunesForModel(model string) int {
	low := strings.ToLower(strings.TrimSpace(model))
	// 512-token models (e.g. bge-large-zh-v1.5 / bge-large-en-v1.5 / bce-embedding) need shorter chunks to avoid HTTP 400/413.
	if strings.Contains(low, "bge-large") || strings.Contains(low, "bge-base") || strings.Contains(low, "bge-small") || strings.Contains(low, "bce-embedding") {
		return 460
	}
	return 1200
}

func embeddingBatchLimit(provider, baseURL string) int {
	detected, _ := detectEmbedProvider(embeddingEndpoint(baseURL))
	switch {
	case detected == "qwen" || provider == "qwen" || provider == "bailian" || provider == "dashscope":
		return 10
	case detected == "siliconflow" || provider == "siliconflow":
		return 32
	default:
		return 12
	}
}

// Direct callers such as cross-course clustering do not have checkpoints.
// Publish vectors only after every subrequest has returned the same space.
func (c *EmbeddingClient) EmbedTexts(ctx context.Context, apiKey, baseURL, model, courseID string, inputs []string) (EmbedResult, error) {
	if len(inputs) == 0 {
		return EmbedResult{Model: model}, nil
	}
	var out EmbedResult
	for batch := range slices.Chunk(inputs, embeddingBatchLimit("", baseURL)) {
		if err := ctx.Err(); err != nil {
			return EmbedResult{PromptTokens: out.PromptTokens}, err
		}
		part, err := c.embedBatch(ctx, apiKey, baseURL, model, courseID, batch)
		out.PromptTokens += part.PromptTokens
		if err != nil {
			return EmbedResult{PromptTokens: out.PromptTokens, Model: part.Model}, err
		}
		if len(out.Vectors) != 0 && (out.Model != part.Model || len(out.Vectors[0]) != len(part.Vectors[0])) {
			return EmbedResult{PromptTokens: out.PromptTokens}, errEmbeddingDimensionChange
		}
		out.Model = part.Model
		out.Vectors = append(out.Vectors, part.Vectors...)
	}
	return out, nil
}

func (c *EmbeddingClient) embedBatch(ctx context.Context, apiKey, baseURL, model, courseID string, inputs []string) (EmbedResult, error) {
	if strings.TrimSpace(apiKey) == "" {
		return EmbedResult{}, fmt.Errorf("missing embedding api key")
	}
	endpoint := embeddingEndpoint(baseURL)
	if strings.TrimSpace(model) == "" {
		model = "text-embedding-v3"
	}
	provCode, provLabel := detectEmbedProvider(endpoint)

	payload, _ := json.Marshal(map[string]any{
		"model": model,
		"input": inputs,
	})
	route := embeddingRoute(endpoint, model)
	if c.breaker.CoolingDown(route, apiKey) {
		return EmbedResult{}, fmt.Errorf("%s 端点正在冷却", provLabel)
	}
	permit, err := c.quota.Acquire(ctx, route, apiKey, llm.UsageKind(ctx, "rag_embed"))
	if err != nil {
		return EmbedResult{}, err
	}
	defer permit.Finish(0, "")
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return EmbedResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	if c.credentialCurrent != nil && !c.credentialCurrent(apiKey, endpoint, model) {
		return EmbedResult{}, errors.New("编码模型密钥或端点已撤销或更新。")
	}

	row := repo.UsageLog{Provider: provCode, Model: llm.ScrubSecrets(model), FeatureTag: "rag_embed", Capability: "embedding", RequestKind: llm.UsageKind(ctx, "rag_embed"), CourseID: courseID, Status: "network_error", UsageSource: "missing"}
	if err := llm.ReserveAttempt(ctx, c.repo, &row, courseID, int64(len(payload)+128), 0); err != nil {
		return EmbedResult{}, err
	}
	resp, err := c.breaker.Do(c.httpClient, req, route, apiKey)
	if errors.Is(err, llm.ErrCircuitOpen) && row.AttemptID != "" {
		_ = c.repo.ReleaseUnsent(context.Background(), row.AttemptID)
	}
	defer permit.FinishHTTP(resp)
	if c.repo != nil && !errors.Is(err, llm.ErrCircuitOpen) {
		defer func() {
			row.LatencyMS = time.Since(start).Milliseconds()
			if row.Status == "network_error" && ctx.Err() != nil {
				row.Status = "cancelled"
			}
			llm.PriceAttempt(c.repo, &row)
			_, _ = c.repo.RecordUsage(context.Background(), row)
		}()
	}
	if err != nil {
		return EmbedResult{}, fmt.Errorf("%s 网络请求失败或端点正在冷却", provLabel)
	}
	defer resp.Body.Close()
	row.Status = "invalid_response"

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		detail := llm.ExtractUpstreamError(bytes.ReplaceAll(errBody, []byte(apiKey), []byte("***")))
		safeModel := llm.ScrubSecrets(model)
		row.Status = fmt.Sprintf("http_%d", resp.StatusCode)
		if detail != "" {
			return EmbedResult{}, fmt.Errorf("%s(%s) HTTP %d: %s", provLabel, safeModel, resp.StatusCode, detail)
		}
		return EmbedResult{}, fmt.Errorf("%s(%s) HTTP %d", provLabel, safeModel, resp.StatusCode)
	}

	var parsed struct {
		Model string `json:"model"`
		Data  []struct {
			Index     *int      `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int64 `json:"prompt_tokens"`
			TotalTokens  int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024*1024)).Decode(&parsed); err != nil {
		return EmbedResult{}, fmt.Errorf("%s 响应解析失败：%v", provLabel, err)
	}
	vecs := make([][]float32, len(inputs))
	valid := len(parsed.Data) == len(inputs)
	dimensions := 0
	for _, item := range parsed.Data {
		index := 0
		if item.Index != nil {
			index = *item.Index
		} else if len(inputs) != 1 {
			valid = false
			break
		}
		if index < 0 || index >= len(vecs) || vecs[index] != nil || len(item.Embedding) == 0 {
			valid = false
			break
		}
		if dimensions == 0 {
			dimensions = len(item.Embedding)
		}
		valid = valid && len(item.Embedding) == dimensions && CosineSimilarity(item.Embedding, item.Embedding) > 0
		vecs[index] = item.Embedding
	}
	tokens := parsed.Usage.PromptTokens
	if tokens == 0 {
		tokens = parsed.Usage.TotalTokens
	}
	usedModel := parsed.Model
	if !secrets.SafeModel(usedModel) || strings.Contains(usedModel, apiKey) {
		usedModel = model
	}
	row.Model = usedModel
	row.PromptTokens = tokens
	if tokens > 0 {
		row.UsageSource = "provider"
	}
	if valid {
		row.Status = "ok"
	}
	if !valid {
		return EmbedResult{PromptTokens: tokens, Model: usedModel}, fmt.Errorf("%s 返回了无效向量（缺失、重复或维度不一致）", provLabel)
	}
	return EmbedResult{Vectors: vecs, PromptTokens: tokens, Model: usedModel}, nil
}

func EncodeVector(vec []float32) []byte {
	buf := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

func DecodeVector(blob []byte) []float32 {
	if len(blob)%4 != 0 || len(blob) == 0 {
		return nil
	}
	out := make([]float32, len(blob)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[i*4:]))
	}
	return out
}

func CosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func contentHash(s string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(s)))
	return hex.EncodeToString(sum[:])
}

type indexCandidate struct {
	SourceType                            string
	SourceID                              string
	Citation                              string
	Title                                 string
	Text                                  string
	Hash                                  string
	PageNo                                int
	LectureID                             string
	TimestampMS                           int64
	EndMS                                 int64
	Section, SlideID, SegmentIDs, ChunkID string
}

const (
	embeddingPassageRunes = 360
	embeddingOverlap      = embeddingPassageRunes * 15 / 100
)

func embeddingPassageLimit(model string) int {
	return min(embeddingPassageRunes, maxEmbeddingRunesForModel(model))
}

type cachedSourceEmbedding struct {
	Hash     string
	Passages int
}

func (c indexCandidate) isFullyIndexed(cached cachedSourceEmbedding, limit int) bool {
	return cached.Hash == c.Hash && cached.Passages == len(splitEmbeddingPassages(c.Text, limit))
}

type IndexReport struct {
	CourseID        string   `json:"course_id"`
	Provider        string   `json:"provider,omitempty"`
	Model           string   `json:"model"`
	TotalItems      int      `json:"total_items"`
	EmbeddedNew     int      `json:"embedded_new"`
	SkippedCached   int      `json:"skipped_cached"`
	ResumedPassages int      `json:"resumed_passages,omitempty"`
	PromptTokens    int64    `json:"prompt_tokens"`
	FailoverLog     []string `json:"failover_log,omitempty"`
	DegradedReason  string   `json:"degraded_reason,omitempty"`
}

type IndexTargetCoverage struct {
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	IndexedItems int    `json:"indexed_items"`
	Active       bool   `json:"active,omitempty"`
}

type IndexCoverage struct {
	TotalItems   int                   `json:"total_items"`
	IndexedItems int                   `json:"indexed_items"`
	Targets      []IndexTargetCoverage `json:"targets"`
}

// CourseIndexCoverage compares current local sources with configured vector
// spaces. It does not probe providers or send course data.
func (e *Engine) CourseIndexCoverage(ctx context.Context, courseID, key, base, model string) (IndexCoverage, error) {
	out := IndexCoverage{Targets: []IndexTargetCoverage{}}
	targets := e.buildEmbeddingTargets(key, base, model)
	tx, err := e.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var present int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM courses WHERE id = ?", courseID).Scan(&present); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return out, repo.ErrNotFound
		}
		return out, err
	}
	sources, err := collectCourseCandidates(ctx, tx, courseID)
	if err != nil {
		return out, err
	}
	out.TotalItems = len(sources)
	publication, err := readEmbeddingPublication(ctx, tx, courseID)
	if err != nil {
		return out, err
	}
	for _, target := range targets {
		cached, _, err := loadExistingEmbeddings(ctx, tx, courseID, target.spaceKey())
		if err != nil {
			return out, err
		}
		coverage := IndexTargetCoverage{Provider: target.Provider, Model: target.Model, Active: publication.space == target.spaceKey()}
		limit := embeddingPassageLimit(target.Model)
		for _, source := range sources {
			if source.isFullyIndexed(cached[source.sourceKey()], limit) {
				coverage.IndexedItems++
			}
		}
		if publication.space == "" || coverage.Active {
			out.IndexedItems = max(out.IndexedItems, coverage.IndexedItems)
		}
		out.Targets = append(out.Targets, coverage)
	}
	return out, nil
}

func (e *Engine) buildEmbeddingTargets(apiKey, baseURL, model string) []EmbeddingRouteTarget {
	targets := make([]EmbeddingRouteTarget, 0, 3)
	seen := map[string]bool{}
	add := func(t EmbeddingRouteTarget) {
		if strings.TrimSpace(t.APIKey) == "" {
			return
		}
		t.BaseURL = embeddingEndpoint(t.BaseURL)
		t.Model = strings.TrimSpace(t.Model)
		if t.Model == "" {
			t.Model = "text-embedding-v3"
		}
		if e.embedder.credentialCurrent != nil && !e.embedder.credentialCurrent(t.APIKey, t.BaseURL, t.Model) {
			return
		}
		sig := t.spaceKey()
		if seen[sig] {
			return
		}
		seen[sig] = true
		if t.Provider == "" {
			t.Provider, t.Label = detectEmbedProvider(t.BaseURL)
		}
		targets = append(targets, t)
	}
	if strings.TrimSpace(apiKey) != "" {
		prov, lbl := detectEmbedProvider(baseURL)
		add(EmbeddingRouteTarget{Provider: prov, Label: lbl, BaseURL: baseURL, APIKey: apiKey, Model: model})
	}
	if e.embedChainResolver != nil {
		for _, t := range e.embedChainResolver() {
			add(t)
		}
	}
	return targets
}

func (e *Engine) IndexCourse(ctx context.Context, courseID, apiKey, baseURL, model string) (IndexReport, error) {
	return e.indexCourse(ctx, courseID, apiKey, baseURL, model, false, nil)
}

// RebuildCourseIndex refreshes all sources, including already indexed rows.
// A retry can resume its own incomplete generation.
func (e *Engine) RebuildCourseIndex(ctx context.Context, courseID, apiKey, baseURL, model string) (IndexReport, error) {
	return e.RebuildCourseIndexGuarded(ctx, courseID, apiKey, baseURL, model, nil)
}

func (e *Engine) RebuildCourseIndexGuarded(ctx context.Context, courseID, apiKey, baseURL, model string, guard func(func() error) error) (IndexReport, error) {
	return e.indexCourse(ctx, courseID, apiKey, baseURL, model, true, guard)
}

func (e *Engine) indexCourse(ctx context.Context, courseID, apiKey, baseURL, model string, refresh bool, guard embeddingGuard) (IndexReport, error) {
	if _, err := e.repo.GetCourse(ctx, courseID); err != nil {
		return IndexReport{}, err
	}
	if strings.TrimSpace(model) == "" {
		model = "text-embedding-v3"
	}
	candidates, err := collectCourseCandidates(ctx, e.store.DB(), courseID)
	if err != nil {
		return IndexReport{}, err
	}
	rep := IndexReport{CourseID: courseID, Model: model, TotalItems: len(candidates)}
	if len(candidates) == 0 {
		if chain, auto := ctx.Value(backgroundIndex{}).(string); auto {
			return rep, e.store.WriteTxGuarded(ctx, func(tx *sql.Tx) error {
				now, err := collectCourseCandidates(ctx, tx, courseID)
				if err != nil || len(now) > 0 {
					return err
				}
				if err := advanceWatermarks(ctx, tx, courseID, chain); err != nil {
					return err
				}
				return repo.FinishBatchTx(ctx, tx, repo.IndexJob, courseID, courseID)
			}, guard)
		}
		return rep, nil
	}
	targets := e.buildEmbeddingTargets(apiKey, baseURL, model)
	if len(targets) == 0 {
		rep.DegradedReason = "未配置硅基流动 / 阿里云百炼 / 独立 Embedding Key，已保持 FTS5 + 跨语言词典/LLM 查询扩展模式。"
		return rep, nil
	}

	run, err := e.beginEmbeddingRun(ctx, courseID, candidates, targets, refresh, guard)
	if errors.Is(err, errEmbeddingSourcesChanged) || errors.Is(err, errEmbeddingRunSuperseded) {
		rep.DegradedReason = err.Error()
		return rep, nil
	}
	if err != nil {
		return IndexReport{}, err
	}
	failoverLog := make([]string, 0, len(targets))
	for _, target := range targets {
		if refresh {
			// v19 manual rebuild rechecks each provider even after an outage.
			e.Embedder().breaker.RequestProbe(embeddingRoute(target.BaseURL, target.Model))
		}
		tryRep, failErr := e.indexCourseWithTarget(ctx, run, candidates, target, refresh, guard)
		rep.PromptTokens += tryRep.PromptTokens
		if repo.SpendPause(failErr) != "" || errors.Is(failErr, repo.ErrJobConflict) {
			return rep, failErr
		}
		if failErr == nil {
			tryRep.PromptTokens = rep.PromptTokens
			tryRep.FailoverLog = failoverLog
			return tryRep, nil
		}
		if err := guard.check(); err != nil {
			return IndexReport{}, err
		}
		if ctx.Err() != nil {
			return IndexReport{}, ctx.Err()
		}
		if errors.Is(failErr, errEmbeddingSourcesChanged) || errors.Is(failErr, errEmbeddingRunSuperseded) {
			rep.DegradedReason = failErr.Error()
			rep.FailoverLog = failoverLog
			return rep, nil
		}
		failoverLog = append(failoverLog, llm.ScrubSecrets(fmt.Sprintf("%s(%s): %v", target.Label, target.Model, failErr)))
	}

	rep.FailoverLog = failoverLog
	rep.DegradedReason = fmt.Sprintf("云端 Embedding 全部受阻（%s），已保留已缓存向量与 FTS5 兜底。", strings.Join(failoverLog, " → "))
	return rep, nil
}

func (e *Engine) indexCourseWithTarget(ctx context.Context, run embeddingRun, candidates []indexCandidate, target EmbeddingRouteTarget, refresh bool, guard embeddingGuard) (IndexReport, error) {
	ctx = llm.WithUsageKind(ctx, "batch")
	courseID := run.courseID
	rep := IndexReport{
		CourseID:   courseID,
		Provider:   target.Provider,
		Model:      target.Model,
		TotalItems: len(candidates),
	}
	space := target.spaceKey()
	var existing map[string]cachedSourceEmbedding
	var dimensions int
	if !refresh {
		var err error
		existing, dimensions, err = loadExistingEmbeddings(ctx, e.store.DB(), courseID, space)
		if err != nil {
			return rep, err
		}
	}
	pending := make([]indexCandidate, 0, len(candidates))
	limit := embeddingPassageLimit(target.Model)
	for _, c := range candidates {
		if c.isFullyIndexed(existing[c.sourceKey()], limit) {
			rep.SkippedCached++
			continue
		}
		pending = append(pending, c)
	}
	var encoded []sourceEmbeddings
	if len(pending) > 0 {
		if rep.SkippedCached == 0 {
			dimensions = 0
		}
		var tokens int64
		var err error
		encoded, tokens, rep.ResumedPassages, err = e.embedCandidates(ctx, run, pending, target, dimensions, limit, guard)
		rep.PromptTokens += tokens
		if errors.Is(err, errEmbeddingDimensionChange) && rep.SkippedCached > 0 {
			// Replace the entire space when the same endpoint/model starts returning a new dimension.
			pending = candidates
			rep.SkippedCached = 0
			if err := e.discardEmbeddingBatches(ctx, run, space, guard); err != nil {
				return rep, err
			}
			encoded, tokens, rep.ResumedPassages, err = e.embedCandidates(ctx, run, pending, target, 0, limit, guard)
			rep.PromptTokens += tokens
		}
		if err != nil {
			return rep, err
		}
	}
	if e.embedder.credentialCurrent != nil && !e.embedder.credentialCurrent(target.APIKey, target.BaseURL, target.Model) {
		return rep, errors.New("编码模型密钥或端点已撤销或更新。")
	}

	// Publish only a complete target, and only if the source snapshot still exists.
	// The worker has finished all upstream requests before taking the write lock.
	err := e.store.WriteDurableTxGuarded(ctx, func(tx *sql.Tx) error {
		if err := run.check(ctx, tx); err != nil {
			return err
		}
		current, err := collectCourseCandidates(ctx, tx, courseID)
		if err != nil {
			return err
		}
		if !slices.Equal(candidates, current) {
			return errEmbeddingSourcesChanged
		}
		if rep.SkippedCached > 0 {
			cached, currentDimensions, err := loadExistingEmbeddings(ctx, tx, courseID, space)
			if err != nil {
				return err
			}
			for _, candidate := range candidates {
				key := candidate.sourceKey()
				if candidate.isFullyIndexed(existing[key], limit) && !candidate.isFullyIndexed(cached[key], limit) {
					return errEmbeddingSourcesChanged
				}
			}
			if currentDimensions != dimensions {
				return errEmbeddingDimensionChange
			}
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if refresh {
			// Clear rows from this space that no longer have eligible source text.
			// Other providers remain dormant while a manual publication is selected.
			if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_embeddings WHERE course_id = ? AND embedding_space = ?`, courseID, space); err != nil {
				return err
			}
		} else {
			// A boundary change can merge two windows without changing the
			// old second window's text. Retire its former start ID on publish.
			starts := make([]string, 0, len(candidates))
			for _, c := range candidates {
				if c.SourceType == "transcript" {
					starts = append(starts, c.SourceID)
				}
			}
			ids, err := json.Marshal(starts)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_embeddings
				WHERE course_id=? AND embedding_space=? AND source_type='transcript'
				  AND source_id NOT IN (SELECT value FROM json_each(?))
				  AND (NOT ? OR lecture_id IN (SELECT id FROM lectures WHERE course_id=?
				      AND status IN ('recorded','repaired','recovered','imported')))`,
				courseID, space, string(ids), ctx.Value(backgroundIndex{}) != nil, courseID); err != nil {
				return err
			}
		}
		for i, candidate := range pending {
			if err := saveSourceEmbeddings(ctx, tx, candidate, courseID, target.Model, space, now, encoded[i]); err != nil {
				return err
			}
		}
		if chain, auto := ctx.Value(backgroundIndex{}).(string); auto {
			if err := advanceWatermarks(ctx, tx, courseID, chain); err != nil {
				return err
			}
		}
		if refresh || ctx.Value(backgroundIndex{}) != nil {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO course_embedding_publications (course_id, embedding_space, generation_id) VALUES (?, ?, ?)
				ON CONFLICT(course_id) DO UPDATE SET embedding_space = excluded.embedding_space, generation_id = excluded.generation_id`,
				courseID, space, run.generation); err != nil {
				return err
			}
		} else if len(pending) > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE course_embedding_publications SET generation_id = ? WHERE course_id = ? AND embedding_space = ?`,
				run.generation, courseID, space); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM course_embedding_runs WHERE course_id=?`, courseID)
		if err != nil {
			return err
		}
		return repo.FinishBatchTx(ctx, tx, repo.IndexJob, courseID, run.generation)
	}, guard)
	if err != nil {
		return rep, err
	}
	rep.EmbeddedNew = len(pending)
	return rep, nil
}

type sourceEmbeddings struct {
	Passages []string
	Vectors  [][]float32
}

func (e *Engine) embedCandidates(ctx context.Context, run embeddingRun, pending []indexCandidate, target EmbeddingRouteTarget, dimensions, limit int, guard embeddingGuard) ([]sourceEmbeddings, int64, int, error) {
	// Preserve compatible checkpoint boundaries. loadEmbeddingBatch checks
	// both the input digest and item count when the former size was 12.
	batchSize := min(12, embeddingBatchLimit(target.Provider, target.BaseURL))
	groups := make([]sourceEmbeddings, len(pending))
	texts := make([]string, 0, len(pending))
	for i, source := range pending {
		groups[i].Passages = splitEmbeddingPassages(source.Text, limit)
		texts = append(texts, groups[i].Passages...)
	}
	vectors := make([][]float32, 0, len(texts))
	var tokens int64
	var resumed int
	space := target.spaceKey()
	// Check one saved passage against the current provider before reusing the
	// generation. Dimension alone does not detect a model deployed in place.
	anchor, err := e.loadEmbeddingBatch(ctx, run, space, 0, texts[:min(batchSize, len(texts))])
	if err != nil {
		return nil, tokens, resumed, err
	}
	if len(anchor) != 0 {
		probeContext, cancel := context.WithTimeout(ctx, 8*time.Second)
		probe, err := e.requestEmbeddingBatch(probeContext, run, target, texts[:1], guard)
		cancel()
		tokens += probe.PromptTokens
		if err != nil {
			return nil, tokens, resumed, err
		}
		if CosineSimilarity(anchor[0], probe.Vectors[0]) < 0.99999 {
			if err := e.discardEmbeddingBatches(ctx, run, space, guard); err != nil {
				return nil, tokens, resumed, err
			}
		}
	}
	for start := 0; start < len(texts); start += batchSize {
		end := min(len(texts), start+batchSize)
		inputs := texts[start:end]
		batch := start / batchSize
		batchVectors, err := e.loadEmbeddingBatch(ctx, run, space, batch, inputs)
		if err != nil {
			return nil, tokens, resumed, err
		}
		staged := len(batchVectors) != 0
		if !staged {
			res, err := e.requestEmbeddingBatch(ctx, run, target, inputs, guard)
			tokens += res.PromptTokens
			if err != nil {
				return nil, tokens, resumed, err
			}
			batchVectors = res.Vectors
		}
		if dimensions == 0 {
			dimensions = len(batchVectors[0])
		}
		if len(batchVectors[0]) != dimensions {
			return nil, tokens, resumed, errEmbeddingDimensionChange
		}
		if staged {
			resumed += len(batchVectors)
		} else if err := e.saveEmbeddingBatch(ctx, run, space, batch, inputs, batchVectors, guard); err != nil {
			return nil, tokens, resumed, err
		}
		if err := e.repo.ReportBatchProgress(ctx, end*95/len(texts)); err != nil {
			return nil, tokens, resumed, err
		}
		vectors = append(vectors, batchVectors...)
	}
	offset := 0
	for i := range groups {
		end := offset + len(groups[i].Passages)
		groups[i].Vectors = vectors[offset:end]
		offset = end
	}
	return groups, tokens, resumed, nil
}

func (e *Engine) UpsertPrecomputedEmbedding(
	ctx context.Context,
	courseID, sourceType, sourceID, citation, title, text, model string,
	vec []float32,
	pageNo int,
	lectureID string,
	timestampMS int64,
) error {
	if len(vec) == 0 {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	candidate := indexCandidate{
		SourceType: sourceType, SourceID: sourceID, Citation: citation, Title: title,
		Text: text, Hash: contentHash(text), PageNo: pageNo, LectureID: lectureID, TimestampMS: timestampMS,
	}
	return e.store.WriteTx(ctx, func(tx *sql.Tx) error {
		return saveEmbedding(ctx, tx, candidate, courseID, model, precomputedSpace(model), now, vec)
	})
}

func saveSourceEmbeddings(ctx context.Context, tx *sql.Tx, c indexCandidate, courseID, model, space, now string, encoded sourceEmbeddings) error {
	c.Text = encoded.Passages[0]
	if err := saveEmbedding(ctx, tx, c, courseID, model, space, now, encoded.Vectors[0]); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_embedding_passages WHERE source_type = ? AND source_id = ? AND embedding_space = ?`,
		c.SourceType, c.SourceID, space); err != nil {
		return err
	}
	for i := 1; i < len(encoded.Passages); i++ {
		_, err := tx.ExecContext(ctx, `INSERT INTO knowledge_embedding_passages
			(source_type, source_id, embedding_space, passage_index, content_text, vector_blob,page_no,section_title,start_ms,end_ms,segment_ids) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			c.SourceType, c.SourceID, space, i, encoded.Passages[i], EncodeVector(encoded.Vectors[i]), c.PageNo, c.Section, c.TimestampMS, c.EndMS, c.SegmentIDs)
		if err != nil {
			return err
		}
	}
	return nil
}

func saveEmbedding(ctx context.Context, tx *sql.Tx, c indexCandidate, courseID, model, space, now string, vec []float32) error {
	if c.SegmentIDs == "" {
		c.SegmentIDs = "[]"
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO knowledge_embeddings
		(course_id, source_type, source_id, embedding_space, citation, title, content_text, content_sha256, model, dimensions, vector_blob, page_no, lecture_id, timestamp_ms, created_at,section_title,start_ms,end_ms,segment_ids)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(source_type, source_id, embedding_space) DO UPDATE SET
			course_id = excluded.course_id, citation = excluded.citation, title = excluded.title,
			content_text = excluded.content_text, content_sha256 = excluded.content_sha256,
			model = excluded.model, dimensions = excluded.dimensions, vector_blob = excluded.vector_blob,
			page_no = excluded.page_no, lecture_id = excluded.lecture_id, timestamp_ms = excluded.timestamp_ms,
			created_at = excluded.created_at,section_title=excluded.section_title,start_ms=excluded.start_ms,end_ms=excluded.end_ms,segment_ids=excluded.segment_ids`,
		courseID, c.SourceType, c.SourceID, space, c.Citation, c.Title,
		c.Text, c.Hash, model, len(vec), EncodeVector(vec),
		c.PageNo, c.LectureID, c.TimestampMS, now, c.Section, c.TimestampMS, c.EndMS, c.SegmentIDs)
	return err
}

type embeddingSourceQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func collectCourseCandidates(ctx context.Context, db embeddingSourceQueryer, courseID string) ([]indexCandidate, error) {
	auto := ctx.Value(backgroundIndex{}) != nil
	rows, err := db.QueryContext(ctx, `
		SELECT 'slide', p.id, d.title, p.page_no, '', 0, p.study_text, '', '',0,'',''
		FROM searchable_pages p
		JOIN documents d ON d.is_active=1 AND d.id = p.document_id
		WHERE d.course_id = ? AND (NOT ? OR d.parse_status IN ('ready','partial'))
		UNION ALL
		SELECT 'transcript', s.id, l.title, 0, l.id, s.start_ms, s.raw_text, s.repaired_text, s.zh_translation,t.end_ms,COALESCE(t.slide_page_id,''),COALESCE(t.chunk_id,'')
		FROM transcript_knowledge s JOIN transcript_segments t ON s.id=t.id
		JOIN lectures l ON l.id = s.lecture_id
		WHERE l.course_id = ? AND (NOT ? OR l.status IN ('recorded','repaired','recovered','imported'))
		UNION ALL
 SELECT 'snapshot',b.id,l.title,0,l.id,b.timestamp_ms,b.ocr_markdown,'','',0,'',''
 FROM snapshots b JOIN lectures l ON l.id=b.lecture_id
 WHERE l.course_id=? AND (NOT ? OR l.status IN ('recorded','repaired','recovered','imported'))
 ORDER BY 1,5,6,2`, courseID, auto, courseID, auto, courseID, auto)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]indexCandidate, 0)
	for rows.Next() {
		var c indexCandidate
		var raw, enhanced, zh string
		if err := rows.Scan(&c.SourceType, &c.SourceID, &c.Title, &c.PageNo, &c.LectureID, &c.TimestampMS, &raw, &enhanced, &zh, &c.EndMS, &c.SlideID, &c.ChunkID); err != nil {
			return nil, err
		}
		c.Text = embeddingSourceText(c.SourceType, raw, enhanced, zh)
		if c.SourceType == "slide" {
			c.Citation = fmt.Sprintf("[Slide %d · %s]", c.PageNo, c.Title)
		} else if c.SourceType == "snapshot" {
			sec := c.TimestampMS / 1000
			c.Citation = fmt.Sprintf("[快照 %02d:%02d · %s · %s]", sec/60, sec%60, c.Title, c.SourceID)
		} else {
			sec := c.TimestampMS / 1000
			c.Citation = fmt.Sprintf("[录音 %02d:%02d · %s]", sec/60, sec%60, c.Title)
		}
		if c.Text != "" {
			out = append(out, c)
		}
	}
	return groupTranscriptWindows(out), rows.Err()
}

func embeddingSourceText(kind, raw, enhanced, translation string) string {
	if kind == "slide" {
		return strings.TrimSpace(raw + "\n" + enhanced)
	}
	text := strings.TrimSpace(enhanced)
	if text == "" {
		text = strings.TrimSpace(raw)
	}
	if translation != "" {
		text += " | " + strings.TrimSpace(translation)
	}
	return text
}

func (c indexCandidate) sourceKey() string {
	return c.SourceType + ":" + c.SourceID
}

func loadExistingEmbeddings(ctx context.Context, db embeddingSourceQueryer, courseID, space string) (map[string]cachedSourceEmbedding, int, error) {
	res := make(map[string]cachedSourceEmbedding)
	rows, err := db.QueryContext(ctx, `
		SELECT e.source_type, e.source_id, e.content_sha256, e.dimensions, 1 + (
			SELECT CASE WHEN COUNT(*) = COALESCE(MAX(p.passage_index), 0) THEN COUNT(*) ELSE -1 END
			FROM knowledge_embedding_passages p
			WHERE p.source_type = e.source_type AND p.source_id = e.source_id AND p.embedding_space = e.embedding_space
			AND length(p.vector_blob) = e.dimensions * 4
		)
		FROM knowledge_embeddings e WHERE course_id = ? AND embedding_space = ?`, courseID, space)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	dimensions := 0
	for rows.Next() {
		var st, sid string
		var cached cachedSourceEmbedding
		var d int
		if err := rows.Scan(&st, &sid, &cached.Hash, &d, &cached.Passages); err != nil {
			return nil, 0, err
		}
		if dimensions != 0 && dimensions != d {
			return nil, 0, nil
		}
		dimensions = d
		res[st+":"+sid] = cached
	}
	return res, dimensions, rows.Err()
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

func storeRef(s *db.Store) *db.Store { return s }
