package secrets

import (
	"regexp"
	"strings"
	"sync"
)

var reSecretValue = regexp.MustCompile(`(?i)^(?:sk|ds)-[A-Za-z0-9_\-]{8,}$`)

// LooksLikeSecret detects API keys accidentally pasted into non-secret fields (such as model name or base URL).
func LooksLikeSecret(val string) bool {
	s := strings.TrimSpace(val)
	if s == "" {
		return false
	}
	return reSecretValue.MatchString(s) || strings.HasPrefix(strings.ToLower(s), "bearer ")
}

type Provider string

const (
	ProviderDeepSeek    Provider = "deepseek"
	ProviderSiliconFlow Provider = "siliconflow"
	ProviderVision      Provider = "vision"
	ProviderCloudASR    Provider = "cloud_asr"
	ProviderEmbedding   Provider = "embedding"
	ProviderCanvasToken Provider = "canvas_token"
)

const (
	DefaultDeepSeekBaseURL           = "https://api.deepseek.com"
	DefaultSiliconFlowBaseURL        = "https://api.siliconflow.cn/v1"
	DefaultSiliconFlowChatModel      = "deepseek-ai/DeepSeek-V3"
	DefaultSiliconFlowReasonerModel  = "deepseek-ai/DeepSeek-R1"
	DefaultSiliconFlowOCRModel       = "deepseek-ai/DeepSeek-OCR"
	DefaultSiliconFlowEmbeddingModel = "BAAI/bge-m3"
	DefaultDashScopeBaseURL          = "https://dashscope.aliyuncs.com/compatible-mode/v1"
	DefaultDashScopeChatModel        = "deepseek-v3"
	DefaultDashScopeReasonerModel    = "deepseek-r1"
	DefaultDashScopeOCRModel         = "qwen-vl-plus"
	DefaultEmbeddingBaseURL          = DefaultDashScopeBaseURL
	DefaultEmbeddingModel            = "text-embedding-v3"
)

type RouteTarget struct {
	Provider string `json:"provider"` // deepseek | siliconflow | qwen | embedding
	Label    string `json:"label"`
	BaseURL  string `json:"base_url"`
	APIKey   string `json:"-"`
	Model    string `json:"model"`
}

type Status struct {
	DeepSeek                bool     `json:"deepseek"`
	SiliconFlow             bool     `json:"siliconflow"`
	Vision                  bool     `json:"vision"`
	CloudASR                bool     `json:"cloud_asr"`
	Embedding               bool     `json:"embedding"`
	EmbeddingViaQwen        bool     `json:"embedding_via_qwen"`
	EmbeddingViaSiliconFlow bool     `json:"embedding_via_siliconflow"`
	CanvasToken             bool     `json:"canvas_token"`
	EmbeddingBaseURL        string   `json:"embedding_base_url"`
	EmbeddingModel          string   `json:"embedding_model"`
	CanvasBaseURL           string   `json:"canvas_base_url"`
	ChatChain               []string `json:"chat_chain"`
	OCRChain                []string `json:"ocr_chain"`
	EmbeddingChain          []string `json:"embedding_chain"`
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
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if b != "" && !LooksLikeSecret(b) {
		v.embeddingBaseURL = b
	} else if v.embeddingBaseURL == "" || LooksLikeSecret(v.embeddingBaseURL) {
		v.embeddingBaseURL = DefaultEmbeddingBaseURL
	}
	m := strings.TrimSpace(model)
	isSF := strings.Contains(strings.ToLower(v.embeddingBaseURL), "siliconflow")
	if m != "" && !LooksLikeSecret(m) {
		v.embeddingModel = m
	} else if v.embeddingModel == "" || LooksLikeSecret(v.embeddingModel) || (isSF && strings.EqualFold(v.embeddingModel, DefaultEmbeddingModel)) {
		if isSF {
			v.embeddingModel = DefaultSiliconFlowEmbeddingModel
		} else {
			v.embeddingModel = DefaultEmbeddingModel
		}
	}
}

func (v *Vault) SetCanvasBaseURL(baseURL string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if LooksLikeSecret(b) {
		return
	}
	v.canvasBaseURL = b
}

func (v *Vault) GetCanvasBaseURL() string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.canvasBaseURL
}

func (v *Vault) siliconFlowKeyLocked() string {
	if k := v.keys[ProviderSiliconFlow]; k != "" {
		return k
	}
	// Seamless compatibility: if user placed their SiliconFlow key into the dedicated embedding field.
	if strings.Contains(strings.ToLower(v.embeddingBaseURL), "siliconflow") {
		if k := v.keys[ProviderEmbedding]; k != "" {
			return k
		}
	}
	return ""
}

