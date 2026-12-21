import { Download, Play, Plus, ShieldCheck, Trash2 } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import {
  createGoldenCase,
  deleteGoldenCase,
  downloadOtelJson,
  listGoldenCases,
  runGoldenAB,
  runGoldenEval,
  type EvalComparisonV3,
  type EvalRunV3,
  type GoldenCase,
} from '../../services/phase3Api';
import type { CoreEndpoint } from '../../shared/desktop';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { Badge, Button, SurfaceCard } from '../../ui/primitives';

function formatGoldenField(value: unknown): string {
  if (value == null) return '';
  if (typeof value === 'string') return value;
  if (typeof value === 'number' || typeof value === 'boolean') return String(value);
  if (typeof value === 'object') {
    const obj = value as Record<string, unknown>;
    for (const key of ['question', 'prompt', 'text', 'message', 'input', 'rubric', 'answer']) {
      if (typeof obj[key] === 'string' && obj[key].trim()) return obj[key];
    }
    try {
      return JSON.stringify(value);
    } catch {
      return String(value);
    }
  }
  return String(value);
}

function triggerJsonDownload(filename: string, content: string) {
  const blob = new Blob([content], { type: 'application/json;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}

export function GoldenEvalPanel({
  endpoint,
  skillId,
  onEvalCompleted,
}: {
  endpoint: CoreEndpoint;
  skillId: string;
  onEvalCompleted?: () => void;
}) {
  const { activeCourseId } = useWorkspace();
  const [cases, setCases] = useState<GoldenCase[]>([]);
  const [inputContext, setInputContext] = useState('');
  const [expectedRubric, setExpectedRubric] = useState('');
  const [cycleIdInput, setCycleIdInput] = useState('');
  const [latestRun, setLatestRun] = useState<EvalRunV3 | null>(null);
  const [abResult, setAbResult] = useState<EvalComparisonV3 | null>(null);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const loadCases = useCallback(async () => {
    try {
      const list = await listGoldenCases(endpoint, { courseId: activeCourseId || undefined, skillId: skillId || undefined });
      setCases(list);
    } catch {
      // Older mock tests may not mock /evals/golden.
    }
  }, [endpoint, activeCourseId, skillId]);

  useEffect(() => {
    void loadCases();
  }, [loadCases]);

  async function handleAddCase(e: React.FormEvent) {
    e.preventDefault();
    if (!inputContext.trim() || !expectedRubric.trim()) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const numVal = Number(expectedRubric.trim());
      const expected = !Number.isNaN(numVal) && /^-?\d+(?:\.\d+)?$/.test(expectedRubric.trim()) ? numVal : expectedRubric.trim();
      await createGoldenCase(endpoint, {
        course_id: activeCourseId || undefined,
        skill_id: skillId || undefined,
        input_context: inputContext.trim(),
        expected_scalar_or_rubric: expected,
      });
      setInputContext('');
      setExpectedRubric('');
      setNotice('已新增黄金评测用例，将在学科回放与 RSI 晋升门禁中生效。');
      await loadCases();
    } catch (err) {
      setError(err instanceof Error ? err.message : '创建黄金用例失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteCase(id: string) {
    setBusy(true);
    setError(null);
    try {
      await deleteGoldenCase(endpoint, id);
      await loadCases();
    } catch (err) {
      setError(err instanceof Error ? err.message : '删除用例失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleRunGolden() {
    if (!skillId) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const run = await runGoldenEval(endpoint, skillId, `golden-${skillId}`);
      setLatestRun(run);
      setNotice(`黄金集回放完成：得分 ${run.overall_score != null ? `${run.overall_score.toFixed(1)}%` : '部分已评'}。`);
      onEvalCompleted?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : '运行黄金集回放失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleRunAB() {
    if (!cycleIdInput.trim()) return;
    setBusy(true);
    setError(null);
    try {
      const cmp = await runGoldenAB(endpoint, cycleIdInput.trim());
      setAbResult(cmp);
      onEvalCompleted?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : '运行 Golden A/B 对比失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleExportEvalOtel(runId: string) {
    try {
      const json = await downloadOtelJson(endpoint, 'eval', runId);
      triggerJsonDownload(`lecture-lens-eval-${runId.slice(0, 8)}-otel.json`, json);
    } catch (err) {
      setError(err instanceof Error ? err.message : '导出 OTel 失败');
    }
  }

  return (
    <SurfaceCard aria-label="黄金评测集与轨迹回归门禁">
      <div className="flex flex-wrap items-center justify-between gap-2 mb-3">
        <div>
          <h3 className="m-0 text-[15px] font-semibold flex items-center gap-2">
            <ShieldCheck className="w-4 h-4 text-[var(--ll-accent)]" />
            Golden Dataset 黄金集与四维轨迹回归台
          </h3>
          <p className="mt-1 mb-0 text-[12.5px] text-[var(--ll-muted)]">
            沉淀真实课堂/导师/错题样本作为客观回归门禁，支持工具轨迹、引用忠实度、缓存命中率、P95 延迟与 OTLP 导出。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="primary" disabled={busy || !skillId} onClick={() => void handleRunGolden()}>
            <Play className="w-3.5 h-3.5" /> 回放黄金集 ({cases.length})
          </Button>
          {latestRun ? (
            <Button size="sm" variant="secondary" onClick={() => void handleExportEvalOtel(latestRun.id)}>
              <Download className="w-3.5 h-3.5" /> 导出 OTel JSON
            </Button>
          ) : null}
        </div>
      </div>

      <form className="grid grid-cols-1 md:grid-cols-5 gap-2 text-[12.5px] mb-3" onSubmit={e => void handleAddCase(e)}>
        <input
          value={inputContext}
          onChange={e => setInputContext(e.target.value)}
          placeholder="输入测试题干或学生提问（如 Calculate d/dx(x^3) at x=2）"
          className="md:col-span-2 px-2.5 py-1.5 rounded-lg border"
        />
        <input
          value={expectedRubric}
          onChange={e => setExpectedRubric(e.target.value)}
          placeholder="期望标量答案或评分要点（如 12）"
          className="md:col-span-2 px-2.5 py-1.5 rounded-lg border"
        />
        <Button type="submit" size="sm" variant="secondary" disabled={busy || !inputContext.trim() || !expectedRubric.trim()}>
          <Plus className="w-3.5 h-3.5" /> 添加黄金用例
        </Button>
      </form>

      <div className="flex flex-wrap items-center gap-2 mb-3 text-[12.5px]">
        <input
          value={cycleIdInput}
          onChange={e => setCycleIdInput(e.target.value)}
          placeholder="输入 RSI Cycle ID 进行候选版本 Golden A/B 对比"
          className="flex-1 min-w-[240px] px-2.5 py-1.5 rounded-lg border ll-mono"
        />
        <Button size="sm" variant="secondary" disabled={busy || !cycleIdInput.trim()} onClick={() => void handleRunAB()}>
          运行 Golden A/B 门禁
        </Button>
      </div>

      {error ? <p role="alert" className="banner error mb-2">{error}</p> : null}
      {notice ? <p role="status" className="banner info mb-2">{notice}</p> : null}

      {latestRun?.trajectory_scores ? (
        <div className="flex flex-wrap gap-2 mb-3">
          <Badge tone="accent">平均 Token: {Math.round(latestRun.trajectory_scores.avg_tokens ?? 0)}</Badge>
          <Badge tone="success">Cache 命中: {Math.round((latestRun.trajectory_scores.cache_hit_ratio ?? 0) * 100)}%</Badge>
          <Badge className="ll-mono">P95 延迟: {Math.round(latestRun.trajectory_scores.p95_ms ?? 0)}ms</Badge>
          <Badge className="ll-mono">均次费用: ${(latestRun.trajectory_scores.avg_cost_usd ?? 0).toFixed(5)}</Badge>
        </div>
      ) : null}

      {abResult?.changes && abResult.changes.length > 0 ? (
        <div className="mb-3 p-3 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)]">
          <p className="m-0 mb-2 text-[12.5px] font-semibold">
            A/B 回归对比：总分变化 {abResult.overall_delta >= 0 ? '+' : ''}{abResult.overall_delta.toFixed(1)}%
          </p>
          <div className="space-y-1">
            {abResult.changes.map(ch => (
              <div key={ch.case_id} className="flex items-center justify-between text-[12px]">
                <span className="ll-mono">{ch.case_id}</span>
                <Badge tone={ch.regression ? 'danger' : ch.change.includes('pass') ? 'success' : 'neutral'}>
                  {ch.change} {ch.regression ? '(退化拦截)' : ''}
                </Badge>
              </div>
            ))}
          </div>
        </div>
      ) : null}

      {cases.length > 0 ? (
        <div className="space-y-1.5 max-h-[220px] overflow-y-auto ll-scrollbar">
          {cases.map(c => (
            <div key={c.id} className="px-3 py-2 rounded-lg bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] flex items-center justify-between gap-2 text-[12px]">
              <div className="min-w-0">
                <div className="flex items-center gap-1.5">
                  <Badge>{c.source_kind || 'manual'}</Badge>
                  <span className="font-medium truncate">{formatGoldenField(c.input_context)}</span>
                </div>
                <p className="m-0 mt-0.5 text-[11.5px] text-[var(--ll-muted)] truncate">期望：{formatGoldenField(c.expected_scalar_or_rubric)}</p>
              </div>
              <Button size="xs" variant="ghost" onClick={() => void handleDeleteCase(c.id)} aria-label="删除黄金用例">
                <Trash2 className="w-3.5 h-3.5 text-[var(--ll-danger)]" />
              </Button>
            </div>
          ))}
        </div>
      ) : (
        <p className="m-0 text-[12.5px] text-[var(--ll-muted)]">当前尚无黄金用例，可从上方手动添加，或在 AI 导师回复中一键转存。</p>
      )}
    </SurfaceCard>
  );
}
