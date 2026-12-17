package mcp

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

type CanvasBridge struct {
	store         *db.Store
	repo          *repo.Repository
	rag           *rag.Engine
	tracer        *trace.Tracer
	httpClient    *http.Client
	AllowTestHTTP bool // strictly false in production; only enabled in unit tests with httptest.Server
}

func NewCanvasBridge(store *db.Store, r *repo.Repository, ragEng *rag.Engine, tr *trace.Tracer) *CanvasBridge {
	return &CanvasBridge{
		store:      store,
		repo:       r,
		rag:        ragEng,
		tracer:     tr,
		httpClient: &http.Client{Timeout: 20 * time.Second},
	}
}

type CanvasStatus struct {
	Connected       bool              `json:"connected"`
	Mode            string            `json:"mode"` // demo | real
	BaseURL         string            `json:"base_url"`
	HasToken        bool              `json:"has_token"`
	LastSyncAt      string            `json:"last_sync_at"`
	LastSyncSummary *CanvasSyncReport `json:"last_sync_summary,omitempty"`
}

type CanvasSyncReport struct {
	Mode            string   `json:"mode"`
	BaseURL         string   `json:"base_url"`
	CoursesSynced   int      `json:"courses_synced"`
	SlidesImported  int      `json:"slides_imported"`
	AssignmentsSync int      `json:"assignments_synced"`
	GraphEdgesAdded int      `json:"graph_edges_added"`
	CourseIDs       []string `json:"course_ids"`
	Notes           []string `json:"notes"`
	TraceRunID      string   `json:"trace_run_id"`
}

func (c *CanvasBridge) GetStatus(ctx context.Context, hasToken bool, configuredBaseURL string) CanvasStatus {
	st := CanvasStatus{Mode: "demo", BaseURL: configuredBaseURL, HasToken: hasToken}
	var baseURL, mode, lastSync, summaryJSON string
	err := c.store.DB().QueryRowContext(ctx, `
		SELECT base_url, mode, last_sync_at, sync_summary_json
		FROM canvas_connections WHERE id = 'default'`).Scan(&baseURL, &mode, &lastSync, &summaryJSON)
	if err == nil {
		st.Connected = lastSync != ""
		st.Mode = mode
		if baseURL != "" {
			st.BaseURL = baseURL
		}
		st.LastSyncAt = lastSync
		var rep CanvasSyncReport
		if json.Unmarshal([]byte(summaryJSON), &rep) == nil && rep.Mode != "" {
			st.LastSyncSummary = &rep
		}
	}
	return st
}

// ValidateCanvasURL enforces HTTPS-only and blocks SSRF targets (loopback/private/link-local IPs).
func (c *CanvasBridge) ValidateCanvasURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("Canvas 域名格式无效，请填写如 https://canvas.university.edu")
	}
	if !c.AllowTestHTTP {
		if u.Scheme != "https" {
			return "", fmt.Errorf("安全策略要求真实 Canvas 地址必须使用 HTTPS 协议")
		}
		host := strings.ToLower(u.Hostname())
		if host == "localhost" || strings.HasSuffix(host, ".local") {
			return "", fmt.Errorf("禁止将本地地址配置为 Canvas 远程域名")
		}
		if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			return "", fmt.Errorf("禁止访问内网或回环 IP 地址")
		}
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host, "/"), nil
}

