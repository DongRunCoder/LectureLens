package rag

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"io"
	"net/http"
	"time"
)

type RetrievalMeta struct {
	Reranked   bool   `json:"reranked"`
	Provider   string `json:"provider,omitempty"`
	Model      string `json:"model,omitempty"`
	Candidates int    `json:"candidates"`
}
type rankRoute struct {
	revoked <-chan struct{}
	route   llm.Route
	key     string
}

func (e *Engine) SetReranker(v *secrets.Vault) {
	e.rankRoutes = func() []rankRoute {
		sf, vision, revoked := v.CaptureRerankerKeys()
		var routes []rankRoute
		if k := sf; k != "" {
			routes = append(routes, rankRoute{revoked, llm.Route{Capability: "rerank", Provider: "siliconflow", BaseURL: secrets.DefaultSiliconFlowBaseURL + "/rerank", Model: "BAAI/bge-reranker-v2-m3"}, k})
		}
		if k := vision; k != "" {
			routes = append(routes, rankRoute{revoked, llm.Route{Capability: "rerank", Provider: "qwen", BaseURL: "https://dashscope.aliyuncs.com/api/v1/services/rerank/text-rerank/text-rerank", Model: "gte-rerank-v2"}, k})
		}
		return routes
	}
}
func (e *Engine) RerankerHealth() []llm.RouteHealth {
	var out []llm.RouteHealth
	if e.rankRoutes != nil {
		for _, r := range e.rankRoutes() {
			out = append(out, e.embedder.breaker.Health(r.route))
		}
	}
	return out
}
func (e *Engine) rerank(ctx context.Context, query string, hits []HybridHit, opts SearchOptions) ([]HybridHit, RetrievalMeta) {
	meta := RetrievalMeta{Candidates: len(hits)}
	if opts.LocalOnly || e.rankRoutes == nil || len(hits) < 2 {
		return hits, meta
	}
	docs := make([]string, len(hits))
	for i, h := range hits {
		docs[i] = h.Snippet
	}
	n := min(6, len(hits))
	for _, t := range e.rankRoutes() {
		if ctx.Err() != nil || opts.CheckCredential != nil && opts.CheckCredential() != nil {
			break
		}
		payload := map[string]any{"model": t.route.Model, "query": query, "documents": docs, "top_n": n, "return_documents": false}
		if t.route.Provider == "qwen" {
			payload = map[string]any{"model": t.route.Model, "input": map[string]any{"query": query, "documents": docs}, "parameters": map[string]any{"top_n": n, "return_documents": false}}
		}
		data, _ := json.Marshal(payload)
		ranked := e.callRank(ctx, t, data, n, hits)
		if len(ranked) == n {
			meta.Reranked = true
			meta.Provider = t.route.Provider
			meta.Model = t.route.Model
			return ranked, meta
		}
	}
	return hits, meta
}
func (e *Engine) callRank(ctx context.Context, t rankRoute, data []byte, n int, hits []HybridHit) []HybridHit {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if t.revoked != nil {
		select {
		case <-t.revoked:
			return nil
		default:
		}
		go func() {
			select {
			case <-t.revoked:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	req, err := http.NewRequestWithContext(ctx, "POST", t.route.BaseURL, bytes.NewReader(data))
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+t.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.embedder.breaker.Do(e.embedder.httpClient, req, t.route, t.key)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	type result struct {
		Index *int     `json:"index"`
		Score *float64 `json:"relevance_score"`
	}
	var reply struct {
		Results []result
		Output  struct{ Results []result }
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&reply) != nil {
		return nil
	}
	if len(reply.Results) == 0 {
		reply.Results = reply.Output.Results
	}
	if len(reply.Results) != n {
		return nil
	}
	seen := make(map[int]bool)
	out := make([]HybridHit, 0, n)
	for _, r := range reply.Results {
		if r.Index == nil || r.Score == nil || *r.Index < 0 || *r.Index >= len(hits) || seen[*r.Index] {
			return nil
		}
		h := hits[*r.Index]
		seen[*r.Index] = true
		h.RerankScore = r.Score
		out = append(out, h)
	}
	select {
	case <-t.revoked:
		return nil
	default:
	}
	return out
}

// Expand only one hop and always retrieve actual course evidence for the name.
func (e *Engine) graphNeighbors(ctx context.Context, courseID, query string) []string {
	rows, err := e.store.DB().QueryContext(ctx, `SELECT DISTINCT a.name FROM concept_edges e
 JOIN concept_nodes a ON a.id=e.from_node_id AND a.course_id=e.course_id
 JOIN concept_nodes b ON b.id=e.to_node_id AND b.course_id=e.course_id
 WHERE e.course_id=? AND e.relation='prerequisite' AND instr(lower(?),lower(b.name))>0
 AND e.evidence!='根据课程资料出现顺序推测' ORDER BY a.name LIMIT 3`, courseID, query)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			out = append(out, name)
		}
	}
	return out
}
