package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/mcp"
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
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, mcp.RPCResponse{
			JSONRPC: "2.0",
			Error:   &mcp.RPCError{Code: -32700, Message: "Could not read request"},
		})
		return
	}
	req, rpcErr := mcp.ParseRequest(raw)
	if rpcErr != nil {
		writeJSON(w, http.StatusBadRequest, mcp.RPCResponse{JSONRPC: "2.0", Error: rpcErr})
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
	tomlExe, _ := json.Marshal(exePath)
	tomlDir, _ := json.Marshal(dataDir)

	cliCmd := fmt.Sprintf(`codex mcp add lecturelens -- %s --mcp-stdio --data-dir %s`,
		quoteMCPCommandArgument(exePath), quoteMCPCommandArgument(dataDir))
	tomlBlock := fmt.Sprintf(`[mcp_servers.lecturelens]
command = %s
args = ["--mcp-stdio", "--data-dir", %s]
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

func quoteMCPCommandArgument(value string) string {
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func (s *Server) handleMCPSelfTest(w http.ResponseWriter, r *http.Request) {
	binary, err := os.Executable()
	var probe mcp.StdioProbeResult
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		probe, err = mcp.ProbeStdio(ctx, filepath.Clean(binary), filepath.Clean(s.deps.DataDir))
	}
	result := struct {
		OK bool `json:"ok"`
		mcp.StdioProbeResult
	}{OK: err == nil, StdioProbeResult: probe}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleCanvasStatus(w http.ResponseWriter, r *http.Request) {
	baseURL, token := s.deps.Vault.CanvasConnection()
	st := s.deps.Canvas.GetStatus(r.Context(), token != "", baseURL)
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
	configuredBaseURL, token := s.deps.Vault.CanvasConnection()
	baseURL := strings.TrimSpace(body.BaseURL)
	if baseURL == "" {
		baseURL = configuredBaseURL
	}
	rep, err := s.deps.Canvas.SyncWithCredentialCheck(r.Context(), body.Mode, baseURL, token, func() bool {
		currentBaseURL, currentToken := s.deps.Vault.CanvasConnection()
		return currentBaseURL == configuredBaseURL && currentToken == token
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "canvas_sync_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
