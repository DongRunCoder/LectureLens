package eval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

// OTLP/HTTP JSON uses hex IDs, integer enums, and decimal strings for int64.
// Export metadata only. Neither prompt text nor provider responses are included.
type otelSpan struct {
	Trace      string         `json:"traceId"`
	ID         string         `json:"spanId"`
	Parent     string         `json:"parentSpanId,omitempty"`
	Name       string         `json:"name"`
	Kind       int            `json:"kind"`
	Start      string         `json:"startTimeUnixNano"`
	End        string         `json:"endTimeUnixNano"`
	Attributes []any          `json:"attributes"`
	Status     map[string]int `json:"status"`
}

func otelID(id string, n int) string {
	hash := sha256.Sum256([]byte(id))
	return hex.EncodeToString(hash[:n])
}

func attr(name, value string) any {
	return map[string]any{"key": name, "value": map[string]string{"stringValue": value}}
}

func nano(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }

func (h *Harness) OTel(ctx context.Context, id string) (map[string]any, error) {
	d, err := h.tracer.GetRunDetail(ctx, id)
	if errors.Is(err, trace.ErrRunNotFound) {
		eval, err := h.GetRun(ctx, id)
		if err != nil {
			return nil, err
		}
		d.Run = trace.Run{ID: id, AgentType: eval.SuiteName, Status: "ok", EstimatedCost: eval.TotalCost, CreatedAt: eval.CreatedAt}
		start, _ := time.Parse(time.RFC3339Nano, eval.CreatedAt)
		for _, c := range eval.Cases {
			s := trace.Span{ID: id + c.ID, SpanType: "case", Name: c.ID, LatencyMS: c.Duration, CreatedAt: start.Format(time.RFC3339Nano), Status: "ok"}
			if !c.Passed {
				s.Status = "failed"
			}
			if c.Trajectory != nil {
				s.Tokens = c.Trajectory.Tokens
				d.Run.TotalTokens += s.Tokens
			}
			d.Spans = append(d.Spans, s)
			start = start.Add(time.Duration(c.Duration) * time.Millisecond)
			d.Run.LatencyMS += c.Duration
		}
	} else if err != nil {
		return nil, err
	}
	makeSpan := func(key, name, created, status string, latency, tokens int64) otelSpan {
		start, e := time.Parse(time.RFC3339Nano, created)
		if e != nil {
			start = time.Unix(0, 0)
		}
		code := 1
		switch status {
		case "error", "failed", "mismatched", "rejected":
			code = 2
		case "running", "skipped":
			code = 0
		}
		return otelSpan{Trace: otelID(id, 16), ID: otelID("span:"+key, 8), Name: name, Kind: 1, Start: nano(start), End: nano(start.Add(time.Duration(latency) * time.Millisecond)), Status: map[string]int{"code": code}, Attributes: []any{attr("lecturelens.tokens", strconv.FormatInt(tokens, 10)), attr("lecturelens.status", status)}}
	}
	r := d.Run
	root := makeSpan(id, r.AgentType, r.CreatedAt, r.Status, r.LatencyMS, r.TotalTokens)
	root.Attributes = append(root.Attributes, attr("lecturelens.cost_usd", strconv.FormatFloat(r.EstimatedCost, 'f', -1, 64)), attr("lecturelens.run_id", id))
	spans := []otelSpan{root}
	for _, s := range d.Spans {
		span := makeSpan(s.ID, s.Name, s.CreatedAt, s.Status, s.LatencyMS, s.Tokens)
		span.Parent = root.ID
		if s.ParentSpanID != "" {
			span.Parent = otelID("span:"+s.ParentSpanID, 8)
		}
		span.Attributes = append(span.Attributes, attr("lecturelens.type", s.SpanType))
		spans = append(spans, span)
	}
	scope := map[string]any{"scope": map[string]string{"name": "lecturelens.go-core"}, "spans": spans}
	resource := map[string]any{"resource": map[string]any{"attributes": []any{attr("service.name", "lecturelens")}}, "scopeSpans": []any{scope}}
	return map[string]any{"resourceSpans": []any{resource}}, nil
}
