package exam

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type HeatmapTopic struct {
	Topic              string   `json:"topic"`
	ExamWeight         float64  `json:"exam_weight"` // 0..100 (4D course importance)
	PastExamHits       int      `json:"past_exam_hits"`
	HomeworkHits       int      `json:"homework_hits"`
	LectureCueHits     int      `json:"lecture_cue_hits"`
	ConfusedHits       int      `json:"confused_hits"`
	MasteryScore       float64  `json:"mastery_score"`     // 0..1 (personal mastery)
	MasteryStatus      string   `json:"mastery_status"`    // weak | learning | mastered
	ManualOverride     string   `json:"manual_override"`   // "" | force_mastered | force_weak
	AdaptivePriority   float64  `json:"adaptive_priority"` // 0..100 (evolution-driven practice priority)
	ActionTag          string   `json:"action_tag"`        // focus_now | reinforce | mastered_skip
	Attempts           int      `json:"attempts"`
	WrongCount         int      `json:"wrong_count"`
	ConsecutiveCorrect int      `json:"consecutive_correct"`
	Retrievability     float64  `json:"retrievability"`
	NextReviewAt       string   `json:"next_review_at,omitempty"`
	DueForReview       bool     `json:"due_for_review"`
	ErrorPatterns      []string `json:"error_patterns"`
	SourceRefs         []string `json:"source_refs"`
}

// SkipsTargetedPractice reports whether a mastered topic is still fresh enough to omit.
// A manual mastery classification does not erase the FSRS review date.
func (t HeatmapTopic) SkipsTargetedPractice() bool {
	return t.MasteryStatus == "mastered" && !t.DueForReview
}

type ProfessorProfile struct {
	llm.Fallback
	StyleSummaryZh string         `json:"style_summary_zh"`
	TypeBreakdown  map[string]int `json:"type_breakdown"`
	TopFocusTopics []string       `json:"top_focus_topics"`
	AdviceZh       string         `json:"advice_zh"`
	GeneratedAI    bool           `json:"generated_ai"`
}

type HeatmapReport struct {
	llm.Fallback
	Topics           []HeatmapTopic   `json:"topics"`
	ProfessorProfile ProfessorProfile `json:"professor_profile"`
	MasteredCount    int              `json:"mastered_count"`
	WeakCount        int              `json:"weak_count"`
	LearningCount    int              `json:"learning_count"`
}

type topicAcc struct {
	displayName string
	pastWeight  float64
	hwWeight    float64
	pastHits    int
	hwHits      int
	cueHits     int
	confHits    int
	refs        []string
	refSet      map[string]bool
}

func (a *topicAcc) addRef(ref string) {
	ref = strings.TrimSpace(ref)
	if ref == "" || a.refSet[ref] || len(a.refs) >= 8 {
		return
	}
	a.refSet[ref] = true
	a.refs = append(a.refs, ref)
}

