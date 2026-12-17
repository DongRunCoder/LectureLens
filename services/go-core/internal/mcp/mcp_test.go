package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestMCPStdioCodexHandshakeAndCanvasDemoSync(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "mcp.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	ragEng := rag.NewEngine(store, r, nil)
	memStore := memory.NewCognitiveStore(store)
	skReg, _ := skills.NewRegistry(dir)
	tr := trace.NewTracer(store)
	ctx := context.Background()

	// 1. Run built-in Demo Canvas MCP Sandbox sync.
	bridge := NewCanvasBridge(store, r, ragEng, tr)
	syncRep, err := bridge.Sync(ctx, "demo", "", "")
	if err != nil {
		t.Fatalf("Canvas demo sync failed: %v", err)
	}
	if syncRep.CoursesSynced != 3 || syncRep.AssignmentsSync < 6 || syncRep.GraphEdgesAdded < 8 {
		t.Fatalf("unexpected demo sync report: %+v", syncRep)
	}

	// 2. Speak MCP JSON-RPC 2.0 over stdio (exact Codex CLI transport).
	mcpSrv := NewServer(r, ragEng, memStore, skReg, tr)
	var inBuf bytes.Buffer
	writeLine := func(v any) {
		b, _ := json.Marshal(v)
		inBuf.Write(b)
		inBuf.WriteByte('\n')
	}
	writeLine(RPCRequest{JSONRPC: "2.0", ID: 1, Method: "initialize"})
	writeLine(RPCRequest{JSONRPC: "2.0", ID: 2, Method: "tools/list"})
	writeLine(RPCRequest{JSONRPC: "2.0", ID: 3, Method: "tools/call", Params: json.RawMessage(`{"name":"search_course_materials","arguments":{"course_id":"` + syncRep.CourseIDs[0] + `","query":"动态规划"}}`)})
	writeLine(RPCRequest{JSONRPC: "2.0", ID: 4, Method: "tools/call", Params: json.RawMessage(`{"name":"trace_concept_prerequisites","arguments":{"course_id":"` + syncRep.CourseIDs[1] + `","topic":"Black-Scholes"}}`)})
	writeLine(RPCRequest{JSONRPC: "2.0", ID: 5, Method: "resources/list"})

	var outBuf bytes.Buffer
	if err := mcpSrv.ServeStdio(ctx, &inBuf, &outBuf); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 JSON-RPC responses, got %d:\n%s", len(lines), outBuf.String())
	}
	if !strings.Contains(lines[0], ProtocolVersion) || !strings.Contains(lines[1], "search_course_materials") {
		t.Fatalf("unexpected initialize/tools_list output:\n%s\n%s", lines[0], lines[1])
	}
	if !strings.Contains(lines[2], "Dynamic Programming") {
		t.Fatalf("expected cross-lingual search hit in Codex MCP response: %s", lines[2])
	}
	if !strings.Contains(lines[3], "Binomial Tree Backward Induction") {
		t.Fatalf("expected prerequisite trace hit in Codex MCP response: %s", lines[3])
	}
}

func TestCanvasBridgeSSRFProtectionAndRealSync(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "canvas.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	bridge := NewCanvasBridge(store, r, nil, trace.NewTracer(store))

	// Production SSRF & HTTPS guards must block http and loopback/private targets.
	if _, err := bridge.ValidateCanvasURL("http://canvas.school.edu"); err == nil {
		t.Fatalf("expected non-HTTPS Canvas URL rejected")
	}
	if _, err := bridge.ValidateCanvasURL("https://127.0.0.1:8443"); err == nil {
		t.Fatalf("expected loopback IP rejected")
	}
	if _, err := bridge.ValidateCanvasURL("https://10.0.0.5"); err == nil {
		t.Fatalf("expected private RFC1918 IP rejected")
	}

	// Mock real Canvas REST endpoints with explicit unit-test flag.
	mockCanvas := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer pat-real-test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasPrefix(req.URL.Path, "/api/v1/courses") && !strings.Contains(req.URL.Path, "/assignments") {
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id": 901, "course_code": "STAT 310", "name": "Probability & Inference",
				"syllabus_body": "<p>Weekly problem sets 30%, Midterm 30%, Final 40%</p>",
			}})
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id": 55, "name": "HW2 Bayes Theorem", "due_at": "2026-10-15T23:59:00Z",
			"points_possible": 50, "description": "<p>Compute posterior distribution.</p>",
		}})
	}))
	defer mockCanvas.Close()

	bridge.AllowTestHTTP = true
	rep, err := bridge.Sync(context.Background(), "real", mockCanvas.URL, "pat-real-test")
	if err != nil {
		t.Fatalf("real Canvas sync failed: %v", err)
	}
	if rep.CoursesSynced != 1 || rep.AssignmentsSync != 1 {
		t.Fatalf("expected 1 course and 1 assignment synced, got %+v", rep)
	}
}
