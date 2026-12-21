package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/study"
)

func TestStudyCourseGroundingWithChineseAndSameNameSources(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "grounding.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	r := repo.New(store)
	course, _ := r.CreateCourse(ctx, "MATH101", "Fixture calculus", "")
	other, _ := r.CreateCourse(ctx, "MATH102", "Other fixture", "")
	engine := rag.NewEngine(store, r, nil)
	pageIDs := map[string]bool{}
	for i, fixture := range []struct{ id, text string }{
		{course.ID, strings.Repeat("这是一段无关背景。", 85) + "复合函数应用链式法则计算导数。"},
		{course.ID, "使用链式法则可以计算内层和外层导数。"},
		{other.ID, "另一门课里的链式法则不能出现在结果中。"},
		{course.ID, "Eigenvalue decomposition gives the principal directions."},
	} {
		doc, pages, err := r.CreateDocumentWithPages(ctx, repo.Document{
			CourseID: fixture.id, DocType: "slides", Title: "Week [1].pdf", FilePath: "test.pdf", SHA256: string(rune('a' + i)),
		}, []repo.DocumentPage{{PageNo: 1, RawText: fixture.text}})
		if err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			pageID := pages[0].ID
			pageIDs[pageID] = true
			if err := engine.UpsertPrecomputedEmbedding(ctx, course.ID, "slide", pageID, "[Slide 1 · Week [1].pdf]", doc.Title,
				fixture.text, "fixture-vectors", []float32{1, 0}, 1, "", 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	lecture, _ := r.CreateLecture(ctx, course.ID, "First lecture", "live")
	if _, err := r.InsertTranscriptSegments(ctx, lecture.ID, []repo.TranscriptSegment{{
		StartMS: 0, EndMS: 1700, RawText: "Differentiate the inner function first.", ZhTranslation: "下面我们介绍链式法则的应用。",
	}}); err != nil {
		t.Fatal(err)
	}

	answers := make(chan string, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case reply := <-answers:
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}, "finish_reason": "stop"}}})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer upstream.Close()
	vault := secrets.NewVault()
	h := New(Dependencies{Store: store, Repo: r, RAG: engine, Vault: vault, DeepSeek: llm.NewDeepSeekClient(upstream.URL, nil), Token: "study-fixture"}).Handler()
	view := func(courseID, question string) (study.GroundedQAResult, int) {
		t.Helper()
		payload, _ := json.Marshal(map[string]string{"question": question})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/courses/"+courseID+"/qa", strings.NewReader(string(payload)))
		req.Header.Set("Authorization", "Bearer study-fixture")
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		var qa study.GroundedQAResult
		if err := json.Unmarshal(res.Body.Bytes(), &qa); err != nil {
			t.Fatal(err)
		}
		return qa, res.Code
	}
	const question = "请解释课程里的链式法则是什么？"
	offline, status := view(course.ID, question)
	if status != http.StatusOK || offline.GeneratedAI || len(offline.Citations) != 3 {
		t.Fatalf("Chinese offline query should find both pages and transcript: HTTP %d, %+v", status, offline)
	}
	citations := map[string]bool{}
	for _, hit := range offline.Citations {
		if citations[hit.Citation] || !strings.Contains(hit.Snippet, "链式法则") || strings.Contains(hit.Snippet, "另一门课") {
			t.Fatalf("ambiguous or unrelated evidence: %+v", hit)
		}
		citations[hit.Citation] = true
	}
	hits, err := engine.HybridSearch(ctx, course.ID, "链式法则", 8, rag.SearchOptions{EmbeddingModel: "fixture-vectors", QueryVector: []float32{1, 0}})
	if err != nil || hits.Mode != "hybrid_rrf" || len(hits.Hits) != 3 {
		t.Fatalf("hybrid fallback merged same-name sources: %+v, %v", hits, err)
	}
	for _, hit := range hits.Hits {
		if hit.Kind == "slide" && (!pageIDs[hit.SourceID] || hit.DocumentID == "" || hit.VectorScore == 0 || hit.FTSRank == 0) {
			t.Fatalf("lexical and vector records did not merge by page ID: %+v", hit)
		}
	}
	if _, status := view("missing-course", question); status != http.StatusNotFound {
		t.Fatalf("missing course returned %d", status)
	}
	if qa, status := view(course.ID, "什么是特征值？"); status != http.StatusOK || len(qa.Citations) != 1 || !strings.Contains(qa.Citations[0].Snippet, "Eigenvalue") {
		t.Fatalf("offline bilingual expansion failed: HTTP %d, %+v", status, qa)
	}

	vault.Set(secrets.ProviderDeepSeek, "synthetic-key")
	validHit := offline.Citations[0]
	for _, hit := range offline.Citations {
		if strings.Contains(hit.Snippet, "复合函数应用链式法则计算导数。") {
			validHit = hit
			break
		}
	}
	valid := validHit.Citation
	for _, answer := range []string{
		"没有引用的模型答复",
		valid + " 与 [Slide 99 · 编造.pdf]",
		"链式法则规定固定导数是 0.9。" + valid,
	} {
		answers <- answer
		qa, status := view(course.ID, question)
		if status != http.StatusOK || qa.GeneratedAI || qa.AnswerZh != offline.AnswerZh {
			t.Fatalf("expected local evidence for unsupported answer, HTTP %d, %+v", status, qa)
		}
	}
	answers <- "复合函数不需要使用链式法则。" + valid
	answers <- `{"checks":[{"id":1,"supported":false}]}`
	rejected, status := view(course.ID, question)
	if status != http.StatusOK || rejected.GeneratedAI || rejected.AnswerZh != offline.AnswerZh {
		t.Fatalf("expected local evidence for a negated claim with a real label, HTTP %d, %+v", status, rejected)
	}
	answers <- "复合函数使用链式法则。" + valid
	check, _ := json.Marshal(map[string]any{"checks": []map[string]any{{
		"id": 1, "supported": true, "quotes": map[string]string{valid: "复合函数应用链式法则计算导数。"},
	}}})
	answers <- string(check)
	qa, status := view(course.ID, question)
	if status != http.StatusOK || !qa.GeneratedAI || len(qa.Citations) != 1 || qa.Citations[0].Citation != valid {
		t.Fatalf("expected exactly the verified citation, HTTP %d, %+v", status, qa)
	}
}

