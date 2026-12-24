package asr

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
)

const DefaultCloudASRBaseURL = "https://api.deepgram.com"

type WorkerCaller interface {
	PostJSON(ctx context.Context, path string, payload any, out any) error
}

type TranscribeRequest struct {
	Language, ModelID string
	SkipLocal         bool
	LectureID         string
	CourseID          string
	AudioPath         string
	MimeType          string
	StartMS           int64
	EndMS             int64
	Keyterms          []string
	CloudAPIKey       string
}

type TranscribeResult struct {
	Mode           string      `json:"mode"` // cloud | local_whisper | offline_queued
	Utterances     []Utterance `json:"utterances"`
	FallbackNotice string      `json:"fallback_notice,omitempty"`
	Retryable      bool        `json:"retryable"`
}

type HybridRouter struct {
	quota        *llm.Quota
	breaker      llm.Breaker
	cloudBaseURL string
	httpClient   *http.Client
	worker       WorkerCaller
	repo         *repo.Repository
}

func NewHybridRouter(cloudBaseURL string, worker WorkerCaller, r *repo.Repository) *HybridRouter {
	u := strings.TrimRight(strings.TrimSpace(cloudBaseURL), "/")
	if u == "" {
		u = DefaultCloudASRBaseURL
	}
	return &HybridRouter{
		cloudBaseURL: u,
		httpClient:   &http.Client{Timeout: 30 * time.Second},
		worker:       worker,
		repo:         r,
	}
}

func (h *HybridRouter) cloudRoute() llm.Route {
	return llm.Route{Capability: "batch_asr", Provider: "deepgram", BaseURL: h.cloudBaseURL, Model: "nova-2"}
}
func (h *HybridRouter) CloudHealth() llm.RouteHealth { return h.breaker.Health(h.cloudRoute()) }
func (h *HybridRouter) ResetCloudCircuit()           { h.breaker.Reset("deepgram") }

func (h *HybridRouter) SetQuota(q *llm.Quota)           { h.quota = q }
func (h *HybridRouter) SetTransport(tr *http.Transport) { h.httpClient.Transport = tr }

func (h *HybridRouter) HasRoute(cloudKey string) bool {
	if strings.TrimSpace(cloudKey) != "" {
		return true
	}
	if supervisor, ok := h.worker.(*worker.Supervisor); ok {
		return supervisor.Status().Capabilities["faster_whisper"]
	}
	return h.worker != nil
}

type providerError struct {
	message   string
	retryable bool
}

func (e *providerError) Error() string { return e.message }

func retryableStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

func retryableASRError(err error) bool {
	var cloudErr *providerError
	if errors.As(err, &cloudErr) {
		return cloudErr.retryable
	}
	var workerErr *worker.WorkerError
	if errors.As(err, &workerErr) {
		return workerErr.Code != "asr_engine_not_installed" && retryableStatus(workerErr.Status)
	}
	return errors.Is(err, context.DeadlineExceeded)
}

