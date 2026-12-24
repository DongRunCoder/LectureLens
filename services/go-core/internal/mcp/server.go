package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

const ProtocolVersion = "2024-11-05"

type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type RPCResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *RPCError `json:"error,omitempty"`
}

type ToolSchema struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type CrossCourseROIProvider interface {
	ListHighROISummary(ctx context.Context, limit int) (any, error)
}

type Server struct {
	Version     string
	repo        *repo.Repository
	rag         *rag.Engine
	mem         *memory.CognitiveStore
	skills      *skills.Registry
	tracer      *trace.Tracer
	crossCourse CrossCourseROIProvider
	reloadSkill bool
}

func NewServer(r *repo.Repository, ragEng *rag.Engine, mem *memory.CognitiveStore, sk *skills.Registry, tr *trace.Tracer) *Server {
	return &Server{Version: "dev", repo: r, rag: ragEng, mem: mem, skills: sk, tracer: tr}
}

func (s *Server) SetCrossCourseProvider(p CrossCourseROIProvider) { s.crossCourse = p }

// EnableSkillReload lets a standalone stdio process see desktop skill edits.
func (s *Server) EnableSkillReload() { s.reloadSkill = true }

func (s *Server) resolveCourseSkill(id string) (skills.Skill, error) {
	if s.skills == nil {
		return skills.Skill{}, fmt.Errorf("skill registry is unavailable")
	}
	if s.reloadSkill {
		if err := s.skills.ReloadCustom(); err != nil {
			return skills.Skill{}, err
		}
	}
	return s.skills.Resolve(id), nil
}

func (s *Server) ToolCatalog() []ToolSchema {
	return []ToolSchema{
		{
			Name:        "list_courses",
			Description: "List all LectureLens courses with their bound discipline skills, lecture counts, and Canvas sync status.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "search_course_materials",
			Description: "Cross-lingual search across a course's slides, snapshots, repaired transcripts, and exam items with exact [Slide X] / [录音 mm:ss] / [快照 mm:ss] citations.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"course_id": map[string]any{"type": "string", "description": "Course UUID from list_courses"},
					"query":     map[string]any{"type": "string", "description": "Search query in English or Chinese"},
					"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 15, "description": "Max hits (default 6)"},
				},
				"required": []string{"course_id", "query"},
			},
		},
		{
			Name:        "get_lecture_transcript_clip",
			Description: "Fetch repaired & raw transcript segments around a timestamp in a lecture so Codex can verify professor's exact verbal constraints.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"lecture_id":   map[string]any{"type": "string"},
					"timestamp_ms": map[string]any{"type": "integer", "minimum": 0, "description": "Center timestamp in milliseconds (0 returns first 12 segments)"},
				},
				"required": []string{"lecture_id"},
			},
		},
		{
			Name:        "get_course_exam_constraints",
			Description: "Retrieve course syllabus summary, extracted homework/past-exam requirements, and 4D exam heatmap weights.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"course_id": map[string]any{"type": "string"},
				},
				"required": []string{"course_id"},
			},
		},
		{
			Name:        "get_weak_topics_and_errors",
			Description: "Retrieve student's FSRS due/weak topics, recurring error patterns, and cognitive memory so Codex tailors explanations and code reviews.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"course_id": map[string]any{"type": "string"},
				},
				"required": []string{"course_id"},
			},
		},
		{
			Name:        "get_course_skill_profile",
			Description: "Return the active discipline SKILL.md rules (CS / Math / Quant Finance) bound to a course.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"course_id": map[string]any{"type": "string"},
				},
				"required": []string{"course_id"},
			},
		},
		{
			Name:        "trace_concept_prerequisites",
			Description: "Walk the course prerequisite concept DAG backwards from a target topic and flag weak foundational concepts.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"course_id": map[string]any{"type": "string"},
					"topic":     map[string]any{"type": "string"},
				},
				"required": []string{"course_id", "topic"},
			},
		},
		{
			Name:        "get_cross_course_high_roi_topics",
			Description: "Find shared mathematical/algorithmic concepts spanning 2+ courses ranked by Study ROI and transfer shortcuts.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 25, "description": "Max high-ROI cross-course clusters (default 10)"},
				},
			},
		},
	}
}

