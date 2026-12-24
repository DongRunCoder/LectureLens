package crosscourse

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

type NotationItem struct {
	CourseCode    string `json:"course_code"`
	LocalTerm     string `json:"local_term"`
	PerspectiveZh string `json:"perspective_zh"`
}

type ClusterMember struct {
	ID             string   `json:"id"`
	ClusterID      string   `json:"cluster_id"`
	CourseID       string   `json:"course_id"`
	CourseCode     string   `json:"course_code"`
	CourseTitle    string   `json:"course_title"`
	ConceptNodeID  string   `json:"concept_node_id,omitempty"`
	LocalName      string   `json:"local_name"`
	ExamWeight     float64  `json:"exam_weight"`
	MasteryScore   float64  `json:"mastery_score"`
	MasteryStatus  string   `json:"mastery_status"`
	DueForReview   bool     `json:"due_for_review"`
	Retrievability float64  `json:"retrievability"`
	Similarity     float64  `json:"similarity"`
	SourceRefs     []string `json:"source_refs"`
}

type SharedCluster struct {
	ID              string          `json:"id"`
	CanonicalName   string          `json:"canonical_name"`
	EssenceZh       string          `json:"essence_zh"`
	BridgeType      string          `json:"bridge_type"` // exact_same | application_of | prerequisite_for
	CourseCount     int             `json:"course_count"`
	ROIScore        float64         `json:"roi_score"` // 0..100
	TotalExamWeight float64         `json:"total_exam_weight"`
	UnlockCount     int             `json:"unlock_count"`
	TransferReady   bool            `json:"transfer_ready"`
	NotationMap     []NotationItem  `json:"notation_map"`
	TransferTipZh   string          `json:"transfer_tip_zh"`
	Members         []ClusterMember `json:"members"`
	TransferHints   []TransferHint  `json:"transfer_hints"`
	UpdatedAt       string          `json:"updated_at"`
}

type AnalyzeOptions struct {
	CourseIDs        []string
	DeepSeekKey      string
	EmbeddingKey     string
	EmbeddingBaseURL string
	EmbeddingModel   string
}

type AnalyzeReport struct {
	llm.Fallback
	Clusters            []SharedCluster `json:"clusters"`
	TransferShortcuts   []SharedCluster `json:"transfer_shortcuts"`
	Persisted           bool            `json:"persisted"`
	ScannedCourses      int             `json:"scanned_courses"`
	ScannedConcepts     int             `json:"scanned_concepts"`
	UsedSemanticVectors bool            `json:"used_semantic_vectors"`
	TraceRunID          string          `json:"trace_run_id"`
}

type Analyzer struct {
	store    *db.Store
	repo     *repo.Repository
	rag      *rag.Engine
	deepseek *llm.DeepSeekClient
	embedder *rag.EmbeddingClient
	tracer   *trace.Tracer
}

func NewAnalyzer(store *db.Store, r *repo.Repository, ragEng *rag.Engine, ds *llm.DeepSeekClient, tr *trace.Tracer) *Analyzer {
	embedder := rag.NewEmbeddingClient(r)
	if ragEng != nil {
		embedder = ragEng.Embedder()
	}
	return &Analyzer{
		store:    store,
		repo:     r,
		rag:      ragEng,
		deepseek: ds,
		embedder: embedder,
		tracer:   tr,
	}
}

type canonicalFamily struct {
	name      string
	essenceZh string
	keywords  []string
}

