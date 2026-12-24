package server

import (
	"context"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"time"
)

func (s *Server) translateSubtitles(parent context.Context, id string) {
	r := s.deps.Repo
	db := context.WithoutCancel(parent)
	j, err := r.ClaimJob(db, id, 5*time.Minute)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	k := batchKey{j.ID, j.Generation}
	s.batchCancels.Store(k, cancel)
	defer s.batchCancels.Delete(k)
	defer cancel()
	s.publishJob(j)
	pause := func(reason string) {
		if next, e := r.CommitJobStep(db, j, repo.JobStep{State: "paused", Reason: reason, Progress: j.ProgressCurrent}, nil); e == nil {
			s.publishJob(next)
		}
	}
	revision := s.deps.Vault.ChatRevision()
	key, ok := s.resolveChatKey()
	if !ok {
		pause("missing_credentials")
		return
	}
	lec, err := r.GetLecture(ctx, j.TargetID)
	if err != nil {
		pause("translation_unavailable")
		return
	}
	segs, err := r.SubtitleBatch(ctx, j.InputRevision, j.ProgressCurrent, 15)
	if err != nil || len(segs) == 0 {
		pause("translation_unavailable")
		return
	}
	glossary, _ := r.ListCourseGlossary(ctx, lec.CourseID)
	prev, _ := r.SubtitleBatch(ctx, j.InputRevision, max(0, j.ProgressCurrent-3), min(j.ProgressCurrent, 3))
	var contextText []string
	for _, seg := range prev {
		contextText = append(contextText, seg.RawText)
	}
	var items []llm.TranslationItem
	for _, seg := range segs {
		items = append(items, llm.TranslationItem{ID: seg.ID, Text: seg.RawText})
	}
	zh, err := s.deps.DeepSeek.TranslateSegments(ctx, key, "", lec.Title, lec.CourseID, lec.ID, glossary, contextText, items)
	if err != nil {
		pause("translation_unavailable")
		return
	}
	next, err := r.CommitSubtitleBatch(db, j, segs, zh, func(commit func() error) error { return s.deps.Vault.GuardChat(revision, commit) })
	if err != nil {
		pause("translation_unavailable")
		return
	}
	s.publishJob(next)
	for _, seg := range segs {
		if !seg.IsUserVerified {
			seg.ZhTranslation = zh[seg.ID]
			s.deps.Hub.Publish("segment", seg)
		}
	}
}