// ParseRequest decodes the envelope shared by the stdio and local HTTP transports.
func ParseRequest(raw []byte) (RPCRequest, *RPCError) {
	var wire struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	invalidRequest := &RPCError{Code: -32600, Message: "Invalid Request"}
	if err := json.Unmarshal(raw, &wire); err != nil {
		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) {
			return RPCRequest{}, &RPCError{Code: -32700, Message: "Parse error"}
		}
		return RPCRequest{}, invalidRequest
	}
	if wire.JSONRPC != "2.0" || strings.TrimSpace(wire.Method) == "" {
		return RPCRequest{}, invalidRequest
	}
	req := RPCRequest{JSONRPC: wire.JSONRPC, Method: wire.Method, Params: wire.Params}
	if len(wire.ID) > 0 {
		// Keep numeric identifiers exact even if they exceed float64 precision.
		switch first := wire.ID[0]; {
		case first == '"':
			var id string
			if err := json.Unmarshal(wire.ID, &id); err != nil {
				return RPCRequest{}, invalidRequest
			}
			req.ID = id
		case first == '-' || first >= '0' && first <= '9':
			if bytes.ContainsAny(wire.ID, ".eE") {
				return RPCRequest{}, invalidRequest
			}
			req.ID = json.Number(wire.ID)
		default:
			return RPCRequest{}, invalidRequest
		}
	}
	return req, nil
}

func rpcError(id any, code int, message string) *RPCResponse {
	return &RPCResponse{JSONRPC: "2.0", ID: id, Error: &RPCError{Code: code, Message: message}}
}

// HandleRequest processes a single MCP JSON-RPC 2.0 request.
func (s *Server) HandleRequest(ctx context.Context, req RPCRequest) *RPCResponse {
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		return rpcError(nil, -32600, "Invalid Request")
	}
	if req.ID == nil {
		return nil
	}
	switch req.Method {
	case "initialize":
		return &RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools":     map[string]any{"listChanged": false},
					"resources": map[string]any{"subscribe": false, "listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "lecturelens-mcp",
					"version": s.Version,
				},
			},
		}
	case "ping":
		return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": s.ToolCatalog()}}
	case "tools/call":
		return s.handleToolsCall(ctx, req)
	case "resources/list":
		return s.handleResourcesList(ctx, req)
	case "resources/templates/list":
		return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resourceTemplates": []map[string]string{{
			"uriTemplate": "lecturelens://course/{courseId}/overview",
			"name":        "Course overview",
			"description": "Syllabus, active skill, lectures and mastery for a local course",
			"mimeType":    "application/json",
		}}}}
	case "resources/read":
		return s.handleResourcesRead(ctx, req)
	default:
		return &RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &RPCError{Code: -32601, Message: "Method not found: " + req.Method},
		}
	}
}

func (s *Server) handleToolsCall(ctx context.Context, req RPCRequest) *RPCResponse {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	decoder := json.NewDecoder(bytes.NewReader(req.Params))
	decoder.UseNumber()
	if err := decoder.Decode(&params); err != nil || params.Name == "" {
		return rpcError(req.ID, -32602, "Invalid tools/call params")
	}
	if err := s.validateToolArguments(params.Name, params.Arguments); err != nil {
		return rpcError(req.ID, -32602, err.Error())
	}
	courseID, _ := params.Arguments["course_id"].(string)
	var ar *trace.ActiveRun
	if s.tracer != nil {
		ar = s.tracer.StartRun(ctx, "mcp_server", courseID, "", "mcp:"+params.Name)
	}
	sp := ar.StartSpan("tool", "mcp_"+params.Name, "", params.Arguments)

	data, toolErr := s.executeTool(ctx, params.Name, params.Arguments)
	if toolErr != nil {
		sp.End(ctx, "error", map[string]string{"error": toolErr.Error()}, 0)
		ar.Finish(ctx, "error", toolErr.Error())
		return &RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"isError": true,
				"content": []map[string]string{{"type": "text", "text": toolErr.Error()}},
			},
		}
	}
	payloadBytes, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		sp.End(ctx, "error", map[string]string{"error": err.Error()}, 0)
		ar.Finish(ctx, "error", "could not encode tool result")
		return rpcError(req.ID, -32603, "Could not encode tool result")
	}
	sp.End(ctx, "ok", map[string]int{"bytes": len(payloadBytes)}, 0)
	ar.Finish(ctx, "ok", "mcp tool "+params.Name+" ok")

	return &RPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"isError": false,
			"content": []map[string]string{{"type": "text", "text": string(payloadBytes)}},
		},
	}
}

