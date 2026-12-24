package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestLatencyStartsWithAudioAtSentenceEnd(t *testing.T) {
	var registry liveASRRegistry
	take := &liveASRTake{start: 5000}
	registry.sent(take, make([]byte, livePCMBytesPerMS*100))
	registry.sent(take, make([]byte, livePCMBytesPerMS*100))
	now := time.Now()
	take.audioLevels[0].sentAt = now.Add(-200 * time.Millisecond)
	take.audioLevels[1].sentAt = now.Add(-100 * time.Millisecond)
	for end, want := range map[int64]time.Duration{5100: 200 * time.Millisecond, 5101: 100 * time.Millisecond, 5200: 100 * time.Millisecond, 4900: 0, 5300: 0} {
		if got := now.Sub(registry.audioTime(take, end, now)); got != want {
			t.Errorf("end=%d got %s want %s", end, got, want)
		}
	}
}

func TestTranslationBeforeWAVAndRevisionBoundMerge(t *testing.T) {
	for _, scenario := range []string{"reuse", "rotate", "wav_first"} {
		rotate, wavFirst := scenario == "rotate", scenario == "wav_first"
		t.Run(scenario, func(t *testing.T) {
			serveBailianFixture(t, 0)
			api, r, l := isolatedRecording(t)
			var calls atomic.Int32
			release := make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct {
					Messages []llm.ChatMessage
					Stream   bool
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || !body.Stream || len(body.Messages) != 2 {
					t.Error("missing streaming prompt")
					return
				}
				var input struct{ Items []llm.TranslationItem }
				if json.Unmarshal([]byte(body.Messages[1].Content), &input) != nil || len(input.Items) != 1 {
					t.Error("bad items")
					return
				}
				if wavFirst {
					select {
					case <-release:
					case <-r.Context().Done():
						return
					case <-time.After(3 * time.Second):
						return
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, delta := range []string{`{"translations":[{"id":"` + input.Items[0].ID + `","zh":"特`, `征值"}]}`} {
					b, _ := json.Marshal(delta)
					fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", b)
					w.(http.Flusher).Flush()
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer up.Close()
			api = New(Dependencies{Store: api.deps.Store, Repo: r, Token: "fixture", DataDir: api.deps.DataDir, DeepSeek: llm.NewDeepSeekClient(up.URL, nil)})
			api.deps.Vault.Set(secrets.ProviderDeepSeek, "test-key")
			setLiveBailianFixtureKey(t, api, "sk-fixture-bailian-asr-key")
			resumeFixtureRecording(t, api, l.ID)
			srv := httptest.NewServer(api.Handler())
			defer srv.Close()
			events, stop := api.deps.Hub.Subscribe()
			defer stop()
			socket, status := liveBailianSocket(t, srv.URL, l.ID, false)
			if status["type"] != "ready" {
				t.Fatal(status)
			}
			start := time.Now()
			sendBailianPCM(t, socket, 13)
			var id, zh string
			var chunk repo.AudioChunk
			upload := func() repo.AudioChunk {
				chunk, err := r.UpsertAudioChunk(t.Context(), repo.AudioChunk{LectureID: l.ID, SeqIndex: 0, StartMS: 0, EndMS: 1230, FilePath: "fixture.wav", TranslationPending: true})
				if err != nil {
					t.Fatal(err)
				}
				return chunk
			}
			timer := time.After(2500 * time.Millisecond)
			for _, kind := range []string{"asr_final_preview", "asr_translation_delta", "asr_translation_final"} {
			wait:
				for {
					select {
					case raw := <-events:
						var ev struct {
							Type string
							Data struct {
								ID      string `json:"sentence_id"`
								Latency *int64 `json:"latency_ms"`
								Start   *int64 `json:"start_ms"`
								Text    string
								Delta   string
							}
						}
						json.Unmarshal(raw, &ev)
						if ev.Type == "asr_draft" && id == "" {
							id = ev.Data.ID
							t.Log("first draft", time.Since(start))
							if time.Since(start) >= 800*time.Millisecond {
								t.Error("slow mock draft")
							}
						}
						if ev.Type == "asr_translation_delta" {
							zh += ev.Data.Delta
						}
						if ev.Type != kind {
							continue
						}
						if ev.Data.ID != id || id == "" || ev.Data.Latency == nil || ev.Data.Start == nil {
							t.Fatal(string(raw))
						}
						if wavFirst && kind == "asr_final_preview" {
							chunk = upload()
							_, rows, handled, err := api.completeLiveASRChunk(t.Context(), chunk, 0)
							if err != nil || !handled || len(rows) != 1 || rows[0].ZhTranslation != "" {
								t.Fatal("audio blocked on translation")
							}
							api.translateAudioChunk(t.Context(), chunk)
							close(release)
						}
						if kind == "asr_translation_final" && (ev.Data.Text != "特征值" || zh != "特征值") {
							t.Fatal(string(raw), zh)
						}
						break wait
					case <-timer:
						t.Fatal(kind + " delayed until WAV")
					}
				}
			}
			t.Log("translation", time.Since(start))
			if rotate {
				api.deps.Vault.Set(secrets.ProviderDeepSeek, "")
				api.deps.Vault.Set(secrets.ProviderDeepSeek, "test-key")
			}
			if wavFirst {
				api.translateAudioChunk(t.Context(), chunk)
				rows, err := r.ListChunkTranscriptSegments(t.Context(), chunk.ID)
				if err != nil || len(rows) != 1 || rows[0].ZhTranslation != "特征值" {
					t.Fatal("late translation missing")
				}
			} else {
				chunk = upload()
				_, rows, handled, err := api.completeLiveASRChunk(t.Context(), chunk, 0)
				if err != nil || !handled || len(rows) != 1 || rows[0].ID != id || (rows[0].ZhTranslation == "特征值") == rotate {
					t.Fatalf("merge %+v %v", rows, err)
				}
			}
			got, err := r.GetAudioChunk(t.Context(), l.ID, chunk.ID)
			if err != nil || got.TranslationPending != rotate || calls.Load() != 1 {
				t.Fatalf("%+v %v calls %d", got, err, calls.Load())
			}
		})
	}
}

func TestRollingFinalWindowReleasesDurableSentences(t *testing.T) {
	var a liveASRRegistry
	take := &liveASRTake{active: true, lectureID: "lesson", bytesSent: 6000000 * livePCMBytesPerMS, translations: map[string]cachedTranslation{}}
	a.add(take)
	for i := range 5200 {
		start := int64(i * 1000)
		seg := repo.TranscriptSegment{ID: fmt.Sprint(i), StartMS: start, EndMS: start + 1000, RawText: "word"}
		added, err := a.addFinal(take, 1, seg)
		if !added || err != nil {
			t.Fatal(i, err)
		}
		chunk := repo.AudioChunk{ID: seg.ID, LectureID: "lesson", StartMS: start, EndMS: start + 1000}
		plan := a.plan(chunk, start)
		if !plan.ready || len(plan.segments) != 1 || plan.segments[0].ID != seg.ID {
			t.Fatal(i, plan)
		}
		a.committed(plan, chunk, start)
		if added, err := a.addFinal(take, 1, seg); added || err != nil {
			t.Fatal("duplicate", i, err)
		}
		if len(take.finals) > 2 {
			t.Fatal("unbounded finals")
		}
	}
}
func TestRollingFinalWindowWhenSpoolLags(t *testing.T) {
	var a liveASRRegistry
	take := &liveASRTake{translator: asr.NewRealtimeTranslator(), active: true, lectureID: "lesson", bytesSent: 6000000 * livePCMBytesPerMS, translations: map[string]cachedTranslation{}}
	a.add(take)
	for i := range 5000 {
		seg := repo.TranscriptSegment{ID: fmt.Sprint(i), StartMS: int64(i * 1000), EndMS: int64(i*1000 + 1000), RawText: "word"}
		if _, err := a.addFinal(take, 1, seg); err != nil {
			t.Fatal(i, err)
		}
	}
	if len(take.finals) > 2048 || len(take.translations) > 2048 {
		t.Fatal("unbounded stalled take")
	}
	if a.plan(repo.AudioChunk{LectureID: "lesson", StartMS: 0, EndMS: 1000}, 0).ready {
		t.Fatal("lost audio was treated as silent")
	}
}

func TestRollingFinalRetainsCrossChunkTailAndPendingTranslation(t *testing.T) {
	var registry liveASRRegistry
	take := &liveASRTake{active: true, lectureID: "lesson", bytesSent: 3000 * livePCMBytesPerMS, translator: asr.NewRealtimeTranslator(), translations: map[string]cachedTranslation{}}
	registry.add(take)
	for i, seg := range []repo.TranscriptSegment{{ID: "cross", StartMS: 400, EndMS: 1500}, {ID: "later", StartMS: 1600, EndMS: 2000}} {
		if _, err := registry.addFinal(take, 1, seg); err != nil {
			t.Fatal(i, err)
		}
	}
	first := repo.AudioChunk{LectureID: "lesson", StartMS: 0, EndMS: 1000, TranslationPending: true}
	registry.committed(registry.plan(first, 0), first, 0)
	if len(take.finals) != 2 || !registry.translation("cross", 1).pending {
		t.Fatal("lost tail")
	}
	next := repo.AudioChunk{LectureID: "lesson", StartMS: 1000, EndMS: 2000}
	plan := registry.plan(next, 1500)
	if len(plan.segments) != 1 || plan.segments[0].ID != "later" {
		t.Fatal("repeated tail")
	}
	registry.committed(plan, next, 1500)
	registry.forgetTranslations(map[string]bool{"cross": true})
	if len(take.finals) != 0 || len(take.translations) != 0 {
		t.Fatal("failed to release durable items")
	}
}