func (h *HybridRouter) TranscribeChunk(ctx context.Context, req TranscribeRequest) TranscribeResult {
	var cloudErr error
	retryable := false
	if strings.TrimSpace(req.CloudAPIKey) != "" {
		utterances, err := h.transcribeCloudDeepgram(ctx, req)
		if err == nil {
			return TranscribeResult{Mode: "cloud", Utterances: normalizeUtterances(req, utterances)}
		}
		cloudErr = err
		retryable = retryableASRError(err)
	}

	if h.worker != nil && !req.SkipLocal && ctx.Err() == nil {
		start := time.Now()
		utterances, err := h.transcribeLocalWhisper(ctx, req)
		row := repo.UsageLog{Provider: "local_whisper", Model: cmp.Or(req.ModelID, "faster-whisper"), FeatureTag: "batch_asr", Capability: "batch_asr", RequestKind: "batch", UsageSource: "local", Status: "ok"}
		if err != nil {
			row.Status = "local_error"
		} else {
			row.AudioSeconds = float64(max(0, req.EndMS-req.StartMS)) / 1000
		}
		Meter{Repo: h.repo, CourseID: req.CourseID, LectureID: req.LectureID}.record(row, start)
		if err == nil {
			notice := ""
			if cloudErr != nil {
				notice = "云端 ASR 暂不可用，已自动切换至本地 Whisper 离线转写。"
			}
			return TranscribeResult{Mode: "local_whisper", Utterances: normalizeUtterances(req, utterances), FallbackNotice: notice}
		}
		retryable = retryable || retryableASRError(err)
	}

	notice := "当前未配置云端 ASR 且未安装本地 Whisper，音频分片已安全保存至离线保险箱，联网或安装离线包后可一键补转写。"
	if cloudErr != nil {
		notice = "云端 ASR 暂时不可用，音频分片已安全保存至本地离线保险箱，稍后可一键补转写。"
	}
	return TranscribeResult{Mode: "offline_queued", Utterances: []Utterance{}, FallbackNotice: notice, Retryable: retryable}
}

func normalizeUtterances(req TranscribeRequest, utterances []Utterance) []Utterance {
	const maxRunes = 4000 // Each transcript row has the same storage limit.
	result := make([]Utterance, 0, len(utterances))
	for _, utterance := range utterances {
		runes := []rune(strings.TrimSpace(utterance.Text))
		startMS := min(req.EndMS, max(req.StartMS, utterance.StartMS))
		endMS := min(req.EndMS, max(startMS, utterance.EndMS))
		for start := 0; start < len(runes); {
			end := min(start+maxRunes, len(runes))
			if end < len(runes) {
				for i := end - 1; i > end-160; i-- {
					if unicode.IsSpace(runes[i]) {
						end = i + 1
						break
					}
				}
			}
			if text := strings.TrimSpace(string(runes[start:end])); text != "" {
				duration := float64(endMS - startMS)
				result = append(result, Utterance{
					StartMS: startMS + int64(duration*float64(start)/float64(len(runes))),
					EndMS:   startMS + int64(duration*float64(end)/float64(len(runes))),
					Text:    text,
				})
			}
			start = end
		}
	}
	return result
}

