package secrets

import (
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const ProviderCustom Provider = "custom"

type Settings struct {
	DeepSeekChatModel     string `json:"deepseek_chat_model"`
	DeepSeekReasonerModel string `json:"deepseek_reasoner_model"`
	DeepSeekOCRModel      string `json:"deepseek_ocr_model"`
	SiliconFlowChatModel  string `json:"siliconflow_chat_model"`
	SiliconFlowOCRModel   string `json:"siliconflow_ocr_model"`
	DashScopeChatModel    string `json:"dashscope_chat_model"`
	DashScopeOCRModel     string `json:"dashscope_ocr_model"`
	CustomLLMBaseURL      string `json:"custom_llm_base_url"`
	CustomLLMModel        string `json:"custom_llm_model"`
	LocalLLMBaseURL       string `json:"local_llm_base_url"`
	LocalLLMModel         string `json:"local_llm_model"`
	ProxyMode             string `json:"proxy_mode"`
	ProxyURL              string `json:"proxy_url"`
	LocalLLMEnabled       bool   `json:"local_llm_enabled"`
	LocalLLMNumCtx        int    `json:"local_llm_num_ctx"`
	RerankEnabled         bool   `json:"rerank_enabled"`
}

type LocalInfo struct {
	Detected bool     `json:"detected"`
	Runtime  string   `json:"runtime"`
	Mode     string   `json:"mode,omitempty"`
	Notice   string   `json:"notice,omitempty"`
	BaseURL  string   `json:"base_url"`
	Models   []string `json:"models"`
}

func (info LocalInfo) ChatModel(preferred string) string {
	if !info.Detected {
		return ""
	}
	for _, m := range info.Models {
		name := strings.ToLower(m)
		if strings.Contains(name, "embed") || strings.Contains(name, "bge-") || strings.Contains(name, "rerank") {
			continue
		}
		if preferred == "" || m == preferred {
			return m
		}
	}
	return ""
}

func (v *Vault) Settings() Settings { v.mu.RLock(); defer v.mu.RUnlock(); return v.settings }

func (v *Vault) SetLocal(cfg Settings, info LocalInfo) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !cfg.LocalLLMEnabled || cfg != v.settings {
		return
	}
	before := v.credentialStateLocked()
	v.local = info
	v.trackCredentialChangesLocked(before)
}
func (v *Vault) LocalInfo() LocalInfo {
	v.mu.RLock()
	defer v.mu.RUnlock()
	info := v.local
	if info.Detected {
		info.Mode = "single_step"
		info.Notice = "本地简化模式支持翻译、救场和课程问答。精修仅提供核对建议，不自动修改原文。"
	}
	if info.Models == nil {
		info.Models = []string{}
	}
	return info
}

var modelPattern = regexp.MustCompile(`^[a-zA-Z0-9_.:/@+-]{1,160}$`)

func SafeModel(s string) bool { return modelPattern.MatchString(s) && !LooksLikeSecret(s) }

var unsafeNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("64:ff9b::/96"),
}

func PublicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	for _, p := range unsafeNets {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func validEndpoint(raw, kind string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || LooksLikeSecret(u.Path) || LooksLikeSecret(raw) {
		return false
	}
	if u.Port() != "" {
		n, err := strconv.Atoi(u.Port())
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	switch kind {
	case "proxy":
		return (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "socks5") && (u.Path == "" || u.Path == "/")
	case "local":
		return (u.Scheme == "http" || u.Scheme == "https") && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")
	}
	if u.Scheme != "https" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.Contains(host, "%") {
		return false
	}
	if ip, e := netip.ParseAddr(host); e == nil {
		return PublicAddress(ip)
	}
	return strings.Contains(host, ".") && strings.Trim(host, "0123456789.") != ""
}

func (p Patch) Validate() error {
	bad := errors.New("invalid routing configuration")
	for _, raw := range p.SystemProxies {
		if !validEndpoint(raw, "proxy") {
			return bad
		}
	}
	for _, field := range []*string{p.EmbeddingBaseURL, p.CustomLLMBaseURL, p.LocalLLMBaseURL, p.ProxyMode, p.ProxyURL} {
		if field != nil {
			*field = strings.TrimSpace(*field)
		}
	}
	for _, m := range []*string{p.EmbeddingModel, p.DeepSeekChatModel, p.DeepSeekReasonerModel, p.DeepSeekOCRModel, p.SiliconFlowChatModel, p.SiliconFlowOCRModel, p.DashScopeChatModel, p.DashScopeOCRModel, p.CustomLLMModel, p.LocalLLMModel} {
		if m == nil {
			continue
		}
		*m = strings.TrimSpace(*m)
		if *m != "" && !SafeModel(*m) {
			return bad
		}
	}
	if p.EmbeddingBaseURL != nil && !validEndpoint(*p.EmbeddingBaseURL, "cloud") {
		return bad
	}
	if p.CustomLLMBaseURL != nil && !validEndpoint(*p.CustomLLMBaseURL, "cloud") || p.LocalLLMBaseURL != nil && !validEndpoint(*p.LocalLLMBaseURL, "local") || p.ProxyURL != nil && !validEndpoint(*p.ProxyURL, "proxy") {
		return bad
	}
	if p.LocalLLMNumCtx != nil && (*p.LocalLLMNumCtx < 0 || *p.LocalLLMNumCtx > 1048576) {
		return bad
	}
	if p.ProxyMode != nil {
		switch *p.ProxyMode {
		case "", "direct", "custom", "follow_system":
		default:
			return bad
		}
	}
	return nil
}

func (v *Vault) applyRouting(p Patch) {
	if p.SystemProxies != nil {
		v.systemProxies = maps.Clone(p.SystemProxies)
	}
	before := v.settings
	s := &v.settings
	if p.DeepSeekChatModel != nil {
		s.DeepSeekChatModel = *p.DeepSeekChatModel
	}
	if p.DeepSeekReasonerModel != nil {
		s.DeepSeekReasonerModel = *p.DeepSeekReasonerModel
	}
	if p.DeepSeekOCRModel != nil {
		s.DeepSeekOCRModel = *p.DeepSeekOCRModel
	}
	if p.SiliconFlowChatModel != nil {
		s.SiliconFlowChatModel = *p.SiliconFlowChatModel
	}
	if p.SiliconFlowOCRModel != nil {
		s.SiliconFlowOCRModel = *p.SiliconFlowOCRModel
	}
	if p.DashScopeChatModel != nil {
		s.DashScopeChatModel = *p.DashScopeChatModel
	}
	if p.DashScopeOCRModel != nil {
		s.DashScopeOCRModel = *p.DashScopeOCRModel
	}
	if p.CustomLLMBaseURL != nil {
		s.CustomLLMBaseURL = *p.CustomLLMBaseURL
	}
	if p.CustomLLMModel != nil {
		s.CustomLLMModel = *p.CustomLLMModel
	}
	if p.LocalLLMBaseURL != nil {
		s.LocalLLMBaseURL = *p.LocalLLMBaseURL
	}
	if p.LocalLLMModel != nil {
		s.LocalLLMModel = *p.LocalLLMModel
	}
	if p.ProxyMode != nil {
		s.ProxyMode = *p.ProxyMode
	}
	if p.ProxyURL != nil {
		s.ProxyURL = *p.ProxyURL
	}
	if p.LocalLLMEnabled != nil {
		s.LocalLLMEnabled = *p.LocalLLMEnabled
	}
	if p.LocalLLMNumCtx != nil {
		s.LocalLLMNumCtx = *p.LocalLLMNumCtx
	}
	if p.RerankEnabled != nil {
		s.RerankEnabled = *p.RerankEnabled
	}
	if s.ProxyMode == "" {
		s.ProxyMode = "follow_system"
	}
	if s.LocalLLMNumCtx == 0 {
		s.LocalLLMNumCtx = 8192
	}
	if before.LocalLLMBaseURL != s.LocalLLMBaseURL || !s.LocalLLMEnabled {
		v.local = LocalInfo{}
	}
}

func (v *Vault) Proxy(r *http.Request) (*url.URL, error) {
	host := r.URL.Hostname()
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return nil, nil
	}
	v.mu.RLock()
	cfg := v.settings
	resolved, ok := v.systemProxies[host]
	if r.URL.Scheme == "wss" || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		if route, found := v.systemProxies["wss://"+r.URL.Host]; found {
			resolved, ok = route, true
		}
	}
	v.mu.RUnlock()
	if cfg.ProxyMode == "follow_system" && ok {
		if resolved == "" {
			return nil, nil
		}
		return url.Parse(resolved)
	}
	if cfg.ProxyMode == "direct" {
		return nil, nil
	}
	if cfg.ProxyURL != "" {
		return url.Parse(cfg.ProxyURL)
	}
	if cfg.ProxyMode == "custom" {
		return nil, errors.New("missing proxy")
	}
	return http.ProxyFromEnvironment(r)
}
func (v *Vault) Transport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = v.Proxy
	return tr
}
func (v *Vault) DeepgramCredentials() (string, <-chan struct{}) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.keys[ProviderCloudASR], v.asrDone
}

// Both snapshots share this lock. Never nest two read guards while a key
// rotation could be waiting for the write lock.
func (v *Vault) GuardLive(done <-chan struct{}, rev *uint64, commit func() error) error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	select {
	case <-done:
		return ErrASRCredentialsChanged
	default:
	}
	if rev != nil && *rev != v.chatRevision {
		return ErrChatCredentialsChanged
	}
	return commit()
}

func (v *Vault) ChatRevision() uint64 { v.mu.RLock(); defer v.mu.RUnlock(); return v.chatRevision }
func (v *Vault) GuardChat(rev uint64, commit func() error) error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if rev != v.chatRevision {
		return ErrChatCredentialsChanged
	}
	return commit()
}

// SetDeepSeekBaseURL binds the Core's existing deployment endpoint before
// resolving credentials, so health and transport see the same model names.
func (v *Vault) SetDeepSeekBaseURL(base string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	previous := v.credentialStateLocked()
	v.deepSeekBaseURL = strings.TrimRight(base, "/")
	v.trackCredentialChangesLocked(previous)
}
