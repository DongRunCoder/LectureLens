package agent

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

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
	tutor := NewSocraticTutor(store, r, ragEng, memStore, nil, skReg, tr, nil)

	sess, err := tutor.CreateSession(ctx, course.ID, "", "Dynamic Programming", "socratic")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if sess.HintLevel != 0 {
		t.Fatalf("expected initial hint level 0, got %d", sess.HintLevel)
	}

	// Turn 1: stays at L0 (no premature spoiling).
	t1, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: sess.ID, Message: "动态规划的状态转移怎么找？"})
	if err != nil || t1.ReplyMessage.HintLevel != 0 {
		t.Fatalf("expected L0 on turn 1, got level=%d err=%v", t1.ReplyMessage.HintLevel, err)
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

	// Complete session -> evolves FSRS mastery & persists cognitive memory.
	comp, err := tutor.CompleteSession(ctx, sess.ID, "understood", "先定义子问题状态再写递推式")
	if err != nil {
		t.Fatalf("CompleteSession failed: %v", err)
	}
	if comp.EvolvedTopic.MasteryScore <= 0.45 || comp.EvolvedTopic.FSRSStability <= 1.5 || comp.MemorySaved == nil {
		t.Fatalf("expected FSRS mastery evolution + cognitive memory save, got %+v", comp)
	}
}
