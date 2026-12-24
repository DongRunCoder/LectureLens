package server

import (
	"context"
	"encoding/json"
	"errors"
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
	s.mux.HandleFunc("PUT /api/v1/usage/budget", s.requireAuth(s.handleUsageBudget))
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
	services, err := s.usageServices(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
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
			svc := services["deepseek"]
			svc.Source = "live"
			services["deepseek"] = svc
		}
	}

	qwenSection := map[string]any{
		"configured":             visionConfigured,
		"live_balance_supported": false,
		"console_url":            qwenBillingConsoleURL,
		"notice":                 "阿里云百炼兼容 API Key 不开放账户余额接口；为保护账号安全不收集阿里云 AK/SK，下方已自动记录本地精确 Token 消耗与估算费用。",
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"services": services, "deepseek": dsSection,
		"qwen": qwenSection,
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
	if !supportedProbe(provider) {
		writeError(w, 400, "unsupported_provider", "不支持该服务的连接测试。")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.probeProvider(ctx, provider, nil))
}

func (s *Server) embeddingClient() *rag.EmbeddingClient {
	if s.deps.RAG != nil && s.deps.RAG.Embedder() != nil {
		return s.deps.RAG.Embedder()
	}
	return rag.NewEmbeddingClient(s.deps.Repo)
}

func writeSpendPause(w http.ResponseWriter, err error) bool {
	if reason := repo.SpendPause(err); reason != "" {
		writeError(w, 409, reason, "后台任务已暂停，请检查本月预算和模型费率。")
		return true
	}
	return false
}

func (s *Server) handleUsageBudget(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MonthlyHard *float64          `json:"monthly_hard_cny"`
		MonthlySoft float64           `json:"monthly_soft_cny"`
		DailyHard   float64           `json:"daily_hard_cny"`
		Rates       []repo.CustomRate `json:"custom_rates"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body.MonthlyHard == nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid_budget", "请输入月度上限，填写 0 可关闭。")
		return
	}
	for _, rate := range body.Rates {
		if !secrets.SafeModel(rate.Model) || secrets.LooksLikeSecret(rate.Model) {
			writeError(w, 400, "invalid_model", "模型名称无效。")
			return
		}
	}
	cfg := repo.BudgetConfig{MonthlyHardCNY: *body.MonthlyHard, MonthlySoftCNY: body.MonthlySoft, DailyHardCNY: body.DailyHard, CustomRates: body.Rates}
	if err := s.deps.Repo.SetBudget(r.Context(), cfg); err != nil {
		writeRepoError(w, err)
		return
	}
	guard, err := s.deps.Repo.SpendGuard(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, 200, guard)
}