func (c *CanvasBridge) Sync(ctx context.Context, mode, baseURL, token string) (CanvasSyncReport, error) {
	if mode != "real" {
		mode = "demo"
	}
	var ar *trace.ActiveRun
	if c.tracer != nil {
		ar = c.tracer.StartRun(ctx, "canvas_sync", "", "", fmt.Sprintf("canvas_sync mode=%s url=%s", mode, baseURL))
	}

	var rep CanvasSyncReport
	var err error
	if mode == "demo" {
		rep, err = c.syncDemoSandbox(ctx, ar)
	} else {
		rep, err = c.syncRealCanvas(ctx, ar, baseURL, token)
	}
	if err != nil {
		if ar != nil {
			ar.Finish(ctx, "error", err.Error())
		}
		return CanvasSyncReport{}, err
	}
	if ar != nil {
		ar.Finish(ctx, "ok", fmt.Sprintf("courses=%d assignments=%d slides=%d", rep.CoursesSynced, rep.AssignmentsSync, rep.SlidesImported))
		rep.TraceRunID = ar.ID()
	}

	now := time.Now().UTC().Format(time.RFC3339)
	summaryBytes, _ := json.Marshal(rep)
	_ = c.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO canvas_connections (id, base_url, mode, last_sync_at, sync_summary_json, updated_at)
			VALUES ('default', ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				base_url = excluded.base_url,
				mode = excluded.mode,
				last_sync_at = excluded.last_sync_at,
				sync_summary_json = excluded.sync_summary_json,
				updated_at = excluded.updated_at`,
			rep.BaseURL, rep.Mode, now, string(summaryBytes), now)
		return err
	})
	return rep, nil
}

func (c *CanvasBridge) syncDemoSandbox(ctx context.Context, ar *trace.ActiveRun) (CanvasSyncReport, error) {
	sp := ar.StartSpan("tool", "canvas_mcp_demo_fetch", "", map[string]string{"mode": "demo"})
	rep := CanvasSyncReport{
		Mode:      "demo",
		BaseURL:   "sandbox://canvas-demo.lecturelens.local",
		CourseIDs: []string{},
		Notes:     []string{"已从内置模拟 Canvas MCP 沙盒完成只读同步（含 STEM/CS 与商科定量示例课程、讲义、作业 DDL 与知识图谱）。"},
	}

	type demoSpec struct {
		canvasID   string
		code       string
		title      string
		term       string
		skillID    string
		syllabus   string
		slideTitle string
		pages      []repo.DocumentPage
		examItems  []repo.ExamItem
		edges      [][3]string
	}
	specs := []demoSpec{
		{
			canvasID:   "demo-cs320",
			code:       "CS 320",
			title:      "Algorithms & Complexity (Canvas Demo)",
			term:       "Fall 2026",
			skillID:    "cs-algorithms-systems",
			syllabus:   "Midterm 35% (Recurrence, DP, Greedy), Homework 25%, Final 40% (Graph Shortest Paths, NP-Completeness). Strict O(V log V) constraint on Dijkstra.",
			slideTitle: "Week5_Dynamic_Programming_and_Dijkstra.pdf",
			pages: []repo.DocumentPage{
				{PageNo: 1, RawText: "Dynamic Programming: optimal substructure and overlapping subproblems. Define state dp[i] and base cases before recurrence.", Keywords: []string{"Dynamic Programming", "Optimal Substructure", "Bellman Equation"}},
				{PageNo: 2, RawText: "Dijkstra shortest path algorithm requires non-negative edge weights; using a binary heap gives O((V + E) log V) time complexity.", Keywords: []string{"Dijkstra", "Shortest Path", "Priority Queue"}},
				{PageNo: 3, RawText: "Bellman-Ford handles negative edge weights in O(VE) and detects negative cycles on the V-th relaxation pass.", Keywords: []string{"Bellman-Ford", "Negative Cycle"}},
			},
			examItems: []repo.ExamItem{
				{QuestionNo: "HW3-Q1", TopicTags: []string{"Dynamic Programming", "Optimal Substructure"}, QuestionType: "algorithm_design", WeightScore: 2.0, ExtractedStem: "Design an O(nW) knapsack DP recurrence and prove loop invariant.", SourceRef: "[Canvas HW3 · Due Oct 24 · 25 pts]"},
				{QuestionNo: "Midterm-Q2", TopicTags: []string{"Dijkstra", "Shortest Path"}, QuestionType: "proof", WeightScore: 3.0, ExtractedStem: "Give a counterexample where Dijkstra fails with a negative edge weight.", SourceRef: "[Canvas Past Midterm · 30 pts]"},
			},
			edges: [][3]string{
				{"Priority Queue", "Dijkstra", "Binary heap yields O((V+E) log V)"},
				{"Optimal Substructure", "Dynamic Programming", "Core prerequisite for DP recurrence"},
				{"Dijkstra", "Bellman-Ford", "Generalizes shortest path to negative edges"},
				{"Hessian Matrix", "Convex Optimization", "Positive definite Hessian guarantees local min is global min"},
			},
		},
		{
			canvasID:   "demo-fin401",
			code:       "FIN 401",
			title:      "Quantitative Derivatives & Pricing (Canvas Demo)",
			term:       "Fall 2026",
			skillID:    "quant-finance-econometrics",
			syllabus:   "Problem Sets 30%, Midterm 30% (No-Arbitrage & Binomial Trees), Final 40% (Black-Scholes-Merton, Greeks, Delta Hedging). Keep 4 significant digits.",
			slideTitle: "Lecture6_Black_Scholes_and_Greeks.pdf",
			pages: []repo.DocumentPage{
				{PageNo: 1, RawText: "No-Arbitrage Replication: risk-neutral probability q = (e^(r*dt) - d) / (u - d) prices derivatives via Binomial Tree Backward Induction.", Keywords: []string{"No-Arbitrage", "Risk-Neutral Pricing", "Binomial Tree Backward Induction"}},
				{PageNo: 2, RawText: "Black-Scholes-Merton PDE: C = S0*N(d1) - K*e^(-rT)*N(d2). Portfolio risk uses Covariance Matrix PSD and Markowitz Efficient Frontier.", Keywords: []string{"Black-Scholes", "Delta Hedging", "Covariance Matrix PSD"}},
			},
			examItems: []repo.ExamItem{
				{QuestionNo: "PS4-Q1", TopicTags: []string{"Black-Scholes", "Delta Hedging", "Covariance Matrix PSD"}, QuestionType: "quantitative_calculation", WeightScore: 2.5, ExtractedStem: "Compute European call price and Delta given S0=100, K=100, r=5%, sigma=20%, T=1.", SourceRef: "[Canvas PS4 · Due Nov 02 · 20 pts]"},
				{QuestionNo: "Midterm-Q3", TopicTags: []string{"No-Arbitrage", "Binomial Tree Backward Induction"}, QuestionType: "derivation", WeightScore: 3.0, ExtractedStem: "Price a 2-step American put via Binomial Tree Backward Induction under risk-neutral measure.", SourceRef: "[Canvas Past Midterm · 25 pts]"},
			},
			edges: [][3]string{
				{"No-Arbitrage", "Risk-Neutral Pricing", "Replicating portfolio implies martingale measure"},
				{"Binomial Tree Backward Induction", "Black-Scholes", "Continuous-time limit of multi-step binomial tree"},
				{"Black-Scholes", "Delta Hedging", "Partial derivative dC/dS yields hedge ratio"},
				{"Covariance Matrix PSD", "Efficient Frontier", "Positive semi-definite covariance ensures valid portfolio variance"},
			},
		},
		{
			canvasID:   "demo-math240",
			code:       "MATH 240",
			title:      "Linear Algebra & Optimization (Canvas Demo)",
			term:       "Fall 2026",
			skillID:    "math-proof-calculus",
			syllabus:   "Weekly Proofs 25%, Midterm 35% (Eigenvalues, Spectral Theorem), Final 40% (SVD, Lagrange Multipliers & KKT Convexity).",
			slideTitle: "Week4_Spectral_Theorem_and_Lagrange.pdf",
			pages: []repo.DocumentPage{
				{PageNo: 1, RawText: "Spectral Decomposition: every real symmetric matrix A = Q*Lambda*Q^T has real eigenvalues and orthogonal eigenvectors; A is Positive Definite iff all eigenvalues > 0.", Keywords: []string{"Spectral Decomposition", "Eigenvalues", "Positive Definite"}},
				{PageNo: 2, RawText: "Lagrange Multipliers & KKT Conditions solve constrained optimization problems subject to equality and inequality constraints.", Keywords: []string{"Lagrange Multipliers", "KKT Conditions", "Convex Optimization"}},
			},
			examItems: []repo.ExamItem{
				{QuestionNo: "HW4-Q2", TopicTags: []string{"Spectral Decomposition", "Eigenvalues"}, QuestionType: "proof", WeightScore: 3.0, ExtractedStem: "Prove that all eigenvalues of a symmetric positive definite matrix are strictly positive.", SourceRef: "[Canvas HW4 · Due Oct 28 · 30 pts]"},
				{QuestionNo: "Final-Q1", TopicTags: []string{"Lagrange Multipliers", "Convex Optimization"}, QuestionType: "derivation", WeightScore: 2.5, ExtractedStem: "Use Lagrange multipliers to minimize x^T Sigma x subject to w^T 1 = 1.", SourceRef: "[Canvas Past Final · 35 pts]"},
			},
			edges: [][3]string{
				{"Eigenvalues", "Spectral Decomposition", "Orthogonal diagonalization of symmetric matrices"},
				{"Spectral Decomposition", "Positive Definite", "Sign of eigenvalues determines quadratic form convexity"},
				{"Lagrange Multipliers", "Convex Optimization", "Necessary and sufficient optimality under convexity"},
			},
		},
	}

	for _, ds := range specs {
		course, err := c.findOrCreateCanvasCourse(ctx, ds.canvasID, ds.code, ds.title, ds.term, ds.skillID, ds.syllabus)
		if err != nil {
			continue
		}
		rep.CoursesSynced++
		rep.CourseIDs = append(rep.CourseIDs, course.ID)

		sha := shaHex(ds.canvasID + ":" + ds.slideTitle)
		doc, found, _ := c.repo.FindDocumentBySHA256(ctx, course.ID, "slides", sha)
		if !found {
			doc, _, err = c.repo.CreateDocumentWithPages(ctx, repo.Document{
				CourseID: course.ID, DocType: "slides", Title: ds.slideTitle, YearTerm: ds.term,
				FilePath: "canvas://" + ds.canvasID + "/" + ds.slideTitle, SHA256: sha, ParseStatus: "ready",
			}, ds.pages)
			if err == nil {
				rep.SlidesImported += len(ds.pages)
			}
		}
		if doc.ID != "" {
			if saved, err := c.repo.ReplaceDocumentExamItems(ctx, course.ID, doc.ID, ds.examItems); err == nil {
				rep.AssignmentsSync += len(saved)
			}
		}
		if c.rag != nil {
			for _, ed := range ds.edges {
				if err := c.rag.UpsertConceptEdge(ctx, course.ID, ed[0], ed[1], "prerequisite", ed[2], 0.92); err == nil {
					rep.GraphEdgesAdded++
				}
			}
		}
	}

	sp.End(ctx, "ok", map[string]int{"courses": rep.CoursesSynced, "assignments": rep.AssignmentsSync}, 0)
	return rep, nil
}

func (c *CanvasBridge) syncRealCanvas(ctx context.Context, ar *trace.ActiveRun, rawBaseURL, token string) (CanvasSyncReport, error) {
	if strings.TrimSpace(token) == "" {
		return CanvasSyncReport{}, errors.New("尚未配置 Canvas Personal Access Token，请先在设置中保存或切换「内置 Demo Canvas 沙盒」体验。")
	}
	baseURL, err := c.ValidateCanvasURL(rawBaseURL)
	if err != nil {
		return CanvasSyncReport{}, err
	}

	rep := CanvasSyncReport{Mode: "real", BaseURL: baseURL, CourseIDs: []string{}, Notes: []string{}}
	sp := ar.StartSpan("tool", "canvas_rest_list_courses", "", map[string]string{"base_url": baseURL})
	var remoteCourses []struct {
		ID           any    `json:"id"`
		CourseCode   string `json:"course_code"`
		Name         string `json:"name"`
		SyllabusBody string `json:"syllabus_body"`
	}
	if err := c.canvasGetJSON(ctx, baseURL+"/api/v1/courses?enrollment_state=active&include[]=syllabus_body&per_page=20", token, &remoteCourses); err != nil {
		sp.End(ctx, "error", map[string]string{"error": err.Error()}, 0)
		return CanvasSyncReport{}, err
	}
	sp.End(ctx, "ok", map[string]int{"remote_courses": len(remoteCourses)}, 0)

	for _, rc := range remoteCourses {
		name := strings.TrimSpace(rc.Name)
		if name == "" {
			continue
		}
		code := strings.TrimSpace(rc.CourseCode)
		if code == "" {
			code = fmt.Sprintf("CANVAS-%v", rc.ID)
		}
		cidStr := fmt.Sprintf("%v", rc.ID)
		skillID := inferSkillForCourse(code + " " + name)
		syllabus := stripHTML(rc.SyllabusBody)
		if len([]rune(syllabus)) > 500 {
			syllabus = string([]rune(syllabus)[:500]) + "…"
		}
		course, err := c.findOrCreateCanvasCourse(ctx, cidStr, code, name, "Canvas", skillID, syllabus)
		if err != nil {
			continue
		}
		rep.CoursesSynced++
		rep.CourseIDs = append(rep.CourseIDs, course.ID)

		// Read-only fetch of assignments (DDLs & point weights -> exam_items).
		var assignments []struct {
			ID             any     `json:"id"`
			Name           string  `json:"name"`
			DueAt          string  `json:"due_at"`
			PointsPossible float64 `json:"points_possible"`
			Description    string  `json:"description"`
		}
		aSpan := ar.StartSpan("tool", "canvas_rest_assignments", "", map[string]string{"canvas_course_id": cidStr})
		if err := c.canvasGetJSON(ctx, fmt.Sprintf("%s/api/v1/courses/%s/assignments?per_page=30", baseURL, url.PathEscape(cidStr)), token, &assignments); err == nil && len(assignments) > 0 {
			sha := shaHex("canvas-assignments:" + cidStr)
			doc, found, _ := c.repo.FindDocumentBySHA256(ctx, course.ID, "homework", sha)
			if !found {
				pages := make([]repo.DocumentPage, 0, len(assignments))
				for i, a := range assignments {
					desc := stripHTML(a.Description)
					pages = append(pages, repo.DocumentPage{
						PageNo:  i + 1,
						RawText: fmt.Sprintf("%s (Due: %s, Points: %.0f)\n%s", a.Name, a.DueAt, a.PointsPossible, desc),
					})
				}
				doc, _, _ = c.repo.CreateDocumentWithPages(ctx, repo.Document{
					CourseID: course.ID, DocType: "homework", Title: code + " Canvas Assignments",
					FilePath: baseURL + "/courses/" + cidStr + "/assignments", SHA256: sha, ParseStatus: "ready",
				}, pages)
			}
			if doc.ID != "" {
				items := make([]repo.ExamItem, 0, len(assignments))
				for i, a := range assignments {
					w := 1.5
					if a.PointsPossible >= 50 {
						w = 3.0
					}
					ref := fmt.Sprintf("[Canvas · %s]", a.Name)
					if a.DueAt != "" {
						ref = fmt.Sprintf("[Canvas · %s · Due %s]", a.Name, a.DueAt[:min(10, len(a.DueAt))])
					}
					items = append(items, repo.ExamItem{
						QuestionNo:    fmt.Sprintf("A%d", i+1),
						TopicTags:     []string{a.Name},
						QuestionType:  "canvas_assignment",
						WeightScore:   w,
						ExtractedStem: a.Name + " — " + firstLineHTML(a.Description, 220),
						SourceRef:     ref,
					})
				}
				if saved, err := c.repo.ReplaceDocumentExamItems(ctx, course.ID, doc.ID, items); err == nil {
					rep.AssignmentsSync += len(saved)
				}
			}
			aSpan.End(ctx, "ok", map[string]int{"assignments": len(assignments)}, 0)
		} else {
			aSpan.End(ctx, "skipped", map[string]string{"note": "no_assignments_or_restricted"}, 0)
		}
	}
	rep.Notes = append(rep.Notes, fmt.Sprintf("已完成 Canvas 只读同步：%d 门课程，%d 项作业/DDL。", rep.CoursesSynced, rep.AssignmentsSync))
	return rep, nil
}

func (c *CanvasBridge) canvasGetJSON(ctx context.Context, endpoint, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("无法连接 Canvas 服务器：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("Canvas Token 无效或缺少只读权限（HTTP %d）", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Canvas 接口返回 HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(out)
}

func (c *CanvasBridge) findOrCreateCanvasCourse(ctx context.Context, canvasID, code, title, term, skillID, syllabus string) (repo.Course, error) {
	existing, _ := c.repo.ListCourses(ctx)
	for _, cur := range existing {
		if cur.CanvasCourseID == canvasID && canvasID != "" {
			_ = c.repo.UpdateCourseCanvasMeta(ctx, cur.ID, canvasID, syllabus)
			return c.repo.GetCourse(ctx, cur.ID)
		}
	}
	created, err := c.repo.CreateCourseWithSkill(ctx, code, title, term, skillID)
	if err != nil {
		return repo.Course{}, err
	}
	_ = c.repo.UpdateCourseCanvasMeta(ctx, created.ID, canvasID, syllabus)
	return c.repo.GetCourse(ctx, created.ID)
}

func inferSkillForCourse(text string) string {
	l := strings.ToLower(text)
	switch {
	case strings.Contains(l, "cs") || strings.Contains(l, "algo") || strings.Contains(l, "system") || strings.Contains(l, "comp") || strings.Contains(l, "machine learning"):
		return "cs-algorithms-systems"
	case strings.Contains(l, "fin") || strings.Contains(l, "econ") || strings.Contains(l, "quant") || strings.Contains(l, "deriv") || strings.Contains(l, "acct"):
		return "quant-finance-econometrics"
	case strings.Contains(l, "math") || strings.Contains(l, "stat") || strings.Contains(l, "calc") || strings.Contains(l, "prob") || strings.Contains(l, "linear"):
		return "math-proof-calculus"
	default:
		return "general-academic"
	}
}

var reHTMLTags = regexp.MustCompile(`<[^>]+>`)

func stripHTML(s string) string {
	clean := reHTMLTags.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(clean), " ")
}

func firstLineHTML(s string, maxChars int) string {
	clean := stripHTML(s)
	r := []rune(clean)
	if len(r) <= maxChars {
		return clean
	}
	return string(r[:maxChars]) + "…"
}

func shaHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
