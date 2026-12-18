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

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

const DefaultDeepSeekBaseURL = "https://api.deepseek.com"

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

type ToolFunctionDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ToolDef struct {
	Type     string          `json:"type"`
	Function ToolFunctionDef `json:"function"`
}

type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

type ChatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	Name       string     `json:"name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

type ChatRequest struct {
	Model       string
	FeatureTag  string
	CourseID    string
	LectureID   string
	Messages    []ChatMessage
	Tools       []ToolDef
	ToolChoice  any
	MaxTokens   int
	Temperature *float64
	JSONMode    bool
}

type ChatRouteTarget struct {
	Provider string
	Label    string
	BaseURL  string
	APIKey   string
	Model    string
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
	baseURL       string
	httpClient    *http.Client
	repo          *repo.Repository
	cacheTTL      time.Duration
	chainResolver ChatChainResolver

	mu    sync.Mutex
	cache *cachedBalance
}

func (c *DeepSeekClient) SetChainResolver(fn ChatChainResolver) {
	c.mu.Lock()
	c.chainResolver = fn
	c.mu.Unlock()
}

func (c *DeepSeekClient) BaseURL() string {
	return c.baseURL
}

func NewDeepSeekClient(baseURL string, r *repo.Repository) *DeepSeekClient {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if u == "" {
		u = DefaultDeepSeekBaseURL
	}
	return &DeepSeekClient{
		baseURL:    u,
		httpClient: &http.Client{Timeout: 120 * time.Second},
		repo:       r,
		cacheTTL:   5 * time.Minute,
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
	suffix := ""
	if strings.TrimSpace(detail) != "" {
		suffix = "（上游返回：" + strings.TrimSpace(detail) + "）"
	}
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return &ProviderError{Code: "invalid_api_key", Message: providerLabel + " API Key 无效或权限不足" + suffix, Status: code}
	case code == http.StatusPaymentRequired:
		return &ProviderError{Code: "insufficient_balance", Message: providerLabel + " 账户余额不足，请充值后再试" + suffix, Status: code}
	case code == http.StatusTooManyRequests:
		return &ProviderError{Code: "rate_limited", Message: providerLabel + " 请求过于频繁（429）" + suffix, Status: code}
	case code >= 500:
		return &ProviderError{Code: "upstream_unavailable", Message: providerLabel + " 服务暂时繁忙" + suffix, Status: code}
	default:
		return &ProviderError{Code: "upstream_error", Message: fmt.Sprintf("%s 请求失败（HTTP %d）%s", providerLabel, code, suffix), Status: code}
	}
}

func (c *DeepSeekClient) FetchBalance(ctx context.Context, apiKey string, force bool) (DeepSeekBalance, error) {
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
		return DeepSeekBalance{}, classifyHTTPStatus("DeepSeek 官方", resp.StatusCode, ExtractUpstreamError(errBody))
	}

	var raw struct {
		IsAvailable  bool          `json:"is_available"`
		BalanceInfos []BalanceItem `json:"balance_infos"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&raw); err != nil {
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

	targets := make([]ChatRouteTarget, 0, 3)
	if resolver != nil {
		targets = append(targets, resolver(reqModel)...)
	}
	trimmedKey := strings.TrimSpace(apiKey)
	if trimmedKey != "" {
		found := false
		for _, t := range targets {
			if t.APIKey == trimmedKey {
				found = true
				break
			}
		}
		if !found {
			targets = append([]ChatRouteTarget{{
				Provider: "deepseek",
				Label:    "DeepSeek 官方",
				BaseURL:  c.baseURL,
				APIKey:   trimmedKey,
				Model:    reqModel,
			}}, targets...)
		}
	}
	return targets
}

func (c *DeepSeekClient) ChatComplete(ctx context.Context, apiKey string, in ChatRequest) (ChatResponse, error) {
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
	for idx, target := range targets {
		isLast := idx == len(targets)-1
		res, err := c.chatCompleteSingle(ctx, target, in, isLast)
		if err == nil {
			res.FailoverLog = failoverLog
			return res, nil
		}
		lastErr = err
		failoverLog = append(failoverLog, fmt.Sprintf("%s(%s): %s", target.Label, target.Model, err.Error()))
		if ctx.Err() != nil {
			break
		}
	}
	if len(failoverLog) > 1 {
		return ChatResponse{}, &ProviderError{
			Code:    "all_providers_failed",
			Message: "三级推理链路均失败：" + strings.Join(failoverLog, " → "),
			Status:  http.StatusBadGateway,
		}
	}
	return ChatResponse{}, lastErr
}

