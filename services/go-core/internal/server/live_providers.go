package server

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type liveRoute struct {
	route   llm.Route
	key     string
	done    <-chan struct{}
	bailian secrets.BailianASRCredentials
}
type liveLink struct {
	asr.LiveSession
	route    liveRoute
	hotwords bool
	notice   string
	cancel   context.CancelFunc
}

func (s *Server) liveRoutes(requested string) []liveRoute {
	b, _ := s.deps.Vault.CaptureBailianASRCredentials()
	key, done := s.deps.Vault.DeepgramCredentials()
	ws, _, _ := asr.BailianWorkspaceURLs(b.Workspace, b.Region)
	bailian := liveRoute{llm.Route{Capability: "live_asr", Provider: "bailian", BaseURL: ws, Model: "fun-asr-realtime"}, b.APIKey, b.Done, b}
	dg := liveRoute{route: llm.Route{Capability: "live_asr", Provider: "deepgram", BaseURL: asr.DeepgramEndpoint, Model: "nova-3"}, key: key, done: done}
	req, _ := http.NewRequest("GET", "https://api.deepgram.com", nil)
	proxy, _ := s.deps.Vault.Proxy(req)
	routes := []liveRoute{bailian, dg}
	if proxy != nil || b.Region == "ap-southeast-1" {
		routes = []liveRoute{dg, bailian}
	}
	var enabled []liveRoute
	for _, r := range routes {
		if requested != "auto" && requested != r.route.Provider {
			continue
		}
		if r.key == "" || r.route.Provider == "bailian" && !b.Configured() {
			continue
		}
		enabled = append(enabled, r)
	}
	return enabled
}

func (s *Server) openLive(ctx context.Context, route liveRoute, courseID string, terms []asr.BailianHotword) *liveLink {
	finish := s.liveBreaker.Begin(route.route, route.key)
	if finish == nil {
		return nil
	}
	attempt, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-route.done:
			cancel()
		case <-attempt.Done():
		}
	}()
	link := &liveLink{route: route, cancel: cancel}
	status := 502
	if route.route.Provider == "deepgram" {
		endpoint := asr.DeepgramEndpoint
		if fixture := os.Getenv("DEEPGRAM_LIVE_WS_URL"); loopbackASRURL(fixture, "ws") {
			endpoint = fixture
		}
		var keys []string
		for _, term := range terms {
			if term.Lang == "en" {
				keys = append(keys, term.Text)
			}
		}
		link.hotwords = len(keys) > 0
		link.LiveSession, status, _ = asr.OpenDeepgram(attempt, endpoint, route.key, keys, s.deps.Vault.Proxy)
	} else if provider, err := bailianClient(route.bailian); err == nil {
		provider.SetTransport(s.deps.Vault.Transport())
		cfg := asr.BailianConfig{APIKey: route.key, SentenceSilenceMS: 700}
		if len(terms) > 0 {
			vocabCtx, stop := context.WithTimeout(attempt, 5*time.Second)
			cfg.VocabularyID, err = provider.Vocabulary(vocabCtx, route.key, courseID, terms)
			stop()
			if err != nil {
				link.notice = "课程热词暂未加载，本次继续普通流式识别。"
			}
		}
		link.hotwords = cfg.VocabularyID != ""
		if up, err := provider.Open(attempt, cfg); err == nil {
			link.LiveSession = up
			status = 200
		}
	}
	if attempt.Err() != nil {
		status = 0
	}
	finish(status)
	if link.LiveSession == nil || attempt.Err() != nil {
		if link.LiveSession != nil {
			link.Close()
		}
		cancel()
		return nil
	}
	return link
}

func (s *Server) selectLive(ctx context.Context, start liveASRStart, courseID string, glossary []repo.GlossaryTerm) (*liveLink, bool) {
	// v19 only opened this socket after explicitly enabling Bailian.
	if start.Provider == "" {
		start.Provider = "bailian"
	}
	var terms []asr.BailianHotword
	if start.Hotwords {
		terms = bailianHotwords(glossary)
	} else {
		for _, g := range glossary {
			if strings.HasPrefix(g.ID, "accent:") {
				terms = append(terms, bailianHotwords([]repo.GlossaryTerm{g})...)
			}
		}
	}
	routes := s.liveRoutes(start.Provider)
	for _, r := range routes {
		if link := s.openLive(ctx, r, courseID, terms); link != nil {
			return link, true
		}
		if ctx.Err() != nil {
			break
		}
	}
	if (start.Provider == "auto" || start.Provider == "local_vad") && s.deps.Worker != nil && s.deps.Worker.Status().Capabilities["local_vad"] && s.models != nil {
		items, _ := s.models.Catalog()
		for _, item := range items {
			if !item.Installed {
				continue
			}
			var keys []string
			for _, term := range terms {
				keys = append(keys, term.Text)
			}
			session := asr.OpenLocalVAD(ctx, s.deps.Worker, keys)
			return &liveLink{LiveSession: session, route: liveRoute{route: llm.Route{Provider: "local_vad", Model: item.ID, Capability: "live_asr"}}, hotwords: len(keys) > 0, notice: "本地 Whisper 正在离线识别。", cancel: func() { session.Close() }}, true
		}
	}
	return nil, len(routes) > 0
}
