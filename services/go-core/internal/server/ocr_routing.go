package server

import (
	"cmp"
	"context"
	"errors"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"net/http"
	"os"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type ocrTarget struct {
	route                       llm.Route
	key, keyHeader, modelHeader string
}

// Mirror the worker's provider presets. Only a single allowed model needs
// an override header when the default SiliconFlow pair is partially open.
func ocrTargets(c secrets.OCRCredentials) []ocrTarget {
	var out []ocrTarget
	add := func(provider, base, model, key, keyHeader, modelHeader string) {
		if key != "" && secrets.SafeModel(model) && model != key {
			out = append(out, ocrTarget{llm.Route{Capability: "ocr", Provider: provider, BaseURL: base, Model: model}, key, keyHeader, modelHeader})
		}
	}
	models := []string{"Qwen/Qwen3-VL-8B-Instruct", secrets.DefaultSiliconFlowOCRModel}
	if m := cmp.Or(c.SiliconFlowModel, os.Getenv("LECTURE_LENS_SILICONFLOW_OCR_MODEL")); m != "" {
		models = []string{m}
	}
	for _, m := range models {
		add("siliconflow", cmp.Or(os.Getenv("LECTURE_LENS_SILICONFLOW_BASE_URL"), secrets.DefaultSiliconFlowBaseURL),
			m, c.SiliconFlow, "X-SiliconFlow-Api-Key", "X-SiliconFlow-Ocr-Model")
	}
	add("qwen", cmp.Or(os.Getenv("LECTURE_LENS_VISION_BASE_URL"), secrets.DefaultDashScopeBaseURL),
		cmp.Or(c.DashScopeModel, os.Getenv("LECTURE_LENS_VISION_MODEL"), secrets.DefaultDashScopeOCRModel), c.Vision, "X-Vision-Api-Key", "X-DashScope-Ocr-Model")
	return out
}

type ocrRequest struct {
	current func() error
	targets []ocrTarget
	headers map[string]string
	guard   func(func() error) error
	pending map[string]func(int)
}

func (s *Server) captureOCRRequest() ocrRequest {
	c, guard := s.deps.Vault.CaptureOCRCredentials()
	req := ocrRequest{headers: make(map[string]string), guard: guard, pending: make(map[string]func(int))}
	for _, t := range ocrTargets(c) {
		done := s.ocrBreaker.Begin(t.route, t.key)
		if done == nil {
			continue
		}
		req.targets = append(req.targets, t)
		req.pending[t.route.Provider+":"+t.route.Model] = done
		if req.headers[t.keyHeader] != "" {
			delete(req.headers, t.modelHeader)
		} else {
			req.headers[t.keyHeader] = t.key
			req.headers[t.modelHeader] = t.route.Model
		}
	}
	return req
}

// Missing entries mean an earlier provider succeeded or the call was
// canceled. Release its unused probes without altering failure counters.
func (req ocrRequest) finish(attempts map[string]int, routeErrors map[string]bool) {
	for id, done := range req.pending {
		status := attempts[id]
		// Legacy workers only report status. Ambiguous client errors belong to the page.
		if (status == 400 || status == 404) && !routeErrors[id] {
			status = 0
		}
		done(status)
	}
}

type ocrUsage struct {
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	CacheHitTokens   int64  `json:"cache_hit_tokens"`
	LatencyMS        int64  `json:"latency_ms"`
	Missing          bool   `json:"usage_missing"`
	Status           string `json:"status"`
	HTTPStatus       int    `json:"http_status"`
	RetryAfter       string `json:"retry_after"`
}

func (out parsedDocumentBatch) attempt(id string) ocrUsage {
	if len(out.Attempts) > 0 {
		return out.Attempts[0]
	}
	if out.SnapshotUsage != nil {
		return *out.SnapshotUsage
	}
	if len(out.Usage) > 0 {
		return out.Usage[0]
	}
	return ocrUsage{Missing: true, Status: "unknown", HTTPStatus: out.OCRAttempts[id]}
}

func (s *Server) runOCR(ctx context.Context, req ocrRequest, path string, payload any, doc repo.Document, job string) (out parsedDocumentBatch, err error) {
	statuses := map[string]int{}
	routeErrors := map[string]bool{}
	defer req.finish(statuses, routeErrors)
	kind := "interactive"
	if job != "" {
		kind = "batch"
	}
	for _, target := range req.targets {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		id := target.route.Provider + ":" + target.route.Model
		var u ocrUsage
		out, u, err = s.ocrAttempt(ctx, req, target, path, payload, doc, job, kind)
		statuses[id] = u.HTTPStatus
		routeErrors[id] = out.OCRRouteErrors[id]
		if err != nil {
			return out, err
		}
		if req.guard != nil {
			if err = req.guard(ctx.Err); err != nil {
				return out, err
			}
		}
		if strings.TrimSpace(out.OCRMarkdown) != "" || len(out.Pages) == 1 && strings.TrimSpace(out.Pages[0].EnhancedMarkdown) != "" {
			return out, nil
		}
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	if req.current != nil {
		if err = req.current(); err != nil {
			return out, err
		}
	}
	out = parsedDocumentBatch{}
	err = s.documentWorker().PostJSONWithHeaders(ctx, path, payload, nil, &out)
	return out, err
}

func (s *Server) ocrAttempt(ctx context.Context, req ocrRequest, t ocrTarget, path string, payload any, doc repo.Document, job, kind string) (out parsedDocumentBatch, u ocrUsage, err error) {
	permit, err := s.quota.Acquire(ctx, t.route, t.key, kind)
	if err != nil {
		return out, u, err
	}
	defer func() { permit.Finish(u.HTTPStatus, u.RetryAfter) }()
	headers := map[string]string{"X-Ocr-Single": "1", t.keyHeader: t.key, t.modelHeader: t.route.Model}
	request, err := http.NewRequest(http.MethodGet, t.route.BaseURL, nil)
	if err != nil {
		return out, u, errors.New("invalid OCR endpoint")
	}
	proxy, err := s.deps.Vault.Proxy(request)
	if err != nil {
		return out, u, errors.New("invalid OCR proxy")
	}
	if proxy != nil {
		headers["X-Proxy-Url"] = proxy.String()
	}
	id := t.route.Provider + ":" + t.route.Model
	row := repo.UsageLog{Provider: t.route.Provider, Model: t.route.Model, CourseID: doc.CourseID, LectureID: doc.LectureID, FeatureTag: "snapshot_ocr", Capability: "ocr", RequestKind: kind, UsageSource: "missing"}
	if job != "" {
		pending, e := s.reserveOCR(context.WithoutCancel(ctx), ocrRequest{targets: []ocrTarget{t}}, doc, job)
		if e != nil {
			return out, u, e
		}
		row = pending[id]
	}
	err = ctx.Err()
	if err == nil && req.guard != nil {
		err = req.guard(ctx.Err)
	}
	if err == nil && req.current != nil {
		err = req.current()
	}
	detached := context.WithoutCancel(ctx)
	if err != nil {
		if row.AttemptID != "" {
			_ = s.deps.Repo.ReleaseUnsent(detached, row.AttemptID)
		}
		return out, u, err
	}
	err = s.documentWorker().PostJSONWithHeaders(ctx, path, payload, headers, &out)
	u = out.attempt(id)
	if u.HTTPStatus == 0 {
		u.HTTPStatus = out.OCRAttempts[id]
	}
	if !u.Missing {
		row.UsageSource = "provider"
		row.PromptTokens, row.CacheHitTokens, row.CompletionTokens = u.PromptTokens, u.CacheHitTokens, u.CompletionTokens
	}
	row.Status, row.LatencyMS = u.Status, u.LatencyMS
	if err != nil {
		row.Status = "worker_error"
	}
	llm.PriceAttempt(s.deps.Repo, &row)
	_, _ = s.deps.Repo.RecordUsage(detached, row)
	return out, u, err
}
