package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/mcp"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerMCPRoutes() {
	s.mux.HandleFunc("POST /mcp", s.requireAuth(s.handleMCPHTTP))
	s.mux.HandleFunc("GET /api/v1/mcp/codex-config", s.requireAuth(s.handleCodexMCPConfig))
	s.mux.HandleFunc("POST /api/v1/mcp/self-test", s.requireAuth(s.handleMCPSelfTest))

	s.mux.HandleFunc("GET /api/v1/canvas/status", s.requireAuth(s.handleCanvasStatus))
	s.mux.HandleFunc("POST /api/v1/canvas/sync", s.requireAuth(s.handleCanvasSync))
}

func (s *Server) handleMCPHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256*1024)
	var req mcp.RPCRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, mcp.RPCResponse{
			JSONRPC: "2.0",
			Error:   &mcp.RPCError{Code: -32700, Message: "Parse error"},
		})
		return
	}
	resp := s.deps.MCPServer.HandleRequest(r.Context(), req)
	if resp == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCodexMCPConfig(w http.ResponseWriter, _ *http.Request) {
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		exePath = "lecture-lens-core"
	}
	exePath = filepath.Clean(exePath)
	dataDir := filepath.Clean(s.deps.DataDir)
	tomlExe := strings.ReplaceAll(exePath, `\`, `\\`)
	tomlDir := strings.ReplaceAll(dataDir, `\`, `\\`)

	cliCmd := fmt.Sprintf(`codex mcp add lecturelens -- "%s" --mcp-stdio --data-dir "%s"`, exePath, dataDir)
	tomlBlock := fmt.Sprintf(`[mcp_servers.lecturelens]
command = "%s"
args = ["--mcp-stdio", "--data-dir", "%s"]
`, tomlExe, tomlDir)

	writeJSON(w, http.StatusOK, map[string]any{
		"server_name":      "lecturelens",
		"protocol_version": mcp.ProtocolVersion,
		"binary_path":      exePath,
		"data_dir":         dataDir,
		"codex_cli_cmd":    cliCmd,
		"codex_toml":       tomlBlock,
		"tools":            s.deps.MCPServer.ToolCatalog(),
	})
}

func (s *Server) handleMCPSelfTest(w http.ResponseWriter, r *http.Request) {
	initResp := s.deps.MCPServer.HandleRequest(r.Context(), mcp.RPCRequest{JSONRPC: "2.0", ID: 1, Method: "initialize"})
	toolsResp := s.deps.MCPServer.HandleRequest(r.Context(), mcp.RPCRequest{JSONRPC: "2.0", ID: 2, Method: "tools/list"})
	resResp := s.deps.MCPServer.HandleRequest(r.Context(), mcp.RPCRequest{JSONRPC: "2.0", ID: 3, Method: "resources/list"})
	ok := initResp != nil && initResp.Error == nil && toolsResp != nil && toolsResp.Error == nil && resResp != nil && resResp.Error == nil
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               ok,
		"protocol_version": mcp.ProtocolVersion,
		"tool_count":       len(s.deps.MCPServer.ToolCatalog()),
		"initialize":       initResp.Result,
		"resources":        resResp.Result,
	})
}

func (s *Server) handleCanvasStatus(w http.ResponseWriter, r *http.Request) {
	_, hasTok := s.deps.Vault.Get(secrets.ProviderCanvasToken)
	st := s.deps.Canvas.GetStatus(r.Context(), hasTok, s.deps.Vault.GetCanvasBaseURL())
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleCanvasSync(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		Mode    string `json:"mode"` // demo | real
		BaseURL string `json:"base_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "Canvas 同步参数无效。")
		return
	}
	baseURL := strings.TrimSpace(body.BaseURL)
	if baseURL == "" {
		baseURL = s.deps.Vault.GetCanvasBaseURL()
	}
	token, _ := s.deps.Vault.Get(secrets.ProviderCanvasToken)
	rep, err := s.deps.Canvas.Sync(r.Context(), body.Mode, baseURL, token)
	if err != nil {
		writeError(w, http.StatusBadRequest, "canvas_sync_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
