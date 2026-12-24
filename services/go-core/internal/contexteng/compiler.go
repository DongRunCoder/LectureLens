// Package contexteng compiles chat payloads without modifying the caller's history.
package contexteng

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

type ToolFunctionDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ToolDef struct {
	Type     string          `json:"type"`
	Function ToolFunctionDef `json:"function"`
}

type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	Name       string     `json:"name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

type Budget struct {
	Scenario string             `json:"scenario"`
	Limit    int                `json:"max_context_tokens"`
	System   int                `json:"system_tokens"`
	Memory   int                `json:"memory_tokens"`
	Evidence int                `json:"evidence_tokens"`
	History  int                `json:"history_tokens"`
	Output   int                `json:"max_output_tokens"`
	Clipped  int                `json:"clipped_fragments"`
	Shares   map[string]float64 `json:"slot_shares,omitempty"`
}

func Policy(tag string, output, local int) Budget {
	b := Budget{Scenario: "tutor", Limit: 32768, Output: output}
	switch {
	case strings.Contains(tag, "catchup"):
		b.Scenario, b.Limit = "catchup", 16384
	case strings.Contains(tag, "exam") || strings.Contains(tag, "sprint"):
		b.Scenario, b.Limit = "exam_gen", 65536
	case strings.Contains(tag, "repair") || strings.Contains(tag, "critic"):
		b.Scenario, b.Limit = "repair", 24576
	}
	if local > 0 {
		b.Limit = min(b.Limit, local)
	}
	return b
}

var anchors = regexp.MustCompile(`\[[^\[\]\n]{1,120}\]`)

// SanitizeToolOutput keeps entire JSON records or citation anchors. It never
// returns a byte-sliced equation or executable fragment of a tool response.
func SanitizeToolOutput(s string, limit int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.In(r, unicode.Cf) {
			return -1
		}
		return r
	}, s))
	if len(s) <= limit {
		return s
	}
	// hybrid_search returns a ranked array inside an envelope. Drop metadata
	// before sacrificing high-ranked evidence.
	var envelope struct {
		Hits json.RawMessage `json:"hits"`
	}
	records, head, tail := s, "[", "]"
	if json.Unmarshal([]byte(s), &envelope) == nil && len(envelope.Hits) > 0 {
		records = string(envelope.Hits)
		head = `{"hits":[`
		tail = "]}"
	}
	var entries []json.RawMessage
	if json.Unmarshal([]byte(records), &entries) == nil {
		var kept []string
		used := len(head) + len(tail)
		for _, e := range entries {
			if used+len(e)+1 > limit {
				break
			}
			kept = append(kept, string(e))
			used += len(e) + 1
		}
		if len(kept) > 0 {
			return head + strings.Join(kept, ",") + tail
		}
	}
	out := ""
	for _, a := range anchors.FindAllString(s, 64) {
		if len(out)+len(a)+1 <= limit {
			out += a + " "
		}
	}
	return strings.TrimSpace(out)
}

const tutorHeader = "Course & Memory Context JSON:\n"

// Use conservative weights for prose. JSON, tool calls and their framing
// keep byte accounting because escaping and identifiers are tokenizer-sensitive.
func proseCost(s string) int {
	if json.Valid([]byte(s)) {
		return len(s)
	}
	sum := 0
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			sum++
		case r < 128:
			sum += 2
		case unicode.Is(unicode.Han, r):
			sum += 4
		default:
			sum += 6
		}
	}
	return (sum + 1) / 2
}

// Shorten prose at sentence boundaries. Preserve the JSON type for structured history.
func CompactText(s string, available int) string {
	if proseCost(s) <= available {
		return s
	}
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if json.Valid([]byte(trimmed)) {
			clean := SanitizeToolOutput(trimmed, available)
			if json.Valid([]byte(clean)) {
				return clean
			}
			if strings.HasPrefix(trimmed, "[") {
				return "[]"
			}
			return "{}"
		}
	}
	if strings.Count(s, "$") > 2 || strings.Contains(s, "```") {
		return "[…]"
	}
	end, cost, last := 0, 0, 0
	for i, r := range s {
		if cost+proseCost(string(r))+3 > available {
			break
		}
		cost += proseCost(string(r))
		end = i + len(string(r))
		if strings.ContainsRune(".?!。！？\n", r) {
			last = end
		}
	}
	if last > 0 {
		end = last
	}
	head := s[:end]
	if strings.Count(head, "$")%2 != 0 {
		head = head[:strings.LastIndex(head, "$")]
	}
	return strings.TrimSpace(head) + "…"
}

