package rag

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type EmbeddingClient struct {
	httpClient *http.Client
	repo       *repo.Repository
}

func NewEmbeddingClient(r *repo.Repository) *EmbeddingClient {
	return &EmbeddingClient{
		httpClient: &http.Client{Timeout: 30 * time.Second},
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

func detectEmbedProvider(baseURL string) (string, string) {
	low := strings.ToLower(baseURL)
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

func (c *EmbeddingClient) EmbedTexts(ctx context.Context, apiKey, baseURL, model, courseID string, inputs []string) (EmbedResult, error) {
	if strings.TrimSpace(apiKey) == "" {
		return EmbedResult{}, fmt.Errorf("missing embedding api key")
	}
	if len(inputs) == 0 {
		return EmbedResult{Model: model}, nil
	}
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if endpoint == "" {
		endpoint = "https://dashscope.aliyuncs.com/compatible-mode/v1"
	}
	if !strings.HasSuffix(endpoint, "/embeddings") {
		endpoint += "/embeddings"
	}
	if strings.TrimSpace(model) == "" {
		model = "text-embedding-v3"
	}
	provCode, provLabel := detectEmbedProvider(endpoint)

	payload, _ := json.Marshal(map[string]any{
		"model": model,
		"input": inputs,
	})
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return EmbedResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return EmbedResult{}, fmt.Errorf("%s 网络请求失败：%v", provLabel, err)
	}
	defer resp.Body.Close()
	latency := time.Since(start).Milliseconds()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		detail := llm.ExtractUpstreamError(errBody)
		safeModel := llm.ScrubSecrets(model)
		if c.repo != nil {
			_, _ = c.repo.RecordUsage(context.Background(), repo.UsageLog{
				Provider: provCode, Model: safeModel, FeatureTag: "rag_embed",
				CourseID: courseID, LatencyMS: latency, Status: fmt.Sprintf("http_%d", resp.StatusCode),
			})
		}
		if detail != "" {
			return EmbedResult{}, fmt.Errorf("%s(%s) HTTP %d: %s", provLabel, safeModel, resp.StatusCode, detail)
		}
		return EmbedResult{}, fmt.Errorf("%s(%s) HTTP %d", provLabel, safeModel, resp.StatusCode)
	}

	var parsed struct {
		Model string `json:"model"`
		Data  []struct {
			Index     int       `json:"index"`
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
	for _, item := range parsed.Data {
		if item.Index >= 0 && item.Index < len(vecs) {
			vecs[item.Index] = item.Embedding
		}
	}
	tokens := parsed.Usage.PromptTokens
	if tokens == 0 {
		tokens = parsed.Usage.TotalTokens
	}
	usedModel := parsed.Model
	if usedModel == "" {
		usedModel = model
	}
	cost, currency := llm.EstimateCost(usedModel, tokens, 0, 0)
	if c.repo != nil {
		_, _ = c.repo.RecordUsage(context.Background(), repo.UsageLog{
			Provider: provCode, Model: usedModel, FeatureTag: "rag_embed",
			CourseID: courseID, PromptTokens: tokens, EstimatedCost: cost,
			Currency: currency, LatencyMS: latency, Status: "ok",
		})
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
	SourceType  string
	SourceID    string
	Citation    string
	Title       string
	Text        string
	Hash        string
	PageNo      int
	LectureID   string
	TimestampMS int64
}

type IndexReport struct {
	CourseID       string   `json:"course_id"`
	Provider       string   `json:"provider,omitempty"`
	Model          string   `json:"model"`
	TotalItems     int      `json:"total_items"`
	EmbeddedNew    int      `json:"embedded_new"`
	SkippedCached  int      `json:"skipped_cached"`
	PromptTokens   int64    `json:"prompt_tokens"`
	FailoverLog    []string `json:"failover_log,omitempty"`
	DegradedReason string   `json:"degraded_reason,omitempty"`
}

func (e *Engine) buildEmbeddingTargets(apiKey, baseURL, model string) []EmbeddingRouteTarget {
	targets := make([]EmbeddingRouteTarget, 0, 3)
	seen := map[string]bool{}
	add := func(t EmbeddingRouteTarget) {
		if strings.TrimSpace(t.APIKey) == "" {
			return
		}
		b := strings.TrimRight(strings.TrimSpace(t.BaseURL), "/")
		if b == "" {
			b = "https://dashscope.aliyuncs.com/compatible-mode/v1"
		}
		m := strings.TrimSpace(t.Model)
		if m == "" {
			m = "text-embedding-v3"
		}
		sig := strings.ToLower(b + "|" + m)
		if seen[sig] {
			return
		}
		seen[sig] = true
		if t.Provider == "" {
			t.Provider, t.Label = detectEmbedProvider(b)
		}
		t.BaseURL = b
		t.Model = m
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
	if strings.TrimSpace(model) == "" {
		model = "text-embedding-v3"
	}
	candidates, err := e.collectCourseCandidates(ctx, courseID)
	if err != nil {
		return IndexReport{}, err
	}
	rep := IndexReport{CourseID: courseID, Model: model, TotalItems: len(candidates)}
	if len(candidates) == 0 {
		return rep, nil
	}
	targets := e.buildEmbeddingTargets(apiKey, baseURL, model)
	if len(targets) == 0 {
		rep.DegradedReason = "未配置硅基流动 / 阿里云百炼 / 独立 Embedding Key，已保持 FTS5 + 跨语言词典/LLM 查询扩展模式。"
		return rep, nil
	}

	failoverLog := make([]string, 0, len(targets))
	for _, target := range targets {
		tryRep, ok, failErr := e.indexCourseWithTarget(ctx, courseID, candidates, target)
		if ok {
			tryRep.FailoverLog = failoverLog
			return tryRep, nil
		}
		if failErr != nil {
			failoverLog = append(failoverLog, llm.ScrubSecrets(fmt.Sprintf("%s(%s): %v", target.Label, target.Model, failErr)))
		}
	}

	rep.FailoverLog = failoverLog
	rep.DegradedReason = fmt.Sprintf("云端 Embedding 全部受阻（%s），已保留已缓存向量与 FTS5 兜底。", strings.Join(failoverLog, " → "))
	return rep, nil
}

func (e *Engine) indexCourseWithTarget(ctx context.Context, courseID string, candidates []indexCandidate, target EmbeddingRouteTarget) (IndexReport, bool, error) {
	rep := IndexReport{
		CourseID:   courseID,
		Provider:   target.Provider,
		Model:      target.Model,
		TotalItems: len(candidates),
	}
	existing := e.loadExistingHashes(ctx, courseID, target.Model)
	pending := make([]indexCandidate, 0, len(candidates))
	for _, c := range candidates {
		if existing[c.SourceType+":"+c.SourceID] == c.Hash {
			rep.SkippedCached++
			continue
		}
		pending = append(pending, c)
	}
	if len(pending) == 0 {
		return rep, true, nil
	}

	const batchSize = 12
	maxRunes := maxEmbeddingRunesForModel(target.Model)
	for start := 0; start < len(pending); start += batchSize {
		end := min(len(pending), start+batchSize)
		batch := pending[start:end]
		texts := make([]string, len(batch))
		for i, c := range batch {
			texts[i] = truncateRunes(c.Text, maxRunes)
		}
		res, err := e.embedder.EmbedTexts(ctx, target.APIKey, target.BaseURL, target.Model, courseID, texts)
		if err != nil {
			return rep, false, err
		}
		rep.PromptTokens += res.PromptTokens
		now := time.Now().UTC().Format(time.RFC3339)
		if err := e.store.WriteTx(ctx, func(tx *sql.Tx) error {
			for i, c := range batch {
				if i >= len(res.Vectors) || len(res.Vectors[i]) == 0 {
					continue
				}
				vecBlob := EncodeVector(res.Vectors[i])
				id := c.SourceType + ":" + c.SourceID + ":" + target.Model
				_, err := tx.ExecContext(ctx, `
					INSERT INTO knowledge_embeddings
					(id, course_id, source_type, source_id, citation, title, content_text, content_sha256, model, dimensions, vector_blob, page_no, lecture_id, timestamp_ms, created_at)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
					ON CONFLICT(source_type, source_id, model) DO UPDATE SET
						citation = excluded.citation,
						title = excluded.title,
						content_text = excluded.content_text,
						content_sha256 = excluded.content_sha256,
						dimensions = excluded.dimensions,
						vector_blob = excluded.vector_blob,
						created_at = excluded.created_at`,
					id, courseID, c.SourceType, c.SourceID, c.Citation, c.Title,
					truncateRunes(c.Text, 800), c.Hash, target.Model, len(res.Vectors[i]),
					vecBlob, c.PageNo, c.LectureID, c.TimestampMS, now)
				if err != nil {
					return err
				}
				rep.EmbeddedNew++
			}
			return nil
		}); err != nil {
			return rep, false, err
		}
	}
	return rep, true, nil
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
	return e.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO knowledge_embeddings
			(id, course_id, source_type, source_id, citation, title, content_text, content_sha256, model, dimensions, vector_blob, page_no, lecture_id, timestamp_ms, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(source_type, source_id, model) DO UPDATE SET
				content_text = excluded.content_text,
				content_sha256 = excluded.content_sha256,
				dimensions = excluded.dimensions,
				vector_blob = excluded.vector_blob,
				created_at = excluded.created_at`,
			sourceType+":"+sourceID+":"+model, courseID, sourceType, sourceID, citation, title,
			truncateRunes(text, 800), contentHash(text), model, len(vec), EncodeVector(vec),
			pageNo, lectureID, timestampMS, now)
		return err
	})
}

func (e *Engine) collectCourseCandidates(ctx context.Context, courseID string) ([]indexCandidate, error) {
	out := make([]indexCandidate, 0)
	// 1. Document pages
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT p.id, d.title, p.page_no, p.raw_text, p.enhanced_markdown
		FROM document_pages p
		JOIN documents d ON d.id = p.document_id
		WHERE d.course_id = ?`, courseID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var pid, title, rawTxt, enh string
			var pageNo int
			if rows.Scan(&pid, &title, &pageNo, &rawTxt, &enh) == nil {
				body := strings.TrimSpace(rawTxt + "\n" + enh)
				if body == "" {
					continue
				}
				out = append(out, indexCandidate{
					SourceType: "slide",
					SourceID:   pid,
					Citation:   fmt.Sprintf("[Slide %d · %s]", pageNo, title),
					Title:      title,
					Text:       body,
					Hash:       contentHash(body),
					PageNo:     pageNo,
				})
			}
		}
	}
	// 2. Transcript segments
	segRows, err := e.store.DB().QueryContext(ctx, `
		SELECT s.id, l.id, l.title, s.start_ms, s.raw_text, s.repaired_text, s.zh_translation
		FROM transcript_segments s
		JOIN lectures l ON l.id = s.lecture_id
		WHERE l.course_id = ?`, courseID)
	if err == nil {
		defer segRows.Close()
		for segRows.Next() {
			var sid, lid, title, rawTxt, repTxt, zh string
			var startMS int64
			if segRows.Scan(&sid, &lid, &title, &startMS, &rawTxt, &repTxt, &zh) == nil {
				txt := strings.TrimSpace(repTxt)
				if txt == "" {
					txt = strings.TrimSpace(rawTxt)
				}
				if zh != "" {
					txt = txt + " | " + strings.TrimSpace(zh)
				}
				if txt == "" {
					continue
				}
				sec := startMS / 1000
				out = append(out, indexCandidate{
					SourceType:  "transcript",
					SourceID:    sid,
					Citation:    fmt.Sprintf("[录音 %02d:%02d · %s]", sec/60, sec%60, title),
					Title:       title,
					Text:        txt,
					Hash:        contentHash(txt),
					LectureID:   lid,
					TimestampMS: startMS,
				})
			}
		}
	}
	return out, nil
}

func (e *Engine) loadExistingHashes(ctx context.Context, courseID, model string) map[string]string {
	res := make(map[string]string)
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT source_type, source_id, content_sha256
		FROM knowledge_embeddings WHERE course_id = ? AND model = ?`, courseID, model)
	if err != nil {
		return res
	}
	defer rows.Close()
	for rows.Next() {
		var st, sid, h string
		if rows.Scan(&st, &sid, &h) == nil {
			res[st+":"+sid] = h
		}
	}
	return res
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

func storeRef(s *db.Store) *db.Store { return s }
