package repair

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"strings"
	"time"
)

type Options struct {
	From int `json:"page_from"`
	To   int `json:"page_to"`
}

type repairInputs struct {
	lecture        repo.Lecture
	doc            repo.Document
	pages          []repo.DocumentPage
	segments       []repo.TranscriptSegment
	docVersion     int64
	lectureVersion int64
	revision       string
}

func (p *Pipeline) inputs(ctx context.Context, l, d string, opts Options) (in repairInputs, err error) {
	in.lecture, err = p.repo.GetLecture(ctx, l)
	if err != nil {
		return
	}
	in.doc, err = p.repo.GetDocument(ctx, d)
	if err != nil {
		return
	}
	doc := in.doc
	if doc.CourseID != in.lecture.CourseID || doc.DocType != "slides" || doc.LectureID != "" && doc.LectureID != l || opts.From < 0 || opts.To < 0 || opts.To > 0 && opts.From > opts.To {
		return in, repo.ErrInvalidInput
	}
	in.lectureVersion, in.docVersion, err = p.repo.RepairVersions(ctx, l, d)
	if err != nil {
		return
	}
	pages, err := p.repo.ListDocumentPages(ctx, d)
	if err != nil {
		return in, err
	}
	for _, pg := range pages {
		if pg.PageNo >= opts.From && (opts.To == 0 || pg.PageNo <= opts.To) {
			in.pages = append(in.pages, pg)
		}
	}
	if len(in.pages) == 0 && len(pages) > 0 {
		return in, repo.ErrInvalidInput
	}
	in.segments, err = p.repo.ListTranscriptSegments(ctx, l)
	if err != nil {
		return
	}
	sum := sha256.New()
	encoder := json.NewEncoder(sum)
	_ = encoder.Encode([]any{doc.ID, doc.Revision, in.docVersion, opts})
	for _, seg := range in.segments {
		_ = encoder.Encode([]any{seg.ID, seg.ChunkID, seg.StartMS, seg.EndMS, seg.RawText, seg.IsUserVerified})
		if seg.IsUserVerified {
			_ = encoder.Encode(seg.RepairRevision)
		}
	}
	in.revision = fmt.Sprintf("%x", sum.Sum(nil))
	return
}
func (p *Pipeline) Schedule(ctx context.Context, l, d string, opts Options, immediate bool) (repo.Job, error) {
	in, err := p.inputs(ctx, l, d, opts)
	if err != nil {
		return repo.Job{}, err
	}
	return p.repo.ScheduleRepair(ctx, repo.JobSpec{Type: repo.RepairJob, Target: l + ":" + d, Revision: in.revision, Parameters: mustJSON(opts), Total: len(in.pages)}, immediate)
}

func (p *Pipeline) RunLectureRepair(ctx context.Context, lectureID, documentID, key string) (RunResult, error) {
	j, err := p.Schedule(ctx, lectureID, documentID, Options{}, true)
	if err != nil {
		return RunResult{}, err
	}
	return p.Execute(ctx, j, key, nil)
}

func (p *Pipeline) Execute(ctx context.Context, j repo.Job, key string, publish func(repo.Job)) (RunResult, error) {
	if publish == nil {
		publish = func(repo.Job) {}
	}
	ctx = repo.WithBatch(ctx, j, publish)
	publish(j)
	l, d, _ := strings.Cut(j.TargetID, ":")
	var opts Options
	if err := json.Unmarshal([]byte(j.Parameters), &opts); err != nil {
		return RunResult{}, err
	}
	in, err := p.inputs(ctx, l, d, opts)
	if err != nil || in.revision != j.InputRevision {
		next, e := p.repo.CommitJobStep(context.WithoutCancel(ctx), j, repo.JobStep{State: "paused", Reason: "repair_inputs_changed", Progress: j.ProgressCurrent}, nil)
		if e == nil {
			publish(next)
		}
		return RunResult{Job: next}, e
	}
	return p.run(ctx, in, j, key, opts, publish)
}

func (p *Pipeline) Claim(ctx context.Context, id string) (repo.Job, error) {
	return p.repo.ClaimJob(ctx, id, time.Hour)
}
