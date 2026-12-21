import { CheckCircle2, Clock, PauseCircle, Play, RefreshCw, Rocket, ShieldAlert, Sparkles } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  approveWorkflowRun,
  fetchWorkflowRun,
  listWorkflowRuns,
  resumeWorkflowRun,
  startExamSprint,
  subscribeWorkflowStream,
  type WorkflowPlan,
  type WorkflowRun,
  type WorkflowRunSummary,
  type WorkflowStep,
} from '../../services/phase3Api';
import type { CoreEndpoint } from '../../shared/desktop';
import { Badge, Button, SurfaceCard } from '../../ui/primitives';

const STATUS_META: Record<string, { label: string; tone: 'accent' | 'warn' | 'success' | 'danger' | 'neutral' }> = {
  running: { label: '执行中', tone: 'accent' },
  waiting_approval: { label: '等待人工审批 (HITL)', tone: 'warn' },
  paused_recovered: { label: '重启待续跑', tone: 'warn' },
  paused: { label: '已暂停', tone: 'warn' },
  completed: { label: '已完成', tone: 'success' },
  partial: { label: '部分题目通过', tone: 'warn' },
  budget_exhausted: { label: '已达预算上限（保留已完成）', tone: 'warn' },
  verification_failed: { label: '验算未通过', tone: 'danger' },
};

