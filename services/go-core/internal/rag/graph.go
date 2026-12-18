package rag

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type ConceptNode struct {
	ID           string   `json:"id"`
	CourseID     string   `json:"course_id"`
	Name         string   `json:"name"`
	CanonicalKey string   `json:"canonical_key"`
	SummaryZh    string   `json:"summary_zh"`
	SourceRefs   []string `json:"source_refs"`
	MasteryScore *float64 `json:"mastery_score,omitempty"`
	MasteryState string   `json:"mastery_status,omitempty"`
	UpdatedAt    string   `json:"updated_at"`
}

type ConceptEdge struct {
	ID         string  `json:"id"`
	CourseID   string  `json:"course_id"`
	FromNodeID string  `json:"from_node_id"`
	FromName   string  `json:"from_name"`
	ToNodeID   string  `json:"to_node_id"`
	ToName     string  `json:"to_name"`
	Relation   string  `json:"relation"` // prerequisite | extends | applied_in | contrasts
	Evidence   string  `json:"evidence"`
	Confidence float64 `json:"confidence"`
}

type CourseGraph struct {
	CourseID string        `json:"course_id"`
	Nodes    []ConceptNode `json:"nodes"`
	Edges    []ConceptEdge `json:"edges"`
}

type PrerequisiteStep struct {
	Depth        int      `json:"depth"`
	Concept      string   `json:"concept"`
	SummaryZh    string   `json:"summary_zh"`
	Relation     string   `json:"relation"`
	Evidence     string   `json:"evidence"`
	MasteryScore *float64 `json:"mastery_score,omitempty"`
	MasteryState string   `json:"mastery_status,omitempty"`
	WeakRoot     bool     `json:"weak_root"`
}

type PrerequisiteChain struct {
	TargetTopic   string             `json:"target_topic"`
	MatchedNode   string             `json:"matched_node,omitempty"`
	Prerequisites []PrerequisiteStep `json:"prerequisites"`
}

var (
	reCourseCodeConcept = regexp.MustCompile(`(?i)^[a-z]{2,6}[-_]?\d{3,4}[a-z]?$`)
	noiseConceptKeys    = map[string]bool{
		"print": true, "pdf": true, "pptx": true, "slide": true, "slides": true, "overview": true,
		"outline": true, "summary": true, "introduction": true, "basics": true, "edu": true,
		"org": true, "com": true, "www": true, "http": true, "https": true, "clint": true,
		"chin": true, "cityu dg": true, "pang": true, "course": true, "lecture": true,
		"question": true, "problem": true, "city": true, "university": true, "hong": true, "kong": true,
		"dong": true, "guan": true, "dong guan": true, "dongguan": true, "learning": true,
		"prediction": true, "principles": true, "practice": true, "learning principles": true,
		"method": true, "model": true, "algorithm": true, "acknowledgement": true,
	}
)

func isNoiseConcept(name string) bool {
	key := CanonicalizeConcept(name)
	if len(key) < 3 || noiseConceptKeys[key] {
		return true
	}
	if reCourseCodeConcept.MatchString(strings.TrimSpace(name)) {
		return true
	}
	if strings.Contains(key, "@") || strings.HasSuffix(key, " print") {
		return true
	}
	return false
}

func CanonicalizeConcept(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.ReplaceAll(s, "-", " ")
	return strings.Join(strings.Fields(s), " ")
}

