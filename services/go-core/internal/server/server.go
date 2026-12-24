package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/crosscourse"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/eval"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/mcp"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/models"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rsi"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
)

var Version = "dev"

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
	mediaUploadMu                 sync.Mutex
	mediaSplitMu                  sync.Mutex
	batchCancels                  sync.Map
	mockAvailable, indexAvailable chan struct{}
	quota                         *llm.Quota
	models                        *models.Manager
	localMu                       sync.Mutex
	lastProbe                     time.Time
	deps                          Dependencies
	mux                           *http.ServeMux
	storageFilesMu                sync.Mutex
	documentUploadMu              sync.Mutex
	documentAvailable             chan struct{}
	snapshotAvailable             chan struct{}
	documentClaims                sync.Map
	audioSessionMu                sync.Mutex
	audioClaimsMu                 sync.Mutex
	audioClaims                   map[string]bool
	audioAvailable                chan struct{}
	audioRecover                  chan struct{}
	translationAvailable          chan struct{}
	liveASR                       liveASRRegistry
	asrSettingMu                  sync.Mutex
	asrSetting                    asrPreference
	liveBreaker                   llm.Breaker
	ocrBreaker                    llm.Breaker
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
		transport := deps.Vault.Transport()
		deps.DeepSeek.SetTransport(transport)
		deps.ASR.SetTransport(transport)
		vault := deps.Vault
		vault.SetDeepSeekBaseURL(deps.DeepSeek.BaseURL())
		deps.DeepSeek.SetChainResolver(func(reqModel string) []llm.ChatRouteTarget {
			raw := vault.ResolveChatChain(reqModel)
			out := make([]llm.ChatRouteTarget, 0, len(raw))
			for _, t := range raw {
				out = append(out, llm.ChatRouteTarget{
					Provider: t.Provider, Label: t.Label, BaseURL: t.BaseURL, APIKey: t.APIKey, Model: t.Model, Thinking: t.Thinking, NumCtx: t.NumCtx,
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
	if deps.Tracer != nil {
		deps.Tracer.SetRedactor(deps.Vault.Redact)
	}
	if deps.RAG == nil && deps.Store != nil {
		deps.RAG = rag.NewEngine(deps.Store, deps.Repo, deps.DeepSeek)
	}
	if deps.RAG != nil && deps.Vault != nil {
		vault := deps.Vault
		deps.RAG.SetReranker(vault)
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
		deps.RAG.Embedder().SetTransport(llm.EmbeddingTransport{Base: vault.Transport()})
		deps.RAG.Embedder().SetCredentialCheck(func(key, endpoint, model string) bool {
			for _, target := range vault.ResolveEmbeddingChain() {
				base := strings.TrimRight(target.BaseURL, "/")
				if !strings.HasSuffix(base, "/embeddings") {
					base += "/embeddings"
				}
				if endpoint == base && model == target.Model && key == target.APIKey {
					return true
				}
			}
			return false
		})
	}
	if deps.Sandbox == nil && deps.Worker != nil {
		deps.Sandbox = agent.NewWorkerSandbox(deps.Worker)
	}
	if deps.RAGAgent == nil && deps.RAG != nil {
		deps.RAGAgent = agent.NewRAGAgent(deps.Repo, deps.RAG, deps.DeepSeek, deps.Skills, deps.Tracer, deps.Sandbox)
	}
	if deps.Verifier == nil {
		deps.Verifier = agent.NewVerifierAgent(deps.Repo, deps.DeepSeek, deps.Tracer, deps.Sandbox)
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
		deps.MCPServer.Version = Version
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
	if deps.RSI != nil && deps.Eval != nil {
		deps.RSI.SetGoldenGate(deps.Eval.PromotionGate(deps.Vault))
	}
	// Shared across clients and credential reuse. Eight background slots
	// leave one interactive and two live slots at full capacity.
	quota := llm.NewQuota(11, 240)
	if deps.DeepSeek != nil {
		deps.DeepSeek.SetQuota(quota)
	}
	if deps.RAG != nil {
		deps.RAG.Embedder().SetQuota(quota)
	}
	deps.ASR.SetQuota(quota)
	s := &Server{quota: quota, mockAvailable: make(chan struct{}, 1), indexAvailable: make(chan struct{}, 1),
		deps: deps, mux: http.NewServeMux(),
		audioClaims:    make(map[string]bool),
		audioAvailable: make(chan struct{}, 1), audioRecover: make(chan struct{}, 1), translationAvailable: make(chan struct{}, 1),
		documentAvailable: make(chan struct{}, 1), snapshotAvailable: make(chan struct{}, 1),
	}
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/system/status", s.requireAuth(s.handleSystemStatus))
	s.mux.HandleFunc("POST /api/v1/secrets/sync", s.requireAuth(s.handleSecretsSync))
	s.mux.HandleFunc("POST /api/v1/system/shutdown", s.requireAuth(s.handleShutdown))
	s.mux.HandleFunc("POST /api/v1/tutor/sessions/{sessionId}/messages/stream", s.stream("socratic_tutor", 900, s.handleSendTutorTurn))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/qa/stream", s.stream("grounded_qa", 900, s.handleGroundedQA))
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/catchup/stream", s.stream("live_catchup", 700, s.handleLectureCatchup))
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
	s.registerGolden()
	s.registerWorkflows()
	s.registerModels()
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
		if origin != "" && !allowedOrigin(origin) && !isLiveASRFileSocket(r) {
			writeError(w, http.StatusForbidden, "origin_rejected", "Origin is not allowed")
			return
		}
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Last-Event-ID, Prefer")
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
	s.refreshLocal(ctx, false)
	courses, err := s.deps.Repo.ListCourses(ctx)
	spend, spendErr := s.deps.Repo.SpendGuard(ctx)
	if spendErr != nil {
		spend.Paused = true
		spend.PauseReason = repo.ErrBudgetUnavailable.Error()
	}
	providers := s.deps.Vault.Status()
	health := s.routeHealth()
	cfg := s.deps.Vault.Settings()
	var workerStatus worker.Status
	if s.deps.Worker != nil {
		workerStatus = s.deps.Worker.Status()
	} else {
		workerStatus = worker.Status{State: "disabled"}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":          Version,
		"db":               dbHealth,
		"worker":           workerStatus,
		"providers":        providers,
		"features":         features,
		"routes_health":    health,
		"routing_settings": cfg, "spend_guard": spend,
		"effective_models":      effectiveModels(cfg, health),
		"deepseek_ocr_disabled": cfg.DeepSeekOCRModel != "",
		"local_llm":             s.deps.Vault.LocalInfo(),
		"onboarding_needed":     err == nil && len(courses) == 0 && len(providers.ChatChain) == 0 && !providers.CloudASR && !providers.BailianASRConfigured,
		"recovered_lectures":    s.deps.RecoveredLectures,
		"checked_at":            time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) resolveChatKey() (string, bool) {
	if s.deps.Vault == nil {
		return "", false
	}
	return s.deps.Vault.ResolveChatKey()
}

func (s *Server) handleSecretsSync(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var payload secrets.Patch
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "Invalid secret sync payload")
		return
	}
	if payload.Validate() != nil {
		writeError(w, 400, "invalid_route", "Invalid model, proxy or endpoint")
		return
	}
	rev := s.deps.Vault.ChatRevision()
	cloudASRChanged := s.applyRoutes(payload)
	if payload.LocalLLMBaseURL != nil || payload.LocalLLMEnabled != nil || payload.LocalLLMModel != nil {
		s.refreshLocal(r.Context(), true)
	}
	status := s.deps.Vault.Status()
	if cloudASRChanged {
		notifyAudioWorker(s.audioRecover)
	}
	if rev != s.deps.Vault.ChatRevision() || payload.DeepSeek != nil || payload.Vision != nil || payload.SiliconFlow != nil || payload.Embedding != nil {
		notifyAudioWorker(s.translationAvailable)
		if len(status.OCRChain) > 0 && s.deps.Repo != nil {
			_ = s.deps.Repo.ResumeDocumentOCRWithCredentials(r.Context())
		}
		s.WakeDocumentProcessing()
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": status})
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
	if stream, ok := w.(*replyStream); ok {
		stream.finish(status, data)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
