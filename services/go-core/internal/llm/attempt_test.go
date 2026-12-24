//go:build go1.25

package llm

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type timedTransport func(*http.Request) (*http.Response, error)

func (f timedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestScenarioTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewDeepSeekClient("", nil)
		route := ChatRouteTarget{Provider: "test", BaseURL: "https://fixture.invalid", APIKey: "fixture", Model: "shared"}
		c.SetChainResolver(func(string) []ChatRouteTarget {
			return []ChatRouteTarget{route, {Provider: "backup", BaseURL: "https://backup.invalid", APIKey: "fixture", Model: "shared"}}
		})
		calls := 0
		c.httpClient.Transport = timedTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-time.After(25 * time.Second):
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`))}, nil
			}
		})
		res, err := c.ChatComplete(t.Context(), "", ChatRequest{Model: "deepseek-reasoner"})
		if err != nil || calls != 1 || res.Provider != "test" {
			t.Errorf("slow reasoning %v calls=%d provider=%s", err, calls, res.Provider)
		}
		for range 2 {
			start := time.Now()
			_, err = c.ChatComplete(t.Context(), "", ChatRequest{FeatureTag: "live_translate", SingleAttempt: true})
			if err == nil || time.Since(start) < 3*time.Second || time.Since(start) >= 8*time.Second {
				t.Errorf("first byte timeout %v %v", time.Since(start), err)
			}
		}
		states := map[string]string{}
		for _, h := range c.Health() {
			if h.Provider == "test" {
				states[h.Capability] = h.State
			}
		}
		if states["live_translate"] != "open" || states["chat"] != "healthy" || states["reasoning"] != "healthy" {
			t.Errorf("circuit isolation: %v", states)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err = c.ChatComplete(ctx, "", ChatRequest{})
		if err != context.DeadlineExceeded || c.Health()[0].State != "healthy" {
			t.Errorf("caller deadline %v %+v", err, c.Health())
		}
	})
}

func TestStreamFirstContentAndNoMidstreamFailover(t *testing.T) {
	for _, emit := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c := NewDeepSeekClient("", nil)
			c.SetChainResolver(func(string) []ChatRouteTarget {
				return []ChatRouteTarget{
					{Provider: "one", BaseURL: "https://fixture.invalid", APIKey: "fixture", Model: "shared"},
					{Provider: "two", BaseURL: "https://backup.invalid", APIKey: "fixture", Model: "shared"}}
			})
			calls := 0
			c.httpClient.Transport = timedTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				reader, writer := io.Pipe()
				go func() {
					defer writer.Close()
					io.WriteString(writer, ":ping\n\n")
					if emit {
						io.WriteString(writer, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
					}
					select {
					case <-r.Context().Done():
					case <-time.After(10 * time.Second):
					}
				}()
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: reader}, nil
			})
			start := time.Now()
			_, err := c.ChatStream(t.Context(), ChatRequest{FeatureTag: "live_translate"}, func(Delta) error { return nil })
			if err == nil || time.Since(start) != 8*time.Second || emit && calls != 1 || !emit && calls != 2 {
				t.Errorf("emitted=%v, duration=%v, calls=%d, err=%v", emit, time.Since(start), calls, err)
			}
		})
	}
}
