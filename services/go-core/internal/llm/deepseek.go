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
	"net/http"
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

type ChatResponse struct {
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	FinishReason     string     `json:"finish_reason,omitempty"`
	Model            string     `json:"model"`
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
	baseURL    string
	httpClient *http.Client
	repo       *repo.Repository
	cacheTTL   time.Duration

	mu    sync.Mutex
	cache *cachedBalance
}

func NewDeepSeekClient(baseURL string, r *repo.Repository) *DeepSeekClient {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if u == "" {
		u = DefaultDeepSeekBaseURL
	}
	return &DeepSeekClient{
		baseURL:    u,
		httpClient: &http.Client{Timeout: 60 * time.Second},
		repo:       r,
		cacheTTL:   5 * time.Minute,
	}
}

func hashKey(apiKey string) string {
	sum := sha256.Sum256([]byte(apiKey))
	return hex.EncodeToString(sum[:])
}

func classifyHTTPStatus(code int) *ProviderError {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return &ProviderError{Code: "invalid_api_key", Message: "DeepSeek API Key 无效或权限不足，请检查后重试。", Status: code}
	case code == http.StatusPaymentRequired:
		return &ProviderError{Code: "insufficient_balance", Message: "DeepSeek 账户余额不足，请充值后再试。", Status: code}
	case code == http.StatusTooManyRequests:
		return &ProviderError{Code: "rate_limited", Message: "DeepSeek 请求过于频繁（429），请稍后重试。", Status: code}
	case code >= 500:
		return &ProviderError{Code: "upstream_unavailable", Message: "DeepSeek 服务暂时繁忙，请稍后重试。", Status: code}
	default:
		return &ProviderError{Code: "upstream_error", Message: fmt.Sprintf("DeepSeek 请求失败（HTTP %d）。", code), Status: code}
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
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return DeepSeekBalance{}, classifyHTTPStatus(resp.StatusCode)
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

func (c *DeepSeekClient) ChatComplete(ctx context.Context, apiKey string, in ChatRequest) (ChatResponse, error) {
	if strings.TrimSpace(apiKey) == "" {
		return ChatResponse{}, &ProviderError{Code: "missing_api_key", Message: "尚未配置 DeepSeek API Key。", Status: http.StatusBadRequest}
	}
	model := in.Model
	if model == "" {
		model = "deepseek-chat"
	}
	payload := map[string]any{
		"model":    model,
		"messages": in.Messages,
		"stream":   false,
	}
	if in.MaxTokens > 0 {
		payload["max_tokens"] = in.MaxTokens
	}
	if in.Temperature != nil && model != "deepseek-reasoner" {
		payload["temperature"] = *in.Temperature
	}
	if in.JSONMode && len(in.Tools) == 0 {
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

	start := time.Now()
	var resp *http.Response
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(bodyBytes))
		if err != nil {
			return ChatResponse{}, err
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err = c.httpClient.Do(req)
		if err != nil {
			if attempt < 2 && ctx.Err() == nil {
				time.Sleep(time.Duration(attempt+1) * 300 * time.Millisecond)
				continue
			}
			return ChatResponse{}, &ProviderError{Code: "network_error", Message: "连接 DeepSeek 接口失败，请检查网络或重试。", Status: http.StatusBadGateway}
		}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < 2 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			time.Sleep(time.Duration(attempt+1) * 400 * time.Millisecond)
			continue
		}
		break
	}
	defer resp.Body.Close()
	latency := time.Since(start).Milliseconds()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		perr := classifyHTTPStatus(resp.StatusCode)
		if c.repo != nil {
			_, _ = c.repo.RecordUsage(context.Background(), repo.UsageLog{
				Provider: "deepseek", Model: model, FeatureTag: in.FeatureTag,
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
		return ChatResponse{}, &ProviderError{Code: "invalid_response", Message: "DeepSeek 返回了无效的响应格式。", Status: http.StatusBadGateway}
	}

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
			Provider: "deepseek", Model: usedModel, FeatureTag: in.FeatureTag,
			CourseID: in.CourseID, LectureID: in.LectureID,
			PromptTokens: out.PromptTokens, CacheHitTokens: out.CacheHitTokens,
			CompletionTokens: out.CompletionTokens, ReasoningTokens: out.ReasoningTokens,
			EstimatedCost: cost, Currency: currency, LatencyMS: latency, Status: "ok",
		})
	}
	return out, nil
}
