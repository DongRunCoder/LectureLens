package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
)

func TestStdioPreservesRequestIDsAndIgnoresNotifications(t *testing.T) {
	in := strings.NewReader(`{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"sample","progress":1}}
{"jsonrpc":"2.0","method":"ping"}
{"jsonrpc":"2.0","id":9007199254740993,"method":"ping"}
{"jsonrpc":"2.0","id":"templates","method":"resources/templates/list"}
{"jsonrpc":"2.0","id":"missing","method":"undefined_example"}
{"jsonrpc":"2.0","id":null,"method":"ping"}
{"jsonrpc":"1.0","id":2,"method":"ping"}
{"jsonrpc":"2.0","id":["invalid"],"method":"ping"}
{"jsonrpc":"2.0","id":"missing-method"}
{"jsonrpc":
{"jsonrpc":"2.0","id":0,"method":"ping"}`)
	var out bytes.Buffer
	if err := (&Server{}).ServeStdio(t.Context(), in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 10 {
		t.Fatalf("got %d replies, want 10:\n%s", len(lines), out.String())
	}
	wantIDs := []string{`"init"`, "9007199254740993", `"templates"`, `"missing"`, "null", "null", "null", "null", "null", "0"}
	wantCodes := []int{0, 0, 0, -32601, -32600, -32600, -32600, -32600, -32700, 0}
	for i, line := range lines {
		var result struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  RPCError        `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &result); err != nil || string(result.ID) != wantIDs[i] || result.Error.Code != wantCodes[i] {
			t.Errorf("reply %d = %s, want id=%s code=%d (decode %v)", i, line, wantIDs[i], wantCodes[i], err)
		}
		if i == 2 && !bytes.Contains(result.Result, []byte("resourceTemplates")) {
			t.Errorf("resource template discovery missing: %s", line)
		}
	}
}

func TestMCPScopesToolsAndCentersEvidenceClip(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	ragEng := rag.NewEngine(store, r, nil)
	mem := memory.NewCognitiveStore(store)
	sk, err := skills.NewRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(r, ragEng, mem, sk, nil)
	first, err := r.CreateCourse(ctx, "FIRST", "First course", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.CreateCourseWithSkill(ctx, "SECOND", "Second course", "", "fixture-custom-skill")
	if err != nil {
		t.Fatal(err)
	}
	lectureA, err := r.CreateLecture(ctx, first.ID, "Local lecture A", "upload")
	if err != nil {
		t.Fatal(err)
	}
	lectureB, err := r.CreateLecture(ctx, second.ID, "Local lecture B", "upload")
	if err != nil {
		t.Fatal(err)
	}
	segments := make([]repo.TranscriptSegment, 0, 100)
	for i := int64(1); i <= 100; i++ {
		segments = append(segments, repo.TranscriptSegment{StartMS: i * 1000, EndMS: i*1000 + 900, RawText: fmt.Sprintf("Evidence line %d", i)})
	}
	if _, err := r.InsertTranscriptSegments(ctx, lectureA.ID, segments); err != nil {
		t.Fatal(err)
	}
	if _, err := r.InsertTranscriptSegments(ctx, lectureB.ID, []repo.TranscriptSegment{{StartMS: 70000, EndMS: 71000, RawText: "Other course evidence"}}); err != nil {
		t.Fatal(err)
	}

	call := func(name string, args map[string]any) *RPCResponse {
		t.Helper()
		params, err := json.Marshal(map[string]any{"name": name, "arguments": args})
		if err != nil {
			t.Fatal(err)
		}
		return s.HandleRequest(ctx, RPCRequest{JSONRPC: "2.0", ID: 1, Method: "tools/call", Params: params})
	}
	toolText := func(result *RPCResponse, wantError bool) string {
		t.Helper()
		if result == nil || result.Error != nil {
			t.Fatalf("unexpected RPC response: %+v", result)
		}
		data, ok := result.Result.(map[string]any)
		if !ok || data["isError"] != wantError {
			t.Fatalf("unexpected tool response: %+v", result)
		}
		return data["content"].([]map[string]string)[0]["text"]
	}
	readClip := func(ts int64) []repo.TranscriptSegment {
		t.Helper()
		result := toolText(call("get_lecture_transcript_clip", map[string]any{"lecture_id": lectureA.ID, "timestamp_ms": ts}), false)
		var clip struct {
			Segments []repo.TranscriptSegment `json:"segments"`
		}
		if err := json.Unmarshal([]byte(result), &clip); err != nil {
			t.Fatal(err)
		}
		return clip.Segments
	}
	clip := readClip(70000)
	if len(clip) != 12 || clip[0].StartMS >= 70000 || clip[0].StartMS < 63000 || clip[11].StartMS <= 70000 || clip[11].StartMS > 77000 {
		t.Errorf("dense transcript window missed center: %+v", clip)
	}
	for i, item := range clip {
		if item.LectureID != lectureA.ID || i > 0 && item.StartMS < clip[i-1].StartMS {
			t.Fatalf("out-of-scope or unordered segment: %+v", item)
		}
	}
	board, err := r.CreateSnapshot(ctx, repo.Snapshot{LectureID: lectureA.ID, ImagePath: "private.png", OCRMarkdown: "eigenvalue"})
	if err != nil {
		t.Fatal(err)
	}
	data := toolText(call("search_course_materials", map[string]any{"course_id": first.ID, "query": "特征值"}), false)
	if !strings.Contains(data, board.ID) || !strings.Contains(data, "快照") || strings.Contains(data, "private.png") {
		t.Fatal(data)
	}
	firstClip := readClip(0)
	if len(firstClip) != 12 || firstClip[0].StartMS != 1000 || firstClip[11].StartMS != 12000 {
		t.Fatalf("unexpected lecture start: %+v", firstClip)
	}
	toolText(call("get_lecture_transcript_clip", map[string]any{"lecture_id": "missing"}), true)
	toolText(call("get_weak_topics_and_errors", map[string]any{"course_id": "missing"}), true)
	toolText(call("search_course_materials", map[string]any{"course_id": "missing", "query": "evidence"}), true)
	toolText(call("trace_concept_prerequisites", map[string]any{"course_id": "missing", "topic": "evidence"}), true)
	if result := call("get_lecture_transcript_clip", map[string]any{"lecture_id": lectureA.ID, "timestamp_ms": 7.5}); result.Error == nil || result.Error.Code != -32602 {
		t.Errorf("invalid timestamp was accepted: %+v", result)
	}
	if result := call("not_a_tool", nil); result.Error == nil || result.Error.Code != -32602 {
		t.Errorf("unknown tool did not return a protocol error: %+v", result)
	}

	s.EnableSkillReload()
	desktopSkills, err := skills.NewRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, instructions := range []string{"First fixture skill text", "Updated fixture skill text"} {
		if _, err := desktopSkills.SaveCustom(skills.Skill{ID: second.SkillID, Name: "Custom fixture", Instructions: instructions}); err != nil {
			t.Fatal(err)
		}
		if text := toolText(call("get_course_skill_profile", map[string]any{"course_id": second.ID}), false); !strings.Contains(text, instructions) {
			t.Fatalf("standalone skill lookup did not see desktop edit: %s", text)
		}
	}
	if err := desktopSkills.DeleteCustom(second.SkillID); err != nil {
		t.Fatal(err)
	}
	if text := toolText(call("get_course_skill_profile", map[string]any{"course_id": second.ID}), false); !strings.Contains(text, "general-academic") {
		t.Fatalf("standalone skill lookup kept a deleted skill: %s", text)
	}
	overview, err := json.Marshal(map[string]string{"uri": "lecturelens://course/" + first.ID + "/overview"})
	if err != nil {
		t.Fatal(err)
	}
	response := s.HandleRequest(ctx, RPCRequest{JSONRPC: "2.0", ID: 1, Method: "resources/read", Params: overview})
	if response.Error != nil {
		t.Fatalf("first course overview failed: %+v", response.Error)
	}
	content := response.Result.(map[string]any)["contents"].([]map[string]string)[0]["text"]
	if !strings.Contains(content, lectureA.ID) || strings.Contains(content, lectureB.ID) {
		t.Fatalf("overview did not isolate the selected course: %s", content)
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	resp := s.HandleRequest(context.Background(), RPCRequest{JSONRPC: "2.0", ID: 1, Method: "resources/list"})
	if resp.Error == nil || resp.Error.Code != -32603 {
		t.Errorf("database outage was reported as empty success: %+v", resp)
	}
}

func TestStdioSelfTestDecodesWireResponses(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "self-test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	if _, err := r.CreateCourse(t.Context(), "PROBE", "Self-test fixture", ""); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(r, nil, nil, nil, nil)
	var stdout bytes.Buffer
	if err := srv.ServeStdio(t.Context(), strings.NewReader(probeRequests), &stdout); err != nil {
		t.Fatal(err)
	}
	result, err := decodeProbeReplies(stdout.Bytes())
	if err != nil || result.ProtocolVersion != ProtocolVersion || result.ToolCount != len(srv.ToolCatalog()) ||
		!bytes.Contains(result.Resources, []byte("Self-test fixture")) {
		t.Fatalf("incorrect self-test result: %+v (%v)", result, err)
	}
	if _, err := decodeProbeReplies(append([]byte("unexpected process logging\n"), stdout.Bytes()...)); err == nil {
		t.Fatal("self-test accepted extra stdout logging")
	}
}
