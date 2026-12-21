package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
func localClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DisableKeepAlives = true
	return &http.Client{Transport: tr, CheckRedirect: noRedirect, Timeout: 120 * time.Second}
}

func ProbeLocal(ctx context.Context, cfg secrets.Settings) secrets.LocalInfo {
	if !cfg.LocalLLMEnabled {
		return secrets.LocalInfo{}
	}
	ctx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()
	var detected secrets.LocalInfo
	for _, runtime := range []string{"ollama", "lmstudio"} {
		base, path := "http://127.0.0.1:11434", "/api/tags"
		if runtime == "lmstudio" {
			base, path = "http://127.0.0.1:1234", "/v1/models"
		}
		if cfg.LocalLLMBaseURL != "" {
			base = strings.TrimSuffix(strings.TrimRight(cfg.LocalLLMBaseURL, "/"), "/v1")
		}
		// Pin localhost even when the system resolver has a non-loopback mapping.
		base = strings.Replace(base, "://localhost", "://127.0.0.1", 1)
		req, err := http.NewRequestWithContext(ctx, "GET", base+path, nil)
		if err != nil || req.URL.Hostname() != "127.0.0.1" {
			continue
		}
		client := localClient()
		client.Timeout = 400 * time.Millisecond
		res, err := client.Do(req)
		if err != nil {
			continue
		}
		var data struct {
			Models []struct{ Name string }
			Data   []struct{ ID string }
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&data)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 {
			continue
		}
		info := secrets.LocalInfo{Runtime: runtime, BaseURL: base, Detected: true}
		if runtime == "ollama" {
			for _, m := range data.Models {
				if secrets.SafeModel(m.Name) {
					info.Models = append(info.Models, m.Name)
				}
			}
		} else {
			info.BaseURL += "/v1"
			for _, m := range data.Data {
				if secrets.SafeModel(m.ID) {
					info.Models = append(info.Models, m.ID)
				}
			}
		}
		if info.ChatModel(cfg.LocalLLMModel) != "" {
			return info
		}
		if !detected.Detected && len(info.Models) > 0 {
			detected = info
		}
	}
	return detected
}

type nativeResponse struct {
	Model      string
	Message    struct{ Content, Thinking string }
	Done       bool
	Error      string
	Prompt     int64 `json:"prompt_eval_count"`
	Completion int64 `json:"eval_count"`
}
