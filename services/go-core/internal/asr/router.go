package asr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

const DefaultCloudASRBaseURL = "https://api.deepgram.com"

type WorkerCaller interface {
	PostJSON(ctx context.Context, path string, payload any, out any) error
}

type TranscribeRequest struct {
	LectureID   string
	CourseID    string
	AudioPath   string
	MimeType    string
	StartMS     int64
	EndMS       int64
	Keyterms    []string
	CloudAPIKey string
}

type TranscribeResult struct {
	Mode           string      `json:"mode"` // cloud | local_whisper | offline_queued
	Utterances     []Utterance `json:"utterances"`
	FallbackNotice string      `json:"fallback_notice,omitempty"`
}

type HybridRouter struct {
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

func (h *HybridRouter) TranscribeChunk(ctx context.Context, req TranscribeRequest) TranscribeResult {
	var cloudErrNotice string
	if strings.TrimSpace(req.CloudAPIKey) != "" {
		utterances, err := h.transcribeCloudDeepgram(ctx, req)
		if err == nil {
			return TranscribeResult{Mode: "cloud", Utterances: utterances}
		}
		cloudErrNotice = err.Error()
	}

	if h.worker != nil {
		utterances, err := h.transcribeLocalWhisper(ctx, req)
		if err == nil {
			notice := ""
			if cloudErrNotice != "" {
				notice = "云端 ASR 暂不可用，已自动切换至本地 Whisper 离线转写。"
			}
			return TranscribeResult{Mode: "local_whisper", Utterances: utterances, FallbackNotice: notice}
		}
	}

	notice := "当前未配置云端 ASR 且未安装本地 Whisper，音频分片已安全保存至离线保险箱，联网或安装离线包后可一键补转写。"
	if cloudErrNotice != "" {
		notice = "云端 ASR 暂时不可用，音频分片已安全保存至本地离线保险箱，稍后可一键补转写。"
	}
	return TranscribeResult{Mode: "offline_queued", Utterances: []Utterance{}, FallbackNotice: notice}
}

func (h *HybridRouter) transcribeCloudDeepgram(ctx context.Context, req TranscribeRequest) ([]Utterance, error) {
	audioBytes, err := os.ReadFile(req.AudioPath)
	if err != nil {
		return nil, fmt.Errorf("read audio chunk failed")
	}
	q := url.Values{}
	q.Set("model", "nova-2")
	q.Set("language", "en")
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

	start := time.Now()
	resp, err := h.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("cloud asr network unreachable")
	}
	defer resp.Body.Close()
	latency := time.Since(start).Milliseconds()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if h.repo != nil {
			_, _ = h.repo.RecordUsage(context.Background(), repo.UsageLog{
				Provider: "cloud_asr", Model: "deepgram-nova-2", FeatureTag: "live_asr",
				CourseID: req.CourseID, LectureID: req.LectureID,
				LatencyMS: latency, Status: fmt.Sprintf("http_%d", resp.StatusCode),
			})
		}
		return nil, fmt.Errorf("cloud asr status %d", resp.StatusCode)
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&dg); err != nil {
		return nil, fmt.Errorf("cloud asr decode failed")
	}

	audioSec := dg.Metadata.Duration
	if audioSec <= 0 && req.EndMS > req.StartMS {
		audioSec = float64(req.EndMS-req.StartMS) / 1000.0
	}
	if h.repo != nil && audioSec > 0 {
		// Deepgram Nova-2 reference rate: $0.0043 per minute.
		estCost := (audioSec / 60.0) * 0.0043
		_, _ = h.repo.RecordUsage(context.Background(), repo.UsageLog{
			Provider: "cloud_asr", Model: "deepgram-nova-2", FeatureTag: "live_asr",
			CourseID: req.CourseID, LectureID: req.LectureID,
			AudioSeconds: audioSec, EstimatedCost: estCost, Currency: "USD",
			LatencyMS: latency, Status: "ok",
		})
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
	payload := map[string]any{
		"audio_path":     req.AudioPath,
		"language":       "en",
		"initial_prompt": strings.Join(req.Keyterms, ", "),
	}
	var resp struct {
		Segments []Utterance `json:"segments"`
	}
	if err := h.worker.PostJSON(ctx, "/v1/asr/transcribe", payload, &resp); err != nil {
		return nil, err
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
