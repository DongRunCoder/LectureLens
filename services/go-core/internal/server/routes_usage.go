package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

const qwenBillingConsoleURL = "https://bailian.console.aliyun.com/"

func (s *Server) registerUsageRoutes() {
	s.mux.HandleFunc("GET /api/v1/usage/summary", s.requireAuth(s.handleUsageSummary))
	s.mux.HandleFunc("GET /api/v1/usage/balance", s.requireAuth(s.handleUsageBalance))
	s.mux.HandleFunc("POST /api/v1/providers/test", s.requireAuth(s.handleProviderTest))
}

func usageFilter(q url.Values) (repo.UsageFilter, error) {
	f := repo.UsageFilter{CourseID: q.Get("course_id"), Provider: q.Get("provider"), Feature: q.Get("feature"), Status: q.Get("status")}
	for _, key := range []string{"tz_offset_min", "limit", "offset"} {
		if !q.Has(key) {
			continue
		}
		n, err := strconv.Atoi(q.Get(key))
		if err != nil {
			return f, repo.ErrInvalidInput
		}
		switch key {
		case "tz_offset_min":
			if n < -12*60 || n > 14*60 {
				return f, repo.ErrInvalidInput
			}
			f.Location = time.FixedZone("client", n*60)
		case "limit":
			if n < 1 || n > 200 {
				return f, repo.ErrInvalidInput
			}
			f.Limit = n
		case "offset":
			if n < 0 {
				return f, repo.ErrInvalidInput
			}
			f.Offset = n
		}
	}
	return f, nil
}
func (s *Server) handleUsageSummary(w http.ResponseWriter, r *http.Request) {
	filter, err := usageFilter(r.URL.Query())
	if err != nil {
		writeError(w, 400, "invalid_usage_filter", "时区或分页参数无效。")
		return
	}
	summary, err := s.deps.Repo.FilterUsage(r.Context(), filter)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleUsageBalance(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") == "true"
	dsKey, dsConfigured := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	_, visionConfigured := s.deps.Vault.Get(secrets.ProviderVision)

	dsSection := map[string]any{
		"configured":             dsConfigured,
		"live_balance_supported": true,
	}
	if dsConfigured && s.deps.DeepSeek != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		bal, err := s.deps.DeepSeek.FetchBalance(ctx, dsKey, force)
		if err != nil {
			var perr *llm.ProviderError
			if errors.As(err, &perr) {
				dsSection["error_code"] = perr.Code
				dsSection["error_message"] = perr.Message
			} else {
				dsSection["error_code"] = "balance_fetch_failed"
				dsSection["error_message"] = "查询 DeepSeek 官方余额失败，请稍后重试。"
			}
		} else {
			dsSection["balance"] = bal
		}
	}

	qwenSection := map[string]any{
		"configured":             visionConfigured,
		"live_balance_supported": false,
		"console_url":            qwenBillingConsoleURL,
		"notice":                 "阿里云百炼兼容 API Key 不开放账户余额接口；为保护账号安全不收集阿里云 AK/SK，下方已自动记录本地精确 Token 消耗与估算费用。",
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"deepseek": dsSection,
		"qwen":     qwenSection,
	})
}

