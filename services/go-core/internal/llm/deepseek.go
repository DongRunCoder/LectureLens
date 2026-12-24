package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/contexteng"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

const DefaultDeepSeekBaseURL = secrets.DefaultDeepSeekBaseURL

type ProviderError struct {
	Code    string
	Message string
	Status  int
}

func (e *ProviderError) Error() string { return e.Message }

type BalanceItem struct {
	Currency        string `json:"currency"`
	TotalBalance    string `json:"total_balance"`
	GrantedBalance  string `json:"granted_balance"`
	ToppedUpBalance string `json:"topped_up_balance"`
}

type DeepSeekBalance struct {
	Available bool          `json:"is_available"`
	Balances  []BalanceItem `json:"balance_infos"`
	FetchedAt string        `json:"fetched_at"`
	Cached    bool          `json:"cached"`
}

type ToolFunctionDef = contexteng.ToolFunctionDef
type ToolDef = contexteng.ToolDef
type ToolCallFunction = contexteng.ToolCallFunction
type ToolCall = contexteng.ToolCall
type ChatMessage = contexteng.Message

type ChatRequest struct {
	APIKey          string `json:"-"`
	emit            DeltaHandler
	Model           string
	FeatureTag      string
	CourseID        string
	LectureID       string
	Messages        []ChatMessage
	LocalMessages   []ChatMessage // optional plain-text fallback for strict structured tasks
	Tools           []ToolDef
	ToolChoice      any
	MaxTokens       int
	Temperature     *float64
	JSONMode        bool
	SingleAttempt   bool         // for bounded experiments that cannot spend on retries or fallback
	CheckCredential func() error // recheck credentials and inputs before each upstream attempt
}

type ChatRouteTarget struct {
	Provider string
	Label    string
	BaseURL  string
	APIKey   string `json:"-"`
	NumCtx   int
	Model    string
	Thinking bool
}

type ChatChainResolver func(requestedModel string) []ChatRouteTarget

type ChatResponse struct {
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	FinishReason     string     `json:"finish_reason,omitempty"`
	Provider         string     `json:"provider,omitempty"`
	Model            string     `json:"model"`
	FailoverLog      []string   `json:"failover_log,omitempty"`
	PromptTokens     int64      `json:"prompt_tokens"`
	CacheHitTokens   int64      `json:"cache_hit_tokens"`
	CompletionTokens int64      `json:"completion_tokens"`
	ReasoningTokens  int64      `json:"reasoning_tokens"`
	EstimatedCost    float64    `json:"estimated_cost"`
	Currency         string     `json:"currency"`
}

type cachedBalance struct {
	keyHash string
	data    DeepSeekBalance
	expires time.Time
}

type DeepSeekClient struct {
	quota         *Quota
	baseURL       string
	httpClient    *http.Client
	repo          *repo.Repository
	cacheTTL      time.Duration
	chainResolver ChatChainResolver
	breaker       *Breaker

	mu    sync.Mutex
	cache *cachedBalance
}

func (c *DeepSeekClient) SetQuota(q *Quota) { c.quota = q }
func (c *DeepSeekClient) SetChainResolver(fn ChatChainResolver) {
	c.mu.Lock()
	c.chainResolver = fn
	c.mu.Unlock()
}

func (c *DeepSeekClient) BaseURL() string {
	return c.baseURL
}

// WithUsageRepository keeps the transport and live provider routing but directs
// usage records to the caller's repository, such as an isolated evaluation.
func (c *DeepSeekClient) WithUsageRepository(r *repo.Repository) *DeepSeekClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	return &DeepSeekClient{
		baseURL: c.baseURL, httpClient: c.httpClient, repo: r, cacheTTL: c.cacheTTL,
		chainResolver: c.chainResolver, breaker: c.breaker, quota: c.quota,
	}
}

func NewDeepSeekClient(baseURL string, r *repo.Repository) *DeepSeekClient {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if u == "" {
		u = DefaultDeepSeekBaseURL
	}
	return &DeepSeekClient{
		baseURL:    u,
		httpClient: &http.Client{Timeout: 120 * time.Second, CheckRedirect: noRedirect}, breaker: &Breaker{},
		repo:     r,
		cacheTTL: 5 * time.Minute,
	}
}

func hashKey(apiKey string) string {
	sum := sha256.Sum256([]byte(apiKey))
	return hex.EncodeToString(sum[:])
}