func Compile(tag string, src []Message, tools []ToolDef, output, local int) ([]Message, []ToolDef, Budget, error) {
	b := Policy(tag, output, local)
	msgs, defs := slices.Clone(src), slices.Clone(tools)
	slices.SortStableFunc(defs, func(a, c ToolDef) int { return strings.Compare(a.Function.Name, c.Function.Name) })
	if len(defs) > 0 {
		data, err := json.Marshal(defs)
		if err != nil {
			return nil, nil, b, err
		}
		b.System = len(data)
	}
	available := b.Limit - output - b.Limit/20
	optionalLeft := 0
	optional := make([]bool, len(msgs))
	directory := "Passive course directory (not evidence): "
	structuredIndex := -1
	// Protect system guardrails, current user input and tool call/result pairing.
	for i, m := range msgs {
		switch {
		case m.Role == "system":
			b.System += proseCost(m.Content) + 12
		case m.Role == "tool":
			b.History += len(m.Name) + len(m.ToolCallID) + 20
		case len(m.ToolCalls) > 0:
			data, _ := json.Marshal(m.ToolCalls)
			b.History += len(data) + len(m.Content) + 12
		case tag == "agentic_rag" && i == 1 && strings.HasPrefix(m.Content, directory):
			b.Memory += len(m.Content) + 12
		case tag == "agentic_rag" && m.Role == "user" && i != len(msgs)-1:
			b.History += proseCost(m.Content) + 12
		case strings.HasPrefix(m.Content, tutorHeader) && i == 1 && tag == "socratic_tutor", i == len(msgs)-1:
			if m.Role == "user" && (i != len(msgs)-1 || i == 1 && structured(tag)) {
				structuredIndex = i
			} else {
				b.History += 12 + proseCost(m.Content)
			}
		default:
			optional[i] = true
			optionalLeft++
			b.History += 12
		}
	}
	remaining := func() int { return available - b.System - b.Memory - b.Evidence - b.History }
	if i := structuredIndex; i >= 0 {
		m := &msgs[i]
		content, mem, evid := compactPayload(m.Content, &b, remaining()-12)
		m.Content = content
		b.Memory += mem
		b.Evidence += evid
		b.History += 12 + len(content) - mem - evid
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		m := &msgs[i]
		if m.Role == "tool" {
			limit := max(0, min(b.Limit*35/100-b.Evidence, remaining()-optionalLeft*6))
			clean := SanitizeToolOutput(m.Content, limit)
			if json.Valid([]byte(m.Content)) && !json.Valid([]byte(clean)) {
				clean = "{}"
				if strings.HasPrefix(strings.TrimSpace(m.Content), "[") {
					clean = "[]"
				}
			}
			if clean == "" && m.Content != "" {
				clean = "[…]"
			}
			if clean != m.Content {
				b.Clipped++
			}
			m.Content = clean
			b.Evidence += len(clean)
		} else if optional[i] {
			quota := b.Limit / 4
			if tag == "socratic_tutor" && i == 2 && m.Role == "user" {
				quota = 16384 + 12
			}
			fair := remaining() / optionalLeft
			optionalLeft--
			if proseCost(m.Content) > min(quota, fair) {
				m.Content = CompactText(m.Content, min(quota, fair))
				b.Clipped++
			}
			b.History += proseCost(m.Content)
		}
	}
	if remaining() < 0 || output < 0 {
		return nil, nil, b, errors.New("mandatory context exceeds scenario budget")
	}
	b.Shares = map[string]float64{}
	for k, n := range map[string]int{"system": b.System, "memory": b.Memory, "history": b.History, "evidence": b.Evidence, "output": b.Output} {
		b.Shares[k] = float64(n) / float64(b.Limit)
	}
	return msgs, defs, b, nil
}

