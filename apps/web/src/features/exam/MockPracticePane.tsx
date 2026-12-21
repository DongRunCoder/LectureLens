import { BookmarkPlus } from 'lucide-react';
import { useState } from 'react';
import { createGoldenCase } from '../../services/phase3Api';
import type { CoreEndpoint } from '../../shared/desktop';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { Button } from '../../ui/primitives';
import {
  generateVariantDrill,
  submitMockAttempt,
  type HeatmapReport,
  type MockExamView,
  type MockQuestion,
  type MockRubric,
  type MockVariant,
  type PracticeAttempt,
} from '../../shared/examApi';

const OUTCOME_LABEL: Record<string, string> = {
  mastered: '✅ 已掌握',
  partial: '🟡 半懂/部分正确',
  wrong: '❌ 做错/待攻克',
};

const CODEACT_LABEL: Record<NonNullable<PracticeAttempt['codeact_status']>, string> = {
  matched: 'CodeAct 验算：最终数值与评分标准完全一致。',
  mismatched: 'CodeAct 验算：最终数值与评分标准存在差异，请结合步骤、单位和取整要求查看反馈。',
  unavailable: '本次未完成 CodeAct 验算，已按评分标准批改。',
  not_applicable: '本题按评分标准批改，CodeAct 仅核对可比较的单一数值。',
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
  const [pending, setPending] = useState<Set<string>>(() => new Set());
  const [newVariants, setNewVariants] = useState<Record<string, MockVariant[]>>({});
  const ws = useWorkspace();
  const [goldenSaved, setGoldenSaved] = useState<Record<string, boolean>>({});
  const [errors, setErrors] = useState<Record<string, string | null>>({});
  const error = errors[exam.id];

  function setPendingFor(key: string, busy: boolean) {
    setPending(prev => {
      const next = new Set(prev);
      if (busy) next.add(key);
      else next.delete(key);
      return next;
    });
  }

  function latestAttemptFor(qId: string): PracticeAttempt | undefined {
    return exam.attempts.find(a => a.question_id === qId);
  }

  async function handleSubmit(qId: string, gradingMode: 'self' | 'ai', outcome?: 'mastered' | 'partial' | 'wrong') {
    const key = `${exam.id}:${qId}`;
    setPendingFor(key, true);
    setErrors(prev => ({ ...prev, [exam.id]: null }));
    try {
      const res = await submitMockAttempt(endpoint, exam.id, {
        course_id: exam.course_id,
        question_id: qId,
        grading_mode: gradingMode,
        outcome,
        user_answer: answers[key] ?? '',
        error_pattern: mistakes[key] ?? '',
      });
      if (res.attempt.course_id !== exam.course_id || res.attempt.mock_exam_id !== exam.id || res.attempt.question_id !== qId) {
        throw new Error('返回的批改记录与当前作答不匹配。');
      }
      onHeatmapEvolved(res.heatmap, res.attempt);
    } catch (err) {
      setErrors(prev => ({ ...prev, [exam.id]: err instanceof Error ? err.message : '提交答题反馈失败' }));
    } finally {
      setPendingFor(key, false);
    }
  }

  async function handleVariant(qId: string, errPattern: string) {
    const key = `${exam.id}:${qId}`;
    const pendingKey = `variant:${key}`;
    setPendingFor(pendingKey, true);
    setErrors(prev => ({ ...prev, [exam.id]: null }));
    try {
      const res = await generateVariantDrill(endpoint, exam.course_id, exam.id, qId, errPattern);
      if (res.source_question_id !== qId || !res.question.id || res.rubric.question_id !== res.question.id) {
        throw new Error('返回的变式题与当前原题不匹配。');
      }
      setNewVariants(prev => ({ ...prev, [exam.id]: [...(prev[exam.id] ?? []), res] }));
    } catch (err) {
      setErrors(prev => ({ ...prev, [exam.id]: err instanceof Error ? err.message : '生成错题变式失败' }));
    } finally {
      setPendingFor(pendingKey, false);
    }
  }

  function renderPractice(q: MockQuestion, rubric: MockRubric | undefined, allowVariant = false) {
    const key = `${exam.id}:${q.id}`;
    const attempt = latestAttemptFor(q.id);
    const isBusy = pending.has(key);
    const isVariantBusy = pending.has(`variant:${key}`);

    return (
      <>
        <div className="feedback-box">
          <textarea
            rows={3}
            placeholder="可选：输入你的解答思路或最终答案，点击右侧「AI 批改」自动判分并提炼错因；若在草稿纸/iPad 手写推导，可直接点击下方一键自评。"
            value={answers[key] ?? ''}
            onChange={e => setAnswers(prev => ({ ...prev, [key]: e.target.value }))}
            aria-label={`${q.question_no} 作答内容`}
          />
          <div className="feedback-actions">
            <button
              type="button"
              className="btn primary small"
              disabled={isBusy || !(answers[key] ?? '').trim()}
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
              value={mistakes[key] ?? ''}
              onChange={e => setMistakes(prev => ({ ...prev, [key]: e.target.value }))}
              aria-label={`${q.question_no} 错因备注`}
            />
          </div>
        </div>

        {attempt ? (
          <div className={attempt.outcome === 'mastered' ? 'banner info' : 'banner warn'}>
            <strong>
              最近反馈：{OUTCOME_LABEL[attempt.outcome] ?? attempt.outcome}（{Math.round(attempt.score)} 分 · {attempt.grading_mode === 'ai' ? 'AI 批改' : '一键自评'}）
            </strong>
            {attempt.codeact_status ? <p className="hint">{CODEACT_LABEL[attempt.codeact_status]}</p> : null}
            {attempt.ai_feedback ? <p style={{ margin: '4px 0 0' }}>{attempt.ai_feedback}</p> : null}
            {attempt.error_pattern ? <p style={{ margin: '4px 0 0' }}>已记录易错模式：<code>{attempt.error_pattern}</code>（下次出题将重点靶向巩固）</p> : null}
            <div className="flex flex-wrap items-center gap-2 mt-2">
              {allowVariant && attempt.outcome !== 'mastered' ? (
                <button
                  type="button"
                  className="btn primary small"
                  disabled={isVariantBusy}
                  onClick={() => void handleVariant(q.id, attempt.error_pattern || mistakes[key] || '')}
                >
                  {isVariantBusy ? '生成变式中…' : '🔁 生成同考点错题变式巩固'}
                </button>
              ) : null}
              {ws.hasProvider ? (
                <Button
                  size="xs"
                  variant="secondary"
                  disabled={goldenSaved[attempt.id]}
                  onClick={() => {
                    void createGoldenCase(endpoint, { attempt_id: attempt.id, course_id: exam.course_id })
                      .then(() => setGoldenSaved(prev => ({ ...prev, [attempt.id]: true })))
                      .catch(err => setErrors(prev => ({ ...prev, [exam.id]: err instanceof Error ? err.message : '保存黄金用例失败' })));
                  }}
                >
                  <BookmarkPlus className="w-3 h-3" /> {goldenSaved[attempt.id] ? '已加入黄金集' : '加为黄金用例'}
                </Button>
              ) : null}
            </div>
          </div>
        ) : null}
        {rubric ? (
          <div>
            <button
              type="button"
              className="btn secondary small"
              onClick={() => setOpenRubrics(prev => ({ ...prev, [key]: !prev[key] }))}
            >
              {openRubrics[key] ? '收起双语评分标准' : '展开双语分步评分标准 (Rubric)'}
            </button>
            {openRubrics[key] ? (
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
      </>
    );
  }

  const variants = new Map((exam.variants ?? []).map(variant => [variant.question.id, variant]));
  for (const variant of newVariants[exam.id] ?? []) {
    variants.set(variant.question.id, variant);
  }
  const variantsBySource = new Map<string, MockVariant[]>();
  for (const variant of variants.values()) {
    const siblings = variantsBySource.get(variant.source_question_id) ?? [];
    siblings.push(variant);
    variantsBySource.set(variant.source_question_id, siblings);
  }

  return (
    <section className="card pane" aria-label="自进化模拟练习与批改">
      <div className="section-row">
        <div>
          <h2>
            {exam.title} · {exam.mode === 'weakness_sprint' ? '🎯 薄弱与到期考点冲刺' : '📝 全真模拟'}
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
          const key = `${exam.id}:${q.id}`;
          const rubric = exam.rubric.find(r => r.question_id === q.id);

          return (
            <article key={key} className="card question-card">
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

              {renderPractice(q, rubric, true)}
              {(variantsBySource.get(q.id) ?? []).map((variant, index) => {
                const question = index === 0 ? variant.question : {
                  ...variant.question,
                  question_no: `${variant.question.question_no} ${index + 1}`,
                };
                return (
                  <div key={question.id} className="vision-box" role="group" aria-label={question.question_no}>
                    <strong>{question.question_no} · {variant.generated_ai ? 'AI 变式' : '本地错因诊断'}</strong>
                    <p className="seg-en">{question.prompt_en}</p>
                    {question.options?.length ? (
                      <ul className="hint">{question.options.map(option => <li key={option}>{option}</li>)}</ul>
                    ) : null}
                    {question.prompt_zh ? <p className="seg-zh">{question.prompt_zh}</p> : null}
                    {renderPractice(question, variant.rubric)}
                  </div>
                );
              })}
            </article>
          );
        })}
      </div>
    </section>
  );
}