func (c *DeepSeekClient) chatCompleteSingle(ctx context.Context, target ChatRouteTarget, in ChatRequest, isLastTier bool) (ChatResponse, error) {
	model := strings.TrimSpace(target.Model)
	if model == "" {
		model = "deepseek-chat"
	}
	lowerModel := strings.ToLower(model)
	isReasoner := strings.Contains(lowerModel, "reasoner") || strings.Contains(lowerModel, "deepseek-r1")

	payload := map[string]any{
		"model":    model,
		"messages": in.Messages,
		"stream":   false,
	}
	if in.MaxTokens > 0 {
		maxTok := in.MaxTokens
		// DeepSeek Reasoner / R1 counts chain-of-thought reasoning_tokens inside max_tokens;
		// ensure sufficient headroom so CoT thinking never truncates structured JSON responses.
		if isReasoner && maxTok < 6144 {
			maxTok = min(16384, max(6144, maxTok*3))
		}
		payload["max_tokens"] = maxTok
	}
	if in.Temperature != nil && !isReasoner {
		payload["temperature"] = *in.Temperature
	}
	// Some OpenAI-compatible gateways reject response_format=json_object on DeepSeek-R1; keep it for non-R1 chat models.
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
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return ChatResponse{}, err
	}

	endpoint := strings.TrimRight(strings.TrimSpace(target.BaseURL), "/")
	if endpoint == "" {
		endpoint = c.baseURL
	}
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	maxAttempts := 2
	if isLastTier {
		maxAttempts = 3
	}
	// Third-party non-streaming DeepSeek-R1 endpoints (e.g. SiliconFlow R1) can stall >120s under load;
	// bound each tier attempt so failover can degrade quickly to fast DeepSeek-V3 / next tier.
	attemptTimeout := 115 * time.Second
	if isReasoner && target.Provider != "deepseek" {
		attemptTimeout = 45 * time.Second
		maxAttempts = 1
	}

	start := time.Now()
	var resp *http.Response
	for attempt := 0; attempt < maxAttempts; attempt++ {
		reqCtx, cancelAttempt := context.WithTimeout(ctx, attemptTimeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			cancelAttempt()
			return ChatResponse{}, err
		}
		req.Header.Set("Authorization", "Bearer "+target.APIKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err = c.httpClient.Do(req)
		if err != nil {
			cancelAttempt()
			var netErr net.Error
			isTimeout := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
			if !isTimeout && attempt < maxAttempts-1 && ctx.Err() == nil {
				time.Sleep(time.Duration(attempt+1) * 300 * time.Millisecond)
				continue
			}
			errCode := "network_error"
			if isTimeout {
				errCode = "timeout"
			}
			if c.repo != nil {
				_, _ = c.repo.RecordUsage(context.Background(), repo.UsageLog{
					Provider: target.Provider, Model: model, FeatureTag: in.FeatureTag,
					CourseID: in.CourseID, LectureID: in.LectureID,
					LatencyMS: time.Since(start).Milliseconds(), Status: errCode,
				})
			}
			return ChatResponse{}, &ProviderError{Code: errCode, Message: fmt.Sprintf("连接 %s 接口失败（%v）", target.Label, err), Status: http.StatusBadGateway}
		}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < maxAttempts-1 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			cancelAttempt()
			time.Sleep(time.Duration(attempt+1) * 400 * time.Millisecond)
			continue
		}
		defer cancelAttempt()
		break
	}
	defer resp.Body.Close()
	latency := time.Since(start).Milliseconds()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		perr := classifyHTTPStatus(target.Label, resp.StatusCode, ExtractUpstreamError(errBody))
		if c.repo != nil {
			_, _ = c.repo.RecordUsage(context.Background(), repo.UsageLog{
				Provider: target.Provider, Model: model, FeatureTag: in.FeatureTag,
				CourseID: in.CourseID, LectureID: in.LectureID, LatencyMS: latency, Status: perr.Code,
			})
		}
		return ChatResponse{}, perr
	}

	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string     `json:"content"`
				ReasoningContent string     `json:"reasoning_content"`
				ToolCalls        []ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens            int64 `json:"prompt_tokens"`
			PromptCacheHitTokens    int64 `json:"prompt_cache_hit_tokens"`
			CompletionTokens        int64 `json:"completion_tokens"`
			CompletionTokensDetails struct {
				ReasoningTokens int64 `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&parsed); err != nil || len(parsed.Choices) == 0 {
		return ChatResponse{}, &ProviderError{Code: "invalid_response", Message: target.Label + " 返回了无效的响应格式。", Status: http.StatusBadGateway}
	}
	latency = time.Since(start).Milliseconds()

	usedModel := parsed.Model
	if usedModel == "" {
		usedModel = model
	}
	cost, currency := EstimateCost(usedModel, parsed.Usage.PromptTokens, parsed.Usage.PromptCacheHitTokens, parsed.Usage.CompletionTokens)
	out := ChatResponse{
		Content:          parsed.Choices[0].Message.Content,
		ReasoningContent: parsed.Choices[0].Message.ReasoningContent,
		ToolCalls:        parsed.Choices[0].Message.ToolCalls,
		FinishReason:     parsed.Choices[0].FinishReason,
		Provider:         target.Provider,
		Model:            usedModel,
		PromptTokens:     parsed.Usage.PromptTokens,
		CacheHitTokens:   parsed.Usage.PromptCacheHitTokens,
		CompletionTokens: parsed.Usage.CompletionTokens,
		ReasoningTokens:  parsed.Usage.CompletionTokensDetails.ReasoningTokens,
		EstimatedCost:    cost,
		Currency:         currency,
	}
	if c.repo != nil {
		_, _ = c.repo.RecordUsage(context.Background(), repo.UsageLog{
			Provider: target.Provider, Model: usedModel, FeatureTag: in.FeatureTag,
			CourseID: in.CourseID, LectureID: in.LectureID,
			PromptTokens: out.PromptTokens, CacheHitTokens: out.CacheHitTokens,
			CompletionTokens: out.CompletionTokens, ReasoningTokens: out.ReasoningTokens,
			EstimatedCost: cost, Currency: currency, LatencyMS: latency, Status: "ok",
		})
	}
	return out, nil
}