var (
	reSecretLike   = regexp.MustCompile(`(?i)\b(?:sk|ds)-[A-Za-z0-9_\-]{8,}`)
	reBearerSecret = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9_\-\.]{8,}`)
)

// ScrubSecrets masks any API key or Bearer token substrings so secrets never leak into logs, banners, or DB rows.
func ScrubSecrets(s string) string {
	if strings.TrimSpace(s) == "" {
		return s
	}
	masked := reSecretLike.ReplaceAllString(s, "sk-***")
	masked = reBearerSecret.ReplaceAllString(masked, "Bearer ***")
	return masked
}

// ExtractUpstreamError extracts a concise, secret-scrubbed error detail from OpenAI/SiliconFlow/DashScope error JSON.
func ExtractUpstreamError(raw []byte) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ""
	}
	var obj struct {
		Error *struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
			Type    string `json:"type"`
		} `json:"error"`
		Message string `json:"message"`
		Detail  any    `json:"detail"`
		Code    any    `json:"code"`
	}
	msg := ""
	if json.Unmarshal(raw, &obj) == nil {
		switch {
		case obj.Error != nil && strings.TrimSpace(obj.Error.Message) != "":
			msg = strings.TrimSpace(obj.Error.Message)
			if obj.Error.Code != nil && fmt.Sprint(obj.Error.Code) != "" {
				msg = fmt.Sprintf("[%v] %s", obj.Error.Code, msg)
			}
		case strings.TrimSpace(obj.Message) != "":
			msg = strings.TrimSpace(obj.Message)
			if obj.Code != nil && fmt.Sprint(obj.Code) != "" {
				msg = fmt.Sprintf("[%v] %s", obj.Code, msg)
			}
		case obj.Detail != nil && strings.TrimSpace(fmt.Sprint(obj.Detail)) != "":
			msg = strings.TrimSpace(fmt.Sprint(obj.Detail))
		}
	}
	if msg == "" {
		msg = strings.Join(strings.Fields(trimmed), " ")
	}
	msg = ScrubSecrets(msg)
	r := []rune(msg)
	if len(r) > 220 {
		return string(r[:220]) + "…"
	}
	return msg
}

func classifyHTTPStatus(providerLabel string, code int, detail string) *ProviderError {
	if providerLabel == "" {
		providerLabel = "DeepSeek"
	}
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return &ProviderError{Code: "invalid_api_key", Message: providerLabel + " API Key 无效或权限不足", Status: code}
	case code == http.StatusPaymentRequired || code == http.StatusBadRequest && strings.HasPrefix(detail, "[Arrearage] "):
		return &ProviderError{Code: "insufficient_balance", Message: providerLabel + " 账户余额不足，请检查账户账单", Status: http.StatusPaymentRequired}
	case code == http.StatusTooManyRequests:
		return &ProviderError{Code: "rate_limited", Message: providerLabel + " 请求过于频繁（429）", Status: code}
	case code >= 500:
		return &ProviderError{Code: "upstream_unavailable", Message: providerLabel + " 服务暂时繁忙", Status: code}
	default:
		return &ProviderError{Code: "upstream_error", Message: fmt.Sprintf("%s 请求失败（HTTP %d）", providerLabel, code), Status: code}
	}
}

func (c *DeepSeekClient) FetchBalance(ctx context.Context, apiKey string, force bool) (balance DeepSeekBalance, failure error) {
	if strings.TrimSpace(apiKey) == "" {
		return DeepSeekBalance{}, &ProviderError{Code: "missing_api_key", Message: "尚未配置 DeepSeek API Key。", Status: http.StatusBadRequest}
	}
	kh := hashKey(apiKey)
	if !force {
		c.mu.Lock()
		if c.cache != nil && c.cache.keyHash == kh && time.Now().Before(c.cache.expires) {
			out := c.cache.data
			out.Cached = true
			c.mu.Unlock()
			return out, nil
		}
		c.mu.Unlock()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/user/balance", nil)
	if err != nil {
		return DeepSeekBalance{}, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	started := time.Now()
	if c.repo != nil {
		defer func() {
			status := "ok"
			if failure != nil {
				status = Failed(failure).DegradedReason
			}
			_, _ = c.repo.RecordUsage(context.Background(), repo.UsageLog{Provider: "deepseek", Capability: "balance", FeatureTag: "provider_probe", IsProbe: true, UsageSource: "probe", PriceStatus: "probe", Status: status, LatencyMS: time.Since(started).Milliseconds()})
		}()
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return DeepSeekBalance{}, &ProviderError{Code: "timeout", Message: "查询 DeepSeek 余额超时，请检查网络连接。", Status: http.StatusGatewayTimeout}
		}
		return DeepSeekBalance{}, &ProviderError{Code: "network_error", Message: "无法连接 DeepSeek 服务，请检查网络或代理设置。", Status: http.StatusBadGateway}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return DeepSeekBalance{}, classifyHTTPStatus("DeepSeek 官方", resp.StatusCode, ExtractUpstreamError(bytes.ReplaceAll(errBody, []byte(apiKey), []byte("***"))))
	}

	var raw struct {
		IsAvailable  bool          `json:"is_available"`
		BalanceInfos []BalanceItem `json:"balance_infos"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&raw); err != nil || raw.BalanceInfos == nil {
		return DeepSeekBalance{}, &ProviderError{Code: "invalid_response", Message: "DeepSeek 余额响应格式异常。", Status: http.StatusBadGateway}
	}

	result := DeepSeekBalance{
		Available: raw.IsAvailable,
		Balances:  raw.BalanceInfos,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Cached:    false,
	}
	if result.Balances == nil {
		result.Balances = []BalanceItem{}
	}

	c.mu.Lock()
	c.cache = &cachedBalance{keyHash: kh, data: result, expires: time.Now().Add(c.cacheTTL)}
	c.mu.Unlock()
	return result, nil
}

