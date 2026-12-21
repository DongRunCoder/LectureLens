package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

const probeRequests = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + ProtocolVersion + `","capabilities":{},"clientInfo":{"name":"lecturelens-self-test","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"resources/list"}
`

type StdioProbeResult struct {
	ProtocolVersion string          `json:"protocol_version"`
	ToolCount       int             `json:"tool_count"`
	Initialize      json.RawMessage `json:"initialize"`
	Resources       json.RawMessage `json:"resources"`
}

// ProbeStdio exercises the same executable and arguments used for external Codex sessions.
func ProbeStdio(ctx context.Context, binaryPath, dataDir string) (StdioProbeResult, error) {
	cmd := exec.CommandContext(ctx, binaryPath, "--mcp-stdio", "--data-dir", dataDir)
	configureProbeCommand(cmd)
	cmd.Stdin = strings.NewReader(probeRequests)
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return StdioProbeResult{}, ctx.Err()
		}
		return StdioProbeResult{}, fmt.Errorf("start or run MCP stdio: %w", err)
	}
	return decodeProbeReplies(output)
}

func decodeProbeReplies(output []byte) (StdioProbeResult, error) {
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 4096), 4*1024*1024)
	replies := make([]json.RawMessage, 0, 3)
	for scanner.Scan() {
		var reply struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      int             `json:"id"`
			Result  json.RawMessage `json:"result"`
			Error   *RPCError       `json:"error"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &reply); err != nil || len(replies) == 3 || reply.JSONRPC != "2.0" ||
			reply.ID != len(replies)+1 || reply.Error != nil || len(reply.Result) == 0 {
			return StdioProbeResult{}, fmt.Errorf("invalid stdio response for request %d", len(replies)+1)
		}
		replies = append(replies, reply.Result)
	}
	if err := scanner.Err(); err != nil {
		return StdioProbeResult{}, err
	}
	if len(replies) != 3 {
		return StdioProbeResult{}, fmt.Errorf("expected three stdio responses, got %d", len(replies))
	}
	var initialization struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	var catalog struct {
		Tools []ToolSchema `json:"tools"`
	}
	var resources struct {
		Resources []struct {
			URI string `json:"uri"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(replies[0], &initialization); err != nil || initialization.ProtocolVersion != ProtocolVersion {
		return StdioProbeResult{}, fmt.Errorf("unsupported protocol in initialize response")
	}
	if err := json.Unmarshal(replies[1], &catalog); err != nil || len(catalog.Tools) == 0 {
		return StdioProbeResult{}, fmt.Errorf("MCP tool catalog is unavailable")
	}
	if err := json.Unmarshal(replies[2], &resources); err != nil || len(resources.Resources) == 0 || resources.Resources[0].URI != "lecturelens://courses" {
		return StdioProbeResult{}, fmt.Errorf("MCP course resource catalog is unavailable")
	}
	return StdioProbeResult{
		ProtocolVersion: initialization.ProtocolVersion,
		ToolCount:       len(catalog.Tools),
		Initialize:      replies[0],
		Resources:       replies[2],
	}, nil
}
