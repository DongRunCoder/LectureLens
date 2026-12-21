package server

import (
	"cmp"
	"os"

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
	add("deepseek", cmp.Or(os.Getenv("LECTURE_LENS_DEEPSEEK_BASE_URL"), secrets.DefaultDeepSeekBaseURL),
		cmp.Or(c.DeepSeekModel, os.Getenv("LECTURE_LENS_DEEPSEEK_OCR_MODEL"), "deepseek-flash"), c.DeepSeek, "X-DeepSeek-Api-Key", "X-DeepSeek-Ocr-Model")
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
func (req ocrRequest) finish(attempts map[string]int) {
	for id, done := range req.pending {
		done(attempts[id])
	}
}