// Built-in L1 STEM/CS/Quant canonical concept families bridging notation & terminology across courses.
var stemConceptFamilies = []canonicalFamily{
	{
		name:      "Eigenvalues, PCA, SVD & Covariance Spectrum",
		essenceZh: "对称矩阵的特征值与奇异值分解（SVD）决定了二次型曲率（优化凹凸性）、主成分降维方向（PCA）以及资产协方差矩阵的风险主轴。",
		keywords:  []string{"eigenvalue", "eigenvector", "spectral", "hessian", "positive definite", "psd", "pca", "principal component", "svd", "singular value", "dimensional reduction", "dimensionality reduction", "covariance matrix", "特征值", "海森矩阵", "协方差矩阵", "主成分", "奇异值"},
	},
	{
		name:      "Dynamic Programming & Backward Induction",
		essenceZh: "最优子结构 + 贝尔曼递推：CS/强化学习中是状态价值与 Bellman 最优方程递推，定量金融中则是二叉树期权定价的逆向无套利折现（Backward Induction）。",
		keywords:  []string{"dynamic programming", "bellman", "optimal substructure", "backward induction", "binomial tree", "memoization", "knapsack", "finite-horizon dp", "动态规划", "贝尔曼", "二叉树"},
	},
	{
		name:      "Constrained Optimization, Lagrange, KKT & SVM",
		essenceZh: "在约束条件下求解极值：优化的拉格朗日乘子与 KKT 互补松弛条件，直接支撑机器学习 SVM 最大间隔对偶、强化学习策略优化以及金融投资组合有效前沿。",
		keywords:  []string{"lagrange", "kkt", "convex optimization", "gradient descent", "policy gradient", "svm", "support vector", "soft-margin", "hard-margin", "max-margin", "efficient frontier", "markowitz", "constrained optimization", "stochastic optimal control", "拉格朗日", "凸优化", "支持向量机", "有效前沿"},
	},
	{
		name:      "Bayes Rule, Parameter Estimation (MLE/MAP) & Conditional Expectation",
		essenceZh: "利用数据与先验更新条件概率与期望：机器学习中的 Bayes 规则、MLE/MAP/BPE 参数估计与条件期望，在强化学习（MDP 期望回报）与定量金融（鞅与风险中性测度）中一脉相承。",
		keywords:  []string{"bayes", "bayesian", "posterior", "likelihood", "mle", "map", "maximum likelihood", "inverse gamma", "conditional expectation", "conditional probability", "martingale", "risk-neutral", "no-arbitrage", "expected return", "贝叶斯", "似然", "后验", "条件期望", "风险中性", "无套利"},
	},
	{
		name:      "Normal Limit Theory, Brownian Motion & Black-Scholes",
		essenceZh: "独立增量累加趋于正态分布（CLT），连续时间极限即为布朗运动，进而由 Ito 引理推导出 Black-Scholes 期权定价 PDE。",
		keywords:  []string{"central limit theorem", "clt", "normal distribution", "brownian", "ito", "black-scholes", "delta hedging", "option pricing", "中心极限定理", "期权定价"},
	},
	{
		name:      "Linear Function Approximation, Least-Squares & Regularization",
		essenceZh: "最小二乘与线性特征逼近本质均为列空间投影与经验风险最小化：机器学习的 Ridge/MAP 正则化线性回归、计量经济 OLS 回归与强化学习的线性价值函数逼近共享同一线性代数求解底座。",
		keywords:  []string{"ols", "least squares", "least-squares", "regression", "function approximation", "linear value function", "feature representation", "orthogonal projection", "heteroskedasticity", "endogeneity", "instrumental variable", "ridge", "lasso", "regularization", "regularisation", "empirical risk", "最小二乘", "线性回归", "函数逼近", "正则化", "岭回归", "异方差", "内生性"},
	},
	{
		name:      "Matrix Factorization, SVD & Rank",
		essenceZh: "矩阵秩、行列式与低秩矩阵分解是求解线性方程组、数值稳定性与伪逆计算的核心底座。",
		keywords:  []string{"determinant", "matrix inverse", "rank", "lu decomposition", "linear algebra", "行列式", "矩阵求逆"},
	},
	{
		name:      "Graph Shortest Paths & Markov Transitions",
		essenceZh: "带权图松弛（Dijkstra / Bellman-Ford / Label Correcting）与状态转移矩阵（Markov Chain / MDP）共享图结构与迭代收敛分析范式。",
		keywords:  []string{"dijkstra", "bellman-ford", "shortest path", "label correcting", "priority queue", "markov", "graph", "最短路径", "马尔可夫"},
	},
	{
		name:      "Asymptotic Complexity & Recurrence Analysis",
		essenceZh: "通过递推式与主定理分析算法时间/空间上下界及均摊复杂度。",
		keywords:  []string{"big-o", "time complexity", "amortized", "recurrence", "master theorem", "复杂度", "递推"},
	},
	{
		name:      "Discounted Cash Flow, NPV & Put-Call Parity",
		essenceZh: "货币时间价值与无套利现金流复制：将未来确定或风险中性现金流按无风险利率/WACC 折现至现值。",
		keywords:  []string{"npv", "irr", "dcf", "wacc", "present value", "put-call parity", "净现值", "平价"},
	},
}

var genericCrossCourseNoise = map[string]bool{
	"learning": true, "prediction": true, "method": true, "methods": true, "model": true,
	"models": true, "algorithm": true, "algorithms": true, "principles": true, "practice": true,
	"learning principles": true, "dong guan": true, "dongguan": true, "overview": true,
	"introduction": true, "summary": true, "basics": true, "course": true, "lecture": true,
	"objective function": true, "data": true, "analysis": true, "theory": true,
}

type harvestedConcept struct {
	course         repo.Course
	nodeID         string
	localName      string
	summary        string
	examWeight     float64
	masteryScore   float64
	masteryStatus  string
	dueForReview   bool
	retrievability float64
	difficulty     float64
	lapses         int
	unlockOut      int
	sourceRefs     []string
}

