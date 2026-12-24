package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type serviceUsage struct {
	Configured       bool    `json:"configured"`
	Source           string  `json:"source"`
	ConsoleURL       string  `json:"console_url,omitempty"`
	AudioSeconds     float64 `json:"audio_seconds"`
	Requests         int64   `json:"requests"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
	EstimatedCostCNY float64 `json:"estimated_cost_cny"`
	UnpricedRequests int64   `json:"unpriced_requests"`
}

func (s *Server) usageServices(ctx context.Context) (map[string]serviceUsage, error) {
	v := s.deps.Vault
	st := v.Status()
	cfg := v.Settings()
	configured := map[string]bool{"deepseek": st.DeepSeek, "qwen": st.Vision, "siliconflow": st.SiliconFlow, "cloud_asr": st.CloudASR, "bailian_asr": st.BailianASRConfigured, "custom": st.CustomLLM, "embedding": len(st.EmbeddingChain) > 0, "local_llm": cfg.LocalLLMEnabled}
	links := map[string]string{"deepseek": "https://platform.deepseek.com/", "siliconflow": "https://cloud.siliconflow.cn/", "qwen": qwenBillingConsoleURL, "bailian_asr": qwenBillingConsoleURL, "cloud_asr": "https://console.deepgram.com/"}
	services := map[string]serviceUsage{}
	for name, enabled := range configured {
		services[name] = serviceUsage{Configured: enabled, Source: "unsupported", ConsoleURL: links[name]}
	}
	if s.deps.Repo != nil {
		summary, err := s.deps.Repo.FilterUsage(ctx, repo.UsageFilter{Limit: 1})
		if err != nil {
			return nil, err
		}
		for _, item := range summary.ByProvider {
			name := item.Key
			switch name {
			case "bailian":
				name = "bailian_asr"
			case "deepgram":
				name = "cloud_asr"
			case "ollama", "lmstudio":
				name = "local_llm"
			case "local_vad", "local_whisper":
				name = "local_asr"
			}
			svc := services[name]
			svc.Source = "ledger"
			svc.Requests += item.Requests
			svc.AudioSeconds += item.AudioSeconds
			svc.EstimatedCostUSD += item.EstimatedCostUSD
			svc.EstimatedCostCNY += item.EstimatedCostCNY
			svc.UnpricedRequests += item.UnpricedRequests
			services[name] = svc
		}
	}
	return services, nil
}

type probeResult struct {
	Provider      string               `json:"provider"`
	OK            bool                 `json:"ok"`
	IsProbe       bool                 `json:"is_probe"`
	Supported     bool                 `json:"supported"`
	Reachable     bool                 `json:"reachable"`
	Authenticated *bool                `json:"authenticated,omitempty"`
	LatencyMS     int64                `json:"latency_ms"`
	Model         string               `json:"model,omitempty"`
	BaseURL       string               `json:"base_url,omitempty"`
	ErrorCode     string               `json:"error_code,omitempty"`
	ErrorMessage  string               `json:"error_message,omitempty"`
	Detail        string               `json:"detail,omitempty"`
	Balance       *llm.DeepSeekBalance `json:"balance,omitempty"`
}

func supportedProbe(name string) bool {
	switch name {
	case "deepseek", "siliconflow", "qwen", "dashscope", "bailian_asr", "cloud_asr", "embedding", "custom", "local_llm", "canvas":
		return true
	}
	return false
}
func (p *probeResult) classify(status int, err error, auth bool) {
	p.Reachable = status != 0
	switch {
	case status == 511 || status >= 300 && status < 400:
		p.ErrorCode, p.ErrorMessage = "network_login_required", "网络可能需要登录，请先检查校园网或代理。"
	case status == 401 || status == 403:
		denied := false
		p.Authenticated = &denied
		p.ErrorCode, p.ErrorMessage = "invalid_api_key", "认证失败或没有访问目录的权限。"
	case status == 404 || status == 405 || status == 501:
		p.Supported = false
		p.ErrorCode, p.ErrorMessage = "probe_unsupported", "服务可达，但未提供只读探测接口。"
	case status == 0:
		p.ErrorCode, p.ErrorMessage = "network_error", "服务连接失败。"
		if errors.Is(err, context.DeadlineExceeded) {
			p.ErrorCode = "timeout"
		}
	case status != 200:
		p.ErrorCode, p.ErrorMessage = fmt.Sprintf("http_%d", status), "只读检查未通过。"
	case err != nil:
		p.ErrorCode, p.ErrorMessage = "invalid_response", "服务响应格式异常。"
	default:
		p.OK = true
		p.Detail = "只读接口可达，未调用模型。"
		if auth {
			p.Authenticated = &auth
			p.Detail = "只读接口鉴权成功，未调用模型。"
		}
	}
}

// A catalog lookup cannot prove permission to run a particular model.
// Only fixed provider endpoints can assert authentication.
func (s *Server) probeProvider(ctx context.Context, name string, tr http.RoundTripper) (p probeResult) {
	if name == "dashscope" {
		name = "qwen"
	}
	p = probeResult{Provider: name, IsProbe: true, Supported: true}
	start := time.Now()
	v := s.deps.Vault
	attempted := false
	defer func() {
		p.LatencyMS = time.Since(start).Milliseconds()
		if !attempted || s.deps.Repo == nil {
			return
		}
		status := p.ErrorCode
		if p.OK {
			status = "ok"
		}
		_, _ = s.deps.Repo.RecordUsage(context.Background(), repo.UsageLog{Provider: name, Model: p.Model, Capability: "probe", FeatureTag: "provider_probe", IsProbe: true, UsageSource: "probe", PriceStatus: "probe", LatencyMS: p.LatencyMS, Status: status})
	}()
	missing := func() probeResult {
		p.ErrorCode, p.ErrorMessage = "missing_api_key", "请先完成服务配置。"
		return p
	}
	var key string
	path, scheme := "/models", "Bearer "
	public := false
	switch name {
	case "deepseek":
		key, _ = v.Get(secrets.ProviderDeepSeek)
		if key == "" || s.deps.DeepSeek == nil {
			return missing()
		}
		p.BaseURL = s.deps.DeepSeek.BaseURL()
		// FetchBalance records only actual HTTP calls, never a cache hit.
		bal, err := s.deps.DeepSeek.FetchBalance(ctx, key, true)
		if err != nil {
			code := 0
			var pe *llm.ProviderError
			if errors.As(err, &pe) && pe.Code != "network_error" && pe.Code != "timeout" {
				code = pe.Status
			}
			p.classify(code, err, true)
			p.ErrorCode = llm.Failed(err).DegradedReason
			return p
		}
		p.Balance = &bal
		p.classify(200, nil, true)
		return p
	case "local_llm":
		cfg := v.Settings()
		if !cfg.LocalLLMEnabled {
			return missing()
		}
		attempted = true
		info := llm.ProbeLocal(ctx, cfg)
		if !info.Detected {
			p.classify(0, ctx.Err(), false)
			return p
		}
		p.BaseURL = info.BaseURL
		p.Model = info.ChatModel(cfg.LocalLLMModel)
		p.classify(200, nil, false)
		return p
	case "canvas":
		base, token := v.CanvasConnection()
		if base == "" || token == "" || s.deps.Canvas == nil {
			return missing()
		}
		attempted = true
		status, err := s.deps.Canvas.Probe(ctx, base, token, func() bool { url, k := v.CanvasConnection(); return url == base && k == token })
		p.classify(status, err, true)
		return p
	case "siliconflow":
		key, _ = v.ResolveSiliconFlowKey()
		p.BaseURL = secrets.DefaultSiliconFlowBaseURL
	case "qwen":
		key, _ = v.Get(secrets.ProviderVision)
		p.BaseURL = "https://dashscope.aliyuncs.com/api/v1"
	case "bailian_asr":
		b, _ := v.CaptureBailianASRCredentials()
		if !b.Configured() {
			return missing()
		}
		key = b.APIKey
		_, p.BaseURL, _ = asr.BailianWorkspaceURLs(b.Workspace, b.Region)
	case "cloud_asr":
		key, _ = v.Get(secrets.ProviderCloudASR)
		p.BaseURL = asr.DefaultCloudASRBaseURL
		path, scheme = "/v1/projects", "Token "
	case "custom":
		p.BaseURL, p.Model, key = v.CustomConnection()
		p.BaseURL = strings.TrimSuffix(strings.TrimRight(p.BaseURL, "/"), "/chat/completions")
		public = true
	case "embedding":
		key, p.BaseURL, p.Model, _ = v.ResolveEmbeddingConfig()
		p.BaseURL = strings.TrimSuffix(strings.TrimRight(p.BaseURL, "/"), "/embeddings")
		if p.BaseURL == secrets.DefaultDashScopeBaseURL {
			p.BaseURL = "https://dashscope.aliyuncs.com/api/v1"
		}
		public = !llm.IsBuiltinEmbeddingURL(p.BaseURL)
	default:
		p.Supported = false
		p.ErrorCode = "unsupported_provider"
		return p
	}
	if key == "" || p.BaseURL == "" {
		return missing()
	}
	if tr == nil {
		transport := v.Transport()
		tr = transport
		if public {
			tr = llm.PublicTransport{Base: transport}
		}
	}
	client := http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(p.BaseURL, "/")+path, nil)
	if err != nil {
		p.classify(0, err, false)
		return p
	}
	req.Header.Set("Authorization", scheme+key)
	req.Header.Set("Accept", "application/json")
	attempted = true
	resp, err := client.Do(req)
	if err != nil {
		p.classify(0, err, false)
		return p
	}
	defer resp.Body.Close()
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") && (resp.StatusCode == 200 || resp.StatusCode == 401 || resp.StatusCode == 403) {
		p.classify(511, nil, false)
		return p
	}
	if resp.StatusCode == 200 {
		var catalog struct {
			Data     []json.RawMessage
			Projects []json.RawMessage
			Output   struct{ Models []json.RawMessage }
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&catalog)
		if name == "cloud_asr" && catalog.Projects == nil || name != "cloud_asr" && catalog.Data == nil && catalog.Output.Models == nil {
			err = errors.New("missing catalog")
		}
	}
	p.classify(resp.StatusCode, err, !public)
	return p
}
