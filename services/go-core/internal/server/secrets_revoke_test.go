package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func syncTestSecrets(t *testing.T, handler http.Handler, body string) secrets.Status {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/secrets/sync", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	var out struct {
		Providers secrets.Status `json:"providers"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &out); res.Code != http.StatusOK || err != nil {
		t.Fatalf("secret sync response: HTTP %d, %v", res.Code, err)
	}
	return out.Providers
}

func TestSecretRevocationClearsFallbackAliasesImmediately(t *testing.T) {
	handler, vault := newTestHandler(t)
	configured := syncTestSecrets(t, handler, `{"embedding":"sk-fixture-alias","embedding_base_url":"https://api.siliconflow.cn/v1","cloud_asr":"asr-fixture","canvas_token":"canvas-fixture","canvas_base_url":"https://canvas.example"}`)
	if !configured.SiliconFlow || !configured.Embedding || !configured.CloudASR || !configured.CanvasToken {
		t.Fatalf("fixture setup failed: %+v", configured)
	}
	cleared := syncTestSecrets(t, handler, `{"siliconflow":"","cloud_asr":"","canvas_token":"","canvas_base_url":"","embedding_base_url":"","embedding_model":""}`)
	if cleared.SiliconFlow || cleared.Embedding || cleared.CloudASR || cleared.CanvasToken || cleared.CanvasBaseURL != "" ||
		cleared.EmbeddingBaseURL != secrets.DefaultEmbeddingBaseURL || cleared.EmbeddingModel != secrets.DefaultEmbeddingModel {
		t.Fatalf("revocation left a provider or custom endpoint active: %+v", cleared)
	}
	if len(vault.ResolveChatChain("deepseek-chat")) != 0 || len(vault.ResolveEmbeddingChain()) != 0 {
		t.Fatal("a removed alias is still configured in failover")
	}
	configured = syncTestSecrets(t, handler, `{"deepseek":"sk-fixture-duplicate","embedding":"sk-fixture-duplicate","vision":"sk-fixture-retained"}`)
	if !configured.DeepSeek || !configured.Embedding || !configured.Vision {
		t.Fatalf("duplicate fixture setup failed: %+v", configured)
	}
	cleared = syncTestSecrets(t, handler, `{"deepseek":""}`)
	if cleared.DeepSeek || !cleared.Vision || cleared.EmbeddingViaQwen || !cleared.Embedding || len(cleared.ChatChain) != 1 || cleared.ChatChain[0] != "qwen" {
		t.Fatalf("specific revocation affected an independent fallback: %+v", cleared)
	}
}

func TestRevokedChatKeyDoesNotRetryOrRestartRound(t *testing.T) {
	arrived := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if upstreamCalls.Add(1) == 1 {
			close(arrived)
			<-release
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	defer finish()
	store, err := db.Open(filepath.Join(t.TempDir(), "revoke-fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	client := llm.NewDeepSeekClient(upstream.URL, nil)
	srv := New(Dependencies{Store: store, DeepSeek: client, Token: "test-secret-session-token-123456"})
	const key = "sk-fixture-revoked-key"
	syncTestSecrets(t, srv.Handler(), `{"deepseek":"`+key+`"}`)
	request := llm.ChatRequest{Messages: []llm.ChatMessage{{Role: "user", Content: "synthetic request"}}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := client.ChatComplete(ctx, key, request)
		result <- err
	}()
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal("first request did not reach the mock provider")
	}
	status := syncTestSecrets(t, srv.Handler(), `{"deepseek":""}`)
	if status.DeepSeek {
		t.Fatal("key remained active in the same Core")
	}
	finish()
	select {
	case err := <-result:
		var providerError *llm.ProviderError
		if !errors.As(err, &providerError) || providerError.Code != "credential_changed" {
			t.Fatalf("expected the retry to fail as revoked, got %v", err)
		}
	case <-ctx.Done():
		t.Fatal("request tried for longer than the local test timeout")
	}
	if _, err := client.ChatComplete(ctx, key, request); err == nil {
		t.Fatal("a stale caller restarted a round with a revoked key")
	}
	if got := upstreamCalls.Load(); got != 1 {
		t.Fatalf("mock upstream received %d calls, want exactly one", got)
	}
}

func TestInFlightAIGradeCannotCommitAfterChatCredentialChange(t *testing.T) {
	const fixtureKey = "sk-fixture-in-flight-grade"
	for _, tc := range []struct {
		name         string
		patches      []string
		blocked      bool
		invalidGrade bool
		changeRubric bool
		deleteCourse bool
	}{
		{name: "revoked", patches: []string{`{"deepseek":""}`}, blocked: true},
		{name: "replaced", patches: []string{`{"deepseek":"sk-fixture-replacement"}`}, blocked: true},
		{name: "revoked then restored", patches: []string{`{"deepseek":""}`, `{"deepseek":"` + fixtureKey + `"}`}, blocked: true},
		{name: "format retry after revocation", patches: []string{`{"deepseek":""}`, `{"deepseek":"` + fixtureKey + `"}`}, blocked: true, invalidGrade: true},
		{name: "rubric replaced during grading", blocked: true, changeRubric: true},
		{name: "course deleted during grading", blocked: true, deleteCourse: true},
		{name: "same key and unrelated settings", patches: []string{`{"deepseek":"` + fixtureKey + `","canvas_token":"canvas-fixture","cloud_asr":"asr-fixture"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arrived := make(chan struct{})
			release := make(chan struct{})
			var releaseOnce sync.Once
			finishUpstream := func() { releaseOnce.Do(func() { close(release) }) }
			var upstreamCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("Authorization") != "Bearer "+fixtureKey {
					t.Error("the grade used a different credential")
				}
				if upstreamCalls.Add(1) == 1 {
					close(arrived)
				}
				<-release
				if tc.invalidGrade {
					_, _ = w.Write([]byte(`{"model":"deepseek-chat","choices":[{"message":{"content":"{}"}}]}`))
					return
				}
				_, _ = w.Write([]byte(`{"model":"deepseek-chat","choices":[{"message":{"content":"{\"score\":100,\"outcome\":\"mastered\"}"}}]}`))
			}))
			defer upstream.Close()
			defer finishUpstream()

			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			dir := t.TempDir()
			store, err := db.Open(filepath.Join(dir, "grade-revocation.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			repository := repo.New(store)
			course, err := repository.CreateCourse(ctx, "GRADE", "Isolated grading", "")
			if err != nil {
				t.Fatal(err)
			}
			paper, err := repository.CreateMockExam(ctx, repo.MockExam{
				CourseID: course.ID, Title: "Practice paper",
				QuestionsJSON: `[{"id":"q1","topic_tags":["Vectors"],"prompt_en":"Explain a vector basis."}]`,
				RubricJSON:    `[{"question_id":"q1","answer_summary":"Linearly independent spanning set."}]`,
			})
			if err != nil {
				t.Fatal(err)
			}
			handler := New(Dependencies{
				Store: store, Repo: repository, DataDir: dir,
				DeepSeek: llm.NewDeepSeekClient(upstream.URL, repository), Token: "test-secret-session-token-123456",
			}).Handler()
			syncTestSecrets(t, handler, `{"deepseek":"`+fixtureKey+`"}`)

			submit := func(mode string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/mock-exams/"+paper.ID+"/submit",
					strings.NewReader(`{"course_id":"`+course.ID+`","question_id":"q1","grading_mode":"`+mode+`","outcome":"partial","user_answer":"Fixture answer."}`)).WithContext(ctx)
				req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, req)
				return res
			}
			grade := make(chan *httptest.ResponseRecorder, 1)
			go func() { grade <- submit("ai") }()
			select {
			case <-arrived:
			case <-ctx.Done():
				t.Fatal("grade did not reach the mock provider")
			}
			for _, patch := range tc.patches {
				syncTestSecrets(t, handler, patch)
			}
			if tc.changeRubric {
				_, err := store.DB().ExecContext(ctx, `UPDATE mock_exams SET rubric_json = ? WHERE id = ?`,
					`[{"question_id":"q1","answer_summary":"Include a worked example as well as the definition."}]`, paper.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
			if tc.deleteCourse {
				req := httptest.NewRequest(http.MethodDelete, "/api/v1/courses/"+course.ID, nil).WithContext(ctx)
				req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, req)
				if res.Code != http.StatusOK {
					t.Fatalf("deletion during AI grading: %d %s", res.Code, res.Body)
				}
			} else if independent := submit("self"); independent.Code != http.StatusOK {
				t.Fatalf("self assessment during AI grading: %d %s", independent.Code, independent.Body)
			}
			finishUpstream()
			var response *httptest.ResponseRecorder
			select {
			case response = <-grade:
			case <-ctx.Done():
				t.Fatal("grade did not return")
			}
			wantAttempts := 2
			if tc.blocked {
				wantAttempts = 1
				wantCode := "ai_grade_credentials_changed"
				if tc.changeRubric || tc.deleteCourse {
					wantCode = "ai_grade_inputs_changed"
				}
				if tc.deleteCourse {
					wantAttempts = 0
				}
				if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), wantCode) {
					t.Errorf("expected a stale grade to be discarded: %d %s", response.Code, response.Body)
				}
			} else if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"score":100`) {
				t.Errorf("the current grade did not succeed: %d %s", response.Code, response.Body)
			}
			attempts, err := repository.ListPracticeAttempts(ctx, paper.ID)
			if err != nil || len(attempts) != wantAttempts {
				t.Errorf("practice history count: got %d, want %d, err=%v", len(attempts), wantAttempts, err)
			}
			var masteryAttempts int
			err = store.DB().QueryRowContext(ctx, `SELECT COALESCE((SELECT attempts FROM topic_mastery WHERE course_id=? AND topic='Vectors'), 0)`, course.ID).Scan(&masteryAttempts)
			if err != nil || masteryAttempts != wantAttempts {
				t.Errorf("FSRS evidence count: got %d, want %d, err=%v", masteryAttempts, wantAttempts, err)
			}
			if got := upstreamCalls.Load(); got != 1 {
				t.Errorf("mock provider received %d requests, want exactly one", got)
			}
		})
	}
}

func TestRevokedEmbeddingEndpointRejectsCachedCredentials(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		_, _ = w.Write([]byte(`{"model":"fixture-embedding","data":[{"embedding":[1,0],"index":0}]}`))
	}))
	defer upstream.Close()
	store, err := db.Open(filepath.Join(t.TempDir(), "embed-fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	srv := New(Dependencies{Store: store, Token: "test-secret-session-token-123456"})
	const key = "sk-fixture-embedding-key"
	const endpoint = "https://fixture.example"
	srv.embeddingClient().SetTransport(embeddingFixtures{"fixture.example": upstream.URL})
	syncTestSecrets(t, srv.Handler(), `{"embedding":"`+key+`","embedding_base_url":"`+endpoint+`","embedding_model":"fixture-embedding"}`)
	ctx := context.Background()
	if _, err := srv.embeddingClient().EmbedTexts(ctx, key, endpoint, "fixture-embedding", "", []string{"before"}); err != nil {
		t.Fatalf("the configured endpoint did not accept the request: %v", err)
	}
	syncTestSecrets(t, srv.Handler(), `{"embedding":"","embedding_base_url":"","embedding_model":""}`)
	if _, err := srv.embeddingClient().EmbedTexts(ctx, key, endpoint, "fixture-embedding", "", []string{"after"}); err == nil {
		t.Fatal("a queued index batch could still use the revoked key")
	}
	if got := upstreamCalls.Load(); got != 1 {
		t.Fatalf("mock endpoint received %d requests, want one", got)
	}
}

func TestASRQueueStopsSendingToCloudAfterKeyRevocation(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		upstreamCalls.Add(1)
		if got := req.Header.Get("Authorization"); got != "Token asr-fixture-key" {
			t.Errorf("ASR request did not use the fixture key: %q", got)
		}
		_, _ = w.Write([]byte(`{"results":{"utterances":[{"start":0,"end":0.001,"transcript":"fixture words"}]}}`))
	}))
	defer upstream.Close()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "asr-fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repository := repo.New(store)
	course, err := repository.CreateCourse(ctx, "ASR", "Revocation fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := repository.CreateLecture(ctx, course.ID, "Audio fixture", "live")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Dependencies{
		Store: store, Repo: repository, DataDir: dir, ASR: asr.NewHybridRouter(upstream.URL, nil, repository),
		Token: "test-secret-session-token-123456",
	})
	file, sha, err := writeAtomicAudioFile(filepath.Join(dir, "media", lecture.ID), "fixture.wav", makeTinyWAV())
	if err != nil {
		t.Fatal(err)
	}
	var chunks []repo.AudioChunk
	for seq := range 2 {
		chunk, err := repository.UpsertAudioChunk(ctx, repo.AudioChunk{
			LectureID: lecture.ID, SeqIndex: seq, StartMS: int64(seq), EndMS: int64(seq + 1),
			FilePath: file, ASRStatus: "saved", SHA256: sha,
		})
		if err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, chunk)
	}
	syncTestSecrets(t, srv.Handler(), `{"cloud_asr":"asr-fixture-key"}`)
	if got, _, err := srv.processAudioChunk(ctx, chunks[0]); err != nil || got.Mode != "cloud" {
		t.Fatalf("key did not send the first chunk via cloud: %+v, %v", got, err)
	}
	syncTestSecrets(t, srv.Handler(), `{"cloud_asr":""}`)
	if got, _, err := srv.processAudioChunk(ctx, chunks[1]); err != nil || got.Mode != "offline_queued" {
		t.Fatalf("second chunk failed to switch to the offline queue: %+v, %v", got, err)
	}
	updated, err := repository.GetAudioChunk(ctx, lecture.ID, chunks[1].ID)
	if err != nil || updated.ASRStatus != "pending_offline" || upstreamCalls.Load() != 1 {
		t.Fatalf("after revocation: chunk=%+v, upstream requests=%d, err=%v", updated, upstreamCalls.Load(), err)
	}
}
