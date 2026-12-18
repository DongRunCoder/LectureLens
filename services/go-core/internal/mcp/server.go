package mcp

import (
	"bufio"
	"context"
	"encoding/json"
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
	ID      any       `json:"id,omitempty"`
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
	repo        *repo.Repository
	rag         *rag.Engine
	mem         *memory.CognitiveStore
	skills      *skills.Registry
	tracer      *trace.Tracer
	crossCourse CrossCourseROIProvider
}

func NewServer(r *repo.Repository, ragEng *rag.Engine, mem *memory.CognitiveStore, sk *skills.Registry, tr *trace.Tracer) *Server {
	return &Server{repo: r, rag: ragEng, mem: mem, skills: sk, tracer: tr}
}

func (s *Server) SetCrossCourseProvider(p CrossCourseROIProvider) { s.crossCourse = p }

func (s *Server) ToolCatalog() []ToolSchema {
	return []ToolSchema{
		{
			Name:        "list_courses",
			Description: "List all LectureLens courses with their bound discipline skills, lecture counts, and Canvas sync status.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "search_course_materials",
			Description: "Cross-lingual search across a course's slides, repaired transcripts, and exam items with exact [Slide X] / [录音 mm:ss] citations.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"course_id": map[string]any{"type": "string", "description": "Course UUID from list_courses"},
					"query":     map[string]any{"type": "string", "description": "Search query in English or Chinese"},
					"limit":     map[string]any{"type": "integer", "description": "Max hits (default 6)"},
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
					"timestamp_ms": map[string]any{"type": "integer", "description": "Center timestamp in milliseconds (0 returns first 12 segments)"},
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
					"limit": map[string]any{"type": "integer", "description": "Max high-ROI cross-course clusters (default 10)"},
				},
			},
		},
	}
}

// HandleRequest processes a single MCP JSON-RPC 2.0 request. Returns nil for notifications without an ID.
func (s *Server) HandleRequest(ctx context.Context, req RPCRequest) *RPCResponse {
	if req.JSONRPC == "" {
		req.JSONRPC = "2.0"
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
					"version": "0.2.1",
				},
			},
		}
	case "notifications/initialized":
		return nil
	case "ping":
		return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": s.ToolCatalog()}}
	case "tools/call":
		return s.handleToolsCall(ctx, req)
	case "resources/list":
		return s.handleResourcesList(ctx, req)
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
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
		return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &RPCError{Code: -32602, Message: "Invalid tools/call params"}}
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
	payloadBytes, _ := json.MarshalIndent(data, "", "  ")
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

func (s *Server) executeTool(ctx context.Context, name string, args map[string]any) (any, error) {
	strArg := func(k string) string {
		v, _ := args[k].(string)
		return strings.TrimSpace(v)
	}
	switch name {
	case "list_courses":
		courses, err := s.repo.ListCourses(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"courses": courses}, nil

	case "search_course_materials":
		cid := strArg("course_id")
		q := strArg("query")
		if cid == "" || q == "" {
			return nil, fmt.Errorf("course_id and query are required")
		}
		limit := 6
		if v, ok := args["limit"].(float64); ok && int(v) > 0 && int(v) <= 15 {
			limit = int(v)
		}
		return s.rag.HybridSearch(ctx, cid, q, limit, rag.SearchOptions{})

	case "get_lecture_transcript_clip":
		lid := strArg("lecture_id")
		if lid == "" {
			return nil, fmt.Errorf("lecture_id is required")
		}
		ts := int64(0)
		if v, ok := args["timestamp_ms"].(float64); ok {
			ts = int64(v)
		}
		segs, err := s.repo.ListTranscriptSegments(ctx, lid)
		if err != nil {
			return nil, err
		}
		out := make([]repo.TranscriptSegment, 0, 12)
		for _, sg := range segs {
			if ts == 0 || (sg.StartMS >= ts-90_000 && sg.StartMS <= ts+90_000) {
				out = append(out, sg)
				if len(out) >= 12 {
					break
				}
			}
		}
		return map[string]any{"lecture_id": lid, "segments": out}, nil

	case "get_course_exam_constraints":
		cid := strArg("course_id")
		course, err := s.repo.GetCourse(ctx, cid)
		if err != nil {
			return nil, err
		}
		eng := exam.NewEngine(s.repo, nil)
		hm, _ := eng.ComputeHeatmap(ctx, cid)
		items, _ := s.repo.ListCourseExamItems(ctx, cid)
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
		cid := strArg("course_id")
		mastery, err := s.repo.ListTopicMastery(ctx, cid)
		if err != nil {
			return nil, err
		}
		weakOrDue := make([]repo.TopicMastery, 0)
		for _, m := range mastery {
			if m.Status != "mastered" || m.DueForReview {
				weakOrDue = append(weakOrDue, m)
			}
		}
		var memories []memory.MemoryItem
		if s.mem != nil {
			memories, _ = s.mem.Recall(ctx, cid, 10)
		}
		return map[string]any{"weak_or_due_topics": weakOrDue, "cognitive_memories": memories}, nil

	case "get_course_skill_profile":
		cid := strArg("course_id")
		course, err := s.repo.GetCourse(ctx, cid)
		if err != nil {
			return nil, err
		}
		sk := s.skills.Resolve(course.SkillID)
		return sk, nil

	case "trace_concept_prerequisites":
		cid := strArg("course_id")
		topic := strArg("topic")
		if cid == "" || topic == "" {
			return nil, fmt.Errorf("course_id and topic are required")
		}
		return s.rag.TracePrerequisites(ctx, cid, topic, 3)

	case "get_cross_course_high_roi_topics":
		limit := 10
		if v, ok := args["limit"].(float64); ok && int(v) > 0 && int(v) <= 25 {
			limit = int(v)
		}
		if s.crossCourse == nil {
			return map[string]any{"clusters": []any{}}, nil
		}
		return s.crossCourse.ListHighROISummary(ctx, limit)

	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func (s *Server) handleResourcesList(ctx context.Context, req RPCRequest) *RPCResponse {
	courses, _ := s.repo.ListCourses(ctx)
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
		courses, _ := s.repo.ListCourses(ctx)
		b, _ := json.MarshalIndent(courses, "", "  ")
		return &RPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Result: map[string]any{"contents": []map[string]string{{"uri": params.URI, "mimeType": "application/json", "text": string(b)}}},
		}
	}
	const prefix = "lecturelens://course/"
	const suffix = "/overview"
	if strings.HasPrefix(params.URI, prefix) && strings.HasSuffix(params.URI, suffix) {
		cid := strings.TrimSuffix(strings.TrimPrefix(params.URI, prefix), suffix)
		course, err := s.repo.GetCourse(ctx, cid)
		if err != nil {
			return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &RPCError{Code: -32002, Message: "Course not found"}}
		}
		lectures, _ := s.repo.ListLectures(ctx, cid)
		mastery, _ := s.repo.ListTopicMastery(ctx, cid)
		b, _ := json.MarshalIndent(map[string]any{
			"course": course, "lectures": lectures, "mastery": mastery,
		}, "", "  ")
		return &RPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Result: map[string]any{"contents": []map[string]string{{"uri": params.URI, "mimeType": "application/json", "text": string(b)}}},
		}
	}
	return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &RPCError{Code: -32002, Message: "Unknown resource URI"}}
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
		var req RPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(RPCResponse{JSONRPC: "2.0", Error: &RPCError{Code: -32700, Message: "Parse error"}})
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