func (c *DeepSeekClient) resolveTargets(apiKey, reqModel string) []ChatRouteTarget {
	c.mu.Lock()
	resolver := c.chainResolver
	c.mu.Unlock()

	if resolver != nil {
		// The mounted Core owns credentials; callers can hold an older key snapshot.
		return resolver(reqModel)
	}
	if trimmedKey := strings.TrimSpace(apiKey); trimmedKey != "" {
		return []ChatRouteTarget{{Provider: "deepseek", Label: "DeepSeek 官方", BaseURL: c.baseURL, APIKey: trimmedKey, Model: reqModel}}
	}
	return nil
}

func (c *DeepSeekClient) ChatComplete(ctx context.Context, apiKey string, in ChatRequest) (ChatResponse, error) {
	if binding, ok := ctx.Value(streamKey{}).(streamBinding); ok && binding.feature == in.FeatureTag && !in.SingleAttempt {
		in.APIKey = apiKey
		return c.ChatStream(ctx, in, binding.emit)
	}
	return c.chat(ctx, apiKey, in)
}

func (c *DeepSeekClient) chat(ctx context.Context, apiKey string, in ChatRequest) (ChatResponse, error) {
	caller := ctx
	ctx, cancel := context.WithTimeout(ctx, budgetFor(in).total)
	defer cancel()
	emitted := false
	if emit := in.emit; emit != nil {
		in.emit = func(d Delta) error { emitted = true; return emit(d) }
	}
	reqModel := strings.TrimSpace(in.Model)
	if reqModel == "" {
		reqModel = "deepseek-chat"
	}
	targets := c.resolveTargets(apiKey, reqModel)
	if len(targets) == 0 {
		return ChatResponse{}, &ProviderError{Code: "missing_api_key", Message: "尚未配置 DeepSeek / 硅基流动 / 阿里云百炼 API Key。", Status: http.StatusBadRequest}
	}

	failoverLog := make([]string, 0, len(targets))
	var lastErr error
	for _, target := range targets {
		if ctx.Err() != nil {
			return ChatResponse{}, ctx.Err()
		}
		finish := c.breaker.Begin(target.route(reqModel, in.FeatureTag), target.APIKey)
		if finish == nil {
			lastErr = &ProviderError{Code: "circuit_open", Message: target.Label + " 正在冷却", Status: 503}
			continue
		}
		res, err := c.chatCompleteSingle(ctx, target, in, reqModel)
		var pe *ProviderError
		switch {
		case ctx.Err() != nil:
			if caller.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				finish(504)
			} else {
				finish(0)
			}
			return ChatResponse{}, ctx.Err()
		case errors.Is(err, context.DeadlineExceeded):
			finish(504)
		case err == nil:
			finish(200)
		case errors.As(err, &pe) && pe.Code != "credential_changed" && pe.Code != "local_simple_mode":
			finish(pe.Status)
		default:
			finish(0)
		}
		if err == nil {
			res.FailoverLog = failoverLog
			return res, nil
		}
		if errors.As(err, &pe) && (pe.Code == "credential_changed" || pe.Code == "local_simple_mode") {
			return ChatResponse{}, err
		}
		if repo.SpendPause(err) != "" {
			return ChatResponse{}, err
		}
		if errors.Is(err, secrets.ErrChatCredentialsChanged) || errors.Is(err, secrets.ErrEmbeddingCredentialsChanged) || errors.Is(err, repo.ErrResultInputsChanged) {
			return ChatResponse{}, err
		}
		lastErr = err
		failoverLog = append(failoverLog, fmt.Sprintf("%s(%s): %s", target.Label, target.Model, Failed(err).DegradedReason))
		if emitted || in.SingleAttempt || ctx.Err() != nil {
			break
		}
	}
	if len(failoverLog) > 1 {
		return ChatResponse{}, &ProviderError{
			Code:    "all_providers_failed",
			Message: "推理链路均失败：" + strings.Join(failoverLog, " → "),
			Status:  http.StatusBadGateway,
		}
	}
	return ChatResponse{}, lastErr
}