export function ExamSprintPanel({
  endpoint,
  courseId,
  suggestedTopics,
  onExamReady,
}: {
  endpoint: CoreEndpoint;
  courseId: string;
  suggestedTopics: string[];
  onExamReady?: (examId: string) => void;
}) {
  const [runs, setRuns] = useState<WorkflowRunSummary[]>([]);
  const [activeRun, setActiveRun] = useState<WorkflowRun | null>(null);
  const [topicsInput, setTopicsInput] = useState('');
  const [questionCount, setQuestionCount] = useState(5);
  const [days, setDays] = useState(5);
  const [difficulty, setDifficulty] = useState('medium');
  const [maxCost, setMaxCost] = useState('0.15');
  const [maxCalls, setMaxCalls] = useState(25);
  const [notes, setNotes] = useState('');

  const [approvalTopics, setApprovalTopics] = useState('');
  const [approvalCount, setApprovalCount] = useState(5);
  const [approvalNotes, setApprovalNotes] = useState('');

  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const unsubRef = useRef<(() => void) | null>(null);

  const stopStream = useCallback(() => {
    unsubRef.current?.();
    unsubRef.current = null;
  }, []);

  const refreshRuns = useCallback(async () => {
    if (!courseId) return;
    try {
      const list = await listWorkflowRuns(endpoint, courseId);
      setRuns(list);
    } catch {
      // Older mock backends may not expose /workflows.
    }
  }, [endpoint, courseId]);

  const syncApprovalDraft = (run: WorkflowRun) => {
    const plannerStep = [...(run.steps ?? [])].reverse().find(s => s.step === 'planner');
    const planObj = (plannerStep?.output as Partial<WorkflowPlan> | undefined) ?? run.plan;
    if (planObj?.focus_topics?.length) setApprovalTopics(planObj.focus_topics.join(', '));
    if (planObj?.question_count) setApprovalCount(planObj.question_count);
    if (typeof planObj?.notes === 'string') setApprovalNotes(planObj.notes);
  };

  const watchRun = useCallback((runId: string) => {
    stopStream();
    unsubRef.current = subscribeWorkflowStream(endpoint, runId, {
      onStep: (step: WorkflowStep) => {
        setActiveRun(prev => {
          if (!prev || prev.run_id !== runId) return prev;
          const exists = prev.steps.some(s => s.id === step.id);
          return exists ? prev : { ...prev, steps: [...prev.steps, step] };
        });
      },
      onSnapshot: (_status, run) => {
        setActiveRun(run);
        if (run.status === 'waiting_approval') syncApprovalDraft(run);
        if (run.exam_id && (run.status === 'completed' || run.status === 'partial' || run.status === 'budget_exhausted')) {
          onExamReady?.(run.exam_id);
        }
        void refreshRuns();
      },
      onError: () => {
        void fetchWorkflowRun(endpoint, runId).then(setActiveRun).catch(() => undefined);
      },
    });
  }, [endpoint, onExamReady, refreshRuns, stopStream]);

  useEffect(() => {
    void refreshRuns();
    return () => stopStream();
  }, [refreshRuns, stopStream]);

  async function selectRun(runId: string) {
    setError(null);
    try {
      const run = await fetchWorkflowRun(endpoint, runId);
      setActiveRun(run);
      if (run.status === 'waiting_approval') syncApprovalDraft(run);
      if (run.status === 'running') watchRun(runId);
    } catch (err) {
      setError(err instanceof Error ? err.message : '加载工作流详情失败');
    }
  }

  async function handleStartSprint() {
    if (!courseId) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const parsedTopics = topicsInput.split(/[,，\n]/).map(s => s.trim()).filter(Boolean);
      const focus = parsedTopics.length > 0 ? parsedTopics : suggestedTopics.slice(0, 5);
      const { run_id } = await startExamSprint(endpoint, {
        course_id: courseId,
        focus_topics: focus,
        question_count: Math.max(1, Math.min(20, questionCount)),
        question_types: { short_answer: Math.max(1, Math.floor(questionCount / 2)), calculation: Math.max(1, Math.ceil(questionCount / 2)) },
        difficulty,
        days: Math.max(1, Math.min(30, days)),
        notes: notes.trim() || undefined,
        max_cost_usd: Math.max(0.01, Number(maxCost) || 0.15),
        max_llm_calls: Math.max(5, Math.min(80, maxCalls)),
      });
      setNotice(`已启动期末冲刺工作流（${run_id.slice(0, 8)}），规划完成后将暂停等待你审批考点计划。`);
      const detail = await fetchWorkflowRun(endpoint, run_id);
      setActiveRun(detail);
      watchRun(run_id);
      await refreshRuns();
    } catch (err) {
      setError(err instanceof Error ? err.message : '启动期末冲刺工作流失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleApprove(keepOriginal = false) {
    if (!activeRun) return;
    setBusy(true);
    setError(null);
    try {
      const topics = approvalTopics.split(/[,，\n]/).map(s => s.trim()).filter(Boolean);
      const body: Partial<WorkflowPlan> = keepOriginal ? {} : {
        ...(topics.length > 0 ? { focus_topics: topics } : {}),
        question_count: Math.max(1, Math.min(20, approvalCount)),
        notes: approvalNotes.trim(),
      };
      await approveWorkflowRun(endpoint, activeRun.run_id, body);
      setNotice('已批准冲刺计划，Retriever → Author → CodeAct Verifier → Coach 正在断点执行中…');
      const detail = await fetchWorkflowRun(endpoint, activeRun.run_id);
      setActiveRun(detail);
      watchRun(activeRun.run_id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '审批计划失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleResume() {
    if (!activeRun) return;
    setBusy(true);
    setError(null);
    try {
      await resumeWorkflowRun(endpoint, activeRun.run_id);
      setNotice('已从上一个 SQLite Checkpoint 断点继续运行。');
      const detail = await fetchWorkflowRun(endpoint, activeRun.run_id);
      setActiveRun(detail);
      watchRun(activeRun.run_id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '恢复工作流失败');
    } finally {
      setBusy(false);
    }
  }

  const meta = activeRun ? (STATUS_META[activeRun.status] ?? { label: activeRun.status, tone: 'neutral' as const }) : null;

  return (
    <SurfaceCard aria-label="Durable 多 Agent 期末冲刺工作流">
      <div className="flex flex-wrap items-center justify-between gap-2 mb-3">
        <div>
          <h3 className="m-0 text-[15px] font-semibold flex items-center gap-2">
            <Rocket className="w-4 h-4 text-[var(--ll-accent)]" />
            Durable 多 Agent 期末冲刺流水线（Checkpoint 断点续跑 + HITL 审批）
          </h3>
          <p className="mt-1 mb-0 text-[12.5px] text-[var(--ll-muted)]">
            Planner → 人工审批 → Retriever → Author → CodeAct 沙盒验算 → Coach 分天复习计划，自带硬预算上限保护。
          </p>
        </div>
        <Button size="xs" variant="secondary" onClick={() => void refreshRuns()}>
          <RefreshCw className="w-3.5 h-3.5" /> 刷新任务
        </Button>
      </div>

      <div className="grid grid-cols-1 md:grid-cols-6 gap-2.5 text-[12.5px] mb-3">
        <label className="md:col-span-2 flex flex-col gap-1">
          <span>聚焦考点（逗号分隔，留空自动从热力图选取）</span>
          <input value={topicsInput} onChange={e => setTopicsInput(e.target.value)} placeholder={suggestedTopics.slice(0, 3).join(', ') || 'Bayes theorem, Markov chain'} className="px-2.5 py-1.5 rounded-lg border" />
        </label>
        <label className="flex flex-col gap-1">
          <span>题数 (1-20)</span>
          <input type="number" min={1} max={20} value={questionCount} onChange={e => setQuestionCount(Number(e.target.value) || 5)} className="px-2.5 py-1.5 rounded-lg border ll-mono" />
        </label>
        <label className="flex flex-col gap-1">
          <span>冲刺天数</span>
          <input type="number" min={1} max={30} value={days} onChange={e => setDays(Number(e.target.value) || 5)} className="px-2.5 py-1.5 rounded-lg border ll-mono" />
        </label>
        <label className="flex flex-col gap-1">
          <span>难度 / 硬预算($)</span>
          <div className="grid grid-cols-2 gap-1.5">
            <select value={difficulty} onChange={e => setDifficulty(e.target.value)} className="px-2 py-1.5 rounded-lg border">
              <option value="easy">基础</option>
              <option value="medium">标准</option>
              <option value="hard">冲刺</option>
            </select>
            <input value={maxCost} onChange={e => setMaxCost(e.target.value)} title="最大美元预算上限" className="px-2 py-1.5 rounded-lg border ll-mono" />
          </div>
        </label>
        <div className="flex items-end">
          <Button variant="primary" size="sm" className="w-full" disabled={busy || !courseId} onClick={() => void handleStartSprint()}>
            <Sparkles className="w-3.5 h-3.5" /> 启动冲刺包
          </Button>
        </div>
      </div>

      <div className="grid grid-cols-1 md:grid-cols-3 gap-2 text-[12px] mb-3">
        <input value={notes} onChange={e => setNotes(e.target.value)} placeholder="补充偏好（例如：重点排查易错符号和边界条件）" className="md:col-span-2 px-2.5 py-1.5 rounded-lg border" />
        <label className="flex items-center gap-2">
          <span className="text-[var(--ll-muted)] shrink-0">调用上限:</span>
          <input type="number" min={5} max={80} value={maxCalls} onChange={e => setMaxCalls(Number(e.target.value) || 25)} className="w-full px-2 py-1 rounded-lg border ll-mono" />
        </label>
      </div>

      {error ? <p role="alert" className="banner error mb-2">{error}</p> : null}
      {notice ? <p role="status" className="banner info mb-2">{notice}</p> : null}

      {runs.length > 0 ? (
        <div className="flex flex-wrap gap-1.5 mb-3">
          {runs.slice(0, 8).map(r => (
            <button
              key={r.run_id}
              type="button"
              onClick={() => void selectRun(r.run_id)}
              className={`px-2.5 py-1 rounded-full text-[11.5px] border cursor-pointer ${
                activeRun?.run_id === r.run_id
                  ? 'bg-[var(--ll-accent-soft)] text-[var(--ll-accent)] border-[var(--ll-accent)]'
                  : 'bg-[var(--ll-surface-subtle)] text-[var(--ll-text-secondary)] border-[var(--ll-border)]'
              }`}
            >
              <span className="ll-mono">{r.run_id.slice(0, 8)}</span> · {STATUS_META[r.status]?.label ?? r.status}
            </button>
          ))}
        </div>
      ) : null}

      {activeRun ? (
        <div className="rounded-xl border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] p-3.5 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <strong className="ll-mono text-[12.5px]">Run {activeRun.run_id.slice(0, 10)}</strong>
              {meta ? <Badge tone={meta.tone}>{meta.label}</Badge> : null}
              <Badge className="ll-mono">费用 ${activeRun.cost_usd.toFixed(4)} / ${activeRun.max_cost_usd.toFixed(2)}</Badge>
              <Badge className="ll-mono">调用 {activeRun.llm_calls} / {activeRun.max_llm_calls}</Badge>
            </div>
            {(activeRun.status === 'paused_recovered' || activeRun.status === 'paused') ? (
              <Button size="sm" variant="primary" disabled={busy} onClick={() => void handleResume()}>
                <Play className="w-3.5 h-3.5" /> 从断点继续运行
              </Button>
            ) : null}
          </div>

          {activeRun.reason ? <p className="m-0 text-[12px] text-[var(--ll-warn)]">{activeRun.reason}</p> : null}

          {activeRun.status === 'waiting_approval' ? (
            <div className="p-3 rounded-xl bg-[var(--ll-surface)] border border-[var(--ll-warn)]/40 space-y-2.5" role="region" aria-label="HITL 审批确认">
              <div className="flex items-center gap-2 text-[13px] font-semibold text-[var(--ll-warn)]">
                <PauseCircle className="w-4 h-4" />
                <span>HITL 人工审批：请核对或微调 Planner 规划的冲刺考点</span>
              </div>
              <div className="grid grid-cols-1 md:grid-cols-3 gap-2 text-[12.5px]">
                <label className="md:col-span-2 flex flex-col gap-1">
                  <span>考点清单（至少保留 1 个）</span>
                  <input value={approvalTopics} onChange={e => setApprovalTopics(e.target.value)} className="px-2.5 py-1.5 rounded-lg border" />
                </label>
                <label className="flex flex-col gap-1">
                  <span>题目数量</span>
                  <input type="number" min={1} max={20} value={approvalCount} onChange={e => setApprovalCount(Number(e.target.value) || 5)} className="px-2.5 py-1.5 rounded-lg border ll-mono" />
                </label>
              </div>
              <input value={approvalNotes} onChange={e => setApprovalNotes(e.target.value)} placeholder="补充给 Author / Coach 的说明（可选）" className="w-full px-2.5 py-1.5 rounded-lg border text-[12.5px]" />
              <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="primary" disabled={busy} onClick={() => void handleApprove(false)}>
                  <CheckCircle2 className="w-3.5 h-3.5" /> 批准修改后的计划并继续
                </Button>
                <Button size="sm" variant="secondary" disabled={busy} onClick={() => void handleApprove(true)}>
                  按原规划直接执行
                </Button>
              </div>
            </div>
          ) : null}

          <ol className="m-0 pl-0 list-none space-y-1.5">
            {(activeRun.steps ?? []).map(st => (
              <li key={st.id} className="px-3 py-2 rounded-lg bg-[var(--ll-surface)] border border-[var(--ll-border)] flex flex-wrap items-center justify-between gap-2 text-[12px]">
                <div className="flex items-center gap-2 min-w-0">
                  {st.step.includes('fail') ? <ShieldAlert className="w-3.5 h-3.5 text-[var(--ll-danger)] shrink-0" /> : <CheckCircle2 className="w-3.5 h-3.5 text-[var(--ll-success)] shrink-0" />}
                  <strong className="uppercase tracking-wide text-[11.5px]">{st.step}</strong>
                  {st.question_index > 0 ? <Badge>Q{st.question_index}{st.attempt > 0 ? ` · 重试#${st.attempt}` : ''}</Badge> : null}
                  <span className="text-[var(--ll-muted)] truncate max-w-[320px]">{st.input_summary}</span>
                </div>
                <div className="flex items-center gap-2 ll-mono text-[11px] text-[var(--ll-muted)]">
                  <span className="inline-flex items-center gap-0.5"><Clock className="w-3 h-3" />{st.latency_ms}ms</span>
                  <span>{st.tokens} tok</span>
                  <span>${st.cost_usd.toFixed(4)}</span>
                </div>
              </li>
            ))}
          </ol>
        </div>
      ) : null}
    </SurfaceCard>
  );
}