func (e *Engine) ComputeHeatmap(ctx context.Context, courseID string) (HeatmapReport, error) {
	items, err := e.repo.ListCourseExamItems(ctx, courseID)
	if err != nil {
		return HeatmapReport{}, err
	}
	masteryRows, err := e.repo.ListTopicMastery(ctx, courseID)
	if err != nil {
		return HeatmapReport{}, err
	}
	topicKey, err := e.repo.MasteryTopicKeyForCourse(ctx, courseID, masteryRows)
	if err != nil {
		return HeatmapReport{}, err
	}
	bookmarks, _ := e.repo.ListCourseConfusedBookmarks(ctx, courseID)
	segments, _ := e.repo.ListCourseSegments(ctx, courseID, 350)
	radar := llm.ScanLocalRadar(segments)

	masteryByKey := make(map[string]repo.TopicMastery, len(masteryRows))
	for _, m := range masteryRows {
		masteryByKey[topicKey(m.Topic)] = m
	}

	accs := make(map[string]*topicAcc)
	ensure := func(name string) *topicAcc {
		key := topicKey(name)
		if key == "" {
			return nil
		}
		if a, ok := accs[key]; ok {
			return a
		}
		a := &topicAcc{displayName: strings.TrimSpace(name), refSet: map[string]bool{}}
		accs[key] = a
		return a
	}

	typeCounts := map[string]int{}
	for _, it := range items {
		if it.QuestionType != "" {
			typeCounts[it.QuestionType]++
		}
		for _, tag := range it.TopicTags {
			a := ensure(tag)
			if a == nil {
				continue
			}
			w := maxFloat(1.0, it.WeightScore)
			switch it.DocType {
			case "past_exam", "study_guide":
				a.pastHits++
				a.pastWeight += w
			default:
				a.hwHits++
				a.hwWeight += w
			}
			a.addRef(it.SourceRef)
		}
	}

	// Ensure any practiced/overridden topic stays visible even if docs were deleted.
	for _, m := range masteryRows {
		if a := ensure(m.Topic); a != nil && len(a.refs) == 0 {
			a.addRef("历史刷题记录")
		}
	}

	// Dimension 3: Oral exam cues from lecture transcripts (20%).
	for _, r := range radar {
		if r.Kind != "exam_cue" {
			continue
		}
		lowerQuote := strings.ToLower(r.QuoteEn)
		for key, a := range accs {
			if strings.Contains(lowerQuote, strings.ToLower(key)) {
				a.cueHits++
				sec := r.TimestampMS / 1000
				a.addRef(fmt.Sprintf("课堂口头考点 @ %02d:%02d", sec/60, sec%60))
			}
		}
	}

	// Dimension 4: Personal unresolved ❓ bookmark density (10%).
	for _, bm := range bookmarks {
		lowerNote := strings.ToLower(bm.Note)
		for key, a := range accs {
			if lowerNote != "" && strings.Contains(lowerNote, strings.ToLower(key)) {
				a.confHits++
				sec := bm.TimestampMS / 1000
				a.addRef(fmt.Sprintf("个人 ❓ 打点 @ %02d:%02d", sec/60, sec%60))
			}
		}
	}

	var maxRaw float64 = 1.0
	rawScores := make(map[string]float64, len(accs))
	for key, a := range accs {
		raw := 0.40*a.pastWeight + 0.30*a.hwWeight + 0.20*float64(a.cueHits) + 0.10*float64(a.confHits)
		if raw <= 0 {
			raw = 0.25
		}
		rawScores[key] = raw
		if raw > maxRaw {
			maxRaw = raw
		}
	}

	topics := make([]HeatmapTopic, 0, len(accs))
	masteredCnt, masteredDueCnt, weakCnt, learningCnt := 0, 0, 0, 0
	for key, a := range accs {
		examWeight := math.Round((rawScores[key]/maxRaw)*1000) / 10
		m, hasM := masteryByKey[key]
		mScore := 0.45
		mStatus := "learning"
		mOverride := ""
		var errPatterns []string
		attempts, wrongCnt, consec := 0, 0, 0
		retrievability := 0.9
		nextReviewAt := ""
		dueForReview := false
		if hasM {
			mScore = m.MasteryScore
			mStatus = m.Status
			mOverride = m.ManualOverride
			errPatterns = m.ErrorPatterns
			attempts = m.Attempts
			wrongCnt = m.WrongCount
			consec = m.ConsecutiveCorrect
			retrievability = m.Retrievability
			nextReviewAt = m.NextReviewAt
			dueForReview = m.DueForReview
		} else if a.confHits > 0 {
			// Unresolved ❓ lowers initial mastery prior so new blind spots rise naturally.
			mScore = math.Max(0.20, 0.45-float64(a.confHits)*0.08)
			if mScore < 0.50 {
				mStatus = "weak"
			}
		}
		if errPatterns == nil {
			errPatterns = []string{}
		}

		wrongBoost := math.Min(25.0, float64(wrongCnt)*7.5)
		adaptive := examWeight*(1.15-0.90*mScore) + wrongBoost
		if dueForReview {
			// FSRS forgetting-curve urgency boost prevents pre-exam decay of previously learned topics.
			adaptive += (1.0 - retrievability) * 35.0
		}
		if mStatus == "mastered" {
			if dueForReview {
				adaptive = math.Min(adaptive, 48.0)
				masteredDueCnt++
			} else {
				adaptive = math.Min(adaptive, 18.0)
			}
			masteredCnt++
		} else if mStatus == "weak" {
			weakCnt++
		} else {
			learningCnt++
		}
		adaptive = math.Round(math.Min(100.0, math.Max(0.0, adaptive))*10) / 10

		actionTag := "reinforce"
		if mStatus == "mastered" && !dueForReview {
			actionTag = "mastered_skip"
		} else if mStatus == "weak" || adaptive >= 60.0 {
			actionTag = "focus_now"
		}

		topics = append(topics, HeatmapTopic{
			Topic:              a.displayName,
			ExamWeight:         examWeight,
			PastExamHits:       a.pastHits,
			HomeworkHits:       a.hwHits,
			LectureCueHits:     a.cueHits,
			ConfusedHits:       a.confHits,
			MasteryScore:       mScore,
			MasteryStatus:      mStatus,
			ManualOverride:     mOverride,
			AdaptivePriority:   adaptive,
			ActionTag:          actionTag,
			Attempts:           attempts,
			WrongCount:         wrongCnt,
			ConsecutiveCorrect: consec,
			Retrievability:     retrievability,
			NextReviewAt:       nextReviewAt,
			DueForReview:       dueForReview,
			ErrorPatterns:      errPatterns,
			SourceRefs:         a.refs,
		})
	}

	sort.Slice(topics, func(i, j int) bool {
		if topics[i].AdaptivePriority != topics[j].AdaptivePriority {
			return topics[i].AdaptivePriority > topics[j].AdaptivePriority
		}
		if topics[i].ExamWeight != topics[j].ExamWeight {
			return topics[i].ExamWeight > topics[j].ExamWeight
		}
		return topics[i].Topic < topics[j].Topic
	})

	topNames := make([]string, 0, min(5, len(topics)))
	for _, t := range topics {
		if !t.SkipsTargetedPractice() {
			topNames = append(topNames, t.Topic)
			if len(topNames) == 5 {
				break
			}
		}
	}
	profile := ProfessorProfile{
		StyleSummaryZh: buildLocalProfileSummary(items, typeCounts, masteredCnt, weakCnt),
		TypeBreakdown:  typeCounts,
		TopFocusTopics: topNames,
		AdviceZh:       fmt.Sprintf("有 %d 个已掌握考点已到复习时间，%d 个未到期的已掌握考点可暂时跳过。建议优先复习到期考点和排名前列的 %d 个薄弱考点。", masteredDueCnt, masteredCnt-masteredDueCnt, weakCnt),
		GeneratedAI:    false,
	}

	return HeatmapReport{
		Topics:           topics,
		ProfessorProfile: profile,
		MasteredCount:    masteredCnt,
		WeakCount:        weakCnt,
		LearningCount:    learningCnt,
	}, nil
}