func (a *Analyzer) Analyze(ctx context.Context, opts AnalyzeOptions) (AnalyzeReport, error) {
	return a.analyze(ctx, opts, true)
}

func (a *Analyzer) analyze(ctx context.Context, opts AnalyzeOptions, explicitScan bool) (AnalyzeReport, error) {
	var ar *trace.ActiveRun
	if explicitScan && a.tracer != nil {
		ar = a.tracer.StartRun(ctx, "cross_course_roi", "", "", "analyze_cross_course_shared_knowledge")
		ctx = ar.Context(ctx)
	}

	allCourses, err := a.repo.ListCourses(ctx)
	if err != nil {
		if ar != nil {
			ar.Finish(ctx, "error", err.Error())
		}
		return AnalyzeReport{}, err
	}
	filterSet := make(map[string]bool, len(opts.CourseIDs))
	for _, id := range opts.CourseIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			ar.Finish(ctx, "error", "empty course in analysis scope")
			return AnalyzeReport{}, repo.ErrInvalidInput
		}
		filterSet[id] = true
	}
	courses := make([]repo.Course, 0, len(allCourses))
	for _, c := range allCourses {
		if len(filterSet) == 0 || filterSet[c.ID] {
			courses = append(courses, c)
		}
	}
	if len(filterSet) > 0 && len(courses) != len(filterSet) {
		ar.Finish(ctx, "error", "course selection no longer exists")
		return AnalyzeReport{}, repo.ErrNotFound
	}

	harvestSpan := ar.StartSpan("retrieval", "harvest_multi_course_concepts", "", map[string]int{"courses": len(courses)})
	harvested, err := a.harvestConcepts(ctx, courses)
	if err != nil {
		harvestSpan.End(ctx, "error", nil, 0)
		ar.Finish(ctx, "error", err.Error())
		return AnalyzeReport{}, err
	}
	harvestSpan.End(ctx, "ok", map[string]int{"concepts": len(harvested)}, 0)

	// L1 + L2 Clustering: group concepts from >=2 distinct courses.
	type bucket struct {
		canonicalName string
		essenceZh     string
		members       []harvestedConcept
		similarities  map[int]float64
		courseSeen    map[string]bool
	}
	buckets := make([]*bucket, 0)
	byFamily := make(map[string]*bucket)
	unmatched := make([]harvestedConcept, 0)

	addToBucket := func(b *bucket, hc harvestedConcept, sim float64) {
		for _, existing := range b.members {
			if existing.course.ID == hc.course.ID && strings.EqualFold(existing.localName, hc.localName) {
				return
			}
		}
		idx := len(b.members)
		b.members = append(b.members, hc)
		b.similarities[idx] = sim
		b.courseSeen[hc.course.ID] = true
	}

	// Tier 1: Built-in STEM/CS/Quant canonical family matching + exact normalized key matching.
	for _, hc := range harvested {
		if fam, ok := matchSTEMFamily(hc.localName + " " + hc.summary); ok {
			b, exists := byFamily[fam.name]
			if !exists {
				b = &bucket{canonicalName: fam.name, essenceZh: fam.essenceZh, similarities: map[int]float64{}, courseSeen: map[string]bool{}}
				byFamily[fam.name] = b
				buckets = append(buckets, b)
			}
			addToBucket(b, hc, 0.94)
			continue
		}
		key := rag.CanonicalizeConcept(hc.localName)
		if key == "" {
			continue
		}
		if b, exists := byFamily["exact:"+key]; exists {
			addToBucket(b, hc, 1.0)
		} else {
			b = &bucket{canonicalName: hc.localName, similarities: map[int]float64{}, courseSeen: map[string]bool{}}
			byFamily["exact:"+key] = b
			addToBucket(b, hc, 1.0)
			buckets = append(buckets, b)
			unmatched = append(unmatched, hc)
		}
	}

	// Tier 2: Optional Cloud Embedding semantic clustering for non-exact cross-course pairs.
	var fallback llm.Fallback
	usedVectors := false
	if strings.TrimSpace(opts.EmbeddingKey) != "" && len(unmatched) >= 2 && len(unmatched) <= 60 {
		vecSpan := ar.StartSpan("retrieval", "cloud_embedding_concept_clustering", "", map[string]int{"candidates": len(unmatched)})
		texts := make([]string, len(unmatched))
		for i, u := range unmatched {
			texts[i] = strings.TrimSpace(u.localName + " " + u.summary)
		}
		embRes, err := a.embedder.EmbedTexts(ctx, opts.EmbeddingKey, opts.EmbeddingBaseURL, opts.EmbeddingModel, "", texts)
		if err == nil && len(embRes.Vectors) == len(unmatched) {
			usedVectors = true
			for i := 0; i < len(unmatched); i++ {
				for j := i + 1; j < len(unmatched); j++ {
					if unmatched[i].course.ID == unmatched[j].course.ID {
						continue
					}
					sim := rag.CosineSimilarity(embRes.Vectors[i], embRes.Vectors[j])
					if sim >= 0.78 {
						bKey := "exact:" + rag.CanonicalizeConcept(unmatched[i].localName)
						if b, ok := byFamily[bKey]; ok {
							addToBucket(b, unmatched[j], math.Round(sim*1000)/1000)
						}
					}
				}
			}
			vecSpan.End(ctx, "ok", map[string]any{"embedded": len(unmatched), "tokens": embRes.PromptTokens}, embRes.PromptTokens)
		} else {
			fallback = llm.Failed(err)
			vecSpan.End(ctx, "skipped", map[string]string{"reason": "embedding_unavailable"}, 0)
		}
	}

	// Compute Study ROI score for every cluster spanning >= 2 distinct courses!
	rawClusters := make([]SharedCluster, 0)
	rawROIs := make([]float64, 0)
	now := time.Now().UTC().Format(time.RFC3339)

	for _, b := range buckets {
		if len(b.courseSeen) < 2 {
			continue
		}
		// Keep best representative member per course to avoid double-counting within the same course.
		bestPerCourse := make(map[string]harvestedConcept)
		simPerCourse := make(map[string]float64)
		for idx, m := range b.members {
			prev, exists := bestPerCourse[m.course.ID]
			if !exists || m.examWeight > prev.examWeight {
				bestPerCourse[m.course.ID] = m
				simPerCourse[m.course.ID] = b.similarities[idx]
			}
		}

		members := make([]ClusterMember, 0, len(bestPerCourse))
		notation := make([]NotationItem, 0, len(bestPerCourse))
		var leverage, totalWeight, sumDiff, sumLapses float64
		unlockSum := 0
		hasMastered, hasUnmastered := false, false
		var masteredCourse, weakCourse string

		for cid, m := range bestPerCourse {
			ew := m.examWeight
			if ew <= 0 {
				ew = 35.0 // reasonable baseline when exam items not yet extracted
			}
			gap := 1.0 - m.masteryScore
			if m.dueForReview {
				gap += 0.35 * (1.0 - m.retrievability)
			}
			if gap < 0.08 {
				gap = 0.08
			}
			leverage += ew * gap
			totalWeight += ew
			sumDiff += m.difficulty
			sumLapses += float64(m.lapses)
			unlockSum += m.unlockOut

			if m.masteryStatus == "mastered" && !m.dueForReview {
				hasMastered = true
				masteredCourse = m.course.Code + " (" + m.localName + ")"
			} else {
				hasUnmastered = true
				weakCourse = m.course.Code + " (" + m.localName + ")"
			}

			members = append(members, ClusterMember{
				ID:             genCCID(),
				CourseID:       cid,
				CourseCode:     m.course.Code,
				CourseTitle:    m.course.Title,
				ConceptNodeID:  m.nodeID,
				LocalName:      m.localName,
				ExamWeight:     math.Round(ew*10) / 10,
				MasteryScore:   math.Round(m.masteryScore*100) / 100,
				MasteryStatus:  m.masteryStatus,
				DueForReview:   m.dueForReview,
				Retrievability: m.retrievability,
				Similarity:     simPerCourse[cid],
				SourceRefs:     m.sourceRefs,
			})
			persp := m.summary
			if persp == "" {
				persp = fmt.Sprintf("在 %s 中作为「%s」出现（考点权重 %.0f%%）", m.course.Code, m.localName, ew)
			}
			notation = append(notation, NotationItem{
				CourseCode:    m.course.Code,
				LocalTerm:     m.localName,
				PerspectiveZh: persp,
			})
		}

		sort.Slice(members, func(i, j int) bool { return members[i].CourseCode < members[j].CourseCode })
		sort.Slice(notation, func(i, j int) bool { return notation[i].CourseCode < notation[j].CourseCode })

		courseCount := len(members)
		transferReady := hasMastered && hasUnmastered
		mCross := 1.0 + 0.45*float64(courseCount-1)
		mUnlock := 1.0 + 0.15*float64(min(5, unlockSum))
		avgDiff := sumDiff / float64(courseCount)
		if avgDiff <= 0 {
			avgDiff = 5.0
		}
		avgLapses := sumLapses / float64(courseCount)
		effort := math.Max(0.45, avgDiff/5.0+avgLapses*0.15)
		if transferReady {
			effort *= 0.60 // 40% transfer shortcut discount!
		}
		rawROI := (leverage * mCross * mUnlock) / effort

		essence := b.essenceZh
		if essence == "" {
			essence = fmt.Sprintf("该核心概念同时横跨 %d 门课程，一次吃透可同步覆盖多门课的高频推导与计算考点。", courseCount)
		}
		transferTip := fmt.Sprintf("学完本概念可一鱼多吃覆盖 %d 门课（合计权重 %.0f），并解锁 %d 个下游知识点。", courseCount, totalWeight, unlockSum)
		if transferReady {
			transferTip = fmt.Sprintf("🚀 以熟带生捷径：你已在 %s 掌握该内核！只需 2 分钟完成符号映射即可直接迁移攻克 %s。", masteredCourse, weakCourse)
		}

		cl := SharedCluster{
			ID:              genCCID(),
			CanonicalName:   b.canonicalName,
			EssenceZh:       essence,
			BridgeType:      "exact_same",
			CourseCount:     courseCount,
			ROIScore:        rawROI,
			TotalExamWeight: math.Round(totalWeight*10) / 10,
			UnlockCount:     unlockSum,
			TransferReady:   transferReady,
			NotationMap:     notation,
			TransferTipZh:   transferTip,
			Members:         members,
			UpdatedAt:       now,
		}
		for i := range cl.Members {
			cl.Members[i].ClusterID = cl.ID
		}
		rawClusters = append(rawClusters, cl)
		rawROIs = append(rawROIs, rawROI)
	}

	// Normalize Study ROI cleanly to 0..100 while preserving ranking and distinguishing high-leverage items.
	maxROI := 1.0
	for _, rVal := range rawROIs {
		if rVal > maxROI {
			maxROI = rVal
		}
	}
	for i := range rawClusters {
		norm := (rawClusters[i].ROIScore / maxROI) * 96.0
		if rawClusters[i].TransferReady {
			norm = math.Min(100.0, norm+4.0)
		}
		rawClusters[i].ROIScore = math.Round(norm*10) / 10
	}
	sort.Slice(rawClusters, func(i, j int) bool {
		if rawClusters[i].ROIScore != rawClusters[j].ROIScore {
			return rawClusters[i].ROIScore > rawClusters[j].ROIScore
		}
		return rawClusters[i].CourseCount > rawClusters[j].CourseCount
	})

	// Tier 3: Optional DeepSeek semantic enrichment for top 5 clusters.
	if strings.TrimSpace(opts.DeepSeekKey) != "" && a.deepseek != nil && len(rawClusters) > 0 {
		if result := a.enrichTopClustersWithLLM(ctx, ar, rawClusters[:min(5, len(rawClusters))], opts.DeepSeekKey); result.Degraded {
			fallback = result
		}
	} else if len(rawClusters) > 0 && !fallback.Degraded {
		fallback = llm.LocalResult(true)
	}
	hints, err := readTransferHints(ctx, a.store.DB(), "")
	if err != nil {
		if ar != nil {
			ar.Finish(ctx, "error", err.Error())
		}
		return AnalyzeReport{}, err
	}
	for i := range rawClusters {
		rawClusters[i].TransferHints = hintsForMembers(rawClusters[i].Members, hints)
	}

	// Only an explicit scan with no course filter can replace the global snapshot.
	persisted := explicitScan && len(filterSet) == 0
	if persisted {
		if err := a.saveClusters(ctx, rawClusters); err != nil {
			ar.Finish(ctx, "error", err.Error())
			return AnalyzeReport{}, err
		}
	}

	shortcuts := make([]SharedCluster, 0)
	for _, cl := range rawClusters {
		if cl.TransferReady {
			shortcuts = append(shortcuts, cl)
		}
	}
	runID := ""
	if ar != nil {
		ar.Finish(ctx, "ok", fmt.Sprintf("courses=%d clusters=%d shortcuts=%d", len(courses), len(rawClusters), len(shortcuts)))
		runID = ar.ID()
	}
	return AnalyzeReport{
		Fallback: fallback, Clusters: rawClusters,
		TransferShortcuts:   shortcuts,
		Persisted:           persisted,
		ScannedCourses:      len(courses),
		ScannedConcepts:     len(harvested),
		UsedSemanticVectors: usedVectors,
		TraceRunID:          runID,
	}, nil
}