func (v *Vault) ResolveSiliconFlowKey() (string, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	k := v.siliconFlowKeyLocked()
	return k, k != ""
}

// ResolveChatChain returns ordered cloud chat/reasoning targets:
// Tier 1: DeepSeek Official -> Tier 2: SiliconFlow -> Tier 3: Alibaba Cloud DashScope (百炼).
func (v *Vault) ResolveChatChain(requestedModel string) []RouteTarget {
	v.mu.RLock()
	defer v.mu.RUnlock()
	reqModel := strings.TrimSpace(requestedModel)
	if reqModel == "" {
		reqModel = "deepseek-chat"
	}
	lower := strings.ToLower(reqModel)
	isReasoner := strings.Contains(lower, "reasoner") || strings.Contains(lower, "r1")

	chain := make([]RouteTarget, 0, 3)
	if k := v.keys[ProviderDeepSeek]; k != "" {
		chain = append(chain, RouteTarget{
			Provider: "deepseek",
			Label:    "DeepSeek 官方",
			BaseURL:  DefaultDeepSeekBaseURL,
			APIKey:   k,
			Model:    reqModel,
		})
	}
	if sfKey := v.siliconFlowKeyLocked(); sfKey != "" {
		if isReasoner {
			chain = append(chain,
				RouteTarget{
					Provider: "siliconflow",
					Label:    "硅基流动 SiliconFlow",
					BaseURL:  DefaultSiliconFlowBaseURL,
					APIKey:   sfKey,
					Model:    DefaultSiliconFlowReasonerModel,
				},
				RouteTarget{
					Provider: "siliconflow",
					Label:    "硅基流动 SiliconFlow (快速回退)",
					BaseURL:  DefaultSiliconFlowBaseURL,
					APIKey:   sfKey,
					Model:    DefaultSiliconFlowChatModel,
				},
			)
		} else {
			chain = append(chain, RouteTarget{
				Provider: "siliconflow",
				Label:    "硅基流动 SiliconFlow",
				BaseURL:  DefaultSiliconFlowBaseURL,
				APIKey:   sfKey,
				Model:    DefaultSiliconFlowChatModel,
			})
		}
	}
	if dsKey := v.keys[ProviderVision]; dsKey != "" {
		dsModel := DefaultDashScopeChatModel
		if isReasoner {
			dsModel = DefaultDashScopeReasonerModel
		}
		chain = append(chain, RouteTarget{
			Provider: "qwen",
			Label:    "阿里云百炼 DashScope",
			BaseURL:  DefaultDashScopeBaseURL,
			APIKey:   dsKey,
			Model:    dsModel,
		})
	}
	return chain
}

// ResolveChatKey returns the highest-priority available chat/reasoning API key across the 3-tier chain.
func (v *Vault) ResolveChatKey() (string, bool) {
	chain := v.ResolveChatChain("deepseek-chat")
	if len(chain) == 0 {
		return "", false
	}
	return chain[0].APIKey, true
}

func detectEmbeddingProvider(baseURL string) (string, string) {
	low := strings.ToLower(baseURL)
	switch {
	case strings.Contains(low, "siliconflow"):
		return "siliconflow", "硅基流动 SiliconFlow"
	case strings.Contains(low, "dashscope"):
		return "qwen", "阿里云百炼 DashScope"
	default:
		return "embedding", "自定义 Embedding 端点"
	}
}