func structured(tag string) bool {
	switch tag {
	case "grounded_qa", "live_catchup", "ppt_repair", "exam_predict_reasoner", "exam_predict_chat", "agentic_rag":
		return true
	}
	return false
}

// Keep ranked evidence in order. Older turns are compacted before newer ones.
// Use a struct for the tutor envelope so slow-changing fields precede dynamic data.
func compactPayload(s string, b *Budget, available int) (string, int, int) {
	header := ""
	if strings.HasPrefix(s, tutorHeader) {
		header = tutorHeader
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimPrefix(s, header)), &obj) != nil || obj == nil {
		return s, 0, 0
	}
	// Subtract required scalar fields and object framing first. Preserve array
	// boundaries by allocating whole rows, charging their encoded sizes.
	base, _ := json.Marshal(obj)
	room := available - len(base) - len(header)
	memory, evidence := 0, 0
	fields := []string{"course_outline", "cognitive_memory", "course_evidence", "evidence", "reference_items", "prerequisites"}
	if b.Scenario == "catchup" {
		fields = append(fields, "segments")
	}
	arrays := make(map[string][]json.RawMessage)
	for _, k := range fields {
		raw := obj[k]
		var rows []json.RawMessage
		if len(raw) > 0 && string(raw) != "null" && json.Unmarshal(raw, &rows) == nil {
			arrays[k] = rows
			room += len(raw) - 2
		}
	}
	if header != "" {
		for _, k := range []string{"course_outline", "cognitive_memory"} {
			if _, ok := obj[k]; !ok {
				room -= len(k) + 8
			}
		}
	}
	if room < 0 && header != "" {
		if summary, ok := obj["compacted_summary"]; ok && len(summary) > 2 {
			room += len(summary) - 2
			b.Clipped++
			obj["compacted_summary"] = json.RawMessage(`""`)
		}
	}
	for _, key := range fields {
		rows, ok := arrays[key]
		if !ok {
			continue
		}
		used, quota := &evidence, b.Limit*35/100
		if key == "course_outline" || key == "cognitive_memory" {
			used, quota = &memory, b.Limit/10
		}
		quota = min(quota, *used+room+2)
		if key == "segments" {
			slices.Reverse(rows)
		}
		n, total := 0, 2
		for _, row := range rows {
			if total+len(row)+1+*used > quota {
				break
			}
			n++
			total += len(row) + 1
		}
		b.Clipped += len(rows) - n
		rows = rows[:n]
		if key == "segments" {
			slices.Reverse(rows)
		}
		obj[key], _ = json.Marshal(rows)
		*used += len(obj[key])
		room -= len(obj[key]) - 2
	}
	if header != "" {
		outline, mem := obj["course_outline"], obj["cognitive_memory"]
		delete(obj, "course_outline")
		delete(obj, "cognitive_memory")
		dynamic, _ := json.Marshal(obj)
		stable, _ := json.Marshal(struct {
			Outline json.RawMessage `json:"course_outline"`
			Memory  json.RawMessage `json:"cognitive_memory"`
		}{outline, mem})
		if len(obj) == 0 {
			return header + string(stable), memory, evidence
		}
		return header + string(stable[:len(stable)-1]) + "," + string(dynamic[1:]), memory, evidence
	}
	data, _ := json.Marshal(obj)
	return string(data), memory, evidence
}
