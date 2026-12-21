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

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestTutorTurnDiscardsResultsAfterChatCredentialChange(t *testing.T) {
	const fixtureKey = "sk-fixture-tutor-revoke"
	const token = "test-secret-session-token-123456"
	for _, tc := range []struct {
		name, reply                                      string
		revoke, restore, busy, expand, verify, truncated bool
	}{
		{name: "revoked", revoke: true},
		{name: "replaced by the same key", revoke: true, restore: true},
		{name: "corrective retry", revoke: true, restore: true, reply: "Can you explain this? And why?"},
		{name: "transport retry", revoke: true, restore: true, busy: true},
		{name: "truncated draft retry", revoke: true, restore: true, truncated: true},
		{name: "query expansion retry", revoke: true, restore: true, busy: true, expand: true},
		{name: "course evidence check revoked", verify: true, revoke: true, restore: true},
		{name: "course evidence check succeeds", verify: true},
		{name: "unchanged credential"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			arrived := make(chan struct{})
			release := make(chan struct{})
			var releaseOnce sync.Once
			finishUpstream := func() { releaseOnce.Do(func() { close(release) }) }
			var upstreamCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("Authorization") != "Bearer "+fixtureKey {
					t.Error("unexpected test key")
				}
				call := upstreamCalls.Add(1)
				first := call == 1
				if first && tc.expand {
					var payload struct {
						Messages []llm.ChatMessage `json:"messages"`
					}
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || len(payload.Messages) == 0 ||
						!strings.Contains(payload.Messages[0].Content, "English search keyword queries") {
						t.Errorf("expected query expansion as the first upstream request: %v", err)
					}
				}
				if tc.verify && first {
					_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"向量基能够张成向量空间 [Slide 1 · Vector notes]。"},"finish_reason":"stop"}]}`))
					return
				}
				if first || tc.verify && call == 2 {
					close(arrived)
				}
				select {
				case <-release:
				case <-req.Context().Done():
					return
				}
				if first && tc.busy {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				reply := "你如何描述向量基的张成性质？"
				if tc.verify {
					reply = `{"checks":[{"id":1,"supported":true,"quotes":{"[Slide 1 · Vector notes]":"A vector basis spans its vector space."}}]}`
				}
				if first && tc.reply != "" {
					reply = tc.reply
				}
				finishReason := "stop"
				if tc.truncated {
					finishReason = "length"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{
					map[string]any{"message": map[string]string{"content": reply}, "finish_reason": finishReason},
				}})
			}))
			defer upstream.Close()
			defer finishUpstream()

			dir := t.TempDir()
			store, err := db.Open(filepath.Join(dir, "tutor-revocation.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			repository := repo.New(store)
			course, err := repository.CreateCourse(ctx, "VECTOR", "Isolated tutoring", "")
			if err != nil {
				t.Fatal(err)
			}
			if tc.expand {
				_, _, err := repository.CreateDocumentWithPages(ctx, repo.Document{
					CourseID: course.ID, DocType: "slides", Title: "Basis notes", SHA256: "expand-fixture", FilePath: filepath.Join(dir, "fixture.pdf"),
				}, []repo.DocumentPage{{PageNo: 1, RawText: "A vector basis spans its vector space."}})
				if err != nil {
					t.Fatal(err)
				}
			}
			if tc.verify {
				_, _, err := repository.CreateDocumentWithPages(ctx, repo.Document{
					CourseID: course.ID, DocType: "slides", Title: "Vector notes", SHA256: "basis-fixture", FilePath: filepath.Join(dir, "fixture.pdf"),
				}, []repo.DocumentPage{{PageNo: 1, RawText: "A vector basis spans its vector space."}})
				if err != nil {
					t.Fatal(err)
				}
			}
			handler := New(Dependencies{
				Store: store, Repo: repository, DataDir: dir, Token: token,
				DeepSeek: llm.NewDeepSeekClient(upstream.URL, repository),
			}).Handler()
			syncTestSecrets(t, handler, `{"deepseek":"`+fixtureKey+`"}`)
			request := func(method, path, body string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
				req.Header.Set("Authorization", "Bearer "+token)
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, req)
				return res
			}
			created := request(http.MethodPost, "/api/v1/courses/"+course.ID+"/tutor/sessions", `{"topic":"Vector basis"}`)
			var session agent.TutorSession
			if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil || created.Code != http.StatusCreated || session.ID == "" {
				t.Fatalf("create isolated session: %d %s, %v", created.Code, created.Body, err)
			}
			path := "/api/v1/tutor/sessions/" + session.ID
			finished := make(chan *httptest.ResponseRecorder, 1)
			message := `{"message":"I am learning vector basis."}`
			if tc.expand {
				message = `{"message":"如何理解向量基？"}`
			}
			if tc.verify {
				message = `{"message":"What does a vector basis span?","request_reveal":true}`
			}
			if tc.truncated {
				message = `{"message":"I am learning vector basis.","request_reveal":true}`
			}
			go func() {
				finished <- request(http.MethodPost, path+"/messages", message)
			}()
			select {
			case <-arrived:
			case <-ctx.Done():
				t.Fatal("mock provider was not reached")
			}
			if tc.revoke {
				syncTestSecrets(t, handler, `{"deepseek":""}`)
				if tc.restore {
					syncTestSecrets(t, handler, `{"deepseek":"`+fixtureKey+`"}`)
				}
			} else {
				syncTestSecrets(t, handler, `{"deepseek":"`+fixtureKey+`","canvas_token":"canvas-fixture"}`)
			}
			finishUpstream()
			var result *httptest.ResponseRecorder
			select {
			case result = <-finished:
			case <-ctx.Done():
				t.Fatal("mock turn did not complete")
			}
			wantMessages := 2
			if tc.revoke {
				wantMessages = 0
				if result.Code != http.StatusConflict || !strings.Contains(result.Body.String(), "tutor_chat_credentials_changed") {
					t.Errorf("changed credential accepted: %d %s", result.Code, result.Body)
				}
			} else if result.Code != http.StatusOK || !strings.Contains(result.Body.String(), `"generated_ai":true`) {
				t.Errorf("unchanged credential did not succeed: %d %s", result.Code, result.Body)
			}
			wantCalls := int32(1)
			if tc.verify {
				wantCalls = 2
			}
			if calls := upstreamCalls.Load(); calls != wantCalls {
				t.Errorf("mock provider received %d requests, want %d", calls, wantCalls)
			}
			read := request(http.MethodGet, path, "")
			var detail agent.TutorSessionDetail
			if err := json.Unmarshal(read.Body.Bytes(), &detail); err != nil || read.Code != http.StatusOK ||
				len(detail.Messages) != wantMessages || detail.Session.Status != "active" {
				t.Fatalf("unexpected saved conversation: %d %s, %v", read.Code, read.Body, err)
			}
			if tc.revoke && !tc.restore {
				local := request(http.MethodPost, path+"/messages", `{"message":"Try again offline."}`)
				if local.Code != http.StatusOK || !strings.Contains(local.Body.String(), `"generated_ai":false`) || upstreamCalls.Load() != 1 {
					t.Fatalf("new local turn failed after changing credentials: %d %s", local.Code, local.Body)
				}
			}
		})
	}
}

func TestTutorTurnDoesNotSaveEvidenceFromDeletedDocument(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "tutor-source-revision.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "PHY", "Isolated physics", "")
	if err != nil {
		t.Fatal(err)
	}
	document, _, err := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Removed course material", SHA256: "tutor-slides",
		FilePath: filepath.Join(dir, "fixture.pdf"),
	}, []repo.DocumentPage{{PageNo: 1, RawText: "Kinetic friction fixture evidence"}})
	if err != nil {
		t.Fatal(err)
	}

	upstreamInput := make(chan bool, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseReply := func() { releaseOnce.Do(func() { close(release) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []llm.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		hasSource := false
		for _, msg := range body.Messages {
			if strings.Contains(msg.Content, "Kinetic friction fixture evidence") {
				hasSource = true
			}
		}
		upstreamInput <- hasSource
		select {
		case <-release:
		case <-req.Context().Done():
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"动摩擦与静摩擦的适用条件有什么区别？"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	defer releaseReply()

	const token = "test-secret-session-token-123456"
	s := New(Dependencies{Store: store, Repo: r, Token: token, DataDir: dir, DeepSeek: llm.NewDeepSeekClient(upstream.URL, r)})
	syncTestSecrets(t, s.Handler(), `{"deepseek":"sk-fixture-tutor-delete"}`)
	session, err := s.deps.Tutor.CreateSession(ctx, course.ID, "", "Kinetic friction", "")
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tutor/sessions/"+session.ID+"/messages",
			strings.NewReader(`{"message":"How is kinetic friction different?"}`)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		s.Handler().ServeHTTP(response, req)
		finished <- response
	}()
	select {
	case hasSource := <-upstreamInput:
		if !hasSource {
			t.Fatal("model prompt did not use the document before deletion")
		}
	case <-ctx.Done():
		t.Fatal("mock model was not reached")
	}
	deleteRequest := httptest.NewRequest(http.MethodDelete, "/api/v1/documents/"+document.ID, nil).WithContext(ctx)
	deleteRequest.Header.Set("Authorization", "Bearer "+token)
	deleteResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(deleteResponse, deleteRequest)
	if deleteResponse.Code != http.StatusOK {
		t.Fatalf("delete isolated document: %d %s", deleteResponse.Code, deleteResponse.Body)
	}
	releaseReply()
	select {
	case response := <-finished:
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "tutor_sources_changed") {
			t.Errorf("tutor used deleted material: %d %s", response.Code, response.Body)
		}
	case <-ctx.Done():
		t.Fatal("mock turn did not complete")
	}
	detail, err := s.deps.Tutor.GetSessionDetail(ctx, session.ID)
	if err != nil || len(detail.Messages) != 0 {
		t.Fatalf("deleted source left a saved response: %+v, %v", detail, err)
	}
}

func TestTutorTurnDiscardsInFlightReplyAfterMemoryDeletion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "tutor-memory-revision.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "MATH", "Isolated tutoring memory", "")
	if err != nil {
		t.Fatal(err)
	}

	const memoryText = "Use an indigo prism to explain matrix rank."
	seen := make(chan bool, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseReply := func() { releaseOnce.Do(func() { close(release) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []llm.ChatMessage `json:"messages"`
		}
		err := json.NewDecoder(req.Body).Decode(&body)
		if err != nil {
			t.Error(err)
		}
		containsMemory := false
		for _, msg := range body.Messages {
			containsMemory = containsMemory || strings.Contains(msg.Content, memoryText)
		}
		select {
		case seen <- containsMemory:
		default:
		}
		select {
		case <-release:
		case <-req.Context().Done():
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Consider an indigo prism when learning matrix rank."},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	defer releaseReply()

	const token = "test-secret-session-token-123456"
	s := New(Dependencies{Store: store, Repo: r, Token: token, DataDir: dir, DeepSeek: llm.NewDeepSeekClient(upstream.URL, r)})
	syncTestSecrets(t, s.Handler(), `{"deepseek":"sk-fixture-tutor-memory"}`)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		return res
	}
	// A globally scoped item can still be a dependency of a course-specific turn.
	memoryResult := request(http.MethodPost, "/api/v1/courses/"+course.ID+"/memory",
		`{"category":"preference","content":"`+memoryText+`","global":true}`)
	var item struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(memoryResult.Body.Bytes(), &item); err != nil || memoryResult.Code != http.StatusCreated || item.ID == "" {
		t.Fatalf("create isolated memory: %d %s, %v", memoryResult.Code, memoryResult.Body, err)
	}
	session, err := s.deps.Tutor.CreateSession(ctx, course.ID, "", "Matrix rank", "direct")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/tutor/sessions/" + session.ID + "/messages"
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() { finished <- request(http.MethodPost, path, `{"message":"Help me understand matrix rank."}`) }()
	select {
	case containsMemory := <-seen:
		if !containsMemory {
			t.Fatal("model prompt did not use the memory before deletion")
		}
	case <-ctx.Done():
		t.Fatal("mock model was not reached")
	}
	deleted := request(http.MethodDelete, "/api/v1/memory/"+item.ID, "")
	if deleted.Code != http.StatusOK {
		t.Fatalf("delete isolated memory: %d %s", deleted.Code, deleted.Body)
	}
	releaseReply()
	select {
	case response := <-finished:
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "tutor_sources_changed") || strings.Contains(response.Body.String(), "indigo prism") {
			t.Errorf("tutor returned a reply using deleted memory: %d %s", response.Code, response.Body)
		}
	case <-ctx.Done():
		t.Fatal("mock turn did not complete")
	}
	detail, err := s.deps.Tutor.GetSessionDetail(ctx, session.ID)
	if err != nil || len(detail.Messages) != 0 || detail.Session.HintLevel != session.HintLevel {
		t.Fatalf("deleted memory left a saved response: %+v, %v", detail, err)
	}
}
