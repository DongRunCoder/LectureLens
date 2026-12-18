package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/crosscourse"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/eval"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/mcp"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rsi"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
)

const Version = "0.2.0"

type Dependencies struct {
	Store             *db.Store
	Repo              *repo.Repository
	DeepSeek          *llm.DeepSeekClient
	ASR               *asr.HybridRouter
	Hub               *LiveHub
	Vault             *secrets.Vault
	Skills            *skills.Registry
	Tracer            *trace.Tracer
	RAG               *rag.Engine
	RAGAgent          *agent.RAGAgent
	Sandbox           agent.SandboxRunner
	Verifier          *agent.VerifierAgent
	Memory            *memory.CognitiveStore
	Tutor             *agent.SocraticTutor
	MCPServer         *mcp.Server
	Canvas            *mcp.CanvasBridge
	CrossCourse       *crosscourse.Analyzer
	RSI               *rsi.Engine
	Eval              *eval.Harness
	Worker            *worker.Supervisor
	DocWorker         WorkerHeaderCaller
	DataDir           string
	RecoveredLectures int64
	Token             string
	OnShutdown        func()
}

type Server struct {
	deps Dependencies
	mux  *http.ServeMux
}

func New(deps Dependencies) *Server {
	if deps.Repo == nil && deps.Store != nil {
		deps.Repo = repo.New(deps.Store)
	}
	if deps.DeepSeek == nil {
		deps.DeepSeek = llm.NewDeepSeekClient("", deps.Repo)
	}
	if deps.ASR == nil {
		var workerCaller asr.WorkerCaller
		if deps.Worker != nil {
			workerCaller = deps.Worker
		}
		deps.ASR = asr.NewHybridRouter("", workerCaller, deps.Repo)
	}
	if deps.Hub == nil {
		deps.Hub = NewLiveHub()
	}
	if deps.Vault == nil {
		deps.Vault = secrets.NewVault()
	}
	if deps.DeepSeek != nil && deps.Vault != nil {
		baseDS := deps.DeepSeek.BaseURL()
		vault := deps.Vault
		deps.DeepSeek.SetChainResolver(func(reqModel string) []llm.ChatRouteTarget {
			raw := vault.ResolveChatChain(reqModel)
			out := make([]llm.ChatRouteTarget, 0, len(raw))
			for _, t := range raw {
				u := t.BaseURL
				if t.Provider == "deepseek" && baseDS != "" {
					u = baseDS
				}
				out = append(out, llm.ChatRouteTarget{
					Provider: t.Provider, Label: t.Label, BaseURL: u, APIKey: t.APIKey, Model: t.Model,
				})
			}
			return out
		})
	}
	if deps.Skills == nil {
		if reg, err := skills.NewRegistry(deps.DataDir); err == nil {
			deps.Skills = reg
		}
	}
	if deps.Tracer == nil && deps.Store != nil {
		deps.Tracer = trace.NewTracer(deps.Store)
	}
	if deps.RAG == nil && deps.Store != nil {
		deps.RAG = rag.NewEngine(deps.Store, deps.Repo, deps.DeepSeek)
	}
	if deps.RAG != nil && deps.Vault != nil {
		vault := deps.Vault
		deps.RAG.SetEmbeddingChainResolver(func() []rag.EmbeddingRouteTarget {
			raw := vault.ResolveEmbeddingChain()
			out := make([]rag.EmbeddingRouteTarget, 0, len(raw))
			for _, t := range raw {
				out = append(out, rag.EmbeddingRouteTarget{
					Provider: t.Provider, Label: t.Label, BaseURL: t.BaseURL, APIKey: t.APIKey, Model: t.Model,
				})
			}
			return out
		})
	}
	if deps.Sandbox == nil && deps.Worker != nil {
		deps.Sandbox = agent.NewWorkerSandbox(deps.Worker)
	}
	if deps.RAGAgent == nil && deps.RAG != nil {
		deps.RAGAgent = agent.NewRAGAgent(deps.Repo, deps.RAG, deps.DeepSeek, deps.Skills, deps.Tracer, deps.Sandbox)
	}
	if deps.Verifier == nil {
		deps.Verifier = agent.NewVerifierAgent(deps.Repo, deps.DeepSeek, deps.Skills, deps.Tracer, deps.Sandbox)
	}
	if deps.Memory == nil && deps.Store != nil {
		deps.Memory = memory.NewCognitiveStore(deps.Store)
	}
	if deps.Tutor == nil && deps.Store != nil {
		deps.Tutor = agent.NewSocraticTutor(deps.Store, deps.Repo, deps.RAG, deps.Memory, deps.DeepSeek, deps.Skills, deps.Tracer, deps.Verifier)
	}
	if deps.CrossCourse == nil && deps.Store != nil {
		deps.CrossCourse = crosscourse.NewAnalyzer(deps.Store, deps.Repo, deps.RAG, deps.DeepSeek, deps.Tracer)
	}
	if deps.MCPServer == nil && deps.Store != nil {
		deps.MCPServer = mcp.NewServer(deps.Repo, deps.RAG, deps.Memory, deps.Skills, deps.Tracer)
	}
	if deps.MCPServer != nil && deps.CrossCourse != nil {
		deps.MCPServer.SetCrossCourseProvider(deps.CrossCourse)
	}
	if deps.Canvas == nil && deps.Store != nil {
		deps.Canvas = mcp.NewCanvasBridge(deps.Store, deps.Repo, deps.RAG, deps.Tracer)
	}
	if deps.RSI == nil && deps.Store != nil {
		deps.RSI = rsi.NewEngine(deps.Store, deps.Skills, deps.DeepSeek, deps.Tracer, nil)
	}
	if deps.Eval == nil && deps.Store != nil {
		deps.Eval = eval.NewHarness(deps.Store, deps.DeepSeek, deps.Skills, deps.Sandbox, deps.Tracer)
	}
	s := &Server{deps: deps, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/system/status", s.requireAuth(s.handleSystemStatus))
	s.mux.HandleFunc("POST /api/v1/secrets/sync", s.requireAuth(s.handleSecretsSync))
	s.mux.HandleFunc("POST /api/v1/system/shutdown", s.requireAuth(s.handleShutdown))
	s.registerCourseRoutes()
	s.registerUsageRoutes()
	s.registerLiveRoutes()
	s.registerReviewRoutes()
	s.registerIntelRoutes()
	s.registerExamRoutes()
	s.registerStudyRoutes()
	s.registerSkillAndTraceRoutes()
	s.registerRAGRoutes()
	s.registerVerifierRoutes()
	s.registerTutorAndMemoryRoutes()
	s.registerMCPRoutes()
	s.registerCrossCourseRoutes()
	s.registerRSIRoutes()
	s.registerEvalRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.corsAndOriginMiddleware(s.mux)
}

func allowedOrigin(origin string) bool {
	if origin == "" || origin == "null" {
		// Empty origin comes from native Electron Main / curl; "null" comes from packaged file:// Electron renderer.
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme == "app" && u.Host == "lecture-lens" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	return host == "127.0.0.1" || host == "localhost"
}

func (s *Server) corsAndOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && !allowedOrigin(origin) {
			writeError(w, http.StatusForbidden, "origin_rejected", "Origin is not allowed")
			return
		}
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Missing bearer token")
			return
		}
		provided := auth[len(prefix):]
		if s.deps.Token == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(s.deps.Token)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Invalid bearer token")
			return
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": Version})
}