// ResolveEmbeddingChain returns ordered cloud embedding targets:
// Primary configured endpoint (e.g. SiliconFlow) -> SiliconFlow fallback -> DashScope (百炼) fallback.
func (v *Vault) ResolveEmbeddingChain() []RouteTarget {
	v.mu.RLock()
	defer v.mu.RUnlock()

	baseURL := v.embeddingBaseURL
	if baseURL == "" {
		baseURL = DefaultEmbeddingBaseURL
	}
	model := v.embeddingModel
	if model == "" {
		model = DefaultEmbeddingModel
	}

	chain := make([]RouteTarget, 0, 3)
	seen := map[string]bool{}
	appendTarget := func(t RouteTarget) {
		sig := strings.ToLower(strings.TrimRight(t.BaseURL, "/") + "|" + t.Model)
		if t.APIKey == "" || seen[sig] {
			return
		}
		seen[sig] = true
		chain = append(chain, t)
	}

	sfKey := v.siliconFlowKeyLocked()
	qwenKey := v.keys[ProviderVision]
	embedKey := v.keys[ProviderEmbedding]
	lowBase := strings.ToLower(baseURL)

	// Tier 1: Explicit or active primary embedding endpoint.
	switch {
	case embedKey != "":
		prov, label := detectEmbeddingProvider(baseURL)
		appendTarget(RouteTarget{Provider: prov, Label: label, BaseURL: baseURL, APIKey: embedKey, Model: model})
	case strings.Contains(lowBase, "siliconflow") && sfKey != "":
		m := model
		if m == DefaultEmbeddingModel {
			m = DefaultSiliconFlowEmbeddingModel
		}
		appendTarget(RouteTarget{Provider: "siliconflow", Label: "硅基流动 SiliconFlow", BaseURL: baseURL, APIKey: sfKey, Model: m})
	case sfKey != "" && (strings.Contains(lowBase, "dashscope") && qwenKey == ""):
		appendTarget(RouteTarget{
			Provider: "siliconflow", Label: "硅基流动 SiliconFlow",
			BaseURL: DefaultSiliconFlowBaseURL, APIKey: sfKey, Model: DefaultSiliconFlowEmbeddingModel,
		})
	case strings.Contains(lowBase, "dashscope") && qwenKey != "":
		appendTarget(RouteTarget{Provider: "qwen", Label: "阿里云百炼 DashScope", BaseURL: baseURL, APIKey: qwenKey, Model: model})
	}

	// Tier 2: SiliconFlow failover if configured and not already Tier 1.
	if sfKey != "" {
		appendTarget(RouteTarget{
			Provider: "siliconflow", Label: "硅基流动 SiliconFlow",
			BaseURL: DefaultSiliconFlowBaseURL, APIKey: sfKey, Model: DefaultSiliconFlowEmbeddingModel,
		})
	}

	// Tier 3: Alibaba Cloud DashScope (百炼) final cloud failover.
	if qwenKey != "" {
		appendTarget(RouteTarget{
			Provider: "qwen", Label: "阿里云百炼 DashScope",
			BaseURL: DefaultDashScopeBaseURL, APIKey: qwenKey, Model: DefaultEmbeddingModel,
		})
	}

	return chain
}

// ResolveEmbeddingConfig returns the active primary embedding API key, base URL, model, and availability.
func (v *Vault) ResolveEmbeddingConfig() (apiKey, baseURL, model string, ok bool) {
	chain := v.ResolveEmbeddingChain()
	if len(chain) > 0 {
		return chain[0].APIKey, chain[0].BaseURL, chain[0].Model, true
	}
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
	return "", baseURL, model, false
}

func (v *Vault) Status() Status {
	v.mu.RLock()
	hasDS := v.keys[ProviderDeepSeek] != ""
	hasSF := v.siliconFlowKeyLocked() != ""
	hasQwen := v.keys[ProviderVision] != ""
	hasASR := v.keys[ProviderCloudASR] != ""
	hasCanvas := v.keys[ProviderCanvasToken] != ""
	hasDedEmbed := v.keys[ProviderEmbedding] != ""
	baseURL := v.embeddingBaseURL
	model := v.embeddingModel
	canvasURL := v.canvasBaseURL
	v.mu.RUnlock()

	chatTargets := v.ResolveChatChain("deepseek-chat")
	chatChain := make([]string, 0, len(chatTargets))
	for _, t := range chatTargets {
		chatChain = append(chatChain, t.Provider)
	}

	ocrChain := make([]string, 0, 3)
	if hasDS {
		ocrChain = append(ocrChain, "deepseek")
	}
	if hasSF {
		ocrChain = append(ocrChain, "siliconflow")
	}
	if hasQwen {
		ocrChain = append(ocrChain, "qwen")
	}

	embTargets := v.ResolveEmbeddingChain()
	embChain := make([]string, 0, len(embTargets))
	for _, t := range embTargets {
		embChain = append(embChain, t.Provider)
	}
	if len(embTargets) > 0 {
		baseURL = embTargets[0].BaseURL
		model = embTargets[0].Model
	}

	viaSF := !hasDedEmbed && len(embTargets) > 0 && embTargets[0].Provider == "siliconflow"
	viaQwen := !hasDedEmbed && len(embTargets) > 0 && embTargets[0].Provider == "qwen"

	return Status{
		DeepSeek:                hasDS,
		SiliconFlow:             hasSF,
		Vision:                  hasQwen,
		CloudASR:                hasASR,
		Embedding:               len(embTargets) > 0,
		EmbeddingViaQwen:        viaQwen,
		EmbeddingViaSiliconFlow: viaSF,
		CanvasToken:             hasCanvas,
		EmbeddingBaseURL:        baseURL,
		EmbeddingModel:          model,
		CanvasBaseURL:           canvasURL,
		ChatChain:               chatChain,
		OCRChain:                ocrChain,
		EmbeddingChain:          embChain,
	}
}