func (h *HybridRouter) transcribeCloudDeepgram(ctx context.Context, req TranscribeRequest) ([]Utterance, error) {
	audioBytes, err := os.ReadFile(req.AudioPath)
	if err != nil {
		return nil, fmt.Errorf("read audio chunk failed")
	}
	q := url.Values{}
	q.Set("model", h.cloudRoute().Model)
	switch req.Language {
	case "auto":
		q.Set("detect_language", "true")
	case "zh":
		q.Set("language", "zh")
	default:
		q.Set("language", "en")
	}
	q.Set("smart_format", "true")
	q.Set("punctuate", "true")
	q.Set("utterances", "true")
	limit := len(req.Keyterms)
	if limit > 25 {
		limit = 25
	}
	for _, term := range req.Keyterms[:limit] {
		if t := strings.TrimSpace(term); t != "" {
			q.Add("keywords", t+":2")
		}
	}

	endpoint := fmt.Sprintf("%s/v1/listen?%s", h.cloudBaseURL, q.Encode())
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(audioBytes))
	if err != nil {
		return nil, err
	}
	mime := req.MimeType
	if mime == "" {
		mime = "audio/wav"
	}
	httpReq.Header.Set("Authorization", "Token "+req.CloudAPIKey)
	httpReq.Header.Set("Content-Type", mime)

	if h.breaker.CoolingDown(h.cloudRoute(), req.CloudAPIKey) {
		return nil, &providerError{message: "ASR cooling down", retryable: h.CloudHealth().LastError != "asr_auth"}
	}
	permit, err := h.quota.Acquire(ctx, h.cloudRoute(), req.CloudAPIKey, "batch")
	if err != nil {
		return nil, err
	}
	start := time.Now()
	resp, err := h.breaker.Do(h.httpClient, httpReq, h.cloudRoute(), req.CloudAPIKey)
	defer permit.FinishHTTP(resp)
	row := repo.UsageLog{Provider: "cloud_asr", Model: "deepgram-nova-2", FeatureTag: "live_asr", Capability: "batch_asr", RequestKind: "batch", UsageSource: "missing", Status: "network_error"}
	if !errors.Is(err, llm.ErrCircuitOpen) {
		defer func() { Meter{Repo: h.repo, CourseID: req.CourseID, LectureID: req.LectureID}.record(row, start) }()
	}
	if err != nil {
		return nil, &providerError{message: "cloud asr network unreachable", retryable: true}
	}
	defer resp.Body.Close()
	row.Status = "invalid_response"

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		row.Status = fmt.Sprintf("http_%d", resp.StatusCode)
		return nil, &providerError{message: fmt.Sprintf("cloud asr status %d", resp.StatusCode), retryable: retryableStatus(resp.StatusCode)}
	}

	var dg struct {
		Metadata struct {
			Duration float64 `json:"duration"`
		} `json:"metadata"`
		Results struct {
			Utterances []struct {
				Start      float64 `json:"start"`
				End        float64 `json:"end"`
				Transcript string  `json:"transcript"`
			} `json:"utterances"`
			Channels []struct {
				Alternatives []struct {
					Transcript string `json:"transcript"`
				} `json:"alternatives"`
			} `json:"channels"`
		} `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&dg); err != nil ||
		(dg.Results.Utterances == nil && dg.Results.Channels == nil) {
		return nil, &providerError{message: "cloud asr response is incomplete", retryable: true}
	}

	row.Status = "ok"
	if dg.Metadata.Duration > 0 {
		row.AudioSeconds = dg.Metadata.Duration
		row.UsageSource = "provider"
	} else if req.EndMS > req.StartMS {
		row.AudioSeconds = float64(req.EndMS-req.StartMS) / 1000
		row.UsageSource = "estimated"
	}
	out := make([]Utterance, 0)
	for _, u := range dg.Results.Utterances {
		txt := strings.TrimSpace(u.Transcript)
		if txt == "" {
			continue
		}
		out = append(out, Utterance{
			StartMS: req.StartMS + int64(u.Start*1000),
			EndMS:   req.StartMS + int64(u.End*1000),
			Text:    txt,
		})
	}
	if len(out) == 0 && len(dg.Results.Channels) > 0 && len(dg.Results.Channels[0].Alternatives) > 0 {
		if txt := strings.TrimSpace(dg.Results.Channels[0].Alternatives[0].Transcript); txt != "" {
			out = append(out, Utterance{StartMS: req.StartMS, EndMS: req.EndMS, Text: txt})
		}
	}
	return out, nil
}

func (h *HybridRouter) transcribeLocalWhisper(ctx context.Context, req TranscribeRequest) ([]Utterance, error) {
	prompt := []rune(strings.Join(req.Keyterms, ", "))
	payload := map[string]any{
		"audio_path": req.AudioPath,
		"language":   cmp.Or(req.Language, "en"), "model_id": req.ModelID,
		"initial_prompt": string(prompt[:min(1800, len(prompt))]),
	}
	var resp struct {
		Segments []Utterance `json:"segments"`
	}
	if err := h.worker.PostJSON(ctx, "/v1/asr/transcribe", payload, &resp); err != nil {
		return nil, err
	}
	if resp.Segments == nil {
		return nil, &providerError{message: "local asr response is incomplete", retryable: true}
	}
	out := make([]Utterance, 0, len(resp.Segments))
	for _, seg := range resp.Segments {
		txt := strings.TrimSpace(seg.Text)
		if txt == "" {
			continue
		}
		out = append(out, Utterance{
			StartMS: req.StartMS + seg.StartMS,
			EndMS:   req.StartMS + max(seg.StartMS, seg.EndMS),
			Text:    txt,
		})
	}
	return out, nil
}
