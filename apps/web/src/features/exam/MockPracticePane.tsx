import { AlertTriangle, BookmarkPlus } from 'lucide-react';
import { useState } from 'react';
import { createGoldenCase } from '../../services/phase3Api';
import type { CoreEndpoint } from '../../shared/desktop';
import {
  ExamReviewRequired,
  generateVariantDrill,
  submitMockAttempt,
  type HeatmapReport,
  type MockExamView,
  type MockQuestion,
  type MockRubric,
  type MockVariant,
  type PracticeAttempt,
} from '../../shared/examApi';
import { DIFFICULTY_LABELS, labelOf, QUESTION_TYPE_LABELS, REASON_LABELS } from '../../shared/labels';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { MarkdownMath } from '../../ui/MarkdownMath';
import { Badge, Button } from '../../ui/primitives';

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

const GRADING_BASIS_LABEL: Record<NonNullable<PracticeAttempt['grading_basis']>, string> = {
  self: '人工自评',
  rubric: '评分标准批改',
  rubric_codeact: '评分标准 + CodeAct',
  exact_codeact: 'CodeAct 精确数值核验',
  tolerance_codeact: 'CodeAct 容差数值核验',
  rubric_only: '仅评分标准（待核验）',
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
  const [pendingReviews, setPendingReviews] = useState<Record<string, ExamReviewRequired['review']>>({});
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
    setPendingReviews(prev => {
      if (!(key in prev)) return prev;
      const copy = { ...prev };
      delete copy[key];
      return copy;
    });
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
      // G7 / AUD-55: Handle HTTP 422 ai_grade_exact_unverified gracefully without writing formal grade/FSRS
      if (err instanceof ExamReviewRequired) {
        setPendingReviews(prev => ({ ...prev, [key]: err.review }));
      } else {
        setErrors(prev => ({ ...prev, [exam.id]: err instanceof Error ? err.message : '提交答题反馈失败' }));
      }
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
    const reviewReq = pendingReviews[key];
    const isBusy = pending.has(key);
    const isVariantBusy = pending.has(`variant:${key}`);

    return (
      <>
        <div className="feedback-box">
          <textarea
            rows={3}
            placeholder="可选：输入你的解答思路或最终答案（支持 LaTeX/分数/百分数），点击右侧「AI 批改」自动判分；手写推导可直接点下方一键自评。"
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
              {isBusy ? '批改中…' : '🤖 AI 批改并进化画像'}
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

        {/* G7 / AUD-55: Exact-answer unverified review guidance */}
        {reviewReq ? (
          <div role="status" className="banner warn space-y-1.5">
            <div className="flex flex-wrap items-center gap-1.5">
              <AlertTriangle className="w-4 h-4 shrink-0" />
              <strong>待复核（本次未写入正式成绩与 FSRS 遗忘曲线）</strong>
              {reviewReq.grading_basis ? <Badge tone="warn">{GRADING_BASIS_LABEL[reviewReq.grading_basis] ?? reviewReq.grading_basis}</Badge> : null}
            </div>
            <p className="m-0 text-[12.5px]">{reviewReq.message}</p>
            {reviewReq.rubric_feedback ? <MarkdownMath content={reviewReq.rubric_feedback} className="text-[12.5px]" /> : null}
            <p className="m-0 text-[12px] text-[var(--ll-muted)]">
              请在上方答案末尾补写清晰的单一最终数值后重新点击「AI 批改」，或直接点击上方「完全掌握 / 半懂 / 不会」完成人工自评。
            </p>
          </div>
        ) : null}

        {attempt ? (
          <div className={attempt.outcome === 'mastered' ? 'banner info space-y-1.5' : 'banner warn space-y-1.5'}>
            <div className="flex flex-wrap items-center gap-2">
              <strong>
                最近反馈：{OUTCOME_LABEL[attempt.outcome] ?? attempt.outcome}（{Math.round(attempt.score)} 分 · {attempt.grading_mode === 'ai' ? 'AI 批改' : '一键自评'}）
              </strong>
              {attempt.grading_basis ? <Badge>{GRADING_BASIS_LABEL[attempt.grading_basis] ?? attempt.grading_basis}</Badge> : null}
            </div>
            {attempt.codeact_status ? <p className="hint">{CODEACT_LABEL[attempt.codeact_status]}</p> : null}
            {attempt.ai_feedback ? <MarkdownMath content={attempt.ai_feedback} className="text-[13px]" /> : null}
            {attempt.error_pattern ? (
              <p className="m-0 text-[12.5px]">已记录易错模式：<code>{attempt.error_pattern}</code>（下次出题将重点靶向巩固）</p>
            ) : null}
            <div className="flex flex-wrap items-center gap-2 pt-1">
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
              <div className="rubric-box space-y-2">
                <div>
                  <strong>核心答案：</strong>
                  <MarkdownMath content={rubric.answer_summary} className="mt-1" />
                </div>
                {rubric.steps_bilingual.length > 0 ? (
                  <ul>
                    {rubric.steps_bilingual.map((s, idx) => (
                      <li key={idx}><MarkdownMath content={s} /></li>
                    ))}
                  </ul>
                ) : null}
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
                <div className="flex flex-wrap items-center gap-1.5">
                  <strong>{q.question_no}</strong>
                  <Badge>{labelOf(QUESTION_TYPE_LABELS, q.question_type)}</Badge>
                  <Badge tone="neutral">{labelOf(DIFFICULTY_LABELS, q.difficulty)}</Badge>
                </div>
                <div className="glossary-pills" style={{ width: 'auto' }}>
                  {q.topic_tags.map(t => <span key={t} className="pill">{t}</span>)}
                </div>
              </div>

              {q.targeted_pitfall ? (
                <p className="banner warn">🎯 靶向易错点提示：{q.targeted_pitfall}</p>
              ) : null}

              <MarkdownMath content={q.prompt_en} className="text-[14px]" />
              {q.options && q.options.length > 0 ? (
                <ul className="m-0 pl-5 space-y-1 text-[13px] text-[var(--ll-text-secondary)]">
                  {q.options.map((opt, idx) => <li key={idx}><MarkdownMath content={opt} /></li>)}
                </ul>
              ) : null}
              {q.prompt_zh ? <MarkdownMath content={q.prompt_zh} className="text-[13px] text-[var(--ll-accent)]" /> : null}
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
                    <div className="flex flex-wrap items-center gap-2">
                      <strong>{question.question_no} · {variant.generated_ai ? 'AI 变式' : '本地错因诊断'}</strong>
                      {variant.degraded ? (
                        <Badge tone="warn">本地降级：{labelOf(REASON_LABELS, variant.degraded_reason, '未调用云端')}</Badge>
                      ) : null}
                    </div>
                    <MarkdownMath content={question.prompt_en} className="text-[13.5px]" />
                    {question.options?.length ? (
                      <ul className="m-0 pl-5 space-y-1 text-[12.5px]">
                        {question.options.map(option => <li key={option}><MarkdownMath content={option} /></li>)}
                      </ul>
                    ) : null}
                    {question.prompt_zh ? <MarkdownMath content={question.prompt_zh} className="text-[13px] text-[var(--ll-accent)]" /> : null}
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
