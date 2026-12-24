package asr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type fakeWorker struct {
	segments []Utterance
	err      error
}

func TestLongASRUtterancePreservesTailAndFitsTranscriptRows(t *testing.T) {
	raw := strings.Repeat("长音频内容", 1400) + "页尾术语"
	router := NewHybridRouter("", &fakeWorker{segments: []Utterance{{StartMS: -100, EndMS: 60_000, Text: raw}}}, nil)
	got := router.TranscribeChunk(context.Background(), TranscribeRequest{StartMS: 10_000, EndMS: 24_000})
	if got.Mode != "local_whisper" || len(got.Utterances) < 2 {
		t.Fatalf("long utterance was not split: mode=%q count=%d", got.Mode, len(got.Utterances))
	}
	var text strings.Builder
	previousEnd := int64(10_000)
	for _, part := range got.Utterances {
		if utf8.RuneCountInString(part.Text) > 4000 || part.StartMS != previousEnd || part.EndMS < part.StartMS {
			t.Fatalf("split is not safe for storage: start=%d end=%d runes=%d", part.StartMS, part.EndMS, utf8.RuneCountInString(part.Text))
		}
		text.WriteString(part.Text)
		previousEnd = part.EndMS
	}
	if text.String() != raw || previousEnd != 24_000 {
		t.Fatal("split lost text or extended the recording timeline")
	}
}

func (f *fakeWorker) PostJSON(_ context.Context, _ string, _ any, out any) error {
	if f.err != nil {
		return f.err
	}
	raw, _ := json.Marshal(map[string]any{"segments": f.segments})
	return json.Unmarshal(raw, out)
}

func TestParseSubtitleFile(t *testing.T) {
	vtt := "WEBVTT\n\n00:01:02.500 --> 00:01:06.000\n<v Prof>Today we cover <b>eigenvalues</b>.</v>\n\n01:06.100 --> 01:10.000\nLet's compute the determinant.\n"
	items, err := ParseSubtitleFile(vtt)
	if err != nil || len(items) != 2 {
		t.Fatalf("parse vtt failed: err=%v len=%d", err, len(items))
	}
	if items[0].StartMS != 62500 || items[0].EndMS != 66000 || items[0].Text != "Today we cover eigenvalues ." && !strings.Contains(items[0].Text, "eigenvalues") {
		t.Fatalf("unexpected vtt cue 0: %+v", items[0])
	}

	srt := "1\r\n00:00:01,250 --> 00:00:04,500\r\nBackpropagation uses chain rule.\r\n"
	srtItems, err := ParseSubtitleFile(srt)
	if err != nil || len(srtItems) != 1 || srtItems[0].StartMS != 1250 {
		t.Fatalf("parse srt failed: err=%v items=%+v", err, srtItems)
	}
}

func TestDetectAudioContentType(t *testing.T) {
	wav := []byte("RIFF\x24\x00\x00\x00WAVEfmt ")
	if ext, mime, ok := DetectAudioContentType(wav); !ok || ext != ".wav" || mime != "audio/wav" {
		t.Fatalf("expected wav, got %s %s %v", ext, mime, ok)
	}
	if _, _, ok := DetectAudioContentType([]byte("<html>not audio</html>")); ok {
		t.Fatalf("expected html payload to be rejected")
	}
}

func TestHybridRouterCloudFallbackAndOffline(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "asr.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()
	r := repo.New(store)

	audioFile := filepath.Join(t.TempDir(), "chunk-0.wav")
	_ = os.WriteFile(audioFile, []byte("RIFF\x24\x00\x00\x00WAVEfmt "), 0o600)

	// 1. Cloud ASR happy path + usage log.
	var sawKeyterm string
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sawKeyterm = req.URL.Query().Get("keywords")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metadata": map[string]any{"duration": 5.0},
			"results": map[string]any{
				"utterances": []map[string]any{
					{"start": 0.2, "end": 4.4, "transcript": "The Hessian matrix is symmetric."},
				},
			},
		})
	}))
	defer cloudSrv.Close()

	router := NewHybridRouter(cloudSrv.URL, nil, r)
	res := router.TranscribeChunk(context.Background(), TranscribeRequest{
		LectureID: "lec-1", CourseID: "course-1", AudioPath: audioFile,
		StartMS: 10000, EndMS: 15000, Keyterms: []string{"Hessian"}, CloudAPIKey: "dg-secret",
	})
	if res.Mode != "cloud" || len(res.Utterances) != 1 || res.Utterances[0].StartMS != 10200 {
		t.Fatalf("unexpected cloud result: %+v", res)
	}
	if !strings.HasPrefix(sawKeyterm, "Hessian:") {
		t.Fatalf("expected keyterm injection, got %q", sawKeyterm)
	}
	summary, _ := r.GetUsageSummary(context.Background(), "")
	if summary.AllTime.AudioSeconds < 4.9 {
		t.Fatalf("expected cloud_asr audio_seconds recorded, got %+v", summary.AllTime)
	}

	// 2. Cloud 429 degrades to local Whisper worker.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer failSrv.Close()

	localRouter := NewHybridRouter(failSrv.URL, &fakeWorker{
		segments: []Utterance{{StartMS: 0, EndMS: 3200, Text: "Offline local whisper transcript."}},
	}, r)
	res2 := localRouter.TranscribeChunk(context.Background(), TranscribeRequest{
		AudioPath: audioFile, StartMS: 5000, EndMS: 10000, CloudAPIKey: "dg-secret",
	})
	if res2.Mode != "local_whisper" || len(res2.Utterances) != 1 || res2.Utterances[0].StartMS != 5000 {
		t.Fatalf("expected local_whisper fallback, got %+v", res2)
	}

	summary, _ = r.GetUsageSummary(t.Context(), "")
	if summary.AllTime.Requests != 3 {
		t.Fatal(summary)
	}
	for _, row := range summary.Recent {
		if row.Status == "http_429" && row.AudioSeconds != 0 {
			t.Fatal(row)
		}
		if row.Provider == "local_whisper" && (row.PriceStatus != "local" || row.AudioSeconds != 5) {
			t.Fatal(row)
		}
	}
	// 3. Both cloud and local unavailable -> safe offline_queued.
	offlineRouter := NewHybridRouter(failSrv.URL, &fakeWorker{err: errors.New("asr_engine_not_installed")}, r)
	res3 := offlineRouter.TranscribeChunk(context.Background(), TranscribeRequest{
		AudioPath: audioFile, StartMS: 0, EndMS: 5000,
	})
	if res3.Mode != "offline_queued" || res3.FallbackNotice == "" {
		t.Fatalf("expected offline_queued fallback, got %+v", res3)
	}
}