func (a *Analyzer) harvestConcepts(ctx context.Context, courses []repo.Course) ([]harvestedConcept, error) {
	examEng := exam.NewEngine(a.repo, nil)
	out := make([]harvestedConcept, 0)
	for _, c := range courses {
		hm, err := examEng.ComputeHeatmap(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		hmByKey := make(map[string]exam.HeatmapTopic)
		for _, t := range hm.Topics {
			hmByKey[rag.CanonicalizeConcept(t.Topic)] = t
		}
		masteryRows, err := a.repo.ListTopicMastery(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		mByKey := make(map[string]repo.TopicMastery)
		for _, m := range masteryRows {
			mByKey[rag.CanonicalizeConcept(m.Topic)] = m
		}

		// Outgoing DAG edge count per concept node (measures downstream concepts unlocked).
		unlockByNode := make(map[string]int)
		var graph rag.CourseGraph
		if a.rag != nil {
			graph, err = a.rag.GetCourseGraph(ctx, c.ID)
			if err != nil {
				return nil, err
			}
			for _, ed := range graph.Edges {
				if ed.Relation == "prerequisite" {
					unlockByNode[ed.FromNodeID]++
				}
			}
		}

		seen := map[string]bool{}
		push := func(name, nodeID, summary string, refs []string) {
			key := rag.CanonicalizeConcept(name)
			if key == "" || len(key) < 3 || genericCrossCourseNoise[key] || seen[key] {
				return
			}
			seen[key] = true
			hc := harvestedConcept{
				course:         c,
				nodeID:         nodeID,
				localName:      strings.TrimSpace(name),
				summary:        strings.TrimSpace(summary),
				examWeight:     40.0,
				masteryScore:   0.45,
				masteryStatus:  "learning",
				retrievability: 0.9,
				difficulty:     5.0,
				unlockOut:      unlockByNode[nodeID],
				sourceRefs:     refs,
			}
			if ht, ok := hmByKey[key]; ok {
				hc.examWeight = ht.ExamWeight
				hc.masteryScore = ht.MasteryScore
				hc.masteryStatus = ht.MasteryStatus
				hc.dueForReview = ht.DueForReview
				hc.retrievability = ht.Retrievability
				if len(hc.sourceRefs) == 0 {
					hc.sourceRefs = ht.SourceRefs
				}
			}
			if tm, ok := mByKey[key]; ok {
				hc.masteryScore = tm.MasteryScore
				hc.masteryStatus = tm.Status
				hc.dueForReview = tm.DueForReview
				hc.retrievability = tm.Retrievability
				hc.difficulty = tm.FSRSDifficulty
				hc.lapses = tm.FSRSLapses
			}
			if hc.sourceRefs == nil {
				hc.sourceRefs = []string{}
			}
			out = append(out, hc)
		}

		for _, n := range graph.Nodes {
			push(n.Name, n.ID, n.SummaryZh, n.SourceRefs)
		}
		for _, ht := range hm.Topics {
			push(ht.Topic, "", "", ht.SourceRefs)
		}
		glossary, err := a.repo.ListCourseGlossary(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		for _, g := range glossary {
			push(g.TermEn, "", strings.TrimSpace(g.TermZh+" "+g.Explanation), []string{"Glossary"})
		}
	}
	return out, nil
}

func (a *Analyzer) enrichTopClustersWithLLM(ctx context.Context, ar *trace.ActiveRun, clusters []SharedCluster, apiKey string) llm.Fallback {
	sp := ar.StartSpan("llm", "cross_course_notation_bridge", "", map[string]int{"clusters": len(clusters)})
	summaryIn := make([]map[string]any, 0, len(clusters))
	for _, cl := range clusters {
		terms := make([]map[string]string, 0, len(cl.Members))
		for _, m := range cl.Members {
			terms = append(terms, map[string]string{"course": m.CourseCode, "term": m.LocalName, "status": m.MasteryStatus})
		}
		summaryIn = append(summaryIn, map[string]any{"id": cl.ID, "name": cl.CanonicalName, "members": terms})
	}
	payload, _ := json.Marshal(summaryIn)
	temp := 0.2
	resp, err := a.deepseek.ChatComplete(ctx, apiKey, llm.ChatRequest{
		Model: "deepseek-chat", FeatureTag: "cross_course_bridge",
		Temperature: &temp, MaxTokens: 1600, JSONMode: true,
		Messages: []llm.ChatMessage{
			{
				Role: "system",
				Content: `For each cross-course STEM/CS/Quant concept cluster in passive JSON, synthesize its shared mathematical/algorithmic essence and how notation/perspective differs across courses.
Return strict JSON: {"bridges":[{"id":"...","bridge_type":"exact_same|application_of|prerequisite_for","essence_zh":"1-2 concise Chinese sentences","transfer_tip_zh":"1 actionable cross-course study shortcut in Chinese"}]}`,
			},
			{Role: "user", Content: string(payload)},
		},
	})
	if err != nil {
		failure := llm.Failed(err)
		sp.End(ctx, "error", map[string]string{"error": failure.DegradedReason}, 0)
		return failure
	}
	ar.AddUsage(resp.PromptTokens+resp.CompletionTokens, resp.CacheHitTokens, resp.EstimatedCost)
	var parsed struct {
		Bridges []struct {
			ID            string `json:"id"`
			BridgeType    string `json:"bridge_type"`
			EssenceZh     string `json:"essence_zh"`
			TransferTipZh string `json:"transfer_tip_zh"`
		} `json:"bridges"`
	}
	clean := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(resp.Content), "```json"), "```"), "```"))
	enriched := 0
	if json.Unmarshal([]byte(clean), &parsed) == nil {
		byID := map[string]int{}
		for i := range clusters {
			byID[clusters[i].ID] = i
		}
		for _, b := range parsed.Bridges {
			if idx, ok := byID[b.ID]; ok {
				if strings.TrimSpace(b.EssenceZh) != "" || strings.TrimSpace(b.TransferTipZh) != "" {
					enriched++
				}
				if b.BridgeType != "" {
					clusters[idx].BridgeType = b.BridgeType
				}
				if strings.TrimSpace(b.EssenceZh) != "" {
					clusters[idx].EssenceZh = strings.TrimSpace(b.EssenceZh)
				}
				if strings.TrimSpace(b.TransferTipZh) != "" {
					clusters[idx].TransferTipZh = strings.TrimSpace(b.TransferTipZh)
				}
			}
		}
	}
	if enriched == 0 {
		sp.End(ctx, "error", map[string]string{"error": "invalid_response"}, resp.PromptTokens+resp.CompletionTokens)
		return llm.Failed(nil)
	}
	sp.End(ctx, "ok", map[string]int{"enriched": enriched}, resp.PromptTokens+resp.CompletionTokens)
	return llm.Fallback{}
}

