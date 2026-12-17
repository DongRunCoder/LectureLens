package secrets

import (
	"strings"
	"sync"
)

type Provider string

const (
	ProviderDeepSeek    Provider = "deepseek"
	ProviderVision      Provider = "vision"
	ProviderCloudASR    Provider = "cloud_asr"
	ProviderEmbedding   Provider = "embedding"
	ProviderCanvasToken Provider = "canvas_token"
)

const (
	DefaultEmbeddingBaseURL = "https://dashscope.aliyuncs.com/compatible-mode/v1"
	DefaultEmbeddingModel   = "text-embedding-v3"
)

type Status struct {
	DeepSeek         bool   `json:"deepseek"`
	Vision           bool   `json:"vision"`
	CloudASR         bool   `json:"cloud_asr"`
	Embedding        bool   `json:"embedding"`
	EmbeddingViaQwen bool   `json:"embedding_via_qwen"`
	CanvasToken      bool   `json:"canvas_token"`
	EmbeddingBaseURL string `json:"embedding_base_url"`
	EmbeddingModel   string `json:"embedding_model"`
	CanvasBaseURL    string `json:"canvas_base_url"`
}

// Vault keeps API keys strictly in memory for the current Go Core session.
// Keys are never persisted to SQLite, logs, or echoed back over HTTP.
type Vault struct {
	mu               sync.RWMutex
	keys             map[Provider]string
	embeddingBaseURL string
	embeddingModel   string
	canvasBaseURL    string
}

func NewVault() *Vault {
	return &Vault{
		keys:             make(map[Provider]string),
		embeddingBaseURL: DefaultEmbeddingBaseURL,
		embeddingModel:   DefaultEmbeddingModel,
	}
}

func (v *Vault) Set(provider Provider, value string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		delete(v.keys, provider)
		return
	}
	v.keys[provider] = trimmed
}

func (v *Vault) Get(provider Provider) (string, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	val, ok := v.keys[provider]
	return val, ok && val != ""
}

func (v *Vault) SetEmbeddingEndpoint(baseURL, model string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if b := strings.TrimRight(strings.TrimSpace(baseURL), "/"); b != "" {
		v.embeddingBaseURL = b
	} else {
		v.embeddingBaseURL = DefaultEmbeddingBaseURL
	}
	if m := strings.TrimSpace(model); m != "" {
		v.embeddingModel = m
	} else {
		v.embeddingModel = DefaultEmbeddingModel
	}
}

func (v *Vault) SetCanvasBaseURL(baseURL string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.canvasBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
}

func (v *Vault) GetCanvasBaseURL() string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.canvasBaseURL
}

// ResolveEmbeddingConfig returns the active API key, base URL, model, and whether a key is available.
// If a dedicated embedding key is absent and the endpoint is DashScope, it seamlessly reuses the Qwen/Vision key.
func (v *Vault) ResolveEmbeddingConfig() (apiKey, baseURL, model string, ok bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	baseURL = v.embeddingBaseURL
	if baseURL == "" {
		baseURL = DefaultEmbeddingBaseURL
	}
	model = v.embeddingModel
	if model == "" {
		model = DefaultEmbeddingModel
	}
	if k := v.keys[ProviderEmbedding]; k != "" {
		return k, baseURL, model, true
	}
	if strings.Contains(strings.ToLower(baseURL), "dashscope") {
		if k := v.keys[ProviderVision]; k != "" {
			return k, baseURL, model, true
		}
	}
	return "", baseURL, model, false
}

func (v *Vault) Status() Status {
	v.mu.RLock()
	defer v.mu.RUnlock()
	hasEmbed := v.keys[ProviderEmbedding] != ""
	viaQwen := !hasEmbed && strings.Contains(strings.ToLower(v.embeddingBaseURL), "dashscope") && v.keys[ProviderVision] != ""
	return Status{
		DeepSeek:         v.keys[ProviderDeepSeek] != "",
		Vision:           v.keys[ProviderVision] != "",
		CloudASR:         v.keys[ProviderCloudASR] != "",
		Embedding:        hasEmbed || viaQwen,
		EmbeddingViaQwen: viaQwen,
		CanvasToken:      v.keys[ProviderCanvasToken] != "",
		EmbeddingBaseURL: v.embeddingBaseURL,
		EmbeddingModel:   v.embeddingModel,
		CanvasBaseURL:    v.canvasBaseURL,
	}
}