func (s *Server) validateToolArguments(name string, args map[string]any) error {
	for _, tool := range s.ToolCatalog() {
		if tool.Name != name {
			continue
		}
		if required, ok := tool.InputSchema["required"].([]string); ok {
			for _, key := range required {
				v, _ := args[key].(string)
				if strings.TrimSpace(v) == "" {
					return fmt.Errorf("%s must be a non-empty string", key)
				}
			}
		}
		properties, _ := tool.InputSchema["properties"].(map[string]any)
		for key, raw := range properties {
			rule, _ := raw.(map[string]any)
			arg, exists := args[key]
			if !exists || rule["type"] != "integer" {
				continue
			}
			n, ok := arg.(json.Number)
			value, err := n.Int64()
			if !ok || err != nil {
				return fmt.Errorf("%s must be an integer", key)
			}
			if lower, ok := rule["minimum"].(int); ok && value < int64(lower) {
				return fmt.Errorf("%s must be at least %d", key, lower)
			}
			if upper, ok := rule["maximum"].(int); ok && value > int64(upper) {
				return fmt.Errorf("%s must be at most %d", key, upper)
			}
		}
		return nil
	}
	return fmt.Errorf("unknown tool: %s", name)
}

func (s *Server) executeTool(ctx context.Context, name string, args map[string]any) (any, error) {
	strArg := func(k string) string {
		v, _ := args[k].(string)
		return strings.TrimSpace(v)
	}
	integerArg := func(k string, fallback int64) int64 {
		if n, ok := args[k].(json.Number); ok {
			value, _ := n.Int64()
			return value
		}
		return fallback
	}
	var course repo.Course
	switch name {
	case "search_course_materials", "get_course_exam_constraints", "get_weak_topics_and_errors", "get_course_skill_profile", "trace_concept_prerequisites":
		var err error
		course, err = s.repo.GetCourse(ctx, strArg("course_id"))
		if errors.Is(err, repo.ErrNotFound) {
			return nil, fmt.Errorf("course not found")
		}
		if err != nil {
			return nil, err
		}
	}
	switch name {
	case "list_courses":
		courses, err := s.repo.ListCourses(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"courses": courses}, nil

	case "search_course_materials":
		return s.rag.HybridSearch(ctx, course.ID, strArg("query"), int(integerArg("limit", 6)), rag.SearchOptions{LocalOnly: true})

	case "get_lecture_transcript_clip":
		lid := strArg("lecture_id")
		if _, err := s.repo.GetLecture(ctx, lid); errors.Is(err, repo.ErrNotFound) {
			return nil, fmt.Errorf("lecture not found")
		} else if err != nil {
			return nil, err
		}
		segs, err := s.repo.ListEvidenceClip(ctx, lid, integerArg("timestamp_ms", 0))
		if err != nil {
			return nil, err
		}
		return map[string]any{"lecture_id": lid, "segments": segs}, nil

	case "get_course_exam_constraints":
		eng := exam.NewEngine(s.repo, nil)
		hm, err := eng.ComputeHeatmap(ctx, course.ID)
		if err != nil {
			return nil, err
		}
		items, err := s.repo.ListCourseExamItems(ctx, course.ID)
		if err != nil {
			return nil, err
		}
		if len(items) > 15 {
			items = items[:15]
		}
		return map[string]any{
			"course":           course,
			"exam_items":       items,
			"top_exam_topics":  hm.Topics[:min(10, len(hm.Topics))],
			"professor_advice": hm.ProfessorProfile.AdviceZh,
		}, nil

	case "get_weak_topics_and_errors":
		mastery, err := s.repo.ListTopicMastery(ctx, course.ID)
		if err != nil {
			return nil, err
		}
		weakOrDue := make([]repo.TopicMastery, 0)
		for _, m := range mastery {
			if m.Status != "mastered" || m.DueForReview {
				weakOrDue = append(weakOrDue, m)
			}
		}
		memories := []memory.MemoryItem{}
		if s.mem != nil {
			memories, err = s.mem.Recall(ctx, course.ID, 10)
			if err != nil {
				return nil, err
			}
		}
		return map[string]any{"weak_or_due_topics": weakOrDue, "cognitive_memories": memories}, nil

	case "get_course_skill_profile":
		return s.resolveCourseSkill(course.SkillID)

	case "trace_concept_prerequisites":
		return s.rag.TracePrerequisites(ctx, course.ID, strArg("topic"), 3)

	case "get_cross_course_high_roi_topics":
		if s.crossCourse == nil {
			return map[string]any{"clusters": []any{}}, nil
		}
		return s.crossCourse.ListHighROISummary(ctx, int(integerArg("limit", 10)))

	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func (s *Server) handleResourcesList(ctx context.Context, req RPCRequest) *RPCResponse {
	courses, err := s.repo.ListCourses(ctx)
	if err != nil {
		return rpcError(req.ID, -32603, "Could not list local courses")
	}
	resources := []map[string]string{
		{
			"uri":         "lecturelens://courses",
			"name":        "LectureLens Courses Catalog",
			"description": "All enrolled courses with bound discipline skills",
			"mimeType":    "application/json",
		},
	}
	for _, c := range courses {
		resources = append(resources, map[string]string{
			"uri":         fmt.Sprintf("lecturelens://course/%s/overview", c.ID),
			"name":        fmt.Sprintf("%s · %s", c.Code, c.Title),
			"description": "Course syllabus, active skill, weak topics and recent lectures",
			"mimeType":    "application/json",
		})
	}
	return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resources": resources}}
}

func (s *Server) handleResourcesRead(ctx context.Context, req RPCRequest) *RPCResponse {
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.URI == "" {
		return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &RPCError{Code: -32602, Message: "uri is required"}}
	}
	if params.URI == "lecturelens://courses" {
		courses, err := s.repo.ListCourses(ctx)
		if err != nil {
			return rpcError(req.ID, -32603, "Could not read local courses")
		}
		return resourceContents(req.ID, params.URI, courses)
	}
	const prefix = "lecturelens://course/"
	const suffix = "/overview"
	if strings.HasPrefix(params.URI, prefix) && strings.HasSuffix(params.URI, suffix) {
		cid := strings.TrimSuffix(strings.TrimPrefix(params.URI, prefix), suffix)
		course, err := s.repo.GetCourse(ctx, cid)
		if errors.Is(err, repo.ErrNotFound) {
			return rpcError(req.ID, -32002, "Course not found")
		}
		if err != nil {
			return rpcError(req.ID, -32603, "Could not read course overview")
		}
		lectures, err := s.repo.ListLectures(ctx, cid)
		if err != nil {
			return rpcError(req.ID, -32603, "Could not read course lectures")
		}
		mastery, err := s.repo.ListTopicMastery(ctx, cid)
		if err != nil {
			return rpcError(req.ID, -32603, "Could not read course mastery")
		}
		data := map[string]any{
			"course": course, "lectures": lectures, "mastery": mastery,
		}
		if s.skills != nil {
			skill, err := s.resolveCourseSkill(course.SkillID)
			if err != nil {
				return rpcError(req.ID, -32603, "Could not read course skill")
			}
			data["skill"] = skill
		}
		return resourceContents(req.ID, params.URI, data)
	}
	return rpcError(req.ID, -32002, "Unknown resource URI")
}

func resourceContents(id any, uri string, data any) *RPCResponse {
	body, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return rpcError(id, -32603, "Could not encode resource")
	}
	return &RPCResponse{
		JSONRPC: "2.0", ID: id,
		Result: map[string]any{"contents": []map[string]string{{"uri": uri, "mimeType": "application/json", "text": string(body)}}},
	}
}

// ServeStdio speaks newline-delimited MCP JSON-RPC 2.0 over stdin/stdout (used directly by Codex CLI).
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		req, rpcErr := ParseRequest([]byte(line))
		if rpcErr != nil {
			if err := enc.Encode(RPCResponse{JSONRPC: "2.0", Error: rpcErr}); err != nil {
				return err
			}
			continue
		}
		if resp := s.HandleRequest(ctx, req); resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}