func (a *Analyzer) saveClusters(ctx context.Context, clusters []SharedCluster) error {
	return a.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM cross_course_members`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cross_course_clusters`); err != nil {
			return err
		}
		for _, cl := range clusters {
			notJSON, _ := json.Marshal(cl.NotationMap)
			trFlag := 0
			if cl.TransferReady {
				trFlag = 1
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO cross_course_clusters
				(id, canonical_name, essence_zh, bridge_type, course_count, roi_score, total_exam_weight, unlock_count, transfer_ready, notation_map_json, transfer_tip_zh, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				cl.ID, cl.CanonicalName, cl.EssenceZh, cl.BridgeType, cl.CourseCount, cl.ROIScore,
				cl.TotalExamWeight, cl.UnlockCount, trFlag, string(notJSON), cl.TransferTipZh, cl.UpdatedAt); err != nil {
				return err
			}
			for _, m := range cl.Members {
				refsJSON, _ := json.Marshal(m.SourceRefs)
				dueFlag := 0
				if m.DueForReview {
					dueFlag = 1
				}
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO cross_course_members
					(id, cluster_id, course_id, course_code, course_title, concept_node_id, local_name, exam_weight, mastery_score, mastery_status, due_for_review, retrievability, similarity, source_refs_json)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					m.ID, cl.ID, m.CourseID, m.CourseCode, m.CourseTitle, m.ConceptNodeID, m.LocalName,
					m.ExamWeight, m.MasteryScore, m.MasteryStatus, dueFlag, m.Retrievability, m.Similarity, string(refsJSON)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (a *Analyzer) ListClusters(ctx context.Context, limit int) ([]SharedCluster, error) {
	if limit <= 0 || limit > 50 {
		limit = 25
	}
	out, err := a.readClusterSnapshot(ctx, limit)
	if err != nil {
		return nil, err
	}
	masteryCache := map[string]map[string]repo.TopicMastery{}
	getLiveMastery := func(courseID, localName string) (repo.TopicMastery, bool) {
		byTopic, loaded := masteryCache[courseID]
		if !loaded {
			byTopic = map[string]repo.TopicMastery{}
			if rowsM, err := a.repo.ListTopicMastery(ctx, courseID); err == nil {
				for _, rm := range rowsM {
					byTopic[strings.ToLower(strings.TrimSpace(rm.Topic))] = rm
				}
			}
			masteryCache[courseID] = byTopic
		}
		m, ok := byTopic[strings.ToLower(strings.TrimSpace(localName))]
		return m, ok
	}

	for j := range out {
		cl := &out[j]
		hasMastered, hasUnmastered := false, false
		for i := range cl.Members {
			m := &cl.Members[i]
			if live, ok := getLiveMastery(m.CourseID, m.LocalName); ok {
				m.MasteryScore = math.Round(live.MasteryScore*100) / 100
				m.MasteryStatus = live.Status
				m.DueForReview = live.DueForReview
				m.Retrievability = live.Retrievability
			}
			if m.MasteryStatus == "mastered" && !m.DueForReview {
				hasMastered = true
			} else {
				hasUnmastered = true
			}
		}
		if len(cl.Members) >= 2 {
			cl.TransferReady = hasMastered && hasUnmastered
		}
	}
	return out, nil
}

func (a *Analyzer) readClusterSnapshot(ctx context.Context, limit int) ([]SharedCluster, error) {
	// Global scans replace headers and members together. Read both from the
	// same SQLite snapshot even if a scan commits while this request is active.
	tx, err := a.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	hints, err := readTransferHints(ctx, tx, "")
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, canonical_name, essence_zh, bridge_type, course_count, roi_score,
		       total_exam_weight, unlock_count, transfer_ready, notation_map_json, transfer_tip_zh, updated_at
		FROM cross_course_clusters ORDER BY roi_score DESC, course_count DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SharedCluster, 0)

	for rows.Next() {
		var cl SharedCluster
		var trFlag int
		var notJSON string
		if err := rows.Scan(
			&cl.ID, &cl.CanonicalName, &cl.EssenceZh, &cl.BridgeType, &cl.CourseCount, &cl.ROIScore,
			&cl.TotalExamWeight, &cl.UnlockCount, &trFlag, &notJSON, &cl.TransferTipZh, &cl.UpdatedAt,
		); err != nil {
			return nil, err
		}
		cl.TransferReady = trFlag != 0
		_ = json.Unmarshal([]byte(notJSON), &cl.NotationMap)
		if cl.NotationMap == nil {
			cl.NotationMap = []NotationItem{}
		}
		out = append(out, cl)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		cl := &out[i]
		cl.Members, err = loadClusterMembers(ctx, tx, cl.ID)
		if err != nil {
			return nil, err
		}
		cl.TransferHints = hintsForMembers(cl.Members, hints)
	}
	return out, tx.Commit()
}

func (a *Analyzer) ListHighROISummary(ctx context.Context, limit int) (any, error) {
	if limit <= 0 || limit > 50 {
		limit = 25
	}
	clusters, err := a.ListClusters(ctx, limit)
	if err != nil {
		return nil, err
	}
	persisted := len(clusters) > 0
	if !persisted {
		rep, err := a.analyze(ctx, AnalyzeOptions{}, false)
		if err != nil {
			return nil, err
		}
		clusters = rep.Clusters
		if len(clusters) > limit {
			clusters = clusters[:limit]
		}
	}
	return map[string]any{"clusters": clusters, "persisted": persisted}, nil
}

func (a *Analyzer) GetCluster(ctx context.Context, clusterID string) (SharedCluster, error) {
	all, err := a.ListClusters(ctx, 50)
	if err != nil {
		return SharedCluster{}, err
	}
	for _, cl := range all {
		if cl.ID == clusterID {
			return cl, nil
		}
	}
	return SharedCluster{}, repo.ErrNotFound
}

func loadClusterMembers(ctx context.Context, tx *sql.Tx, clusterID string) ([]ClusterMember, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, cluster_id, course_id, course_code, course_title, concept_node_id, local_name,
		       exam_weight, mastery_score, mastery_status, due_for_review, retrievability, similarity, source_refs_json
		FROM cross_course_members WHERE cluster_id = ? ORDER BY course_code ASC`, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ClusterMember, 0)
	for rows.Next() {
		var m ClusterMember
		var dueFlag int
		var refsJSON string
		if err := rows.Scan(
			&m.ID, &m.ClusterID, &m.CourseID, &m.CourseCode, &m.CourseTitle, &m.ConceptNodeID, &m.LocalName,
			&m.ExamWeight, &m.MasteryScore, &m.MasteryStatus, &dueFlag, &m.Retrievability, &m.Similarity, &refsJSON,
		); err != nil {
			return nil, err
		}
		m.DueForReview = dueFlag != 0
		_ = json.Unmarshal([]byte(refsJSON), &m.SourceRefs)
		if m.SourceRefs == nil {
			m.SourceRefs = []string{}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func matchSTEMFamily(text string) (canonicalFamily, bool) {
	lower := strings.ToLower(text)
	for _, fam := range stemConceptFamilies {
		for _, kw := range fam.keywords {
			if strings.Contains(lower, kw) {
				return fam, true
			}
		}
	}
	return canonicalFamily{}, false
}

func genCCID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