func TestStudyPreviewSeedsOnlyNewTermsFromTheSelectedSlides(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "preview.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	r := repo.New(store)
	course, _ := r.CreateCourse(ctx, "MATH101", "Fixture calculus", "")
	usrTerm, err := r.UpsertGlossaryTerm(ctx, course.ID, "Eigenvalue", "我的原译", "我的原释义")
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Week1.pdf", FilePath: "w1.pdf", SHA256: "fixture",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "使用Eigenvalue计算。The derivative uses the chain rule."}})
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		content := `{"overview_zh":"导读","watch_questions":["如何求导？"],"terms":[{"term_en":"EIGENVALUE","term_zh":"模型替换"},{"term_en":"chain rule","term_zh":"链式法则"},{"term_en":"imaginary fabricated term"},{"term_en":"rivative"}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}, "finish_reason": "stop"}}})
	}))
	defer upstream.Close()
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderDeepSeek, "synthetic-key")
	h := New(Dependencies{Store: store, Vault: vault, DeepSeek: llm.NewDeepSeekClient(upstream.URL, nil), Token: "study-fixture"}).Handler()
	for i, want := range []int{1, 0} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/courses/"+course.ID+"/preclass-prep", strings.NewReader(`{"document_id":"`+doc.ID+`"}`))
		req.Header.Set("Authorization", "Bearer study-fixture")
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		var prep study.PreclassPrepResult
		if err := json.Unmarshal(res.Body.Bytes(), &prep); err != nil || res.Code != http.StatusOK || !prep.GeneratedAI || len(prep.InjectedTerms) != want {
			t.Fatalf("preview %d: expected %d new terms, got HTTP %d, %+v, %v", i, want, res.Code, prep, err)
		}
		if want > 0 && prep.InjectedTerms[0].TermEn != "chain rule" {
			t.Fatalf("unexpected hotword injection: %+v", prep.InjectedTerms)
		}
	}
	terms, err := r.ListCourseGlossary(ctx, course.ID)
	if err != nil || len(terms) != 2 {
		t.Fatalf("expected existing and new term: %+v, %v", terms, err)
	}
	for _, term := range terms {
		if term.Frequency != 1 || (term.ID == usrTerm.ID && term != usrTerm) {
			t.Fatalf("preview should preserve existing translations and counters: %+v", terms)
		}
	}
}
