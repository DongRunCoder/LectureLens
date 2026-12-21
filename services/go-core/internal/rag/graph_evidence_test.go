package rag

import (
	"context"
	"errors"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestOfflineGraphDoesNotInferPrerequisitesFromTermOrder(t *testing.T) {
	ctx := context.Background()
	engine, r, course := embeddingTestCourse(t)
	for _, term := range []string{"Chain rule", "Dijkstra algorithm"} {
		if _, err := r.UpsertGlossaryTerm(ctx, course, term, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := engine.UpsertConceptEdge(ctx, course, "Chain rule", "Dijkstra algorithm", "prerequisite", "根据课程资料出现顺序推测", 0.65); err != nil {
		t.Fatal(err)
	}
	if err := engine.UpsertConceptEdge(ctx, course, "Weighted graphs", "Dijkstra algorithm", "prerequisite", "Source explicitly requires weighted graph notation.", 0.9); err != nil {
		t.Fatal(err)
	}
	chain, err := engine.TracePrerequisites(ctx, course, "Dijkstra algorithm", 2)
	if err != nil || len(chain.Prerequisites) != 1 || chain.Prerequisites[0].Concept != "Weighted graphs" {
		t.Errorf("older guessed edge must be hidden from prerequisite guidance: %+v, %v", chain, err)
	}
	graph, err := engine.BuildCourseConceptGraph(ctx, course, "")
	if err != nil || len(graph.Nodes) != 2 || len(graph.Edges) != 0 {
		t.Fatalf("offline graph may keep known concepts without inventing arrows: %+v, %v", graph, err)
	}
}

func TestPrerequisiteResultGuardDiscardsChangedAndDeletedGraphSources(t *testing.T) {
	ctx := context.Background()
	engine, r, course := embeddingTestCourse(t)
	document, _, err := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course, DocType: "slides", Title: "Graph fixture", SHA256: "graph-result-guard", FilePath: "fixture.pdf",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "Weighted graphs are required for Dijkstra algorithm."}})
	if err != nil {
		t.Fatal(err)
	}
	setEdge := func(evidence string) {
		t.Helper()
		if err := engine.UpsertConceptEdge(ctx, course, "Weighted graphs", "Dijkstra algorithm", "prerequisite", evidence, 0.9); err != nil {
			t.Fatal(err)
		}
	}
	readGuard := func() *repo.ResultGuard {
		t.Helper()
		chain, err := engine.TracePrerequisites(ctx, course, "Dijkstra algorithm", 2)
		if err != nil || len(chain.Prerequisites) != 1 {
			t.Fatalf("expected graph prerequisite: %+v, %v", chain, err)
		}
		guard := r.NewResultGuard(nil)
		chain.RequireCurrent(guard, course)
		if err := guard.Check(ctx); err != nil {
			t.Fatalf("fresh graph input did not pass the guard: %v", err)
		}
		return guard
	}
	setEdge("original graph evidence")
	guard := readGuard()
	setEdge("revised graph evidence")
	if err := guard.Check(ctx); !errors.Is(err, repo.ErrResultInputsChanged) {
		t.Fatalf("guard allowed a rewritten edge: %v", err)
	}
	guard = readGuard()
	if err := r.DeleteDocument(ctx, document.ID); err != nil {
		t.Fatal(err)
	}
	if err := guard.Check(ctx); !errors.Is(err, repo.ErrResultInputsChanged) {
		t.Fatalf("guard allowed a graph result after source deletion: %v", err)
	}
}
