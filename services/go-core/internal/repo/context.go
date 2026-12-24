package repo

import (
	"context"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func (r *Repository) ContextTracer() *trace.Tracer {
	if r == nil {
		return nil
	}
	return trace.NewTracer(r.store)
}

type Section struct {
	Title   string `json:"title"`
	Heading string `json:"heading,omitempty"`
	Start   int    `json:"page_start"`
	End     int    `json:"page_end"`
}

// CourseOutline only discloses document names and short chapter headings.
// Do not expose exam/homework contents or use this directory as citation evidence.
func (r *Repository) CourseOutline(ctx context.Context, id string) []Section {
	if r == nil {
		return nil
	}
	rows, err := r.store.DB().QueryContext(ctx, `SELECT d.id,substr(d.title,1,96),p.page_no,
 substr(trim(COALESCE(NULLIF(p.enhanced_markdown,''),p.raw_text)),1,120)
 FROM documents d JOIN document_pages p ON d.is_active=1 AND p.document_id=d.id
 WHERE d.course_id=? AND d.doc_type NOT IN ('past_exam','homework')
 ORDER BY d.id,p.page_no LIMIT 2000`, id)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Section
	var last string
	for rows.Next() {
		var doc, title, line string
		var page int
		if rows.Scan(&doc, &title, &page, &line) != nil {
			return nil
		}
		head, _, _ := strings.Cut(line, "\n")
		if !strings.HasPrefix(head, "#") || len(head) > 96 || strings.ContainsAny(head, "$\x60") {
			head = ""
		}
		head = strings.TrimSpace(strings.TrimLeft(head, "#"))
		if doc != last || head != "" && head != out[len(out)-1].Heading {
			if len(out) >= 32 {
				break
			}
			out = append(out, Section{title, head, page, page})
		} else {
			out[len(out)-1].End = page
		}
		last = doc
	}
	return out
}