func (s *Server) handleProviderTest(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024)
	var body struct {
		Provider string `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "请求体格式无效。")
		return
	}
	provider := strings.ToLower(strings.TrimSpace(body.Provider))
	if provider == "dashscope" {
		provider = "qwen"
	}
	if provider != "" {
		s.deps.DeepSeek.ResetCircuit(provider)
		s.ocrBreaker.Reset(provider)
		if provider == "qwen" || provider == "siliconflow" {
			s.embeddingClient().ResetCircuit(provider)
		}
	}
	switch provider {
	case "deepseek":
		s.testDeepSeekProvider(w, r)
	case "siliconflow":
		s.testSiliconFlowProvider(w, r)
	case "qwen", "dashscope":
		s.testDashScopeProvider(w, r)
	case "embedding":
		s.embeddingClient().ResetCircuit("")
		s.testEmbeddingProvider(w, r)
	default:
		writeError(w, http.StatusBadRequest, "unsupported_provider", "仅支持测试 deepseek / siliconflow / qwen / embedding 连通性。")
	}
}

func (s *Server) testDeepSeekProvider(w http.ResponseWriter, r *http.Request) {
	key, ok := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"provider":      "deepseek",
			"error_code":    "missing_api_key",
			"error_message": "请先在设置中保存 DeepSeek 官方 API Key。",
		})
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	bal, err := s.deps.DeepSeek.FetchBalance(ctx, key, true)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		var perr *llm.ProviderError
		if errors.As(err, &perr) {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":            false,
				"provider":      "deepseek",
				"latency_ms":    latency,
				"error_code":    perr.Code,
				"error_message": perr.Message,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"provider":      "deepseek",
			"latency_ms":    latency,
			"error_code":    "network_error",
			"error_message": "无法连接 DeepSeek 官方服务：" + err.Error(),
		})
		return
	}
	detail := fmt.Sprintf("DeepSeek 官方连通正常（0 Token 探测，%d ms）", latency)
	if len(bal.Balances) > 0 {
		detail = fmt.Sprintf("DeepSeek 官方连通正常（余额 %s %s，%d ms）", bal.Balances[0].Currency, bal.Balances[0].TotalBalance, latency)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"provider":   "deepseek",
		"base_url":   s.deps.DeepSeek.BaseURL(),
		"latency_ms": latency,
		"detail":     detail,
		"balance":    bal,
	})
}

func (s *Server) testSiliconFlowProvider(w http.ResponseWriter, r *http.Request) {
	key, ok := s.deps.Vault.ResolveSiliconFlowKey()
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"provider":      "siliconflow",
			"error_code":    "missing_api_key",
			"error_message": "请先保存硅基流动 API Key（或先点硅基流动预设并填入 Key）。",
		})
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 12 * time.Second, Transport: s.deps.Vault.Transport()}
	// SiliconFlow retired legacy /v1/user/info (HTTP 410 / code 20092); /v1/models is the canonical 0-token auth & catalog probe.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, secrets.DefaultSiliconFlowBaseURL+"/models", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "provider": "siliconflow", "error_message": err.Error()})
		return
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"provider":      "siliconflow",
			"base_url":      secrets.DefaultSiliconFlowBaseURL,
			"latency_ms":    latency,
			"error_code":    "network_error",
			"error_message": "无法连接硅基流动接口：" + err.Error(),
		})
		return
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode != http.StatusOK {
		detail := llm.ExtractUpstreamError(bytes.ReplaceAll(bodyBytes, []byte(key), []byte("***")))
		msg := fmt.Sprintf("硅基流动鉴权或接口异常（HTTP %d）", resp.StatusCode)
		if detail != "" {
			msg += "：" + detail
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"provider":      "siliconflow",
			"base_url":      secrets.DefaultSiliconFlowBaseURL,
			"latency_ms":    latency,
			"error_code":    fmt.Sprintf("http_%d", resp.StatusCode),
			"error_message": msg,
		})
		return
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	modelCount := 0
	if json.Unmarshal(bodyBytes, &parsed) == nil {
		modelCount = len(parsed.Data)
	}
	detail := fmt.Sprintf("硅基流动鉴权与模型目录连通正常（0 Token 探测，可用模型 %d 个，%d ms；余额请见 cloud.siliconflow.cn）", modelCount, latency)
	if modelCount == 0 {
		detail = fmt.Sprintf("硅基流动连通正常（0 Token 探测，%d ms）", latency)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"provider":   "siliconflow",
		"base_url":   secrets.DefaultSiliconFlowBaseURL,
		"latency_ms": latency,
		"detail":     detail,
	})
}

func (s *Server) testDashScopeProvider(w http.ResponseWriter, r *http.Request) {
	key, ok := s.deps.Vault.Get(secrets.ProviderVision)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"provider":      "qwen",
			"error_code":    "missing_api_key",
			"error_message": "请先在设置中保存阿里云百炼 API Key。",
		})
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	embClient := s.embeddingClient()
	res, err := embClient.EmbedTexts(ctx, key, secrets.DefaultDashScopeBaseURL, secrets.DefaultEmbeddingModel, "", []string{"ping"})
	latency := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"provider":      "qwen",
			"base_url":      secrets.DefaultDashScopeBaseURL,
			"model":         secrets.DefaultEmbeddingModel,
			"latency_ms":    latency,
			"error_code":    "upstream_error",
			"error_message": err.Error(),
		})
		return
	}
	dims := 0
	if len(res.Vectors) > 0 {
		dims = len(res.Vectors[0])
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"provider":   "qwen",
		"base_url":   secrets.DefaultDashScopeBaseURL,
		"model":      res.Model,
		"dimensions": dims,
		"latency_ms": latency,
		"detail":     fmt.Sprintf("阿里云百炼兜底通道连通正常（%s · %d 维 · %d ms）", res.Model, dims, latency),
	})
}

func (s *Server) testEmbeddingProvider(w http.ResponseWriter, r *http.Request) {
	chain := s.deps.Vault.ResolveEmbeddingChain()
	if len(chain) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"provider":      "embedding",
			"error_code":    "missing_api_key",
			"error_message": "请先配置硅基流动 Key、百炼 Key 或独立 Embedding Key 后再测试。",
		})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	embClient := s.embeddingClient()
	attempts := make([]string, 0, len(chain))

	for idx, target := range chain {
		start := time.Now()
		res, err := embClient.EmbedTexts(ctx, target.APIKey, target.BaseURL, target.Model, "", []string{"Bellman optimality equation"})
		latency := time.Since(start).Milliseconds()
		if err == nil && len(res.Vectors) > 0 && len(res.Vectors[0]) > 0 {
			dims := len(res.Vectors[0])
			fallbackUsed := idx > 0
			detail := fmt.Sprintf("编码模型连通正常：%s · %s（%d 维 · %d ms）", target.Label, res.Model, dims, latency)
			if fallbackUsed {
				detail = fmt.Sprintf("主端点异常，已自动兜底切换至 %s · %s（%d 维 · %d ms）", target.Label, res.Model, dims, latency)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":            true,
				"provider":      target.Provider,
				"base_url":      target.BaseURL,
				"model":         res.Model,
				"dimensions":    dims,
				"latency_ms":    latency,
				"fallback_used": fallbackUsed,
				"attempts":      attempts,
				"detail":        detail,
			})
			return
		}
		errMsg := "空向量返回"
		if err != nil {
			errMsg = llm.ScrubSecrets(err.Error())
		}
		attempts = append(attempts, errMsg)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            false,
		"provider":      chain[0].Provider,
		"base_url":      llm.ScrubSecrets(chain[0].BaseURL),
		"model":         llm.ScrubSecrets(chain[0].Model),
		"attempts":      attempts,
		"error_code":    "all_embedding_providers_failed",
		"error_message": llm.ScrubSecrets(strings.Join(attempts, " → ")),
	})
}

func (s *Server) embeddingClient() *rag.EmbeddingClient {
	if s.deps.RAG != nil && s.deps.RAG.Embedder() != nil {
		return s.deps.RAG.Embedder()
	}
	return rag.NewEmbeddingClient(s.deps.Repo)
}
