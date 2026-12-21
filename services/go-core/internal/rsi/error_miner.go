package rsi

import (
	"context"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

// Aggregate within a course before grouping by Skill. Never send answers,
// full conversations or other courses' transcripts to the mutator.
func (e *Engine) mineErrors(ctx context.Context, skill string) ([]Signal, error) {
	rows, err := e.store.DB().QueryContext(ctx, `WITH patterns AS (
 SELECT course_id,'practice_error' kind,trim(error_pattern) sample,count(*) n FROM practice_attempts
 WHERE outcome IN ('wrong','partial') AND trim(error_pattern)!='' GROUP BY course_id,lower(trim(error_pattern)) HAVING count(*)>=2
 UNION ALL
 SELECT l.course_id,'confusion_cluster',l.title||' @ '||min(b.timestamp_ms)/1000||'s',count(*)
 FROM bookmarks b JOIN lectures l ON l.id=b.lecture_id WHERE b.tag='confused' AND b.resolved=0
 GROUP BY l.id,b.timestamp_ms/90000 HAVING count(*)>=3
 UNION ALL
 SELECT s.course_id,'tutor_stuck',s.topic,count(*) FROM tutor_sessions s JOIN tutor_messages m ON m.session_id=s.id
 WHERE m.role='user' AND s.hint_level>=2 GROUP BY s.id HAVING count(*)>=3
 UNION ALL
 SELECT s.course_id,'negative_feedback',s.topic,count(*) FROM tutor_sessions s JOIN tutor_session_completions t ON t.session_id=s.id
 WHERE t.self_assessment IN ('still_confused','partial') GROUP BY s.course_id,s.topic
 UNION ALL
 SELECT course_id,'mastery_error',topic||' '||error_patterns_json,max(wrong_count,fsrs_lapses) FROM topic_mastery
 WHERE max(wrong_count,fsrs_lapses)>=2)
 SELECT c.skill_id,p.kind,p.sample,p.n FROM patterns p JOIN courses c ON c.id=p.course_id
 WHERE (?='' OR c.skill_id=?) ORDER BY p.n DESC,p.kind,p.sample LIMIT 12`, skill, skill)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Signal
	labels := map[string]string{"practice_error": "重复错因", "confusion_cluster": "密集疑问打点", "tutor_stuck": "多轮提示后仍卡壳", "negative_feedback": "辅导后反馈未掌握", "mastery_error": "重复复习失误"}
	for rows.Next() {
		var s Signal
		var n int
		if err := rows.Scan(&s.Scope, &s.Kind, &s.Detail, &n); err != nil {
			return nil, err
		}
		if secrets.LooksLikeSecret(s.Detail) {
			continue
		}
		s.Detail = clipStr(s.Detail, 160)
		s.SummaryZh = fmt.Sprintf("%s（%d 次）%s", labels[s.Kind], n, s.Detail)
		s.Severity = min(1, 0.6+0.1*float64(n))
		out = append(out, s)
	}
	return out, rows.Err()
}