func (s *Server) handleSystemStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	dbHealth := s.deps.Store.HealthCheck(ctx)
	var workerStatus worker.Status
	if s.deps.Worker != nil {
		workerStatus = s.deps.Worker.Status()
	} else {
		workerStatus = worker.Status{State: "disabled"}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":            Version,
		"db":                 dbHealth,
		"worker":             workerStatus,
		"providers":          s.deps.Vault.Status(),
		"recovered_lectures": s.deps.RecoveredLectures,
		"checked_at":         time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) resolveChatKey() (string, bool) {
	if s.deps.Vault == nil {
		return "", false
	}
	return s.deps.Vault.ResolveChatKey()
}

func (s *Server) ocrHeaders() map[string]string {
	headers := map[string]string{}
	if s.deps.Vault == nil {
		return headers
	}
	if dsKey, ok := s.deps.Vault.Get(secrets.ProviderDeepSeek); ok && strings.TrimSpace(dsKey) != "" {
		headers["X-DeepSeek-Api-Key"] = dsKey
	}
	if sfKey, ok := s.deps.Vault.ResolveSiliconFlowKey(); ok && strings.TrimSpace(sfKey) != "" {
		headers["X-SiliconFlow-Api-Key"] = sfKey
	}
	if vKey, ok := s.deps.Vault.Get(secrets.ProviderVision); ok && strings.TrimSpace(vKey) != "" {
		headers["X-Vision-Api-Key"] = vKey
	}
	return headers
}

func (s *Server) handleSecretsSync(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var payload struct {
		DeepSeek         *string `json:"deepseek"`
		SiliconFlow      *string `json:"siliconflow"`
		Vision           *string `json:"vision"`
		CloudASR         *string `json:"cloud_asr"`
		Embedding        *string `json:"embedding"`
		EmbeddingBaseURL *string `json:"embedding_base_url"`
		EmbeddingModel   *string `json:"embedding_model"`
		CanvasToken      *string `json:"canvas_token"`
		CanvasBaseURL    *string `json:"canvas_base_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "Invalid secret sync payload")
		return
	}
	if payload.DeepSeek != nil {
		s.deps.Vault.Set(secrets.ProviderDeepSeek, *payload.DeepSeek)
	}
	if payload.SiliconFlow != nil {
		s.deps.Vault.Set(secrets.ProviderSiliconFlow, *payload.SiliconFlow)
	}
	if payload.Vision != nil {
		s.deps.Vault.Set(secrets.ProviderVision, *payload.Vision)
	}
	if payload.CloudASR != nil {
		s.deps.Vault.Set(secrets.ProviderCloudASR, *payload.CloudASR)
	}
	if payload.Embedding != nil {
		s.deps.Vault.Set(secrets.ProviderEmbedding, *payload.Embedding)
	}
	if payload.CanvasToken != nil {
		s.deps.Vault.Set(secrets.ProviderCanvasToken, *payload.CanvasToken)
	}
	if payload.EmbeddingBaseURL != nil || payload.EmbeddingModel != nil {
		st := s.deps.Vault.Status()
		baseURL, model := st.EmbeddingBaseURL, st.EmbeddingModel
		if payload.EmbeddingBaseURL != nil {
			baseURL = *payload.EmbeddingBaseURL
			if payload.EmbeddingModel == nil {
				model = ""
			}
		}
		if payload.EmbeddingModel != nil {
			model = *payload.EmbeddingModel
		}
		s.deps.Vault.SetEmbeddingEndpoint(baseURL, model)
	}
	if payload.CanvasBaseURL != nil {
		s.deps.Vault.SetCanvasBaseURL(*payload.CanvasBaseURL)
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": s.deps.Vault.Status()})
}

func (s *Server) handleShutdown(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "shutting_down"})
	if s.deps.OnShutdown != nil {
		go func() {
			time.Sleep(50 * time.Millisecond)
			s.deps.OnShutdown()
		}()
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
