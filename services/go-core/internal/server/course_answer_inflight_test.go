package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestCourseAnswerDiscardsInvalidatedEvidenceAndCredentials(t *testing.T) {
	const (
		token = "test-secret-session-token-123456"
		key   = "sk-course-answer-fixture"
		title = "Isolated Vector Notes"
		prose = "A vector basis spans its entire vector space."
		label = "[Slide 1 · " + title + "]"
	)
	for _, route := range []string{"/agent/ask", "/qa"} {
		for _, change := range []string{"unchanged", "delete", "edit", "revoke", "revoke and restore", "delete during rejected verification"} {
			t.Run(route+"/"+change, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				dir := t.TempDir()
				store, err := db.Open(filepath.Join(dir, "course-answer.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				repository := repo.New(store)
				course, err := repository.CreateCourse(ctx, "VECTORS", "Isolated vectors", "")
				if err != nil {
					t.Fatal(err)
				}
				doc, _, err := repository.CreateDocumentWithPages(ctx, repo.Document{
					CourseID: course.ID, DocType: "slides", Title: title, FilePath: filepath.Join(dir, "fixture.pdf"), SHA256: "inflight-vector-notes",
				}, []repo.DocumentPage{{PageNo: 1, RawText: prose}})
				if err != nil {
					t.Fatal(err)
				}
				arrived := make(chan struct{})
				release := make(chan struct{})
				var releaseOnce sync.Once
				unpause := func() { releaseOnce.Do(func() { close(release) }) }
				var requests atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var input llm.ChatRequest
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
						t.Error(err)
					}
					call := requests.Add(1)
					toolTurns := int32(0)
					if route == "/agent/ask" {
						toolTurns = 1
						if call == 1 {
							sendCourseAnswerFixture(t, w, llm.ChatMessage{ToolCalls: []llm.ToolCall{{
								ID: "fixture-query", Type: "function",
								Function: llm.ToolCallFunction{Name: "hybrid_search", Arguments: `{"query":"vector basis"}`},
							}}}, "tool_calls")
							return
						}
					}
					switch call - toolTurns {
					case 1:
						sendCourseAnswerFixture(t, w, llm.ChatMessage{Content: "向量基可以张成其向量空间 " + label + "。"}, "stop")
					case 2:
						for _, message := range input.Messages {
							if strings.Contains(message.Content, prose) {
								close(arrived)
								break
							}
						}
						select {
						case <-release:
						case <-r.Context().Done():
							return
						}
						supported, _ := json.Marshal(map[string]any{"checks": []map[string]any{{
							"id": 1, "supported": true, "quotes": map[string]string{label: prose},
						}}})
						verdict := string(supported)
						if change == "delete during rejected verification" {
							verdict = `{"checks":[{"id":1,"supported":false}]}`
						}
						sendCourseAnswerFixture(t, w, llm.ChatMessage{Content: verdict}, "stop")
					default:
						t.Errorf("unexpected model call %d", call)
						w.WriteHeader(http.StatusBadRequest)
					}
				}))
				defer upstream.Close()
				defer unpause()

				handler := New(Dependencies{Store: store, Repo: repository, DataDir: dir, Token: token,
					DeepSeek: llm.NewDeepSeekClient(upstream.URL, repository)}).Handler()
				syncTestSecrets(t, handler, `{"deepseek":"`+key+`"}`)
				request := func(method, path, body string) *httptest.ResponseRecorder {
					req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
					req.Header.Set("Authorization", "Bearer "+token)
					result := httptest.NewRecorder()
					handler.ServeHTTP(result, req)
					return result
				}
				results := make(chan *httptest.ResponseRecorder, 1)
				go func() {
					results <- request(http.MethodPost, "/api/v1/courses/"+course.ID+route, `{"question":"What does a vector basis span?"}`)
				}()
				select {
				case <-arrived:
				case <-ctx.Done():
					t.Fatal("the verifier did not receive the source")
				}
				switch change {
				case "delete", "delete during rejected verification":
					if result := request(http.MethodDelete, "/api/v1/documents/"+doc.ID, ""); result.Code != http.StatusOK {
						t.Fatalf("delete the active source: %d %s", result.Code, result.Body)
					}
				case "edit":
					if _, err := store.DB().ExecContext(ctx, `UPDATE document_pages SET raw_text = ? WHERE document_id = ?`,
						"A basis is both independent and spanning.", doc.ID); err != nil {
						t.Fatal(err)
					}
				case "revoke", "revoke and restore":
					syncTestSecrets(t, handler, `{"deepseek":""}`)
					if change == "revoke and restore" {
						syncTestSecrets(t, handler, `{"deepseek":"`+key+`"}`)
					}
				}
				unpause()
				select {
				case result := <-results:
					if change == "unchanged" {
						if result.Code != http.StatusOK || !strings.Contains(result.Body.String(), `"generated_ai":true`) || !strings.Contains(result.Body.String(), label) {
							t.Fatalf("valid answer lost: %d %s", result.Code, result.Body)
						}
					} else if result.Code != http.StatusConflict || strings.Contains(result.Body.String(), title) ||
						strings.Contains(result.Body.String(), prose) || strings.Contains(result.Body.String(), `"generated_ai":true`) {
						t.Fatalf("stale answer was not discarded: %d %s", result.Code, result.Body)
					}
				case <-ctx.Done():
					t.Fatal("the answer did not finish")
				}
				if change != "unchanged" {
					var leaked int
					err := store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_spans
						WHERE instr(input_json || output_json, ?) > 0 OR instr(input_json || output_json, ?) > 0`, title, prose).Scan(&leaked)
					if err != nil || leaked != 0 {
						t.Fatalf("discarded content in trace spans: count=%d, err=%v", leaked, err)
					}
				}
			})
		}
	}
}

func TestStudyPreviewDoesNotSaveHotwordsAfterInvalidation(t *testing.T) {
	const title = "Preview Calculus Notes"
	const glossaryTerm = "tangent"
	const token = "test-secret-session-token-123456"
	for _, change := range []string{"unchanged", "revoke", "delete", "edit"} {
		t.Run(change, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			dir := t.TempDir()
			store, err := db.Open(filepath.Join(dir, "study-preview.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			repository := repo.New(store)
			course, err := repository.CreateCourse(ctx, "PREVIEW", "Isolated preview", "")
			if err != nil {
				t.Fatal(err)
			}
			doc, _, err := repository.CreateDocumentWithPages(ctx, repo.Document{
				CourseID: course.ID, DocType: "slides", Title: title, FilePath: filepath.Join(dir, "fixture.pdf"), SHA256: "preview-inflight",
			}, []repo.DocumentPage{{PageNo: 1, RawText: "The tangent line gives the local slope."}})
			if err != nil {
				t.Fatal(err)
			}
			arrived := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			unpause := func() { once.Do(func() { close(release) }) }
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				close(arrived)
				select {
				case <-release:
				case <-req.Context().Done():
					return
				}
				reply := `{"overview_zh":"切线给出局部斜率。","terms":[{"term_en":"` + glossaryTerm + `","term_zh":"切线"}]}`
				sendCourseAnswerFixture(t, w, llm.ChatMessage{Content: reply}, "stop")
			}))
			defer upstream.Close()
			defer unpause()
			handler := New(Dependencies{Store: store, Repo: repository, DataDir: dir, Token: token,
				DeepSeek: llm.NewDeepSeekClient(upstream.URL, repository)}).Handler()
			syncTestSecrets(t, handler, `{"deepseek":"sk-study-preview-fixture"}`)
			request := func(method, path, body string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
				req.Header.Set("Authorization", "Bearer "+token)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, req)
				return response
			}
			finished := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				finished <- request(http.MethodPost, "/api/v1/courses/"+course.ID+"/preclass-prep", `{"document_id":"`+doc.ID+`"}`)
			}()
			select {
			case <-arrived:
			case <-ctx.Done():
				t.Fatal("preview did not reach the local model")
			}
			switch change {
			case "delete":
				if response := request(http.MethodDelete, "/api/v1/documents/"+doc.ID, ""); response.Code != http.StatusOK {
					t.Fatalf("delete: %d %s", response.Code, response.Body)
				}
			case "revoke":
				syncTestSecrets(t, handler, `{"deepseek":""}`)
			case "edit":
				if _, err := store.DB().ExecContext(ctx, `UPDATE document_pages SET raw_text = 'Updated course content.' WHERE document_id = ?`, doc.ID); err != nil {
					t.Fatal(err)
				}
			}
			unpause()
			select {
			case response := <-finished:
				expected := http.StatusConflict
				if change == "unchanged" {
					expected = http.StatusOK
				}
				if response.Code != expected || (change != "unchanged" && strings.Contains(response.Body.String(), "切线给出局部斜率")) {
					t.Fatalf("preview delivery: %d %s", response.Code, response.Body)
				}
			case <-ctx.Done():
				t.Fatal("preview did not finish")
			}
			terms, err := repository.ListCourseGlossary(ctx, course.ID)
			if err != nil {
				t.Fatal(err)
			}
			if change == "unchanged" {
				if len(terms) != 1 || terms[0].TermEn != glossaryTerm {
					t.Fatalf("valid preview lost its hotword: %+v", terms)
				}
			} else if len(terms) != 0 {
				t.Fatalf("invalidated preview saved glossary terms: %+v", terms)
			}
		})
	}
}

func TestStudyDraftDoesNotReturnDeletedBookmark(t *testing.T) {
	const token = "test-secret-session-token-123456"
	const note = "How is the tangent line defined?"
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "study-draft.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repository := repo.New(store)
	course, err := repository.CreateCourse(ctx, "DRAFT", "Isolated draft", "")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := repository.CreateLecture(ctx, course.ID, "Tangent lecture", "live")
	if err != nil {
		t.Fatal(err)
	}
	bookmark, err := repository.CreateBookmark(ctx, lecture.ID, "confused", 1000, note)
	if err != nil {
		t.Fatal(err)
	}
	arrived := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unpause := func() { once.Do(func() { close(release) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		close(arrived)
		select {
		case <-release:
		case <-req.Context().Done():
			return
		}
		reply := `{"subject":"Course follow-up","body_en":"` + note + `"}`
		sendCourseAnswerFixture(t, w, llm.ChatMessage{Content: reply}, "stop")
	}))
	defer upstream.Close()
	defer unpause()
	handler := New(Dependencies{Store: store, Repo: repository, DataDir: dir, Token: token,
		DeepSeek: llm.NewDeepSeekClient(upstream.URL, repository)}).Handler()
	syncTestSecrets(t, handler, `{"deepseek":"sk-study-draft-fixture"}`)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		finished <- request(http.MethodPost, "/api/v1/courses/"+course.ID+"/email-draft", `{"lecture_id":"`+lecture.ID+`"}`)
	}()
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal("email draft did not reach the local model")
	}
	if response := request(http.MethodDelete, "/api/v1/bookmarks/"+bookmark.ID, ""); response.Code != http.StatusOK {
		t.Fatalf("delete bookmark: %d %s", response.Code, response.Body)
	}
	unpause()
	select {
	case response := <-finished:
		if response.Code != http.StatusConflict || strings.Contains(response.Body.String(), note) {
			t.Fatalf("deleted note escaped in email draft: %d %s", response.Code, response.Body)
		}
	case <-ctx.Done():
		t.Fatal("email draft did not finish")
	}
}

func sendCourseAnswerFixture(t *testing.T, w http.ResponseWriter, message llm.ChatMessage, finish string) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": message, "finish_reason": finish}}}); err != nil {
		t.Error(err)
	}
}