func (e *Engine) UpsertConceptNode(ctx context.Context, courseID, name, summaryZh string, refs []string) (ConceptNode, error) {
	key := CanonicalizeConcept(name)
	if key == "" {
		return ConceptNode{}, repo.ErrInvalidInput
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if refs == nil {
		refs = []string{}
	}
	refsJSON, _ := json.Marshal(refs)
	node := ConceptNode{
		ID:           genRAGID(),
		CourseID:     courseID,
		Name:         strings.TrimSpace(name),
		CanonicalKey: key,
		SummaryZh:    strings.TrimSpace(summaryZh),
		SourceRefs:   refs,
		UpdatedAt:    now,
	}
	err := e.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var existingID string
		err := tx.QueryRowContext(ctx, `SELECT id FROM concept_nodes WHERE course_id = ? AND canonical_key = ?`, courseID, key).Scan(&existingID)
		if err == nil && existingID != "" {
			node.ID = existingID
			_, err = tx.ExecContext(ctx, `
				UPDATE concept_nodes
				SET name = ?, summary_zh = CASE WHEN ? != '' THEN ? ELSE summary_zh END,
				    source_refs_json = CASE WHEN ? != '[]' THEN ? ELSE source_refs_json END,
				    updated_at = ?
				WHERE id = ?`,
				node.Name, node.SummaryZh, node.SummaryZh, string(refsJSON), string(refsJSON), now, existingID)
			return err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO concept_nodes (id, course_id, name, canonical_key, summary_zh, source_refs_json, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			node.ID, courseID, node.Name, key, node.SummaryZh, string(refsJSON), now)
		return err
	})
	return node, err
}

