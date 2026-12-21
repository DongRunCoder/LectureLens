package rag

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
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

var (
	ErrGraphProvider       = errors.New("concept graph provider did not return a usable snapshot")
	ErrGraphSourcesChanged = errors.New("course sources or concept graph changed during rebuild")
)

type PrerequisiteStep struct {
	Depth        int      `json:"depth"`
	Concept      string   `json:"concept"`
	SummaryZh    string   `json:"summary_zh"`
	Relation     string   `json:"relation"`
	Evidence     string   `json:"evidence"`
	MasteryScore *float64 `json:"mastery_score,omitempty"`
	MasteryState string   `json:"mastery_status,omitempty"`
	WeakRoot     bool     `json:"weak_root"`
	edgeID       string
	fromNodeID   string
	toNodeID     string
}

type PrerequisiteChain struct {
	TargetTopic   string             `json:"target_topic"`
	MatchedNode   string             `json:"matched_node,omitempty"`
	Prerequisites []PrerequisiteStep `json:"prerequisites"`
}

// RequireCurrent checks the selected edges and their displayed concepts in the
// same transaction that validates a reply. Removing a course document or lecture
// clears the graph, including dependencies that were not retrieved as citations.
func (p PrerequisiteChain) RequireCurrent(guard *repo.ResultGuard, courseID string) {
	if len(p.Prerequisites) == 0 {
		return
	}
	guard.Require(func(ctx context.Context, tx *sql.Tx) error {
		for _, step := range p.Prerequisites {
			var current bool
			err := tx.QueryRowContext(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM concept_edges AS e JOIN concept_nodes AS n ON n.id = e.from_node_id
					WHERE e.id = ? AND e.course_id = ? AND e.from_node_id = ? AND e.to_node_id = ?
					AND e.relation = ? AND e.evidence = ? AND n.course_id = e.course_id
					AND n.name = ? AND n.summary_zh = ?
				)`, step.edgeID, courseID, step.fromNodeID, step.toNodeID, step.Relation, step.Evidence, step.Concept, step.SummaryZh).Scan(&current)
			if err != nil {
				return err
			}
			if !current {
				return repo.ErrResultInputsChanged
			}
		}
		return nil
	})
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
	return e.BuildCourseConceptGraphGuarded(ctx, courseID, deepseekKey, nil)
}

func (e *Engine) BuildCourseConceptGraphGuarded(ctx context.Context, courseID, deepseekKey string, guard func(func() error) error) (CourseGraph, error) {
	tx, err := e.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return CourseGraph{}, err
	}
	snapshot, err := readGraphRebuildSnapshot(ctx, tx, courseID)
	// Release the read snapshot before any network work.
	_ = tx.Rollback()
	if err != nil {
		return CourseGraph{}, err
	}

	// Collect concise slide titles/snippets + glossary for AI or deterministic extraction.
	snippets := make([]string, 0, 24)
	draft := CourseGraph{CourseID: courseID}
	knownRefs := make(map[string]bool)
	localConcepts := make(map[string]ConceptNode)
	addConcept := func(name, summary, ref string) {
		key := CanonicalizeConcept(name)
		if _, exists := localConcepts[key]; exists || len(draft.Nodes) >= 24 || isNoiseConcept(name) {
			return
		}
		node := ConceptNode{Name: strings.TrimSpace(name), CanonicalKey: key, SummaryZh: summary, SourceRefs: []string{}}
		if strings.TrimSpace(ref) != "" {
			knownRefs[ref] = true
			node.SourceRefs = append(node.SourceRefs, ref)
		}
		localConcepts[key] = node
		draft.Nodes = append(draft.Nodes, node)
	}
	for _, g := range snapshot.sources.Glossary {
		addConcept(g.TermEn, strings.TrimSpace(g.TermZh+" "+g.Explanation), "Glossary")
	}
	for i, pages := range snapshot.sources.Pages {
		doc := snapshot.sources.TeachingDocuments[i]
		for _, pg := range pages {
			ref := repo.DocumentPageCitation(doc.DocType, doc.Title, pg.PageNo)
			line := firstLineText(pg.RawText, 120)
			if line != "" && len(snippets) < 32 {
				knownRefs[ref] = true
				snippets = append(snippets, ref+" "+line)
			}
			for _, kw := range pg.Keywords {
				if len(draft.Nodes) >= 22 {
					break
				}
				addConcept(kw, "", ref)
			}
		}
	}
	for _, it := range snapshot.sources.ExamItems {
		for _, tag := range it.TopicTags {
			addConcept(tag, "", it.SourceRef)
		}
	}

	if strings.TrimSpace(deepseekKey) != "" && e.deepseek != nil && (len(snippets) > 0 || len(draft.Nodes) > 1) {
		var checkCredential func() error
		if guard != nil {
			checkCredential = func() error { return guard(ctx.Err) }
			if err := checkCredential(); err != nil {
				return CourseGraph{}, err
			}
		}
		payload, _ := json.Marshal(map[string]any{
			"concepts": draft.Nodes,
			"slides":   snippets,
		})
		temp := 0.1
		resp, err := e.deepseek.ChatComplete(ctx, deepseekKey, llm.ChatRequest{
			Model: "deepseek-chat", FeatureTag: "concept_graph_build", CourseID: courseID,
			Temperature: &temp, MaxTokens: 2800, JSONMode: true,
			CheckCredential: checkCredential,
			Messages: []llm.ChatMessage{
				{
					Role: "system",
					Content: `Extract a complete concept graph from the passive JSON course materials. Use fewer nodes and edges if evidence is limited.
Use exact source reference labels from the materials. Include both arrays even if empty. Edge endpoints must match names in nodes.
Use "prerequisite" only for a required earlier concept. Prerequisite edges must be acyclic.
Return strict JSON: {"nodes":[{"name":"...","summary_zh":"1 concise Chinese sentence","source_refs":["..."]}],"edges":[{"from":"earlier concept","to":"advanced concept","relation":"prerequisite|extends|applied_in|contrasts","evidence":"short reason"}]}`,
				},
				{Role: "user", Content: string(payload)},
			},
		})
		if err != nil {
			if errors.Is(err, secrets.ErrChatCredentialsChanged) {
				return CourseGraph{}, err
			}
			return CourseGraph{}, ErrGraphProvider
		}
		draft, err = parseGraphSnapshot(courseID, resp.Content, localConcepts, knownRefs)
		if err != nil {
			return CourseGraph{}, err
		}
	} else {
		guard = nil
	}

	if err := e.replaceCourseGraph(ctx, draft, snapshot, guard); err != nil {
		return CourseGraph{}, err
	}
	return e.GetCourseGraph(ctx, courseID)
}

func parseGraphSnapshot(courseID, content string, localConcepts map[string]ConceptNode, knownRefs map[string]bool) (CourseGraph, error) {
	var parsed struct {
		Nodes []ConceptNode `json:"nodes"`
		Edges []struct {
			From     string `json:"from"`
			To       string `json:"to"`
			Relation string `json:"relation"`
			Evidence string `json:"evidence"`
		} `json:"edges"`
	}
	// A missing or null field is incomplete. An explicitly empty array may clear old data.
	if err := json.Unmarshal([]byte(stripCodeFence(content)), &parsed); err != nil ||
		parsed.Nodes == nil || parsed.Edges == nil || len(parsed.Nodes) > 64 || len(parsed.Edges) > 128 {
		return CourseGraph{}, ErrGraphProvider
	}
	g := CourseGraph{CourseID: courseID}
	nodeNames := make(map[string]string, len(parsed.Nodes))
	for _, n := range parsed.Nodes {
		key := CanonicalizeConcept(n.Name)
		if key == "" || nodeNames[key] != "" {
			return CourseGraph{}, ErrGraphProvider
		}
		name := strings.TrimSpace(n.Name)
		nodeNames[key] = name
		refs := make([]string, 0, len(n.SourceRefs))
		seenRef := make(map[string]bool)
		for _, ref := range append(localConcepts[key].SourceRefs, n.SourceRefs...) {
			if knownRefs[ref] && !seenRef[ref] {
				seenRef[ref] = true
				refs = append(refs, ref)
			}
		}
		summary := strings.TrimSpace(n.SummaryZh)
		if summary == "" {
			summary = localConcepts[key].SummaryZh
		}
		g.Nodes = append(g.Nodes, ConceptNode{Name: name, CanonicalKey: key, SummaryZh: summary, SourceRefs: refs})
	}
	edgeKeys := make(map[[3]string]bool)
	prerequisites := make(map[string][]string)
	for _, ed := range parsed.Edges {
		from, to := CanonicalizeConcept(ed.From), CanonicalizeConcept(ed.To)
		rel := strings.ToLower(strings.TrimSpace(ed.Relation))
		key := [3]string{from, to, rel}
		if nodeNames[from] == "" || nodeNames[to] == "" || from == to || edgeKeys[key] {
			return CourseGraph{}, ErrGraphProvider
		}
		switch rel {
		case "prerequisite":
			prerequisites[from] = append(prerequisites[from], to)
		case "extends", "applied_in", "contrasts":
		default:
			return CourseGraph{}, ErrGraphProvider
		}
		edgeKeys[key] = true
		g.Edges = append(g.Edges, ConceptEdge{
			FromName: nodeNames[from], ToName: nodeNames[to], Relation: rel,
			Evidence: strings.TrimSpace(ed.Evidence), Confidence: 0.85,
		})
	}
	visiting := make(map[string]bool)
	visited := make(map[string]bool)
	var hasCycle func(string) bool
	hasCycle = func(node string) bool {
		if visiting[node] {
			return true
		}
		if visited[node] {
			return false
		}
		visiting[node] = true
		for _, next := range prerequisites[node] {
			if hasCycle(next) {
				return true
			}
		}
		delete(visiting, node)
		visited[node] = true
		return false
	}
	for node := range prerequisites {
		if hasCycle(node) {
			return CourseGraph{}, ErrGraphProvider
		}
	}
	return g, nil
}

type graphRebuildSnapshot struct {
	sources repo.GraphSources
	nodes   string
	edges   string
}

func readGraphRebuildSnapshot(ctx context.Context, tx *sql.Tx, courseID string) (graphRebuildSnapshot, error) {
	sources, err := repo.ReadGraphSources(ctx, tx, courseID)
	if err != nil {
		return graphRebuildSnapshot{}, err
	}
	snapshot := graphRebuildSnapshot{sources: sources}
	err = tx.QueryRowContext(ctx, `SELECT
		(SELECT json_group_array(json_array(id, name, canonical_key, summary_zh, source_refs_json, updated_at))
		 FROM (SELECT * FROM concept_nodes WHERE course_id = ? ORDER BY id)),
		(SELECT json_group_array(json_array(id, from_node_id, to_node_id, relation, evidence, confidence))
		 FROM (SELECT * FROM concept_edges WHERE course_id = ? ORDER BY id))`, courseID, courseID).Scan(&snapshot.nodes, &snapshot.edges)
	return snapshot, err
}

func (e *Engine) replaceCourseGraph(ctx context.Context, graph CourseGraph, expected graphRebuildSnapshot, guard func(func() error) error) error {
	now := time.Now().UTC().Format(time.RFC3339)
	return e.store.WriteTxGuarded(ctx, func(tx *sql.Tx) error {
		current, err := readGraphRebuildSnapshot(ctx, tx, graph.CourseID)
		if err != nil {
			return err
		}
		if current.nodes != expected.nodes || current.edges != expected.edges || !reflect.DeepEqual(current.sources, expected.sources) {
			return ErrGraphSourcesChanged
		}
		rows, err := tx.QueryContext(ctx, `SELECT canonical_key, id FROM concept_nodes WHERE course_id = ?`, graph.CourseID)
		if err != nil {
			return err
		}
		defer rows.Close()
		oldIDs := make(map[string]string)
		for rows.Next() {
			var key, id string
			if err := rows.Scan(&key, &id); err != nil {
				return err
			}
			oldIDs[key] = id
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM concept_edges WHERE course_id = ?`, graph.CourseID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM concept_nodes WHERE course_id = ?`, graph.CourseID); err != nil {
			return err
		}
		ids := make(map[string]string, len(graph.Nodes))
		for _, n := range graph.Nodes {
			id := oldIDs[n.CanonicalKey]
			if id == "" {
				id = genRAGID()
			}
			refs, err := json.Marshal(n.SourceRefs)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO concept_nodes (id, course_id, name, canonical_key, summary_zh, source_refs_json, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, id, graph.CourseID, n.Name, n.CanonicalKey, n.SummaryZh, string(refs), now); err != nil {
				return err
			}
			ids[n.Name] = id
		}
		for _, ed := range graph.Edges {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO concept_edges (id, course_id, from_node_id, to_node_id, relation, evidence, confidence, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, genRAGID(), graph.CourseID, ids[ed.FromName], ids[ed.ToName], ed.Relation, ed.Evidence, ed.Confidence, now); err != nil {
				return err
			}
		}
		return nil
	}, guard)
}

func (e *Engine) GetCourseGraph(ctx context.Context, courseID string) (CourseGraph, error) {
	g := CourseGraph{CourseID: courseID, Nodes: []ConceptNode{}, Edges: []ConceptEdge{}}
	masteryList, err := e.repo.ListTopicMastery(ctx, courseID)
	if err != nil {
		return g, err
	}
	masteryKey, err := e.repo.MasteryTopicKeyForCourse(ctx, courseID, masteryList)
	if err != nil {
		return g, err
	}
	masteryMap := make(map[string]repo.TopicMastery, len(masteryList))
	for _, m := range masteryList {
		masteryMap[masteryKey(m.Topic)] = m
	}

	// Nodes and edges need the same SQLite snapshot while rebuilds replace both.
	tx, err := e.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return g, err
	}
	defer tx.Rollback()
	var found int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM courses WHERE id = ?`, courseID).Scan(&found); errors.Is(err, sql.ErrNoRows) {
		return g, repo.ErrNotFound
	} else if err != nil {
		return g, err
	}
	nodeNames := make(map[string]string)
	rows, err := tx.QueryContext(ctx, `
		SELECT id, course_id, name, canonical_key, summary_zh, source_refs_json, updated_at
		FROM concept_nodes WHERE course_id = ? ORDER BY name ASC`, courseID)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var n ConceptNode
		var refsJSON string
		if err := rows.Scan(&n.ID, &n.CourseID, &n.Name, &n.CanonicalKey, &n.SummaryZh, &refsJSON, &n.UpdatedAt); err != nil {
			return g, err
		}
		_ = json.Unmarshal([]byte(refsJSON), &n.SourceRefs)
		if n.SourceRefs == nil {
			n.SourceRefs = []string{}
		}
		if m, ok := masteryMap[masteryKey(n.Name)]; ok {
			score := m.MasteryScore
			n.MasteryScore = &score
			n.MasteryState = m.Status
		}
		nodeNames[n.ID] = n.Name
		g.Nodes = append(g.Nodes, n)
	}
	if err := rows.Err(); err != nil {
		return g, err
	}

	erows, err := tx.QueryContext(ctx, `
		SELECT id, course_id, from_node_id, to_node_id, relation, evidence, confidence
		FROM concept_edges WHERE course_id = ?
		AND NOT (relation = 'prerequisite' AND evidence = '根据课程资料出现顺序推测')
		ORDER BY confidence DESC`, courseID)
	if err != nil {
		return g, err
	}
	defer erows.Close()
	for erows.Next() {
		var ed ConceptEdge
		if err := erows.Scan(&ed.ID, &ed.CourseID, &ed.FromNodeID, &ed.ToNodeID, &ed.Relation, &ed.Evidence, &ed.Confidence); err != nil {
			return g, err
		}
		ed.FromName = nodeNames[ed.FromNodeID]
		ed.ToName = nodeNames[ed.ToNodeID]
		if ed.FromName != "" && ed.ToName != "" {
			g.Edges = append(g.Edges, ed)
		}
	}
	if err := erows.Err(); err != nil {
		return g, err
	}
	return g, tx.Commit()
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
		if ed.Relation == "prerequisite" {
			incoming[ed.ToNodeID] = append(incoming[ed.ToNodeID], ed)
		}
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
				edgeID:       ed.ID,
				fromNodeID:   ed.FromNodeID,
				toNodeID:     ed.ToNodeID,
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
