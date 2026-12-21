package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestSocraticL0RetriesCompoundQuestionBeforeSaving(t *testing.T) {
	const compound = "梯度和 Hessian 的形状分别是什么，为什么？"
	const focused = "梯度有几个分量？"
	for _, tc := range []struct {
		name, firstFinish string
		corrected         bool
	}{
		{name: "corrected compound question", corrected: true},
		{name: "local fallback"},
		{name: "retry token-limited opening", firstFinish: "length", corrected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store, err := db.Open(filepath.Join(t.TempDir(), "socratic-l0.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			repository := repo.New(store)
			course, err := repository.CreateCourse(ctx, "MATH", "Calculus", "")
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					Messages  []llm.ChatMessage `json:"messages"`
					MaxTokens int               `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Messages) == 0 {
					t.Errorf("invalid tutor payload: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if !strings.Contains(payload.Messages[0].Content, "The latest student message sets the focus") ||
					!strings.Contains(payload.Messages[0].Content, "name both in the question and ask about ONE difference") {
					t.Error("L0 prompt did not prioritize the student's named concepts")
				}
				content, finish := compound, tc.firstFinish
				if calls.Add(1) == 2 {
					if !strings.Contains(payload.Messages[0].Content, "one question without subquestions") {
						t.Error("the format retry did not request a single question")
					}
					if tc.firstFinish == "length" && payload.MaxTokens <= 160 {
						t.Error("opening retry retained the original token ceiling")
					}
					finish = "stop"
					if tc.corrected {
						content = focused
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": llm.ChatMessage{Content: content}, "finish_reason": finish}}})
			}))
			defer upstream.Close()

			tutor := NewSocraticTutor(store, repository, nil, nil, llm.NewDeepSeekClient(upstream.URL, nil), nil, nil, nil)
			session, err := tutor.CreateSession(ctx, course.ID, "", "Hessian", "socratic")
			if err != nil {
				t.Fatal(err)
			}
			turn, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: session.ID, Message: "梯度和 Hessian 有什么区别？", DeepSeekKey: "fixture"})
			if err != nil || calls.Load() != 2 || turn.GeneratedAI != tc.corrected || turn.ReplyMessage.HintLevel != 0 {
				t.Fatalf("L0 result: %+v, calls=%d, err=%v", turn, calls.Load(), err)
			}
			detail, err := tutor.GetSessionDetail(ctx, session.ID)
			if err != nil || len(detail.Messages) != 2 || strings.Contains(detail.Messages[1].Content, compound) ||
				tc.corrected && detail.Messages[1].Content != focused {
				t.Fatalf("unexpected L0 history: %+v, err=%v", detail, err)
			}
		})
	}
}

func TestSocraticMathSkillDiscardsUnverifiedGeneratedAnswers(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "socratic-math.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourseWithSkill(ctx, "MATH", "Calculus", "", "math-proof-calculus")
	if err != nil {
		t.Fatal(err)
	}
	registry, err := skills.NewRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, message, reply string
		reveal, wantAI       bool
	}{
		{name: "wrong assertion framed as a question", message: "这章导数的几何意义是什么？", reply: "答案为 7，你能解释理由吗？"},
		{name: "wrong direct answer", message: "求 x² 在 x=3 时的导数", reveal: true, reply: "答案为 7。"},
		{name: "wrong direct answer in words", message: "求 x² 在 x=3 时的导数", reveal: true, reply: "答案：七。"},
		{name: "unfamiliar calculation syntax", message: "What is the inverse of this matrix?", reveal: true, reply: "The inverse is the identity matrix."},
		{name: "implicit numerical question", message: "How many degrees in a full turn?", reveal: true, reply: "Three hundred and sixty degrees."},
		{name: "unclassified reveal", message: "Try the example from class.", reveal: true, reply: "Three hundred and sixty degrees."},
		{name: "wrong English number in a conceptual reply", message: "What does a derivative represent?", reveal: true, reply: "The result is seven."},
		{name: "bare English number in a conceptual reply", message: "What does a derivative represent?", reveal: true, reply: "Three hundred and sixty degrees."},
		{name: "qualitative opening remains available", message: "这章导数的几何意义是什么？", reply: "你能说明导数的几何意义吗？", wantAI: true},
		{name: "qualitative reveal remains available", message: "What does a derivative represent?", reveal: true, reply: "The derivative is the local rate of change.", wantAI: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{
					map[string]any{"message": map[string]string{"content": tc.reply}, "finish_reason": "stop"},
				}})
			}))
			defer upstream.Close()
			tutor := NewSocraticTutor(store, r, nil, nil, llm.NewDeepSeekClient(upstream.URL, nil), registry, nil, nil)
			session, err := tutor.CreateSession(ctx, course.ID, "", "Derivative of x squared", "")
			if err != nil {
				t.Fatal(err)
			}
			turn, err := tutor.SendTurn(ctx, TutorTurnRequest{
				SessionID: session.ID, Message: tc.message, DeepSeekKey: "fixture", RequestReveal: tc.reveal,
			})
			if err != nil || turn.GeneratedAI != tc.wantAI || strings.Contains(turn.ReplyMessage.Content, tc.reply) != tc.wantAI {
				t.Fatalf("unexpected tutor reply: %+v, err=%v", turn, err)
			}
			detail, err := tutor.GetSessionDetail(ctx, session.ID)
			if err != nil || len(detail.Messages) != 2 || detail.Messages[1].Content != turn.ReplyMessage.Content {
				t.Fatalf("saved tutor history differs from the reply: %+v, err=%v", detail, err)
			}
		})
	}
}

func TestSocraticTutorScaffoldingCompactionAndMasteryFeedback(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "socratic.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	ctx := context.Background()
	course, _ := r.CreateCourseWithSkill(ctx, "CS320", "Algorithms", "Fall 2026", "cs-algorithms-systems")
	_, _, _ = r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "DP.pdf", FilePath: "dp.pdf", SHA256: "sha-dp",
	}, []repo.DocumentPage{
		{PageNo: 3, RawText: "Dynamic programming requires optimal substructure and overlapping subproblems."},
	})

	ragEng := rag.NewEngine(store, r, nil)
	memStore := memory.NewCognitiveStore(store)
	skReg, _ := skills.NewRegistry(dir)
	tr := trace.NewTracer(store)
	worker := &fakeSandbox{fn: func(string, int) SandboxResult {
		return SandboxResult{Passed: true, Stdout: `{"matched":true,"result":"4"}`}
	}}
	tutor := NewSocraticTutor(store, r, ragEng, memStore, nil, skReg, tr, NewVerifierAgent(r, nil, tr, worker))

	sess, err := tutor.CreateSession(ctx, course.ID, "", "Dynamic Programming", "socratic")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if sess.HintLevel != 0 {
		t.Fatalf("expected initial hint level 0, got %d", sess.HintLevel)
	}

	// An unrelated expression that matches a user-provided expected value is not practice evidence.
	t1, err := tutor.SendTurn(ctx, TutorTurnRequest{
		SessionID: sess.ID, Message: "动态规划的状态转移怎么找？", StudentExpr: "2+2", ExpectedExpr: "4",
	})
	if err != nil || t1.ReplyMessage.HintLevel != 0 {
		t.Fatalf("expected L0 on turn 1, got level=%d err=%v", t1.ReplyMessage.HintLevel, err)
	}
	if verification := t1.ReplyMessage.Verification; verification == nil || !verification.Equivalent || worker.calls != 1 {
		t.Fatalf("the unrelated expression comparison must succeed: %+v, calls=%d", verification, worker.calls)
	}

	// Turn 2 with request_hint -> advances to L1.
	t2, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: sess.ID, Message: "给我一点提示", RequestHint: true})
	if err != nil || t2.ReplyMessage.HintLevel != 1 {
		t.Fatalf("expected L1 on hint request, got level=%d err=%v", t2.ReplyMessage.HintLevel, err)
	}

	// Send additional turns to trigger automatic Context Compaction (>=8 messages).
	var lastResp TutorTurnResponse
	for i := 0; i < 3; i++ {
		lastResp, err = tutor.SendTurn(ctx, TutorTurnRequest{SessionID: sess.ID, Message: "我试试列出边界条件"})
		if err != nil {
			t.Fatalf("turn %d failed: %v", i+3, err)
		}
	}
	if !lastResp.CompactedNow || lastResp.Session.CompactedSummary == "" {
		t.Fatalf("expected context compaction after >=8 messages, got compacted=%v summary=%q", lastResp.CompactedNow, lastResp.Session.CompactedSummary)
	}

	// Complete session records self-assessment and persists explicitly supplied memory.
	comp, err := tutor.CompleteSession(ctx, sess.ID, course.ID, "understood", "先定义子问题状态再写递推式")
	if err != nil {
		t.Fatalf("CompleteSession failed: %v", err)
	}
	if comp.Session.SelfAssessment != "understood" || comp.EvolvedTopic != nil || comp.MemorySaved == nil {
		t.Fatalf("expected self-assessment and cognitive memory, got %+v", comp)
	}
	if rows, err := r.ListTopicMastery(ctx, course.ID); err != nil || len(rows) != 0 {
		t.Fatalf("the unrelated comparison altered topic mastery: %+v %v", rows, err)
	}
}

func TestTutorCompletionRollsBackWithFailedMemoryWrite(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "A", "Algorithms", "")
	if err != nil {
		t.Fatal(err)
	}
	mem := memory.NewCognitiveStore(store)
	tutor := NewSocraticTutor(store, r, nil, mem, nil, nil, nil, nil)
	sess, err := tutor.CreateSession(ctx, course.ID, "", "Knapsack", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: sess.ID, Message: "What is the base case?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `CREATE TRIGGER fail_memory BEFORE INSERT ON user_memory_items
		BEGIN SELECT RAISE(ABORT, 'fixture refused the memory'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := tutor.CompleteSession(ctx, sess.ID, course.ID, "still_confused", "Base case"); err == nil {
		t.Fatal("successful result despite failed memory write")
	}
	detail, err := tutor.GetSessionDetail(ctx, sess.ID)
	if err != nil || detail.Session.Status != "active" {
		t.Fatalf("expected active session after rollback: %+v, %v", detail.Session, err)
	}
	mastery, err := r.ListTopicMastery(ctx, course.ID)
	if err != nil || len(mastery) != 0 {
		t.Fatalf("FSRS changed despite rollback: %+v, %v", mastery, err)
	}
	if _, err := store.DB().ExecContext(ctx, `DROP TRIGGER fail_memory`); err != nil {
		t.Fatal(err)
	}
	res, err := tutor.CompleteSession(ctx, sess.ID, course.ID, "still_confused", "Base case")
	if err != nil || res.Session.Status != "resolved" || res.Session.SelfAssessment != "still_confused" ||
		res.EvolvedTopic != nil || res.MemorySaved == nil {
		t.Fatalf("retry did not commit once: %+v, %v", res, err)
	}
}

func TestTutorCompletionKeepsResolvedSessionFromV9Closed(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-tutor.db")
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "A", "Algorithms", "")
	if err != nil {
		t.Fatal(err)
	}
	tutor := NewSocraticTutor(store, r, nil, nil, nil, nil, nil, nil)
	sess, err := tutor.CreateSession(ctx, course.ID, "", "Knapsack", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: sess.ID, Message: "I understand the base case."}); err != nil {
		t.Fatal(err)
	}
	original, err := r.RecordTutorTopicOutcome(ctx, course.ID, sess.Topic, "mastered", "")
	if err != nil {
		t.Fatal(err)
	}
	// V9 had the resolved status and evolved topic but no settlement snapshot.
	if _, err := store.DB().ExecContext(ctx, `UPDATE tutor_sessions SET status = 'resolved' WHERE id = ?`, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `
		DROP TABLE tutor_session_completions;
		DROP TABLE mock_exam_variants;
		ALTER TABLE practice_attempts DROP COLUMN codeact_status;
		DELETE FROM schema_migrations WHERE version > 9
	`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	migrated, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = migrated.Close() })
	if h := migrated.HealthCheck(ctx); !h.OK || h.SchemaVersion != db.CurrentSchemaVersion {
		t.Fatalf("v9 migration failed: %+v", h)
	}
	r = repo.New(migrated)
	tutor = NewSocraticTutor(migrated, r, nil, nil, nil, nil, nil, nil)
	if _, err := tutor.CompleteSession(ctx, sess.ID, course.ID, "still_confused", "Ignore"); !errors.Is(err, ErrTutorSessionResolved) {
		t.Fatalf("legacy session retry returned %v", err)
	}
	mastery, err := r.ListTopicMastery(ctx, course.ID)
	if err != nil || len(mastery) != 1 || mastery[0].Attempts != original.Attempts || mastery[0].WrongCount != 0 {
		t.Fatalf("legacy mastery changed: %+v, %v", mastery, err)
	}
}

func TestTutorCompletionKeepsLegacyFSRSSnapshotAfterUpgrade(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-tutor.db")
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "A", "Algorithms", "")
	if err != nil {
		t.Fatal(err)
	}
	tutor := NewSocraticTutor(store, r, nil, nil, nil, nil, nil, nil)
	sess, err := tutor.CreateSession(ctx, course.ID, "", "Knapsack", "")
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := r.RecordTutorTopicOutcome(ctx, course.ID, sess.Topic, "mastered", "")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE tutor_sessions SET status = 'resolved' WHERE id = ?`, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `
		INSERT INTO tutor_session_completions (session_id, evolved_topic_json) VALUES (?, ?)`, sess.ID, string(snapshot)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `
		ALTER TABLE tutor_session_completions DROP COLUMN self_assessment;
		DELETE FROM schema_migrations WHERE version > 14`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	migrated, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = migrated.Close() })
	r = repo.New(migrated)
	tutor = NewSocraticTutor(migrated, r, nil, nil, nil, nil, nil, nil)
	result, err := tutor.CompleteSession(ctx, sess.ID, course.ID, "still_confused", "")
	if err != nil || result.Session.Status != "resolved" || result.Session.SelfAssessment != "" ||
		result.EvolvedTopic == nil || result.EvolvedTopic.ID != legacy.ID || result.EvolvedTopic.Attempts != legacy.Attempts {
		t.Fatalf("legacy completion was rewritten or lost: %+v, %v", result, err)
	}
	mastery, err := r.ListTopicMastery(ctx, course.ID)
	if err != nil || len(mastery) != 1 || mastery[0].ID != legacy.ID || mastery[0].Attempts != legacy.Attempts || mastery[0].NextReviewAt != legacy.NextReviewAt {
		t.Fatalf("legacy FSRS changed: %+v, %v", mastery, err)
	}
}

func TestTutorTurnDoesNotCommitAgainstChangedSession(t *testing.T) {
	for _, tc := range []struct {
		name      string
		close     bool
		wantErr   error
		wantCount int
	}{
		{name: "closed while generating", close: true, wantErr: ErrTutorSessionResolved, wantCount: 2},
		{name: "turn committed while generating", wantErr: ErrTutorTurnStale, wantCount: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			store, err := db.Open(filepath.Join(t.TempDir(), "tutor-race.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			r := repo.New(store)
			course, err := r.CreateCourse(ctx, "A", "Algorithms", "")
			if err != nil {
				t.Fatal(err)
			}
			entered := make(chan struct{}, 1)
			release := make(chan struct{}, 1)
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				entered <- struct{}{}
				select {
				case <-release:
					_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Do you know the base case?"}}]}`)
				case <-req.Context().Done():
				case <-ctx.Done():
				}
			}))
			t.Cleanup(model.Close)
			tutor := NewSocraticTutor(store, r, nil, nil, llm.NewDeepSeekClient(model.URL, nil), nil, nil, nil)
			sess, err := tutor.CreateSession(ctx, course.ID, "", "Knapsack", "")
			if err != nil {
				t.Fatal(err)
			}
			if tc.close {
				if _, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: sess.ID, Message: "Earlier completed exchange."}); err != nil {
					t.Fatal(err)
				}
			}
			finished := make(chan error, 1)
			go func() {
				_, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: sess.ID, Message: "Slow turn", DeepSeekKey: "test-fixture", RequestReveal: true})
				finished <- err
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("mock model was not called")
			}
			if tc.close {
				_, err = tutor.CompleteSession(ctx, sess.ID, course.ID, "understood", "")
			} else {
				_, err = tutor.SendTurn(ctx, TutorTurnRequest{SessionID: sess.ID, Message: "Fast turn", RequestHint: true})
			}
			if err != nil {
				t.Fatal(err)
			}
			release <- struct{}{}
			select {
			case err := <-finished:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("late turn returned %v, want %v", err, tc.wantErr)
				}
			case <-ctx.Done():
				t.Fatal("late turn did not finish")
			}
			detail, err := tutor.GetSessionDetail(ctx, sess.ID)
			if err != nil || len(detail.Messages) != tc.wantCount || detail.Session.HintLevel > 1 {
				t.Fatalf("late turn altered the session: %+v, %v", detail, err)
			}
		})
	}
}
