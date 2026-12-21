package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestTutorLongConversationKeepsOpeningConstraintsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tutor-long-history.db")
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "LANG", "Mixed language course", "")
	if err != nil {
		t.Fatal(err)
	}

	requests := make(chan []llm.ChatMessage, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var request struct {
			Messages []llm.ChatMessage `json:"messages"`
		}
		if json.NewDecoder(req.Body).Decode(&request) != nil {
			http.Error(w, "bad fixture request", http.StatusBadRequest)
			return
		}
		requests <- request.Messages
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": llm.ChatMessage{
			Role: "assistant", Content: "你打算先核对哪一条线索？",
		}, "finish_reason": "stop"}}})
	}))
	defer upstream.Close()
	client := llm.NewDeepSeekClient(upstream.URL, nil)
	tutor := NewSocraticTutor(store, r, nil, nil, client, nil, nil, nil)
	session, err := tutor.CreateSession(ctx, course.ID, "", "Searching and bounds", "")
	if err != nil {
		t.Fatal(err)
	}

	const constraint = "首轮约束只有有限区间 Ω，使用迭代方法，始终保留变量 λ。"
	const correction = "更正约束：后续允许使用递归，有限区间 Ω 与变量 λ 的要求照旧。"
	opening := "Opening material from the first session turn. " + strings.Repeat("推导背景内容。", 740) + "\n" + constraint
	longFollowup := "回顾开头。" + strings.Repeat("中段占位内容。", 550) + "回顾尾部。"
	for turn := 1; turn <= 32; turn++ {
		msg := fmt.Sprintf("Turn %02d: what is the next clue?", turn)
		switch turn {
		case 1:
			msg = opening
		case 7:
			msg = correction
		case 14:
			msg = longFollowup
		case 18:
			// Simulate a user upgrading from the previous lossy summary and reopening.
			if _, err := store.DB().ExecContext(ctx, "UPDATE tutor_sessions SET compacted_summary = ? WHERE id = ?", strings.Repeat("legacy repeated fragment ", 20), session.ID); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store, err = db.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			tutor = NewSocraticTutor(store, repo.New(store), nil, nil, client, nil, nil, nil)
		}
		got, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: session.ID, CourseID: course.ID, Message: msg, DeepSeekKey: "loopback-fixture"})
		if err != nil || !got.GeneratedAI {
			t.Fatalf("turn %d: %+v, %v", turn, got, err)
		}
		packet := <-requests
		if turn == 2 && packet[2].Content != opening {
			t.Fatal("the opening message must remain complete even before compaction")
		}
		if turn == 15 {
			latestHistoryUser := packet[len(packet)-3].Content
			if len(latestHistoryUser) > 4*1024 || !strings.HasPrefix(latestHistoryUser, "回顾开头。") || !strings.HasSuffix(latestHistoryUser, "回顾尾部。") {
				t.Fatalf("turn %d: bad recent history truncation (%d bytes)", turn, len(latestHistoryUser))
			}
		}
		if turn < 5 {
			continue
		}
		if !got.CompactedNow || len(packet) != 7 || packet[len(packet)-1].Content != msg {
			t.Fatalf("turn %d: missing compaction, received %d messages", turn, len(packet))
		}
		contents := make([]string, 0, len(packet))
		for _, m := range packet {
			contents = append(contents, m.Content)
		}
		contextJSON := strings.TrimPrefix(packet[1].Content, "Course & Memory Context JSON:\n")
		var history struct {
			Opening string `json:"first_student_message"`
			Summary string `json:"compacted_summary"`
		}
		if err := json.Unmarshal([]byte(contextJSON), &history); err != nil || history.Opening != opening ||
			strings.Count(strings.Join(contents, "\n"), constraint) != 1 {
			t.Fatalf("turn %d: opening constraint lost or repeated; %v", turn, err)
		}
		if turn >= 7 && strings.Count(strings.Join(contents, "\n"), correction) != 1 {
			t.Fatalf("turn %d: later constraint change lost or repeated", turn)
		}
		if strings.Contains(history.Summary, "legacy repeated fragment") || len(history.Summary) > 4*1024 {
			t.Fatalf("turn %d: stale or unbounded compacted context", turn)
		}
		if turn == 32 && (strings.Count(history.Summary, "Turn 29:") != 1 || strings.Contains(history.Summary, "Turn 30:")) {
			t.Fatalf("turn %d: compacted context duplicated or overlapped recent messages: %s", turn, history.Summary)
		}
	}
	detail, err := tutor.GetSessionDetail(ctx, session.ID)
	if err != nil || len(detail.Messages) != 64 || detail.Messages[0].Content != opening || detail.Messages[2*(14-1)].Content != longFollowup {
		t.Fatalf("full history was changed by prompt compaction: %d messages, %v", len(detail.Messages), err)
	}
}
