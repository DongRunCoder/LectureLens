package eval

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestGoldenSourceSnapshots(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, err = store.DB().Exec(`
 INSERT INTO courses(id,code,title,created_at,updated_at) VALUES('c','CS','Algorithms','now','now');
 INSERT INTO lectures(id,course_id,title,created_at,updated_at) VALUES('l','c','Trees','now','now');
 INSERT INTO transcript_segments(id,lecture_id,seq_index,start_ms,end_ms,raw_text,repaired_text,is_user_verified,created_at)
 VALUES('s','l',1,0,1000,'binary three','binary tree',1,'now');
 INSERT INTO tutor_sessions(id,course_id,topic,skill_id,created_at,updated_at) VALUES('t','c','Trees','pinned','now','now');
 INSERT INTO tutor_messages(id,session_id,role,content,citations_json,created_at) VALUES
 ('u','t','user','What is a leaf?','[]','now'),
 ('a','t','assistant','A node without children [Slide 2]','[{"citation":"[Slide 2]"}]','now');
 INSERT INTO mock_exams(id,course_id,title,questions_json,rubric_json,created_at)
 VALUES('e','c','Final','[{"id":"q","prompt_en":"Calculate 3+2"}]','[{"question_id":"q","answer_summary":"5"}]','now');
 INSERT INTO practice_attempts(id,course_id,mock_exam_id,question_id,user_answer,outcome,codeact_status,created_at)
 VALUES('p','c','e','q','6','wrong','mismatched','now');`)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHarness(store, nil, nil, nil, trace.NewTracer(store))
	v := secrets.NewVault()
	for _, tc := range []struct {
		input                      GoldenInput
		before, after, skill, tool string
	}{
		{GoldenInput{MessageID: "a"}, "What is a leaf?", "without children", "pinned", ""},
		{GoldenInput{SegmentID: "s"}, "binary three", "binary tree", "general-academic", ""},
		{GoldenInput{AttemptID: "p"}, "Calculate 3+2", "5", "general-academic", "run_python_verify"},
	} {
		item, err := h.AddGolden(ctx, tc.input, v)
		if err != nil || !strings.Contains(string(item.Input), tc.before) || !strings.Contains(item.Expected, tc.after) || item.SkillID != tc.skill || item.CourseID != "c" || tc.tool != "" && !strings.Contains(encode(item.Tools), tc.tool) {
			t.Fatal(item, err)
		}
		if tc.input.MessageID != "" && (len(item.Citations) != 1 || item.Citations[0] != "[Slide 2]") {
			t.Fatal(item)
		}
		tc.input.CourseID = "wrong"
		if _, err = h.AddGolden(ctx, tc.input, v); !errors.Is(err, ErrGoldenInput) {
			t.Fatal("course spoofing", err)
		}
	}
	if _, err = store.DB().Exec("DELETE FROM courses WHERE id='c'"); err != nil {
		t.Fatal(err)
	}
	if rows, err := h.ListGolden(ctx, "", ""); err != nil || len(rows) != 0 {
		t.Fatal("orphaned cases", rows, err)
	}
}