func (e *Engine) AnalyzeAndSave(ctx context.Context, courseID, deepseekKey string) (HeatmapReport, error) {
	report, err := e.ComputeHeatmap(ctx, courseID)
	if err != nil {
		return HeatmapReport{}, err
	}
	if len(report.Topics) > 0 {
		report.Fallback = llm.LocalResult(true)
	}
	if strings.TrimSpace(deepseekKey) != "" && e.deepseek != nil && len(report.Topics) > 0 {
		payload, _ := json.Marshal(map[string]any{
			"topics":         report.Topics[:min(15, len(report.Topics))],
			"type_breakdown": report.ProfessorProfile.TypeBreakdown,
		})
		resp, err := e.deepseek.ChatComplete(ctx, deepseekKey, llm.ChatRequest{
			Model: "deepseek-reasoner", FeatureTag: "exam_profile_reasoner",
			CourseID: courseID, MaxTokens: 2400, JSONMode: true,
			Messages: []llm.ChatMessage{
				{
					Role: "system",
					Content: `Analyze the professor's exam preferences and student mastery heatmap from passive JSON data.
Return strict JSON: {"style_summary_zh":"2-3 sentences on professor style & heavy question types","advice_zh":"2-3 sentences emphasizing weak high-weight topics and reviewing every due_for_review topic, including mastered topics. Skip only mastered topics that are not due."}`,
				},
				{Role: "user", Content: string(payload)},
			},
		})
		report.Fallback = llm.Failed(err)
		if err == nil {
			var parsed struct {
				StyleSummaryZh string `json:"style_summary_zh"`
				AdviceZh       string `json:"advice_zh"`
			}
			if json.Unmarshal([]byte(cleanJSON(resp.Content)), &parsed) == nil && strings.TrimSpace(parsed.StyleSummaryZh) != "" {
				report.ProfessorProfile.StyleSummaryZh = strings.TrimSpace(parsed.StyleSummaryZh)
				if strings.TrimSpace(parsed.AdviceZh) != "" {
					report.ProfessorProfile.AdviceZh = strings.TrimSpace(parsed.AdviceZh)
				}
				report.ProfessorProfile.GeneratedAI = true
				report.Fallback = llm.Fallback{}
			}
		}
	}
	report.ProfessorProfile.Fallback = report.Fallback
	hmBytes, _ := json.Marshal(report.Topics)
	profBytes, _ := json.Marshal(report.ProfessorProfile)
	_, err = e.repo.SaveExamAnalysis(ctx, courseID, string(hmBytes), string(profBytes))
	return report, err
}

func buildLocalProfileSummary(items []repo.ExamItem, typeCounts map[string]int, mastered, weak int) string {
	if len(items) == 0 {
		return "尚未上传作业或往年真题 PDF，上传后将自动分析教授偏好的题型比例与高频溯源考点。"
	}
	dominant := "综合计算"
	maxCnt := 0
	for k, v := range typeCounts {
		if v > maxCnt {
			maxCnt = v
			dominant = k
		}
	}
	return fmt.Sprintf("已从课程资料中提炼 %d 道历史真题/作业样本，教授高频偏好题型为「%s」；结合你的作答画像，已识别 %d 个高危薄弱考点与 %d 个已稳稳掌握考点。",
		len(items), dominant, weak, mastered)
}
