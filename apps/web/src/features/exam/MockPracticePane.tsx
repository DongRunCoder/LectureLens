import { useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import {
  generateVariantDrill,
  submitMockAttempt,
  type HeatmapReport,
  type MockExamView,
  type MockQuestion,
  type MockRubric,
  type PracticeAttempt,
} from '../../shared/examApi';

const OUTCOME_LABEL: Record<string, string> = {
  mastered: '✅ 已掌握',
  partial: '🟡 半懂/部分正确',
  wrong: '❌ 做错/待攻克',
};

export function MockPracticePane({
  endpoint,
  exam,
  onHeatmapEvolved,
}: {
  endpoint: CoreEndpoint;
  exam: MockExamView;
  onHeatmapEvolved: (heatmap: HeatmapReport, attempt: PracticeAttempt) => void;
}) {
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const [mistakes, setMistakes] = useState<Record<string, string>>({});
  const [openRubrics, setOpenRubrics] = useState<Record<string, boolean>>({});
  const [busyId, setBusyId] = useState<string>('');
  const [variants, setVariants] = useState<Record<string, { question: MockQuestion; rubric: MockRubric }>>({});
  const [error, setError] = useState<string | null>(null);

  function latestAttemptFor(qId: string): PracticeAttempt | undefined {
    return exam.attempts.find(a => a.question_id === qId);
  }

  async function handleSubmit(qId: string, gradingMode: 'self' | 'ai', outcome?: 'mastered' | 'partial' | 'wrong') {
    setBusyId(qId);
    setError(null);
    try {
      const res = await submitMockAttempt(endpoint, exam.id, {
        question_id: qId,
        grading_mode: gradingMode,
        outcome,
        user_answer: answers[qId] ?? '',
        error_pattern: mistakes[qId] ?? '',
      });
      onHeatmapEvolved(res.heatmap, res.attempt);
    } catch (err) {
      setError(err instanceof Error ? err.message : '提交答题反馈失败');
    } finally {
      setBusyId('');
    }
  }

  async function handleVariant(qId: string, errPattern: string) {
    setBusyId(`var-${qId}`);
    setError(null);
    try {
      const res = await generateVariantDrill(endpoint, exam.id, qId, errPattern);
      setVariants(prev => ({ ...prev, [qId]: res }));
    } catch (err) {
      setError(err instanceof Error ? err.message : '生成错题变式失败');
    } finally {
      setBusyId('');
    }
  }

  return (
    <section className="card pane" aria-label="自进化模拟练习与批改">
      <div className="section-row">
        <div>
          <h2>
            {exam.title} · {exam.mode === 'weakness_sprint' ? '🎯 薄弱项靶向冲刺' : '📝 全真模拟（≤10%已掌握防遗忘）'}
          </h2>
          <p className="hint">
            本次重点考察：{exam.targeted_weak_topics.join('、') || '综合考点'}
            {exam.skipped_mastered_topics.length > 0
              ? ` ｜ 已自动跳过 ${exam.skipped_mastered_topics.length} 个已掌握考点（${exam.skipped_mastered_topics.join('、')}）`
              : ''}
          </p>
        </div>
      </div>

      {error ? <p role="alert" className="banner error">{error}</p> : null}

      <div className="workspace-stack">
        {exam.questions.map(q => {
          const rubric = exam.rubric.find(r => r.question_id === q.id);
          const attempt = latestAttemptFor(q.id);
          const variant = variants[q.id];
          const isBusy = busyId === q.id;

          return (
            <article key={q.id} className="card question-card">
              <div className="section-row">
                <strong>{q.question_no} · [{q.question_type}] · {q.difficulty}</strong>
                <div className="glossary-pills" style={{ width: 'auto' }}>
                  {q.topic_tags.map(t => <span key={t} className="pill">{t}</span>)}
                </div>
              </div>

              {q.targeted_pitfall ? (
                <p className="banner warn">🎯 靶向易错点提示：{q.targeted_pitfall}</p>
              ) : null}

              <p className="seg-en">{q.prompt_en}</p>
              {q.options && q.options.length > 0 ? (
                <ul className="hint" style={{ margin: '6px 0 8px 18px', lineHeight: 1.6 }}>
                  {q.options.map((opt, idx) => <li key={idx}>{opt}</li>)}
                </ul>
              ) : null}
              {q.prompt_zh ? <p className="seg-zh">{q.prompt_zh}</p> : null}
              {q.glossary_hints && q.glossary_hints.length > 0 ? (
                <p className="hint">🔤 关键术语提示：{q.glossary_hints.join(' · ')}</p>
              ) : null}

              {q.source_refs.length > 0 ? (
                <p className="hint">溯源依据：{q.source_refs.join(' · ')}</p>
              ) : null}

              <div className="feedback-box">
                <textarea
                  rows={3}
                  placeholder="可选：输入你的解答思路或最终答案，点击右侧「AI 批改」自动判分并提炼错因；若在草稿纸/iPad 手写推导，可直接点击下方一键自评。"
                  value={answers[q.id] ?? ''}
                  onChange={e => setAnswers(prev => ({ ...prev, [q.id]: e.target.value }))}
                  aria-label={`${q.question_no} 作答内容`}
                />
                <div className="feedback-actions">
                  <button
                    type="button"
                    className="btn primary small"
                    disabled={isBusy || !(answers[q.id] ?? '').trim()}
                    onClick={() => void handleSubmit(q.id, 'ai')}
                  >
                    {isBusy ? '批改中…' : '🤖 DeepSeek AI 批改并进化画像'}
                  </button>
                  <span className="hint">或手写速刷一键自评：</span>
                  <button type="button" className="btn secondary small" disabled={isBusy} onClick={() => void handleSubmit(q.id, 'self', 'mastered')}>
                    ✅ 完全掌握
                  </button>
                  <button type="button" className="btn secondary small" disabled={isBusy} onClick={() => void handleSubmit(q.id, 'self', 'partial')}>
                    🟡 半懂/蒙对
                  </button>
                  <button type="button" className="btn secondary small" disabled={isBusy} onClick={() => void handleSubmit(q.id, 'self', 'wrong')}>
                    ❌ 不会/做错
                  </button>
                  <input
                    className="mistake-input"
                    placeholder="可选：记一句错因（如 漏查正定条件）"
                    value={mistakes[q.id] ?? ''}
                    onChange={e => setMistakes(prev => ({ ...prev, [q.id]: e.target.value }))}
                    aria-label={`${q.question_no} 错因备注`}
                  />
                </div>
              </div>

              {attempt ? (
                <div className={attempt.outcome === 'mastered' ? 'banner info' : 'banner warn'}>
                  <strong>
                    最近反馈：{OUTCOME_LABEL[attempt.outcome] ?? attempt.outcome}（{Math.round(attempt.score)} 分 · {attempt.grading_mode === 'ai' ? 'AI 批改' : '一键自评'}）
                  </strong>
                  {attempt.ai_feedback ? <p style={{ margin: '4px 0 0' }}>{attempt.ai_feedback}</p> : null}
                  {attempt.error_pattern ? <p style={{ margin: '4px 0 0' }}>已记录易错模式：<code>{attempt.error_pattern}</code>（下次出题将重点靶向巩固）</p> : null}
                  {attempt.outcome !== 'mastered' ? (
                    <button
                      type="button"
                      className="btn primary small"
                      disabled={busyId === `var-${q.id}`}
                      onClick={() => void handleVariant(q.id, attempt.error_pattern || mistakes[q.id] || '')}
                    >
                      {busyId === `var-${q.id}` ? '生成变式中…' : '🔁 生成同考点错题变式巩固'}
                    </button>
                  ) : null}
                </div>
              ) : null}

              {variant ? (
                <div className="vision-box" aria-label="错题变式题">
                  <strong>🔁 {variant.question.question_no}（针对薄弱点变式训练）</strong>
                  <p className="seg-en">{variant.question.prompt_en}</p>
                  <p className="seg-zh">{variant.question.prompt_zh}</p>
                  <p className="hint">参考思路：{variant.rubric.answer_summary}</p>
                </div>
              ) : null}

              {rubric ? (
                <div>
                  <button
                    type="button"
                    className="btn secondary small"
                    onClick={() => setOpenRubrics(prev => ({ ...prev, [q.id]: !prev[q.id] }))}
                  >
                    {openRubrics[q.id] ? '收起双语评分标准' : '展开双语分步评分标准 (Rubric)'}
                  </button>
                  {openRubrics[q.id] ? (
                    <div className="rubric-box">
                      <p><strong>核心答案：</strong>{rubric.answer_summary}</p>
                      <ul>
                        {rubric.steps_bilingual.map((s, idx) => <li key={idx}>{s}</li>)}
                      </ul>
                      {rubric.common_mistakes.length > 0 ? (
                        <p className="hint">常见扣分陷阱：{rubric.common_mistakes.join('；')}</p>
                      ) : null}
                    </div>
                  ) : null}
                </div>
              ) : null}
            </article>
          );
        })}
      </div>
    </section>
  );
}