func (e *Engine) UpsertConceptEdge(ctx context.Context, courseID, fromName, toName, relation, evidence string, confidence float64) error {
	fromNode, err := e.UpsertConceptNode(ctx, courseID, fromName, "", nil)
	if err != nil {
		return err
	}
	toNode, err := e.UpsertConceptNode(ctx, courseID, toName, "", nil)
	if err != nil {
		return err
	}
	if fromNode.ID == toNode.ID {
		return nil
	}
	if relation == "" {
		relation = "prerequisite"
	}
	if confidence <= 0 || confidence > 1 {
		confidence = 0.8
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return e.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO concept_edges (id, course_id, from_node_id, to_node_id, relation, evidence, confidence, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(course_id, from_node_id, to_node_id, relation) DO UPDATE SET
				evidence = excluded.evidence,
				confidence = excluded.confidence`,
			genRAGID(), courseID, fromNode.ID, toNode.ID, relation, strings.TrimSpace(evidence), confidence, now)
		return err
	})
}

func (e *Engine) BuildCourseConceptGraph(ctx context.Context, courseID, deepseekKey string) (CourseGraph, error) {
	glossary, _ := e.repo.ListCourseGlossary(ctx, courseID)
	docs, _ := e.repo.ListDocuments(ctx, courseID, "", "")
	examItems, _ := e.repo.ListCourseExamItems(ctx, courseID)

	// Collect concise slide titles/snippets + glossary for AI or deterministic extraction.
	snippets := make([]string, 0, 24)
	orderedConcepts := make([]string, 0, 16)
	seen := map[string]bool{}
	for _, g := range glossary {
		if isNoiseConcept(g.TermEn) {
			continue
		}
		if key := CanonicalizeConcept(g.TermEn); key != "" && !seen[key] {
			seen[key] = true
			orderedConcepts = append(orderedConcepts, g.TermEn)
			_, _ = e.UpsertConceptNode(ctx, courseID, g.TermEn, strings.TrimSpace(g.TermZh+" "+g.Explanation), []string{"Glossary"})
		}
	}
	for _, d := range docs[:min(6, len(docs))] {
		pages, _ := e.repo.ListDocumentPages(ctx, d.ID)
		stepBudget := min(16, len(pages))
		for s := 0; s < stepBudget; s++ {
			idx := s
			if len(pages) > stepBudget {
				idx = (s * (len(pages) - 1)) / max(1, stepBudget-1)
			}
			pg := pages[idx]
			line := firstLineText(pg.RawText, 120)
			if line != "" && len(snippets) < 32 {
				snippets = append(snippets, fmt.Sprintf("[Slide %d · %s] %s", pg.PageNo, d.Title, line))
			}
			for _, kw := range pg.Keywords {
				if isNoiseConcept(kw) {
					continue
				}
				if key := CanonicalizeConcept(kw); key != "" && !seen[key] && len(orderedConcepts) < 22 {
					seen[key] = true
					orderedConcepts = append(orderedConcepts, kw)
					_, _ = e.UpsertConceptNode(ctx, courseID, kw, "", []string{fmt.Sprintf("[Slide %d · %s]", pg.PageNo, d.Title)})
				}
			}
		}
	}
	for _, it := range examItems[:min(12, len(examItems))] {
		for _, tag := range it.TopicTags {
			if isNoiseConcept(tag) {
				continue
			}
			if key := CanonicalizeConcept(tag); key != "" && !seen[key] && len(orderedConcepts) < 24 {
				seen[key] = true
				orderedConcepts = append(orderedConcepts, tag)
				_, _ = e.UpsertConceptNode(ctx, courseID, tag, "", []string{it.SourceRef})
			}
		}
	}

	usedAI := false
	if strings.TrimSpace(deepseekKey) != "" && e.deepseek != nil && (len(snippets) > 0 || len(orderedConcepts) > 1) {
		payload, _ := json.Marshal(map[string]any{
			"concepts": orderedConcepts,
			"slides":   snippets,
		})
		temp := 0.1
		resp, err := e.deepseek.ChatComplete(ctx, deepseekKey, llm.ChatRequest{
			Model: "deepseek-chat", FeatureTag: "concept_graph_build", CourseID: courseID,
			Temperature: &temp, MaxTokens: 2800, JSONMode: true,
			Messages: []llm.ChatMessage{
				{
					Role: "system",
					Content: `Extract a clean prerequisite knowledge graph (DAG) with 10 to 16 core academic nodes and 10 to 18 directed edges for this STEM/CS/Quant university course from passive JSON course materials.
Return strict JSON: {"nodes":[{"name":"...","summary_zh":"1 concise Chinese sentence","source_refs":["..."]}],"edges":[{"from":"prerequisite concept","to":"advanced concept","relation":"prerequisite|extends|applied_in","evidence":"short reason"}]}`,
				},
				{Role: "user", Content: string(payload)},
			},
		})
		if err == nil {
			var parsed struct {
				Nodes []struct {
					Name       string   `json:"name"`
					SummaryZh  string   `json:"summary_zh"`
					SourceRefs []string `json:"source_refs"`
				} `json:"nodes"`
				Edges []struct {
					From     string `json:"from"`
					To       string `json:"to"`
					Relation string `json:"relation"`
					Evidence string `json:"evidence"`
				} `json:"edges"`
			}
			if json.Unmarshal([]byte(stripCodeFence(resp.Content)), &parsed) == nil && len(parsed.Nodes) > 0 {
				usedAI = true
				for _, n := range parsed.Nodes {
					_, _ = e.UpsertConceptNode(ctx, courseID, n.Name, n.SummaryZh, n.SourceRefs)
				}
				for _, ed := range parsed.Edges {
					_ = e.UpsertConceptEdge(ctx, courseID, ed.From, ed.To, ed.Relation, ed.Evidence, 0.85)
				}
			}
		}
	}

	// Deterministic structural prerequisite chain fallback from slide/glossary progression.
	if !usedAI && len(orderedConcepts) >= 2 {
		for i := 0; i < len(orderedConcepts)-1 && i < 10; i++ {
			_ = e.UpsertConceptEdge(ctx, courseID, orderedConcepts[i], orderedConcepts[i+1], "prerequisite", "课程讲义递进顺序自动抽取", 0.65)
		}
	}

	return e.GetCourseGraph(ctx, courseID)
}

func (e *Engine) GetCourseGraph(ctx context.Context, courseID string) (CourseGraph, error) {
	masteryList, _ := e.repo.ListTopicMastery(ctx, courseID)
	masteryMap := make(map[string]repo.TopicMastery, len(masteryList))
	for _, m := range masteryList {
		masteryMap[CanonicalizeConcept(m.Topic)] = m
	}

	g := CourseGraph{CourseID: courseID, Nodes: []ConceptNode{}, Edges: []ConceptEdge{}}
	nodeNames := make(map[string]string)
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, course_id, name, canonical_key, summary_zh, source_refs_json, updated_at
		FROM concept_nodes WHERE course_id = ? ORDER BY name ASC`, courseID)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var n ConceptNode
		var refsJSON string
		if rows.Scan(&n.ID, &n.CourseID, &n.Name, &n.CanonicalKey, &n.SummaryZh, &refsJSON, &n.UpdatedAt) == nil {
			_ = json.Unmarshal([]byte(refsJSON), &n.SourceRefs)
			if n.SourceRefs == nil {
				n.SourceRefs = []string{}
			}
			if m, ok := masteryMap[n.CanonicalKey]; ok {
				score := m.MasteryScore
				n.MasteryScore = &score
				n.MasteryState = m.Status
			}
			nodeNames[n.ID] = n.Name
			g.Nodes = append(g.Nodes, n)
		}
	}

	erows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, course_id, from_node_id, to_node_id, relation, evidence, confidence
		FROM concept_edges WHERE course_id = ? ORDER BY confidence DESC`, courseID)
	if err != nil {
		return g, err
	}
	defer erows.Close()
	for erows.Next() {
		var ed ConceptEdge
		if erows.Scan(&ed.ID, &ed.CourseID, &ed.FromNodeID, &ed.ToNodeID, &ed.Relation, &ed.Evidence, &ed.Confidence) == nil {
			ed.FromName = nodeNames[ed.FromNodeID]
			ed.ToName = nodeNames[ed.ToNodeID]
			g.Edges = append(g.Edges, ed)
		}
	}
	return g, nil
}

// TracePrerequisites walks incoming prerequisite edges backwards (BFS) and annotates weak root prerequisites.
func (e *Engine) TracePrerequisites(ctx context.Context, courseID, topic string, maxDepth int) (PrerequisiteChain, error) {
	if maxDepth <= 0 || maxDepth > 5 {
		maxDepth = 3
	}
	g, err := e.GetCourseGraph(ctx, courseID)
	if err != nil {
		return PrerequisiteChain{}, err
	}
	targetKey := CanonicalizeConcept(topic)
	chain := PrerequisiteChain{TargetTopic: strings.TrimSpace(topic), Prerequisites: []PrerequisiteStep{}}
	if targetKey == "" || len(g.Nodes) == 0 {
		return chain, nil
	}

	nodeByID := make(map[string]ConceptNode, len(g.Nodes))
	var startID string
	for _, n := range g.Nodes {
		nodeByID[n.ID] = n
		if n.CanonicalKey == targetKey {
			startID = n.ID
		}
	}
	if startID == "" {
		// Fuzzy substring match fallback (e.g. "PCA" matches "PCA / Eigenvalues" or Chinese summary).
		for _, n := range g.Nodes {
			if strings.Contains(n.CanonicalKey, targetKey) || strings.Contains(targetKey, n.CanonicalKey) || strings.Contains(strings.ToLower(n.SummaryZh), targetKey) {
				startID = n.ID
				break
			}
		}
	}
	if startID == "" {
		return chain, nil
	}
	chain.MatchedNode = nodeByID[startID].Name

	incoming := make(map[string][]ConceptEdge)
	for _, ed := range g.Edges {
		incoming[ed.ToNodeID] = append(incoming[ed.ToNodeID], ed)
	}

	type qItem struct {
		nodeID string
		depth  int
	}
	visited := map[string]bool{startID: true}
	queue := []qItem{{nodeID: startID, depth: 0}}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= maxDepth {
			continue
		}
		for _, ed := range incoming[cur.nodeID] {
			if visited[ed.FromNodeID] {
				continue
			}
			visited[ed.FromNodeID] = true
			prev := nodeByID[ed.FromNodeID]
			weakRoot := prev.MasteryState == "weak" || (prev.MasteryScore != nil && *prev.MasteryScore < 0.50)
			chain.Prerequisites = append(chain.Prerequisites, PrerequisiteStep{
				Depth:        cur.depth + 1,
				Concept:      prev.Name,
				SummaryZh:    prev.SummaryZh,
				Relation:     ed.Relation,
				Evidence:     ed.Evidence,
				MasteryScore: prev.MasteryScore,
				MasteryState: prev.MasteryState,
				WeakRoot:     weakRoot,
			})
			queue = append(queue, qItem{nodeID: ed.FromNodeID, depth: cur.depth + 1})
		}
	}
	return chain, nil
}

func firstLineText(s string, maxChars int) string {
	line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(s), "\n", 2)[0])
	r := []rune(line)
	if len(r) <= maxChars {
		return line
	}
	return string(r[:maxChars]) + "…"
}

func genRAGID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
