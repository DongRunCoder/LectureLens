package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestTutorCompletionCommitsOnceAndSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "tutor.db")
	open := func() (*db.Store, *repo.Repository, http.Handler) {
		t.Helper()
		store, err := db.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		r := repo.New(store)
		return store, r, New(Dependencies{Store: store, Repo: r, Token: "tutor-fixture", DataDir: dir}).Handler()
	}
	post := func(api http.Handler, path string, payload []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer tutor-fixture")
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		return res
	}

	store, r, api := open()
	course, err := r.CreateCourse(ctx, "ALG", "Algorithms", "")
	if err != nil {
		t.Fatal(err)
	}
	created := post(api, "/api/v1/courses/"+course.ID+"/tutor/sessions", []byte(`{"topic":"Optimal substructure"}`))
	var session agent.TutorSession
	if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil || created.Code != http.StatusCreated || session.ID == "" {
		t.Fatalf("create tutor session: %d %s, %v", created.Code, created.Body, err)
	}
	sessionPath := "/api/v1/tutor/sessions/" + session.ID
	payload, _ := json.Marshal(map[string]string{"course_id": course.ID, "outcome": "understood", "note": "Use an optimal subproblem"})

	for _, emptyCompletion := range [][]byte{payload, []byte(`{"outcome":"still_confused","note":"Only a self-report"}`)} {
		res := post(api, sessionPath+"/complete", emptyCompletion)
		if res.Code != http.StatusConflict || !bytes.Contains(res.Body.Bytes(), []byte("tutor_session_empty")) {
			t.Fatalf("empty session settled: %d %s", res.Code, res.Body)
		}
	}
	var emptyStatus string
	var emptyMastery, emptyMemory, emptySettlements int
	err = store.DB().QueryRowContext(ctx, `SELECT status,
		(SELECT count(*) FROM topic_mastery),
		(SELECT count(*) FROM user_memory_items),
		(SELECT count(*) FROM tutor_session_completions)
		FROM tutor_sessions WHERE id = ?`, session.ID).Scan(&emptyStatus, &emptyMastery, &emptyMemory, &emptySettlements)
	if err != nil || emptyStatus != "active" || emptyMastery != 0 || emptyMemory != 0 || emptySettlements != 0 {
		t.Fatalf("rejected completion changed session or learning evidence: %q %d %d %d, %v",
			emptyStatus, emptyMastery, emptyMemory, emptySettlements, err)
	}
	if res := post(api, sessionPath+"/messages", []byte(`{"message":"I can describe the optimal subproblem."}`)); res.Code != http.StatusOK {
		t.Fatalf("persist first turn: %d %s", res.Code, res.Body)
	}

	const concurrent = 8
	start := make(chan struct{})
	responses := make([]*httptest.ResponseRecorder, concurrent)
	var wg sync.WaitGroup
	for i := range responses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			responses[i] = post(api, sessionPath+"/complete", payload)
		}()
	}
	close(start)
	wg.Wait()

	for _, res := range responses {
		if res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), responses[0].Body.Bytes()) {
			t.Fatalf("parallel completion diverged: %d %s vs %d %s", res.Code, res.Body, responses[0].Code, responses[0].Body)
		}
	}
	if body := responses[0].Body.Bytes(); bytes.Contains(body, []byte(`"evolved_topic"`)) || !bytes.Contains(body, []byte(`"self_assessment":"understood"`)) {
		t.Fatalf("completion did not record only a self-assessment: %s", body)
	}
	var result agent.CompleteSessionResult
	if err := json.Unmarshal(responses[0].Body.Bytes(), &result); err != nil || result.Session.Status != "resolved" ||
		result.Session.SelfAssessment != "understood" || result.EvolvedTopic != nil || result.MemorySaved == nil ||
		result.MemorySaved.EvidenceCount != 1 || result.MemorySaved.Content != "[Optimal substructure] 辅导自评备注 · Use an optimal subproblem" {
		t.Fatalf("unexpected first result: %+v, %v", result, err)
	}
	if mastery, err := r.ListTopicMastery(ctx, course.ID); err != nil || len(mastery) != 0 {
		t.Fatalf("self-assessment created FSRS mastery: %+v, %v", mastery, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, r, api := open()
	exam, err := r.CreateMockExam(ctx, repo.MockExam{CourseID: course.ID, Title: "Practice"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.RecordPracticeAttemptAndEvolve(ctx, repo.PracticeAttempt{
		CourseID: course.ID, MockExamID: exam.ID, QuestionID: "q1", TopicTags: []string{session.Topic},
		Outcome: "wrong", GradingMode: "ai", UserAnswer: "Attempted", ErrorPattern: "Independent practice",
	}); err != nil {
		t.Fatal(err)
	}
	masteryBefore, err := r.ListTopicMastery(ctx, course.ID)
	if err != nil || len(masteryBefore) != 1 || masteryBefore[0].NextReviewAt == "" {
		t.Fatalf("practice did not generate an FSRS schedule: %+v, %v", masteryBefore, err)
	}
	res := post(api, sessionPath+"/complete", []byte(`{"outcome":"still_confused","note":"Should not overwrite settlement"}`))
	if res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), responses[0].Body.Bytes()) {
		t.Fatalf("retry after restart: %d %s", res.Code, res.Body)
	}
	res = post(api, sessionPath+"/messages", []byte(`{"message":"Late turn"}`))
	if res.Code != http.StatusConflict || !bytes.Contains(res.Body.Bytes(), []byte("tutor_session_resolved")) {
		t.Fatalf("closed session accepted turn: %d %s", res.Code, res.Body)
	}
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer tutor-fixture")
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		return res
	}
	var detail agent.TutorSessionDetail
	if res := get(sessionPath); res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &detail) != nil || detail.Session.SelfAssessment != "understood" {
		t.Fatalf("self-assessment missing after reopening: %d %s", res.Code, res.Body)
	}
	for _, outcome := range []string{"understood", "still_confused"} {
		created := post(api, "/api/v1/courses/"+course.ID+"/tutor/sessions", []byte(`{"topic":"Optimal substructure"}`))
		var extra agent.TutorSession
		if err := json.Unmarshal(created.Body.Bytes(), &extra); err != nil || created.Code != http.StatusCreated {
			t.Fatalf("create another session: %d %s %v", created.Code, created.Body, err)
		}
		path := "/api/v1/tutor/sessions/" + extra.ID
		if res := post(api, path+"/messages", []byte(`{"message":"Can we look at this again?","student_expr":"2+2","expected_expr":"4"}`)); res.Code != http.StatusOK {
			t.Fatalf("persist another turn: %d %s", res.Code, res.Body)
		}
		payload, _ := json.Marshal(map[string]string{"outcome": outcome})
		if res := post(api, path+"/complete", payload); res.Code != http.StatusOK || bytes.Contains(res.Body.Bytes(), []byte(`"evolved_topic"`)) {
			t.Fatalf("separate session did not save self-assessment only: %d %s", res.Code, res.Body)
		}
	}
	var sessions struct{ Sessions []agent.TutorSession }
	if res := get("/api/v1/courses/" + course.ID + "/tutor/sessions"); res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &sessions) != nil || len(sessions.Sessions) != 3 {
		t.Fatalf("session self-assessments could not be listed: %d %s", res.Code, res.Body)
	}
	counts := make(map[string]int)
	for _, sess := range sessions.Sessions {
		counts[sess.SelfAssessment]++
	}
	if counts["understood"] != 2 || counts["still_confused"] != 1 {
		t.Fatalf("unexpected self-assessments in list: %v", counts)
	}
	mastery, err := r.ListTopicMastery(ctx, course.ID)
	if err != nil || len(mastery) != 1 || mastery[0].Attempts != 1 || mastery[0].CorrectCount != 0 || mastery[0].WrongCount != 1 ||
		mastery[0].FSRSStability != masteryBefore[0].FSRSStability || mastery[0].FSRSDifficulty != masteryBefore[0].FSRSDifficulty ||
		mastery[0].FSRSLapses != masteryBefore[0].FSRSLapses || mastery[0].NextReviewAt != masteryBefore[0].NextReviewAt || mastery[0].MasteryScore != masteryBefore[0].MasteryScore {
		t.Fatalf("unexpected mastery after retry: %+v, %v", mastery, err)
	}
	if attempts, err := r.ListPracticeAttempts(ctx, exam.ID); err != nil || len(attempts) != 1 || attempts[0].GradingMode != "ai" {
		t.Fatalf("unexpected practice attempts: %+v %v", attempts, err)
	}
	var messages, memories, evidence int
	if err := reopened.DB().QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM tutor_messages WHERE session_id = ?),
		(SELECT count(*) FROM user_memory_items),
		(SELECT COALESCE(sum(evidence_count), 0) FROM user_memory_items)`, session.ID).Scan(&messages, &memories, &evidence); err != nil ||
		messages != 2 || memories != 1 || evidence != 1 {
		t.Fatalf("unexpected writes: messages=%d, memories=%d, evidence=%d, err=%v", messages, memories, evidence, err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/memory/"+result.MemorySaved.ID, nil)
	req.Header.Set("Authorization", "Bearer tutor-fixture")
	deleted := httptest.NewRecorder()
	api.ServeHTTP(deleted, req)
	if deleted.Code != http.StatusOK {
		t.Fatalf("delete saved memory: %d %s", deleted.Code, deleted.Body)
	}
	res = post(api, sessionPath+"/complete", payload)
	var afterDelete agent.CompleteSessionResult
	if err := json.Unmarshal(res.Body.Bytes(), &afterDelete); err != nil || res.Code != http.StatusOK ||
		afterDelete.Session.SelfAssessment != "understood" || afterDelete.EvolvedTopic != nil || afterDelete.MemorySaved != nil {
		t.Fatalf("retry restored a deleted memory: %d %s, %v", res.Code, res.Body, err)
	}
}
