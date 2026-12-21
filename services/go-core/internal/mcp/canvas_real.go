package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

type canvasCourse struct {
	ID           json.Number `json:"id"`
	CourseCode   string      `json:"course_code"`
	Name         string      `json:"name"`
	SyllabusBody string      `json:"syllabus_body"`
}

type canvasAssignment struct {
	ID             json.Number `json:"id"`
	Name           string      `json:"name"`
	DueAt          string      `json:"due_at"`
	PointsPossible float64     `json:"points_possible"`
	Description    string      `json:"description"`
}

func (c *CanvasBridge) syncRealCanvas(ctx context.Context, ar *trace.ActiveRun, rawBaseURL, token string, stillCurrent func() bool) (CanvasSyncReport, error) {
	if strings.TrimSpace(token) == "" {
		return CanvasSyncReport{}, errors.New("尚未配置 Canvas Personal Access Token，请先在设置中保存或切换「内置 Demo Canvas 沙盒」体验。")
	}
	baseURL, err := c.ValidateCanvasURL(rawBaseURL)
	if err != nil {
		return CanvasSyncReport{}, err
	}
	origin, err := url.Parse(baseURL)
	if err != nil {
		return CanvasSyncReport{}, err
	}
	session := c.newCanvasSession(origin, token, stillCurrent)
	rep := CanvasSyncReport{Mode: "real", BaseURL: baseURL, CourseIDs: []string{}, Notes: []string{}}
	sp := ar.StartSpan("tool", "canvas_rest_list_courses", "", map[string]string{"base_url": baseURL})
	remoteCourses, err := fetchCanvasPages[canvasCourse](ctx, session, baseURL+"/api/v1/courses?enrollment_state=active&include%5B%5D=syllabus_body&per_page=20")
	if err != nil {
		sp.End(ctx, "error", map[string]string{"error": err.Error()}, 0)
		return CanvasSyncReport{}, err
	}
	sp.End(ctx, "ok", map[string]int{"remote_courses": len(remoteCourses)}, 0)
	seen := make(map[string]bool)
	for _, rc := range remoteCourses {
		cid, err := canvasNumericID(rc.ID)
		if err != nil {
			rep.CoursesFailed++
			rep.Notes = append(rep.Notes, "Canvas 返回的课程编号无效，未写入该课程。")
			continue
		}
		if seen[cid] {
			continue
		}
		seen[cid] = true
		assignmentsURL := "/courses/" + cid + "/assignments"
		span := ar.StartSpan("tool", "canvas_rest_assignments", "", map[string]string{"canvas_course_id": cid})
		snapshot, err := fetchCanvasCourseSnapshot(ctx, session, rc, cid, baseURL, assignmentsURL)
		var localID string
		if err == nil {
			localID, err = c.repo.ApplyCanvasCourseSnapshot(ctx, snapshot)
			if err != nil {
				err = errors.New("无法保存本地课程数据")
			}
		}
		if err != nil {
			span.End(ctx, "error", map[string]string{"error": err.Error()}, 0)
			if ctx.Err() != nil {
				return CanvasSyncReport{}, ctx.Err()
			}
			rep.CoursesFailed++
			rep.Notes = append(rep.Notes, fmt.Sprintf("课程 %s 同步失败，保留原有作业与截止日期。%s", compactCanvasText(rc.Name, 120, cid), err))
			// Revoking a credential stops the remaining requests for this run.
			if errors.Is(err, errCanvasCredentialsChanged) {
				break
			}
			continue
		}
		rep.CoursesSynced++
		rep.AssignmentsSync += len(snapshot.Items)
		rep.CourseIDs = append(rep.CourseIDs, localID)
		span.End(ctx, "ok", map[string]int{"assignments": len(snapshot.Items)}, 0)
	}
	return rep, nil
}

func fetchCanvasCourseSnapshot(ctx context.Context, session *canvasSession, rc canvasCourse, id, origin, assignmentsURL string) (repo.CanvasCourseSnapshot, error) {
	remote, err := fetchCanvasPages[canvasAssignment](ctx, session, origin+"/api/v1"+assignmentsURL+"?per_page=30&override_assignment_dates=true")
	if err != nil {
		return repo.CanvasCourseSnapshot{}, err
	}
	if err := session.checkCredentials(); err != nil {
		return repo.CanvasCourseSnapshot{}, err
	}
	code := compactCanvasText(rc.CourseCode, 32, "CANVAS-"+id)
	name := compactCanvasText(rc.Name, 120, code)
	snap := repo.CanvasCourseSnapshot{
		Course: repo.Course{
			Code: code, Title: name, Term: "Canvas", SkillID: inferSkillForCourse(code + " " + name),
			CanvasCourseID: id, SyllabusSummary: compactCanvasText(stripHTML(rc.SyllabusBody), 500, ""),
		},
		Origin: origin,
		Doc: repo.Document{
			DocType: "homework", Title: code + " Canvas Assignments", FilePath: origin + assignmentsURL,
			SHA256: shaHex("canvas-assignments:" + id), ParseStatus: "ready",
		},
		Pages: make([]repo.DocumentPage, 0, len(remote)), Items: make([]repo.ExamItem, 0, len(remote)),
	}
	seen := make(map[string]bool)
	for _, a := range remote {
		assignmentID, err := canvasNumericID(a.ID)
		if err != nil {
			return repo.CanvasCourseSnapshot{}, errors.New("Canvas 返回的作业编号无效")
		}
		if seen[assignmentID] {
			continue
		}
		seen[assignmentID] = true
		title := strings.TrimSpace(a.Name)
		if title == "" {
			title = "Canvas 作业 " + assignmentID
		}
		snap.Pages = append(snap.Pages, repo.DocumentPage{
			PageNo:  len(snap.Pages) + 1,
			RawText: fmt.Sprintf("%s (Due: %s, Points: %.2f)\n%s", title, a.DueAt, a.PointsPossible, stripHTML(a.Description)),
		})
		weight := 1.5
		if a.PointsPossible >= 50 {
			weight = 3
		}
		ref := fmt.Sprintf("[Canvas · %s]", title)
		if a.DueAt != "" {
			ref = fmt.Sprintf("[Canvas · %s · Due %s]", title, a.DueAt)
		}
		snap.Items = append(snap.Items, repo.ExamItem{
			QuestionNo: fmt.Sprintf("A%d", len(snap.Items)+1), TopicTags: []string{title},
			QuestionType: "canvas_assignment", WeightScore: weight,
			ExtractedStem: title + " — " + firstLineHTML(a.Description, 220), SourceRef: ref,
		})
	}
	return snap, nil
}

func canvasNumericID(value json.Number) (string, error) {
	id, err := strconv.ParseUint(value.String(), 10, 64)
	if err != nil || id == 0 {
		return "", errors.New("Canvas 对象编号无效")
	}
	return strconv.FormatUint(id, 10), nil
}

func compactCanvasText(value string, maxRunes int, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	if chars := []rune(value); len(chars) > maxRunes {
		return string(chars[:maxRunes-1]) + "…"
	}
	return value
}
