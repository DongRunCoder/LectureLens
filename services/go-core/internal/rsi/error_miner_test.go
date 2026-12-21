package rsi

import (
	"context"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"testing"
)

func TestSkillNeedsRealFeedback(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	registry, _ := skills.NewRegistry("")
	e := NewEngine(store, registry, nil, nil, nil)
	ctx := context.Background()
	c, _ := repo.New(store).CreateCourse(ctx, "A", "lecture", "")
	cycle, err := e.Evolve(ctx, EvolveRequest{TargetType: "skill", TargetID: "general-academic"})
	if err != nil || cycle.GenerationsRun != 0 || len(cycle.Candidates) > 0 || cycle.SummaryZh == "" {
		t.Fatal(cycle, err)
	}
	_, err = store.DB().Exec(`INSERT INTO lectures(id,course_id,title,created_at,updated_at) VALUES('l',?,'lecture','a','a');
 INSERT INTO bookmarks(id,lecture_id,tag,timestamp_ms,created_at) VALUES('a','l','confused',2000,'a'),('b','l','confused',4000,'a'),('c','l','confused',5000,'a')`, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.CollectSignals(ctx, 10)
	if err != nil || len(got) != 1 || got[0].Kind != "confusion_cluster" || got[0].Scope != c.SkillID {
		t.Fatal(got, err)
	}
}
