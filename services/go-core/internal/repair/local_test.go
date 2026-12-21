package repair

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestLocalRepairProducesReviewNoteOnly(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		if json.NewDecoder(r.Body).Decode(&in) != nil || in["format"] != nil || in["tools"] != nil {
			t.Error("strict format or tools in simplified mode")
		}
		w.Write([]byte(`{"message":{"content":"请核对 Hessian 拼写"},"done":true}`))
	}))
	defer local.Close()
	c := llm.NewDeepSeekClient("", nil)
	c.SetChainResolver(func(string) []llm.ChatRouteTarget {
		return []llm.ChatRouteTarget{{Provider: "ollama", BaseURL: local.URL, APIKey: "local", Model: "qwen", NumCtx: 8192}}
	})
	p := NewPipeline(nil, c)
	out, code := p.preparePageRepairs(t.Context(), repo.Lecture{}, []repo.DocumentPage{{PageNo: 1, RawText: "Hessian matrix"}}, 0, []repo.TranscriptSegment{{ID: "s", RawText: "Hesian matrix"}}, "local")
	if code != "local_simple_mode" || len(out.repairs) > 0 || len(out.insights) != 1 {
		t.Fatalf("got %s %+v", code, out)
	}
}
