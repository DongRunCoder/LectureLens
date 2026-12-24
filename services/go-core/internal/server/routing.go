package server

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

var features = map[string]bool{
	"streaming_llm": true, "deepgram_live": true, "circuit_breaker": true, "local_ollama": true,
	"auto_rag": true, "reranker": true, "durable_workflow": true, "context_engineering": true, "golden_eval": true, "otel_export": true, "model_manager": true,
}

func (s *Server) routeHealth() []llm.RouteHealth {
	health := s.deps.DeepSeek.Health()
	ocr, _ := s.deps.Vault.CaptureOCRCredentials()
	for _, t := range ocrTargets(ocr) {
		health = append(health, s.ocrBreaker.Health(t.route))
	}
	for _, r := range s.liveRoutes("auto") {
		health = append(health, s.liveBreaker.Health(r.route))
	}
	if _, ok := s.deps.Vault.Get(secrets.ProviderCloudASR); ok {
		health = append(health, s.deps.ASR.CloudHealth())
	}
	if s.deps.RAG != nil {
		health = append(health, s.deps.RAG.RerankerHealth()...)
		for _, t := range s.deps.Vault.ResolveEmbeddingChain() {
			health = append(health, s.deps.RAG.Embedder().Health(t.BaseURL, t.Model))
		}
	}
	return health
}

// Clear stale failures on revocation as well as key replacement. A change
// to an unrelated provider must not release a cooling endpoint.
func (s *Server) applyRoutes(p secrets.Patch) bool {
	v := s.deps.Vault
	oldChat, oldEmbed := v.ResolveChatChain("deepseek-chat"), v.ResolveEmbeddingChain()
	_, dg := v.DeepgramCredentials()
	b, _ := v.CaptureBailianASRCredentials()
	_, changed := v.Apply(p)
	chat, embed := v.ResolveChatChain("deepseek-chat"), v.ResolveEmbeddingChain()
	for _, old := range oldChat {
		if !slices.Contains(chat, old) {
			s.deps.DeepSeek.ResetCircuit(old.Provider)
			s.ocrBreaker.Reset(old.Provider)
		}
	}
	if s.deps.RAG != nil {
		for _, old := range oldEmbed {
			if !slices.Contains(embed, old) {
				s.deps.RAG.Embedder().ResetCircuit(old.Provider)
			}
		}
	}
	if _, now := v.DeepgramCredentials(); now != dg {
		s.liveBreaker.Reset("deepgram")
		s.deps.ASR.ResetCloudCircuit()
		if key, _ := v.DeepgramCredentials(); key != "" {
			notifyAudioWorker(s.audioRecover)
		}
	}
	if now, _ := v.CaptureBailianASRCredentials(); now.Done != b.Done {
		s.liveBreaker.Reset("bailian")
	}
	return changed
}

func (s *Server) refreshLocal(ctx context.Context, force bool) {
	s.localMu.Lock()
	defer s.localMu.Unlock()
	if !force && time.Since(s.lastProbe) < 30*time.Second {
		return
	}
	cfg := s.deps.Vault.Settings()
	info := llm.ProbeLocal(ctx, cfg)
	if ctx.Err() == nil {
		s.deps.Vault.SetLocal(cfg, info)
		s.lastProbe = time.Now()
	}
}

type effectiveModel struct {
	Provider   string `json:"provider"`
	Capability string `json:"capability"`
	Model      string `json:"model"`
	Source     string `json:"source"`
}

func effectiveModels(cfg secrets.Settings, health []llm.RouteHealth) []effectiveModel {
	models := make([]effectiveModel, 0, len(health))
	for _, route := range health {
		if route.Model == "" {
			continue
		}
		source := "default"
		var configured, envName string
		switch route.Provider {
		case "deepseek":
			configured = cfg.DeepSeekChatModel
			if route.Capability == "reasoning" {
				configured = cfg.DeepSeekReasonerModel
			}
		case "siliconflow":
			configured = cfg.SiliconFlowChatModel
			if route.Capability == "ocr" {
				configured, envName = cfg.SiliconFlowOCRModel, "LECTURE_LENS_SILICONFLOW_OCR_MODEL"
			}
		case "qwen":
			configured = cfg.DashScopeChatModel
			if route.Capability == "ocr" {
				configured, envName = cfg.DashScopeOCRModel, "LECTURE_LENS_VISION_MODEL"
			}
		case "custom":
			configured = cfg.CustomLLMModel
		case "ollama", "lmstudio":
			configured = cfg.LocalLLMModel
			source = "detected"
		}
		if route.Capability == "embedding" || route.Capability == "rerank" {
			source = "resolved"
			configured = ""
		}
		if configured == route.Model {
			source = "override"
		} else if envName != "" && os.Getenv(envName) == route.Model {
			source = "environment"
		}
		models = append(models, effectiveModel{route.Provider, route.Capability, route.Model, source})
	}
	return models
}