func (c *DeepSeekClient) chatCompleteSingle(ctx context.Context, target ChatRouteTarget, in ChatRequest, requestedModel string) (result ChatResponse, failure error) {
	model := strings.TrimSpace(target.Model)
	if model == "" {
		model = "deepseek-chat"
	}
	if target.local() && len(in.LocalMessages) > 0 {
		in.Messages, in.Tools, in.JSONMode = in.LocalMessages, nil, false
	} else if target.local() && (len(in.Tools) > 0 || in.FeatureTag == "ppt_repair") {
		return ChatResponse{}, &ProviderError{Code: "local_simple_mode", Message: "本地简化模式仅使用单步回答与规则纠偏。", Status: 400}
	}
	lowerModel := strings.ToLower(model)
	isReasoner := strings.Contains(lowerModel, "reasoner") || strings.Contains(lowerModel, "deepseek-r1")

	payload := map[string]any{
		"model":    model,
		"messages": in.Messages,
		"stream":   false,
	}
	if target.Provider == "deepseek" && target.BaseURL == DefaultDeepSeekBaseURL {
		if model == secrets.DefaultDeepSeekChatModel || model == secrets.DefaultDeepSeekReasonerModel {
			isReasoner = requestedModel == "deepseek-reasoner"
			mode := "disabled"
			if isReasoner {
				mode = "enabled"
			}
			payload["thinking"] = map[string]string{"type": mode}
		}
	}
	isSiliconFlowFlash := target.Provider == "siliconflow" && model == secrets.DefaultSiliconFlowChatModel
	if isSiliconFlowFlash {
		isReasoner = target.Thinking
		payload["enable_thinking"] = isReasoner
	} else if target.Provider == "qwen" && model == secrets.DefaultDashScopeChatModel {
		requested := strings.ToLower(requestedModel)
		isReasoner = len(in.Tools) == 0 && (strings.Contains(requested, "reasoner") || strings.Contains(requested, "r1"))
		payload["enable_thinking"] = isReasoner
	}
	maxTok := in.MaxTokens
	if in.MaxTokens > 0 {
		// DeepSeek Reasoner / R1 counts chain-of-thought reasoning_tokens inside max_tokens;
		// ensure sufficient headroom so CoT thinking never truncates structured JSON responses.
		if isReasoner && !isSiliconFlowFlash && maxTok < 6144 && !in.SingleAttempt {
			maxTok = min(16384, max(6144, maxTok*3))
		}
		payload["max_tokens"] = maxTok
	}
	msgs, defs, budget, compileErr := contexteng.Compile(in.FeatureTag, in.Messages, in.Tools, maxTok, target.NumCtx)
	if compileErr != nil {
		return ChatResponse{}, compileErr
	}
	in.Messages, in.Tools = msgs, defs
	payload["messages"] = msgs
	if c.repo != nil || trace.Bound(ctx) {
		defer func() {
			route := trace.ProviderRoute{Provider: target.Provider, Model: ScrubSecrets(model), Success: failure == nil}
			if target.APIKey != "" && strings.Contains(model, target.APIKey) {
				route.Model = "[redacted]"
			}
			c.repo.ContextTracer().Record(ctx, in.FeatureTag, in.CourseID, budget, route, result.PromptTokens, result.CacheHitTokens)
		}()
	}
	if in.Temperature != nil && !isReasoner {
		payload["temperature"] = *in.Temperature
	}
	// Keep JSON mode off on third-party reasoning routes that may reject it.
	if in.JSONMode && len(in.Tools) == 0 && !(isReasoner && target.Provider != "deepseek") {
		payload["response_format"] = map[string]string{"type": "json_object"}
	}
	if len(in.Tools) > 0 {
		payload["tools"] = in.Tools
		if in.ToolChoice != nil {
			payload["tool_choice"] = in.ToolChoice
		} else {
			payload["tool_choice"] = "auto"
		}
	}
	if target.Provider == "ollama" {
		options := map[string]any{"num_ctx": target.NumCtx}
		if in.MaxTokens > 0 {
			options["num_predict"] = in.MaxTokens
		}
		if in.Temperature != nil {
			options["temperature"] = *in.Temperature
		}
		payload = map[string]any{"model": model, "stream": false, "think": false, "messages": in.Messages, "options": options}
		if in.JSONMode {
			payload["format"] = "json"
		}
	}
	if in.emit != nil {
		payload["stream"] = true
		if target.Provider != "ollama" {
			payload["stream_options"] = map[string]bool{"include_usage": true}
		}
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return ChatResponse{}, err
	}

	endpoint := strings.TrimRight(strings.TrimSpace(target.BaseURL), "/")
	if endpoint == "" {
		endpoint = c.baseURL
	}
	if target.Provider == "ollama" {
		endpoint += "/api/chat"
	} else if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	permit, err := c.quota.Acquire(ctx, target.route(requestedModel, in.FeatureTag), target.APIKey, UsageKind(ctx, in.FeatureTag))
	if err != nil {
		return ChatResponse{}, err
	}
	defer permit.Finish(0, "")
	start := time.Now()

	if in.CheckCredential != nil {
		if err := in.CheckCredential(); err != nil {
			return ChatResponse{}, err
		}
	}
	if !c.targetConfigured(target, requestedModel) {
		return ChatResponse{}, &ProviderError{Code: "credential_changed", Message: "服务商密钥已撤销或更新。", Status: http.StatusBadRequest}
	}
	reqCtx, received, cancelAttempt := beginAttempt(ctx, &in)
	defer cancelAttempt()
	defer func() {
		if code := timeoutCode(reqCtx); code != "" && ctx.Err() == nil {
			result = ChatResponse{}
			failure = &ProviderError{Code: code, Message: "模型响应超时。", Status: http.StatusGatewayTimeout}
		}
	}()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return ChatResponse{}, &ProviderError{Code: "invalid_route", Message: "模型地址无效。", Status: 400}
	}
	if !target.local() {
		req.Header.Set("Authorization", "Bearer "+target.APIKey)
	}
	req.Header.Set("Content-Type", "application/json")
	if in.emit != nil {
		req.Header.Set("Accept", "text/event-stream")
	}
	var parsed completion
	row := repo.UsageLog{Provider: target.Provider, Model: model, FeatureTag: in.FeatureTag, CourseID: in.CourseID, LectureID: in.LectureID, Capability: target.route(requestedModel, in.FeatureTag).Capability, RequestKind: UsageKind(ctx, in.FeatureTag), UsageSource: "missing"}
	if target.local() {
		row.UsageSource = "local"
	}
	if err := ReserveAttempt(ctx, c.repo, &row, in.CourseID, int64(len(bodyBytes)+256), int64(maxTok)); err != nil {
		return ChatResponse{}, err
	}
	captureUsage := func() {
		if secrets.SafeModel(parsed.Model) && !strings.Contains(parsed.Model, target.APIKey) {
			row.Model = parsed.Model
		}
		if u := parsed.Usage; u != nil {
			if !target.local() {
				row.UsageSource = "provider"
			}
			row.PromptTokens = max(0, u.PromptTokens)
			row.CompletionTokens = max(0, u.CompletionTokens)
			row.ReasoningTokens = min(row.CompletionTokens, max(0, u.CompletionTokensDetails.ReasoningTokens))
			hit := u.PromptCacheHitTokens
			if hit == 0 {
				hit = u.PromptTokensDetails.CachedTokens
			}
			row.CacheHitTokens = min(row.PromptTokens, max(0, hit))
		}
		PriceAttempt(c.repo, &row)
	}
	defer func() {
		if c.repo == nil {
			return
		}
		row.LatencyMS = time.Since(start).Milliseconds()
		if failure != nil {
			captureUsage()
			row.Status = Failed(failure).DegradedReason
			if code := timeoutCode(reqCtx); code != "" {
				row.Status = code
			} else if ctx.Err() != nil {
				row.Status = "cancelled"
			}
		}
		_, _ = c.repo.RecordUsage(context.Background(), row)
	}()
	resp, err := c.send(req, target)
	defer permit.FinishHTTP(resp)
	received()
	if err != nil {
		var netErr net.Error
		isTimeout := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
		errCode := "network_error"
		if isTimeout {
			errCode = "timeout"
		}
		if code := timeoutCode(reqCtx); code != "" {
			errCode = code
		}

		return ChatResponse{}, &ProviderError{Code: errCode, Message: "连接 " + target.Label + " 接口失败", Status: http.StatusBadGateway}
	}
	if in.CheckCredential != nil {
		if err := in.CheckCredential(); err != nil {
			resp.Body.Close()
			return ChatResponse{}, err
		}
	}
	if !c.targetConfigured(target, requestedModel) {
		resp.Body.Close()
		return ChatResponse{}, &ProviderError{Code: "credential_changed", Message: "服务商密钥已撤销或更新。", Status: 400}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		perr := classifyHTTPStatus(target.Label, resp.StatusCode, ExtractUpstreamError(bytes.ReplaceAll(errBody, []byte(target.APIKey), []byte("***"))))

		return ChatResponse{}, perr
	}

	if in.emit != nil && (target.Provider == "ollama" || !strings.Contains(resp.Header.Get("Content-Type"), "application/json")) {
		parsed, err = readStream(reqCtx, resp.Body, target.Provider == "ollama", in.emit)
		if err != nil {
			return ChatResponse{}, err
		}
	} else if target.Provider == "ollama" {
		var data nativeResponse
		err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&data)
		if err == nil && data.Done && data.Error == "" {
			parsed.Choices = make([]completionChoice, 1)
			parsed.Choices[0].Message.Content = data.Message.Content
			parsed.Choices[0].Message.ReasoningContent = data.Message.Thinking
			parsed.Choices[0].FinishReason = "stop"
			parsed.Usage = &completionUsage{}
			parsed.Usage.PromptTokens = data.Prompt
			parsed.Usage.CompletionTokens = data.Completion
		}
	} else {
		err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&parsed)
		if err == nil && in.emit != nil && len(parsed.Choices) > 0 {
			if err := in.emit(parsed.Choices[0].Message.Delta); err != nil {
				return ChatResponse{}, err
			}
		}
	}
	if err != nil || len(parsed.Choices) == 0 {
		return ChatResponse{}, &ProviderError{Code: "invalid_response", Message: target.Label + " 返回了无效的响应格式。", Status: http.StatusBadGateway}
	}
	captureUsage()
	out := ChatResponse{
		Content:          parsed.Choices[0].Message.Content,
		ReasoningContent: parsed.Choices[0].Message.ReasoningContent,
		ToolCalls:        parsed.Choices[0].Message.ToolCalls,
		FinishReason:     parsed.Choices[0].FinishReason,
		Provider:         target.Provider,
		Model:            row.Model, PromptTokens: row.PromptTokens, CacheHitTokens: row.CacheHitTokens, CompletionTokens: row.CompletionTokens, ReasoningTokens: row.ReasoningTokens,
		EstimatedCost: UsageUSD(row), Currency: "USD",
	}
	return out, nil
}

func (c *DeepSeekClient) targetConfigured(previous ChatRouteTarget, model string) bool {
	c.mu.Lock()
	resolver := c.chainResolver
	c.mu.Unlock()
	if resolver == nil {
		return true
	}
	for _, current := range resolver(model) {
		if current.Provider == previous.Provider && current.BaseURL == previous.BaseURL &&
			current.Model == previous.Model && current.Thinking == previous.Thinking && current.NumCtx == previous.NumCtx && current.APIKey == previous.APIKey {
			return true
		}
	}
	return false
}
