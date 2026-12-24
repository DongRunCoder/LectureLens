package llm

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

type Route struct{ Capability, Provider, BaseURL, Model string }
type RouteHealth struct {
	Capability string     `json:"capability"`
	Provider   string     `json:"provider"`
	Model      string     `json:"model"`
	State      string     `json:"circuit_state"`
	Until      *time.Time `json:"cooldown_until"`
	LastError  string     `json:"last_error"`
}
type circuit struct {
	credential string
	failures   int
	until      time.Time
	probing    bool
	reason     string
}
type Breaker struct {
	mu     sync.Mutex
	states map[Route]*circuit
	now    func() time.Time
}

func (b *Breaker) clock() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now().UTC()
}

func (b *Breaker) Reset(provider string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k := range b.states {
		if k.Provider == provider || provider == "" {
			delete(b.states, k)
		}
	}
}

// RequestProbe lets an explicit user retry bring forward the next half-open
// probe. Other callers still cannot enter while that probe is in flight.
func (b *Breaker) RequestProbe(k Route) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.states[k]; s != nil && !s.probing && b.clock().Before(s.until) {
		s.until = b.clock()
	}
}

// CoolingDown skips idle queue polls without claiming a half-open probe.
// Unlike display health, it accounts for credentials that have just changed.
func (b *Breaker) CoolingDown(route Route, key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	state := b.states[route]
	return state != nil && state.credential == hashKey(key) && (state.probing || b.clock().Before(state.until))
}

// Begin returns nil for an open circuit. A completion from an older credential
// or a concurrent request started before the circuit opened cannot close it.
func (b *Breaker) Begin(k Route, credential string) func(int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.states == nil {
		b.states = make(map[Route]*circuit)
	}
	s := b.states[k]
	id := hashKey(credential)
	if s == nil || s.credential != id {
		s = &circuit{credential: id}
		b.states[k] = s
	}
	if s.probing || b.clock().Before(s.until) {
		return nil
	}
	probe := !s.until.IsZero()
	s.probing = probe
	return func(status int) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.states[k] != s || !probe && !s.until.IsZero() {
			return
		}
		s.probing = false
		if status == 0 {
			return
		} // canceled or revoked
		cooldown := time.Minute
		switch {
		case k.Capability == "embedding" && (status == 400 || status == 404 || status == 413 || status == 422):
			s.reason = "invalid_embedding_request"
			s.failures = max(1, s.failures)
			cooldown = 5 * time.Minute
		case k.Capability == "ocr" && (status == 400 || status == 404):
			s.reason = "unsupported_ocr_route"
			s.failures = max(1, s.failures)
			cooldown = 5 * time.Minute
		case (k.Capability == "live_asr" || k.Capability == "batch_asr") && (status == 401 || status == 403):
			s.reason = "asr_auth"
			s.failures++
			s.until = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
			return
		case status == 401 || status == 402 || status == 403:
			cooldown = 5 * time.Minute
			s.reason = "credentials_or_balance"
		case status == 429:
			s.reason = "rate_limited"
		case status >= 500 || status == 408:
			s.reason = "upstream_unavailable"
		default:
			delete(b.states, k)
			return
		}
		s.failures++
		if s.failures >= 2 {
			s.until = b.clock().Add(cooldown << min(4, s.failures-2))
		}
	}
}

// Do handles non-streaming HTTP routes. A canceled caller does not count
// against the upstream, but a network timeout does.
var ErrCircuitOpen = errors.New("endpoint cooling down")

func (b *Breaker) Do(client *http.Client, req *http.Request, route Route, credential string) (*http.Response, error) {
	finish := b.Begin(route, credential)
	if finish == nil {
		return nil, ErrCircuitOpen
	}
	resp, err := client.Do(req)
	switch {
	case errors.Is(req.Context().Err(), context.Canceled):
		finish(0)
	case err != nil:
		finish(http.StatusBadGateway)
	default:
		finish(resp.StatusCode)
	}
	return resp, err
}

func (b *Breaker) Health(k Route) RouteHealth {
	b.mu.Lock()
	defer b.mu.Unlock()
	h := RouteHealth{k.Capability, k.Provider, k.Model, "healthy", nil, ""}
	if s := b.states[k]; s != nil && s.failures > 0 {
		h.State = "degraded"
		h.LastError = s.reason
		if s.reason == "asr_auth" {
			h.State = "open"
			return h
		}
		if b.clock().Before(s.until) {
			h.State = "open"
			until := s.until
			h.Until = &until
		}
	}
	return h
}
func (c *DeepSeekClient) ResetCircuit(provider string) { c.breaker.Reset(provider) }
func (c *DeepSeekClient) Health() []RouteHealth {
	out := []RouteHealth{}
	seen := map[Route]bool{}
	for _, model := range []string{"deepseek-chat", "deepseek-reasoner"} {
		for _, t := range c.resolveTargets("", model) {
			features := []string{""}
			if model == "deepseek-chat" {
				features = append(features, "live_translate")
			}
			for _, feature := range features {
				k := t.route(model, feature)
				if !seen[k] {
					out = append(out, c.breaker.Health(k))
					seen[k] = true
				}
			}
		}
	}
	return out
}
func (t ChatRouteTarget) route(model, feature string) Route {
	capability := "chat"
	if feature == "live_translate" {
		capability = feature
	} else if model == "deepseek-reasoner" {
		capability = "reasoning"
	}
	return Route{capability, t.Provider, t.BaseURL, t.Model}
}
