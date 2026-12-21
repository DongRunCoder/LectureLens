package rag

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestGraphRebuildPublishesOnlyACompleteCourseSnapshot(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "MATH", "Linear algebra", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.CreateCourse(ctx, "CS", "Algorithms", "")
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Matrices", FilePath: "matrices.pdf", SHA256: "fixture",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "Linear algebra slides", Keywords: []string{"Matrices", "Determinant"}}})
	if err != nil {
		t.Fatal(err)
	}

	var raw atomic.Value
	raw.Store(`{"nodes":[{"name":"Matrices"},{"name":"Determinant"},{"name":"PCA"}],
		"edges":[{"from":"Matrices","to":"Determinant","relation":"prerequisite"},
		{"from":"PCA","to":"Determinant","relation":"applied_in"}]}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		content := raw.Load().(string)
		if content == "" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}}}})
	}))
	defer srv.Close()
	engine := NewEngine(store, r, llm.NewDeepSeekClient(srv.URL, r))
	if err := engine.UpsertConceptEdge(ctx, course.ID, "Old Topic", "Matrices", "prerequisite", "stale graph", 0.9); err != nil {
		t.Fatal(err)
	}
	if err := engine.UpsertConceptEdge(ctx, other.ID, "Recurrences", "Dynamic Programming", "prerequisite", "other course", 0.9); err != nil {
		t.Fatal(err)
	}
	otherBefore, err := engine.GetCourseGraph(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	before, err := engine.GetCourseGraph(ctx, course.ID)
	if err != nil {
		t.Fatal(err)
	}
	g, err := engine.BuildCourseConceptGraph(ctx, course.ID, "fixture")
	if err != nil || len(g.Nodes) != 3 || len(g.Edges) != 2 {
		t.Fatalf("first rebuild retained stale material: graph=%+v err=%v", g, err)
	}
	matricesID := before.Edges[0].ToNodeID
	if chain, err := engine.TracePrerequisites(ctx, course.ID, "Determinant", 3); err != nil ||
		len(chain.Prerequisites) != 1 || chain.Prerequisites[0].Concept != "Matrices" {
		t.Fatalf("non-prerequisite leaked into traversal: chain=%+v err=%v", chain, err)
	}
	for _, invalid := range []string{
		"",
		`{}`,
		`{"nodes":[{"name":"New"}],"edges":[{"from":"Missing","to":"New","relation":"prerequisite"}]}`,
		`{"nodes":[{"name":"New"},{"name":"Other"}],"edges":[
			{"from":"New","to":"Other","relation":"prerequisite"},
			{"from":"Other","to":"New","relation":"prerequisite"}]}`,
	} {
		raw.Store(invalid)
		if _, err := engine.BuildCourseConceptGraph(ctx, course.ID, "fixture"); err == nil {
			t.Fatalf("rebuild accepted %q", invalid)
		}
		if saved, err := engine.GetCourseGraph(ctx, course.ID); err != nil || !reflect.DeepEqual(saved, g) {
			t.Fatalf("failed rebuild replaced previous snapshot: graph=%+v err=%v", saved, err)
		}
	}
	if _, err := store.DB().Exec(`CREATE TRIGGER fail_graph_rebuild BEFORE INSERT ON concept_edges
		BEGIN SELECT RAISE(ABORT, 'fixture write failure'); END;`); err != nil {
		t.Fatal(err)
	}
	raw.Store(`{"nodes":[{"name":"Draft A"},{"name":"Draft B"}],
		"edges":[{"from":"Draft A","to":"Draft B","relation":"prerequisite"}]}`)
	if _, err := engine.BuildCourseConceptGraph(ctx, course.ID, "fixture"); err == nil {
		t.Fatal("expected an edge insert failure")
	}
	if saved, err := engine.GetCourseGraph(ctx, course.ID); err != nil || !reflect.DeepEqual(saved, g) {
		t.Fatalf("failed write did not roll back the node and edge replacement: graph=%+v err=%v", saved, err)
	}
	if _, err := store.DB().Exec(`DROP TRIGGER fail_graph_rebuild`); err != nil {
		t.Fatal(err)
	}

	raw.Store(`{"nodes":[{"name":"Matrices"}],"edges":[]}`)
	if saved, err := engine.BuildCourseConceptGraph(ctx, course.ID, "fixture"); err != nil ||
		len(saved.Nodes) != 1 || saved.Nodes[0].ID != matricesID || len(saved.Edges) != 0 {
		t.Fatalf("explicit empty edges did not clear stale edges or changed the surviving ID: graph=%+v err=%v", saved, err)
	}
	raw.Store(`{"nodes":[],"edges":[]}`)
	if saved, err := engine.BuildCourseConceptGraph(ctx, course.ID, "fixture"); err != nil || len(saved.Nodes) != 0 || len(saved.Edges) != 0 {
		t.Fatalf("explicit empty graph did not replace old snapshot: graph=%+v err=%v", saved, err)
	}
	if saved, err := engine.BuildCourseConceptGraph(ctx, course.ID, ""); err != nil || len(saved.Nodes) != 2 || len(saved.Edges) != 0 {
		t.Fatalf("offline build did not retain local graph generation: graph=%+v err=%v", saved, err)
	}
	if err := r.DeleteDocument(ctx, doc.ID); err != nil {
		t.Fatal(err)
	}
	if saved, err := engine.BuildCourseConceptGraph(ctx, course.ID, ""); err != nil || len(saved.Nodes) != 0 || len(saved.Edges) != 0 {
		t.Fatalf("removed sources left stale offline graph entries: graph=%+v err=%v", saved, err)
	}
	if saved, err := engine.GetCourseGraph(ctx, other.ID); err != nil || !reflect.DeepEqual(saved, otherBefore) {
		t.Fatalf("rebuilding affected the other course: graph=%+v err=%v", saved, err)
	}
}
