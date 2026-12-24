package secrets

import (
	"cmp"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
)

var reSecretValue = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:sk|ds)-[A-Za-z0-9_\-]{8,}`)

var ErrChatCredentialsChanged = errors.New("chat credentials changed during the request")
var ErrEmbeddingCredentialsChanged = errors.New("embedding credentials changed during the request")
var ErrOCRCredentialsChanged = errors.New("OCR credentials changed during the request")
var ErrASRCredentialsChanged = errors.New("ASR credentials changed during the request")
var ErrBailianASRCredentialsChanged = errors.New("Bailian ASR credentials changed during the session")

var reBailianWorkspace = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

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
	ProviderBailianASR  Provider = "bailian_asr"
	ProviderEmbedding   Provider = "embedding"
	ProviderCanvasToken Provider = "canvas_token"
)

const (
	DefaultDeepSeekChatModel         = "deepseek-flash"
	DefaultDeepSeekReasonerModel     = "deepseek-v4-pro"
	DefaultDeepSeekBaseURL           = "https://api.deepseek.com"
	DefaultSiliconFlowBaseURL        = "https://api.siliconflow.cn/v1"
	DefaultSiliconFlowChatModel      = "deepseek-ai/DeepSeek-V4.1-Flash"
	DefaultSiliconFlowOCRModel       = "deepseek-ai/DeepSeek-OCR"
	DefaultSiliconFlowEmbeddingModel = "BAAI/bge-m3"
	DefaultDashScopeBaseURL          = "https://dashscope.aliyuncs.com/compatible-mode/v1"
	DefaultDashScopeChatModel        = "deepseek-v4.1-flash"
	DefaultDashScopeOCRModel         = "qwen-vl-plus"
	DefaultEmbeddingBaseURL          = DefaultDashScopeBaseURL
	DefaultEmbeddingModel            = "text-embedding-v3"
	DefaultBailianASRRegion          = "cn-beijing"
)

type RouteTarget struct {
	Provider string `json:"provider"` // deepseek | siliconflow | qwen | embedding
	Label    string `json:"label"`
	BaseURL  string `json:"base_url"`
	APIKey   string `json:"-"`
	Model    string `json:"model"`
	Thinking bool   `json:"-"`
	NumCtx   int    `json:"-"`
}

type Status struct {
	CustomLLM                bool     `json:"custom_llm"`
	SiliconFlowReuseDisabled bool     `json:"siliconflow_reuse_disabled"`
	BailianASRReuseDisabled  bool     `json:"bailian_asr_reuse_disabled"`
	BailianASRReusingVision  bool     `json:"bailian_asr_reusing_vision"`
	DeepSeek                 bool     `json:"deepseek"`
	SiliconFlow              bool     `json:"siliconflow"`
	Vision                   bool     `json:"vision"`
	CloudASR                 bool     `json:"cloud_asr"`
	BailianASRConfigured     bool     `json:"bailian_asr_configured"`
	BailianASRWorkspace      string   `json:"bailian_asr_workspace"`
	BailianASRRegion         string   `json:"bailian_asr_region"`
	Embedding                bool     `json:"embedding"`
	EmbeddingViaQwen         bool     `json:"embedding_via_qwen"`
	EmbeddingViaSiliconFlow  bool     `json:"embedding_via_siliconflow"`
	CanvasToken              bool     `json:"canvas_token"`
	EmbeddingBaseURL         string   `json:"embedding_base_url"`
	EmbeddingModel           string   `json:"embedding_model"`
	CanvasBaseURL            string   `json:"canvas_base_url"`
	ChatChain                []string `json:"chat_chain"`
	OCRChain                 []string `json:"ocr_chain"`
	EmbeddingChain           []string `json:"embedding_chain"`
}

// Vault keeps API keys strictly in memory for the current Go Core session.
// Keys are never persisted to SQLite, logs, or echoed back over HTTP.
type Vault struct {
	deepSeekBaseURL                       string
	sfReuseDisabled, bailianReuseDisabled bool
	rankDone                              chan struct{}
	systemProxies                         map[string]string
	settings                              Settings
	local                                 LocalInfo
	asrDone                               chan struct{}
	mu                                    sync.RWMutex
	keys                                  map[Provider]string
	chatRevision                          uint64
	embeddingRevision                     uint64
	ocrRevision                           uint64
	asrRevision                           uint64
	bailianASRRevision                    uint64
	bailianASRDone                        chan struct{}
	bailianASRWorkspace                   string
	bailianASRRegion                      string
	embeddingBaseURL                      string
	embeddingModel                        string
	canvasBaseURL                         string
}

// Patch distinguishes omitted fields from explicit deletion by an empty value.
type Patch struct {
	SiliconFlowReuseDisabled *bool             `json:"siliconflow_reuse_disabled"`
	BailianASRReuseDisabled  *bool             `json:"bailian_asr_reuse_disabled"`
	SystemProxies            map[string]string `json:"system_proxies"`
	CustomLLMAPIKey          *string           `json:"custom_llm_api_key"`
	DeepSeekChatModel        *string           `json:"deepseek_chat_model"`
	DeepSeekReasonerModel    *string           `json:"deepseek_reasoner_model"`
	DeepSeekOCRModel         *string           `json:"deepseek_ocr_model"`
	SiliconFlowChatModel     *string           `json:"siliconflow_chat_model"`
	SiliconFlowOCRModel      *string           `json:"siliconflow_ocr_model"`
	DashScopeChatModel       *string           `json:"dashscope_chat_model"`
	DashScopeOCRModel        *string           `json:"dashscope_ocr_model"`
	CustomLLMBaseURL         *string           `json:"custom_llm_base_url"`
	CustomLLMModel           *string           `json:"custom_llm_model"`
	LocalLLMBaseURL          *string           `json:"local_llm_base_url"`
	LocalLLMModel            *string           `json:"local_llm_model"`
	ProxyMode                *string           `json:"proxy_mode"`
	ProxyURL                 *string           `json:"proxy_url"`
	LocalLLMEnabled          *bool             `json:"local_llm_enabled"`
	LocalLLMNumCtx           *int              `json:"local_llm_num_ctx"`
	RerankEnabled            *bool             `json:"rerank_enabled"`
	DeepSeek                 *string           `json:"deepseek"`
	SiliconFlow              *string           `json:"siliconflow"`
	Vision                   *string           `json:"vision"`
	CloudASR                 *string           `json:"cloud_asr"`
	BailianASR               *string           `json:"bailian_asr"`
	BailianASRWorkspace      *string           `json:"bailian_asr_workspace"`
	BailianASRRegion         *string           `json:"bailian_asr_region"`
	Embedding                *string           `json:"embedding"`
	EmbeddingBaseURL         *string           `json:"embedding_base_url"`
	EmbeddingModel           *string           `json:"embedding_model"`
	CanvasToken              *string           `json:"canvas_token"`
	CanvasBaseURL            *string           `json:"canvas_base_url"`
}

func NewVault() *Vault {
	return &Vault{deepSeekBaseURL: DefaultDeepSeekBaseURL, rankDone: make(chan struct{}), settings: Settings{RerankEnabled: true, LocalLLMEnabled: true, LocalLLMNumCtx: 8192, ProxyMode: "follow_system"}, asrDone: make(chan struct{}),
		keys:             make(map[Provider]string),
		bailianASRDone:   make(chan struct{}),
		bailianASRRegion: DefaultBailianASRRegion,
		embeddingBaseURL: DefaultEmbeddingBaseURL,
		embeddingModel:   DefaultEmbeddingModel,
	}
}

func (v *Vault) Set(provider Provider, value string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	previous := v.credentialStateLocked()
	v.setLocked(provider, value)
	v.updateReuseLocked(provider, value)
	v.trackCredentialChangesLocked(previous)
}

func (v *Vault) setLocked(provider Provider, value string) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		delete(v.keys, provider)
		return
	}
	v.keys[provider] = trimmed
}

func (v *Vault) updateReuseLocked(provider Provider, value string) {
	switch provider {
	case ProviderSiliconFlow:
		v.sfReuseDisabled = strings.TrimSpace(value) == ""
	case ProviderBailianASR:
		v.bailianReuseDisabled = strings.TrimSpace(value) == ""
	case ProviderVision:
		v.bailianReuseDisabled = false
	case ProviderEmbedding:
		v.sfReuseDisabled = false
	}
}

// Apply updates keys and their associated endpoints together. Identical
// strings supplied for independent capabilities have independent lifetimes.
func (v *Vault) Apply(patch Patch) (status Status, cloudASRChanged bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if patch.Validate() != nil {
		return v.statusLocked(), false
	}
	previous := v.credentialStateLocked()
	// A destination change never silently transfers the old key.
	if patch.CustomLLMBaseURL != nil && *patch.CustomLLMBaseURL != v.settings.CustomLLMBaseURL && patch.CustomLLMAPIKey == nil {
		delete(v.keys, ProviderCustom)
	}
	v.applyRouting(patch)
	updates := []struct {
		provider Provider
		value    *string
	}{
		{ProviderDeepSeek, patch.DeepSeek}, {ProviderSiliconFlow, patch.SiliconFlow},
		{ProviderVision, patch.Vision}, {ProviderCloudASR, patch.CloudASR},
		{ProviderBailianASR, patch.BailianASR}, {ProviderCustom, patch.CustomLLMAPIKey},
		{ProviderEmbedding, patch.Embedding}, {ProviderCanvasToken, patch.CanvasToken},
	}
	// Legacy complete snapshots include empty override fields for all providers.
	// Partial requests can revoke an alias without destroying its source.
	for _, item := range updates {
		if item.value != nil {
			v.setLocked(item.provider, *item.value)
		}
	}
	if patch.Vision != nil {
		v.bailianReuseDisabled = false
	}
	if patch.Embedding != nil {
		v.sfReuseDisabled = false
	}
	if patch.BailianASR != nil && patch.Vision == nil {
		v.updateReuseLocked(ProviderBailianASR, *patch.BailianASR)
	}
	if patch.SiliconFlow != nil && patch.Embedding == nil {
		v.updateReuseLocked(ProviderSiliconFlow, *patch.SiliconFlow)
	}
	if patch.BailianASRReuseDisabled != nil {
		v.bailianReuseDisabled = *patch.BailianASRReuseDisabled
	}
	if patch.SiliconFlowReuseDisabled != nil {
		v.sfReuseDisabled = *patch.SiliconFlowReuseDisabled
	}
	if patch.EmbeddingBaseURL != nil && !LooksLikeSecret(*patch.EmbeddingBaseURL) {
		next := strings.TrimRight(strings.TrimSpace(*patch.EmbeddingBaseURL), "/")
		if next == "" {
			next = DefaultEmbeddingBaseURL
		}
		if next != v.embeddingBaseURL && patch.Embedding == nil {
			delete(v.keys, ProviderEmbedding)
		}
		v.embeddingBaseURL = next
		if v.embeddingBaseURL == "" {
			v.embeddingBaseURL = DefaultEmbeddingBaseURL
		}
		v.embeddingModel = ""
	}
	if patch.EmbeddingModel != nil && !LooksLikeSecret(*patch.EmbeddingModel) {
		v.embeddingModel = strings.TrimSpace(*patch.EmbeddingModel)
	}
	if v.embeddingModel == "" {
		v.embeddingModel = DefaultEmbeddingModel
		if isVendorBase(v.embeddingBaseURL, DefaultSiliconFlowBaseURL) {
			v.embeddingModel = DefaultSiliconFlowEmbeddingModel
		}
	}
	if patch.CanvasBaseURL != nil && !LooksLikeSecret(*patch.CanvasBaseURL) {
		v.canvasBaseURL = strings.TrimRight(strings.TrimSpace(*patch.CanvasBaseURL), "/")
	}
	if patch.BailianASRWorkspace != nil {
		workspace := strings.TrimSpace(*patch.BailianASRWorkspace)
		if workspace == "" || reBailianWorkspace.MatchString(workspace) && !LooksLikeSecret(workspace) {
			v.bailianASRWorkspace = workspace
		}
	}
	if patch.BailianASRRegion != nil {
		region := strings.TrimSpace(*patch.BailianASRRegion)
		if region == "" {
			region = DefaultBailianASRRegion
		}
		if region == DefaultBailianASRRegion || region == "ap-southeast-1" {
			v.bailianASRRegion = region
		}
	}
	v.trackCredentialChangesLocked(previous)
	return v.statusLocked(), v.keys[ProviderCloudASR] != "" && v.keys[ProviderCloudASR] != previous.asr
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
	previous := v.credentialStateLocked()
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if b != "" && !LooksLikeSecret(b) {
		v.embeddingBaseURL = b
	} else if v.embeddingBaseURL == "" || LooksLikeSecret(v.embeddingBaseURL) {
		v.embeddingBaseURL = DefaultEmbeddingBaseURL
	}
	m := strings.TrimSpace(model)
	isSF := isVendorBase(v.embeddingBaseURL, DefaultSiliconFlowBaseURL)
	if m != "" && !LooksLikeSecret(m) {
		v.embeddingModel = m
	} else if v.embeddingModel == "" || LooksLikeSecret(v.embeddingModel) || (isSF && strings.EqualFold(v.embeddingModel, DefaultEmbeddingModel)) {
		if isSF {
			v.embeddingModel = DefaultSiliconFlowEmbeddingModel
		} else {
			v.embeddingModel = DefaultEmbeddingModel
		}
	}
	v.trackCredentialChangesLocked(previous)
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

func (v *Vault) CanvasConnection() (baseURL, token string) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.canvasBaseURL, v.keys[ProviderCanvasToken]
}

func (v *Vault) siliconFlowKeyLocked() string {
	if k := v.keys[ProviderSiliconFlow]; k != "" {
		return k
	}
	// Seamless compatibility: if user placed their SiliconFlow key into the dedicated embedding field.
	if !v.sfReuseDisabled && isVendorBase(v.embeddingBaseURL, DefaultSiliconFlowBaseURL) {
		if k := v.keys[ProviderEmbedding]; k != "" {
			return k
		}
	}
	return ""
}

func (v *Vault) CaptureRerankerKeys() (string, string, <-chan struct{}) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if !v.settings.RerankEnabled {
		return "", "", v.rankDone
	}
	return v.siliconFlowKeyLocked(), v.keys[ProviderVision], v.rankDone
}

func (v *Vault) ResolveSiliconFlowKey() (string, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	k := v.siliconFlowKeyLocked()
	return k, k != ""
}

// ResolveChatChain orders presets, the custom gateway, then a detected loopback model.
func (v *Vault) ResolveChatChain(requestedModel string) []RouteTarget {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.chatChainLocked(requestedModel)
}

func (v *Vault) chatChainLocked(requestedModel string) []RouteTarget {
	reqModel := strings.TrimSpace(requestedModel)
	if reqModel == "" {
		reqModel = "deepseek-chat"
	}
	lower := strings.ToLower(reqModel)
	isReasoner := strings.Contains(lower, "reasoner") || strings.Contains(lower, "r1")

	cfg := v.settings
	// Logical roles select defaults only for the official service. An
	// explicitly saved model (even one equal to a role name) wins below.
	if v.deepSeekBaseURL == DefaultDeepSeekBaseURL {
		switch reqModel {
		case "deepseek-chat":
			reqModel = DefaultDeepSeekChatModel
		case "deepseek-reasoner":
			reqModel = DefaultDeepSeekReasonerModel
		}
	}
	if isReasoner {
		reqModel = cmp.Or(cfg.DeepSeekReasonerModel, reqModel)
	} else {
		reqModel = cmp.Or(cfg.DeepSeekChatModel, reqModel)
	}
	chain := make([]RouteTarget, 0, 5)
	if k := v.keys[ProviderDeepSeek]; k != "" {
		chain = append(chain, RouteTarget{
			Provider: "deepseek",
			Label:    "DeepSeek 官方",
			BaseURL:  v.deepSeekBaseURL,
			APIKey:   k,
			Model:    reqModel,
		})
	}
	if sfKey := v.siliconFlowKeyLocked(); sfKey != "" {
		target := RouteTarget{
			Provider: "siliconflow",
			Label:    "硅基流动 SiliconFlow",
			BaseURL:  DefaultSiliconFlowBaseURL,
			APIKey:   sfKey,
			Model:    cmp.Or(cfg.SiliconFlowChatModel, DefaultSiliconFlowChatModel),
		}
		if isReasoner && target.Model == DefaultSiliconFlowChatModel {
			reasoning := target
			reasoning.Thinking = true
			chain = append(chain, reasoning)
			target.Label += " (快速回退)"
		}
		chain = append(chain, target)
	}
	if dsKey := v.keys[ProviderVision]; dsKey != "" {
		chain = append(chain, RouteTarget{
			Provider: "qwen",
			Label:    "阿里云百炼 DashScope",
			BaseURL:  DefaultDashScopeBaseURL,
			APIKey:   dsKey,
			Model:    cmp.Or(cfg.DashScopeChatModel, DefaultDashScopeChatModel),
		})
	}
	if k := v.keys[ProviderCustom]; k != "" && cfg.CustomLLMBaseURL != "" && cfg.CustomLLMModel != "" {
		chain = append(chain, RouteTarget{Provider: "custom", Label: "兼容网关", BaseURL: cfg.CustomLLMBaseURL, APIKey: k, Model: cfg.CustomLLMModel})
	}
	if m := v.local.ChatModel(cfg.LocalLLMModel); cfg.LocalLLMEnabled && m != "" {
		// Legacy callers use a nonempty key as an availability flag. Never send it.
		chain = append(chain, RouteTarget{Provider: v.local.Runtime, Label: "本地模型（简化单步）", BaseURL: v.local.BaseURL, Model: m, APIKey: "local", NumCtx: cfg.LocalLLMNumCtx})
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

type OCRCredentials struct {
	DeepSeekModel, SiliconFlowModel, DashScopeModel string
	DeepSeek                                        string `json:"-"`
	SiliconFlow                                     string `json:"-"`
	Vision                                          string `json:"-"`
}

func (v *Vault) ocrCredentialsLocked() OCRCredentials {
	if v.siliconFlowKeyLocked() == "" && v.keys[ProviderVision] == "" {
		return OCRCredentials{}
	}
	return OCRCredentials{SiliconFlowModel: v.settings.SiliconFlowOCRModel, DashScopeModel: v.settings.DashScopeOCRModel,
		SiliconFlow: v.siliconFlowKeyLocked(), Vision: v.keys[ProviderVision],
	}
}

type BailianASRCredentials struct {
	ReusingVision bool
	APIKey        string `json:"-"`
	Workspace     string
	Region        string
	// Done closes as soon as the snapshot is superseded by a key or endpoint change.
	Done <-chan struct{} `json:"-"`
}

func (c BailianASRCredentials) Configured() bool {
	return c.APIKey != "" && c.Workspace != ""
}

func (v *Vault) bailianASRCredentialsLocked() BailianASRCredentials {
	key, workspace := v.keys[ProviderBailianASR], v.bailianASRWorkspace
	inherited := key == "" && !v.bailianReuseDisabled && v.keys[ProviderVision] != ""
	if inherited {
		key = v.keys[ProviderVision]
		workspace = cmp.Or(workspace, "default")
	}
	return BailianASRCredentials{
		ReusingVision: inherited, APIKey: key, Workspace: workspace,
		Region: v.bailianASRRegion, Done: v.bailianASRDone,
	}
}

type credentialState struct {
	rerank                     bool
	chat, reasoning, embedding []RouteTarget
	ocr                        OCRCredentials
	asr                        string
	bailianASR                 BailianASRCredentials
}

func (v *Vault) credentialStateLocked() credentialState {
	return credentialState{rerank: v.settings.RerankEnabled,
		chat: v.chatChainLocked("deepseek-chat"), reasoning: v.chatChainLocked("deepseek-reasoner"), embedding: v.embeddingChainLocked(),
		ocr: v.ocrCredentialsLocked(), asr: v.keys[ProviderCloudASR],
		bailianASR: v.bailianASRCredentialsLocked(),
	}
}

func (v *Vault) trackCredentialChangesLocked(previous credentialState) {
	if !slices.Equal(previous.reasoning, v.chatChainLocked("deepseek-reasoner")) || !slices.Equal(previous.chat, v.chatChainLocked("deepseek-chat")) {
		v.chatRevision++
	}
	if !slices.Equal(previous.embedding, v.embeddingChainLocked()) {
		v.embeddingRevision++
	}
	ocr := v.ocrCredentialsLocked()
	if previous.rerank != v.settings.RerankEnabled || previous.ocr.SiliconFlow != ocr.SiliconFlow || previous.ocr.Vision != ocr.Vision {
		close(v.rankDone)
		v.rankDone = make(chan struct{})
	}
	if previous.ocr != ocr {
		v.ocrRevision++
	}
	if previous.asr != v.keys[ProviderCloudASR] {
		v.asrRevision++
		close(v.asrDone)
		v.asrDone = make(chan struct{})
	}
	if previous.bailianASR != v.bailianASRCredentialsLocked() {
		v.bailianASRRevision++
		close(v.bailianASRDone)
		v.bailianASRDone = make(chan struct{})
	}
}

// These snapshots guard just the involved capability. A removed and then
// re-added key still invalidates a result from the earlier request.
func (v *Vault) CaptureOCRCredentials() (OCRCredentials, func(func() error) error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	credentials := v.ocrCredentialsLocked()
	if credentials == (OCRCredentials{}) {
		return credentials, nil
	}
	return credentials, v.guardRevisionLocked(&v.ocrRevision, ErrOCRCredentialsChanged)
}

func (v *Vault) CaptureCloudASRCredential() (string, func(func() error) error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	key := v.keys[ProviderCloudASR]
	if key == "" {
		return "", nil
	}
	return key, v.guardRevisionLocked(&v.asrRevision, ErrASRCredentialsChanged)
}

func (v *Vault) CaptureBailianASRCredentials() (BailianASRCredentials, func(func() error) error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	credentials := v.bailianASRCredentialsLocked()
	if !credentials.Configured() {
		return credentials, nil
	}
	return credentials, v.guardRevisionLocked(&v.bailianASRRevision, ErrBailianASRCredentialsChanged)
}

func (v *Vault) CaptureEmbeddingCredentials() ([]RouteTarget, func(func() error) error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.embeddingChainLocked(), v.guardRevisionLocked(&v.embeddingRevision, ErrEmbeddingCredentialsChanged)
}

func (v *Vault) guardRevisionLocked(revision *uint64, changed error) func(func() error) error {
	captured := *revision
	return func(commit func() error) error {
		v.mu.RLock()
		defer v.mu.RUnlock()
		if *revision != captured {
			return changed
		}
		return commit()
	}
}

// CaptureChatCredential binds a result commit to the current effective chat chain.
// The returned guard holds the read lock only while committing, after network work.
func (v *Vault) CaptureChatCredential() (string, func(commit func() error) error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	chain := v.chatChainLocked("deepseek-chat")
	if len(chain) == 0 {
		return "", nil
	}
	return chain[0].APIKey, v.credentialGuardLocked(false)
}

// CaptureRetrievalCredentials takes one snapshot for paths that may use both
// chat and embedding providers. Either chain changing invalidates the request.
func (v *Vault) CaptureRetrievalCredentials() (chatKey string, embedding RouteTarget, guard func(func() error) error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if chain := v.chatChainLocked("deepseek-chat"); len(chain) != 0 {
		chatKey = chain[0].APIKey
	}
	if chain := v.embeddingChainLocked(); len(chain) != 0 {
		embedding = chain[0]
	}
	return chatKey, embedding, v.credentialGuardLocked(true)
}

func (v *Vault) credentialGuardLocked(includeEmbedding bool) func(func() error) error {
	chatRevision, embeddingRevision := v.chatRevision, v.embeddingRevision
	return func(commit func() error) error {
		v.mu.RLock()
		defer v.mu.RUnlock()
		if v.chatRevision != chatRevision {
			return ErrChatCredentialsChanged
		}
		if includeEmbedding && v.embeddingRevision != embeddingRevision {
			return ErrEmbeddingCredentialsChanged
		}
		return commit()
	}
}

func isVendorBase(base, official string) bool {
	return strings.EqualFold(strings.TrimSuffix(strings.TrimRight(base, "/"), "/embeddings"), official)
}
func detectEmbeddingProvider(baseURL string) (string, string) {
	low := strings.ToLower(baseURL)
	switch {
	case isVendorBase(low, DefaultSiliconFlowBaseURL):
		return "siliconflow", "硅基流动 SiliconFlow"
	case isVendorBase(low, DefaultDashScopeBaseURL):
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
	return v.embeddingChainLocked()
}

func (v *Vault) embeddingChainLocked() []RouteTarget {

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
	case isVendorBase(lowBase, DefaultSiliconFlowBaseURL) && sfKey != "":
		m := model
		if m == DefaultEmbeddingModel {
			m = DefaultSiliconFlowEmbeddingModel
		}
		appendTarget(RouteTarget{Provider: "siliconflow", Label: "硅基流动 SiliconFlow", BaseURL: baseURL, APIKey: sfKey, Model: m})
	case sfKey != "" && (isVendorBase(lowBase, DefaultDashScopeBaseURL) && qwenKey == ""):
		appendTarget(RouteTarget{
			Provider: "siliconflow", Label: "硅基流动 SiliconFlow",
			BaseURL: DefaultSiliconFlowBaseURL, APIKey: sfKey, Model: DefaultSiliconFlowEmbeddingModel,
		})
	case isVendorBase(lowBase, DefaultDashScopeBaseURL) && qwenKey != "":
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
	v.mu.RLock()
	defer v.mu.RUnlock()
	chain := v.embeddingChainLocked()
	if len(chain) > 0 {
		return chain[0].APIKey, chain[0].BaseURL, chain[0].Model, true
	}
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
	defer v.mu.RUnlock()
	return v.statusLocked()
}

func (v *Vault) statusLocked() Status {
	hasDS := v.keys[ProviderDeepSeek] != ""
	hasSF := v.siliconFlowKeyLocked() != ""
	hasQwen := v.keys[ProviderVision] != ""
	hasASR := v.keys[ProviderCloudASR] != ""
	hasCanvas := v.keys[ProviderCanvasToken] != ""
	hasDedEmbed := v.keys[ProviderEmbedding] != ""
	baseURL := v.embeddingBaseURL
	model := v.embeddingModel
	canvasURL := v.canvasBaseURL
	chatTargets := v.chatChainLocked("deepseek-chat")
	chatChain := make([]string, 0, len(chatTargets))
	for _, t := range chatTargets {
		chatChain = append(chatChain, t.Provider)
	}

	ocrChain := make([]string, 0, 3)
	if hasSF {
		ocrChain = append(ocrChain, "siliconflow")
	}
	if hasQwen {
		ocrChain = append(ocrChain, "qwen")
	}

	embTargets := v.embeddingChainLocked()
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

	bailian := v.bailianASRCredentialsLocked()
	return Status{
		CustomLLM:                v.keys[ProviderCustom] != "",
		BailianASRReusingVision:  bailian.ReusingVision,
		SiliconFlowReuseDisabled: v.sfReuseDisabled,
		BailianASRReuseDisabled:  v.bailianReuseDisabled,
		DeepSeek:                 hasDS,
		SiliconFlow:              hasSF,
		Vision:                   hasQwen,
		CloudASR:                 hasASR,
		BailianASRConfigured:     bailian.Configured(),
		BailianASRWorkspace:      bailian.Workspace,
		BailianASRRegion:         v.bailianASRRegion,
		Embedding:                len(embTargets) > 0,
		EmbeddingViaQwen:         viaQwen,
		EmbeddingViaSiliconFlow:  viaSF,
		CanvasToken:              hasCanvas,
		EmbeddingBaseURL:         baseURL,
		EmbeddingModel:           model,
		CanvasBaseURL:            canvasURL,
		ChatChain:                chatChain,
		OCRChain:                 ocrChain,
		EmbeddingChain:           embChain,
	}
}

// CustomConnection captures the endpoint and key under the same read lock.
func (v *Vault) CustomConnection() (base, model, key string) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.settings.CustomLLMBaseURL, v.settings.CustomLLMModel, v.keys[ProviderCustom]
}
