import { useWorkspace } from '../../stores/WorkspaceContext';
import { BookmarkPlus, Check, Copy, Download } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  createGoldenCase,
  downloadOtelJson,
  fetchTraceDetailV3,
  type AgentRunV3,
  type TraceCallRecord,
} from '../../services/phase3Api';
import {
  compareEvalRuns,
  listAgentTraces,
  listEvalRuns,
  listSkills,
  triggerEvalRun,
  type AgentSpan,
  type EvalComparison,
  type EvalRun,
  type SkillProfile,
} from '../../shared/agentApi';
import type { CoreEndpoint } from '../../shared/desktop';
import { AGENT_TYPE_LABELS, labelOf, USAGE_STATUS_LABELS } from '../../shared/labels';
import { Badge, Button } from '../../ui/primitives';
import { AccentEvolutionPanel } from './AccentEvolutionPanel';
import { GoldenEvalPanel } from './GoldenEvalPanel';
import { RSIPanel } from './RSIPanel';

type OpsFocus = 'all' | 'eval' | 'rsi' | 'traces';

function prettyJson(raw?: string): string {
  if (!raw) return '{}';
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

function JsonPreviewBlock({ label, raw }: { label: string; raw?: string }) {
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);
  const formatted = prettyJson(raw);
  return (
    <div className="mt-1.5">
      <div className="flex items-center justify-between text-[11px] text-[var(--ll-muted)] mb-0.5">
        <span>{label}</span>
        <button
          type="button"
          onClick={async () => {
            setCopyFailed(false);
            try {
              await navigator.clipboard.writeText(formatted);
              setCopied(true);
              setTimeout(() => setCopied(false), 1500);
            } catch {
              setCopyFailed(true);
            }
          }}
          className="inline-flex items-center gap-1 bg-transparent border-0 text-[var(--ll-muted)] hover:text-[var(--ll-text)] cursor-pointer text-[11px]"
        >
          {copied ? <Check className="w-3 h-3 text-[var(--ll-success)]" /> : <Copy className="w-3 h-3" />}
          {copyFailed ? '复制失败，请手动选择' : copied ? '已复制' : '复制 JSON'}
        </button>
      </div>
      <pre className="code-box m-0">{formatted}</pre>
    </div>
  );
}

function evalScore(run: EvalRun) {
  return run.overall_score == null
    ? `未出总分（${run.scored_cases ?? 0}/${run.cases.length} 项已评分）`
    : `${run.overall_score.toFixed(1)}%`;
}

export function AgentOpsView({ endpoint }: { endpoint: CoreEndpoint }) {
  const [focus, setFocus] = useState<OpsFocus>('all');
  const [traces, setTraces] = useState<AgentRunV3[]>([]);
  const [agentFilter, setAgentFilter] = useState('');
  const [selectedRun, setSelectedRun] = useState<AgentRunV3 | null>(null);
  const [spans, setSpans] = useState<AgentSpan[]>([]);
  const [traceCalls, setTraceCalls] = useState<TraceCallRecord[]>([]);

  const [evalRuns, setEvalRuns] = useState<EvalRun[]>([]);
  const [skills, setSkills] = useState<SkillProfile[]>([]);
  const [evalLabel, setEvalLabel] = useState('v2-stem-check');
  const { activeCourse } = useWorkspace();
  const [evalSkill, setEvalSkill] = useState('cs-algorithms-systems');
  useEffect(() => {
    if (activeCourse) setEvalSkill(activeCourse.skill_id || 'general-academic');
  }, [activeCourse?.id, activeCourse?.skill_id]);
  const [activeEval, setActiveEval] = useState<EvalRun | null>(null);
  const [compareA, setCompareA] = useState('');
  const [compareB, setCompareB] = useState('');
  const [comparison, setComparison] = useState<EvalComparison | null>(null);

  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [traceError, setTraceError] = useState<string | null>(null);
  const loadRequest = useRef(0);
  const traceRequest = useRef(0);
  const baseRun = evalRuns.find(run => run.id === compareA);
  const compatibleRuns = evalRuns.filter(run => run.id !== compareA && run.suite_name === baseRun?.suite_name &&
    run.overall_score != null && baseRun?.overall_score != null);
  const actualCompareB = compatibleRuns.some(run => run.id === compareB) ? compareB : compatibleRuns[0]?.id ?? '';

  const loadAll = useCallback(async () => {
    const request = ++loadRequest.current;
    try {
      const [trList, evList, sks] = await Promise.all([
        listAgentTraces(endpoint, agentFilter), listEvalRuns(endpoint), listSkills(endpoint),
      ]);
      if (request !== loadRequest.current) return;
      setTraces(trList);
      setEvalRuns(evList);
      setSkills(sks);
      setEvalSkill(prev => sks.some(skill => skill.id === prev) ? prev : sks[0]?.id ?? '');
      if (evList[0]) {
        setActiveEval(prev => prev ?? evList[0]);
        setCompareA(prev => evList.some(run => run.id === prev) ? prev : evList[Math.min(1, evList.length - 1)].id);
      }
      setLoadError(null);
    } catch (err) {
      if (request === loadRequest.current) setLoadError(err instanceof Error ? err.message : '读取 AgentOps 记录失败');
    }
  }, [endpoint, agentFilter]);

  useEffect(() => {
    void loadAll();
    return () => { loadRequest.current++; };
  }, [loadAll]);

  useEffect(() => {
    setSelectedRun(null);
    setSpans([]);
    setTraceCalls([]);
    setTraceError(null);
    return () => { traceRequest.current++; };
  }, [endpoint, agentFilter]);

  async function handleSelectTrace(runId: string) {
    const request = ++traceRequest.current;
    setTraceError(null);
    setSelectedRun(null);
    setSpans([]);
    setTraceCalls([]);
    try {
      const detail = await fetchTraceDetailV3(endpoint, runId);
      if (request !== traceRequest.current) return;
      setSelectedRun(detail.run);
      setSpans(detail.spans);
      setTraceCalls(detail.calls ?? []);
    } catch (err) {
      if (request === traceRequest.current) setTraceError(err instanceof Error ? err.message : '读取轨迹详情失败');
    }
  }

  async function handleExportTraceOtel(runId: string) {
    try {
      const json = await downloadOtelJson(endpoint, 'trace', runId);
      const blob = new Blob([json], { type: 'application/json;charset=utf-8' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `lecture-lens-trace-${runId.slice(0, 8)}-otel.json`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      setTraceError(err instanceof Error ? err.message : '导出 OTel JSON 失败');
    }
  }

  async function handlePromoteTraceToGolden(runId: string) {
    try {
      await createGoldenCase(endpoint, { trace_run_id: runId });
      setNotice(`已将轨迹 ${runId.slice(0, 8)} 沉淀至黄金评测集。`);
    } catch (err) {
      setTraceError(err instanceof Error ? err.message : '转存黄金用例失败');
    }
  }

  async function handleRunEval(mode: 'offline' | 'workflow' | 'live_judge') {
    setBusy(true);
    setNotice(null);
    try {
      const run = await triggerEvalRun(endpoint, {
        mode,
        label: evalLabel.trim() || `${mode}-${evalSkill}`,
        skill_id: evalSkill,
      });
      setActiveEval(run);
      setNotice(`评测完成（${run.label}）。${run.overall_score == null ? '部分项目未评分' : `综合得分 ${run.overall_score.toFixed(1)}%`}${mode === 'live_judge' ? `，USD 计费估算 $${run.total_cost.toFixed(5)}` : ''}。`);
      await loadAll();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '运行评测失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleCompare() {
    if (!compareA || !actualCompareB) return;
    setBusy(true);
    try {
      const cmp = await compareEvalRuns(endpoint, compareA, actualCompareB);
      setComparison(cmp);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '对比评测失败');
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="workspace-stack">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="m-0 text-[18px] font-semibold">AgentOps 评测、自进化与轨迹追踪台</h2>
          <p className="mt-0.5 mb-0 text-[12.5px] text-[var(--ll-muted)]">自动化评测门禁、黄金集回归、教授口音与 RSI 进化、以及完整 Span 调用树。</p>
        </div>
        <div className="nav-tabs" role="tablist" aria-label="AgentOps 模块筛选">
          {[
            { id: 'all' as const, label: '全部模块' },
            { id: 'eval' as const, label: '评测与黄金集' },
            { id: 'rsi' as const, label: 'RSI 与口音进化' },
            { id: 'traces' as const, label: '轨迹追踪' },
          ].map(t => (
            <button key={t.id} type="button" role="tab" aria-selected={focus === t.id} onClick={() => setFocus(t.id)} className={`tab ${focus === t.id ? 'active' : ''}`}>
              {t.label}
            </button>
          ))}
        </div>
      </div>

      {notice ? <p role="status" className="banner info">{notice}</p> : null}
      {loadError ? <p role="alert" className="banner error">{loadError} <button type="button" className="btn secondary small ml-2" onClick={() => void loadAll()}>重试</button></p> : null}

      {focus === 'all' || focus === 'eval' ? (
      <section className="card" aria-label="自动化评测台">
        <div className="section-head">
          <h2>自动化评测（Eval Harness）</h2>
          <div className="btn-row">
            <button type="button" className="btn primary small" disabled={busy || !evalSkill} onClick={() => void handleRunEval('offline')}>
              运行离线 0-Token 基准（8 项）
            </button>
            <button type="button" className="btn secondary small" disabled={busy || !evalSkill} onClick={() => void handleRunEval('workflow')}>
              运行本地业务评测（4 项）
            </button>
            <button type="button" className="btn secondary small" disabled={busy || !evalSkill} onClick={() => void handleRunEval('live_judge')}>
              运行在线业务评测与 Judge
            </button>
          </div>
        </div>
        <div className="inline-form">
          <input value={evalLabel} onChange={e => setEvalLabel(e.target.value)} placeholder="版本/实验标签，如 cs-skill-v2" aria-label="评测实验标签" />
          <select value={evalSkill} onChange={e => setEvalSkill(e.target.value)} aria-label="评测目标 Skill">
            {skills.map(s => (
              <option key={s.id} value={s.id}>{s.name} ({s.id})</option>
            ))}
          </select>
        </div>

        {activeEval ? (
          <div className="stack-sm">
            <p>
              <strong>{activeEval.label}</strong> · Skill <code>{activeEval.skill_id}</code>
              {activeEval.provenance?.skill_version && <> v{activeEval.provenance.skill_version}</>}
              {activeEval.provenance?.skill_revision && <> · <code>{activeEval.provenance.skill_revision.slice(0, 12)}</code></>}
              {' '}· 模式 <code>{activeEval.mode}</code> · <strong>{evalScore(activeEval)}</strong>
            </p>
            {activeEval.provenance?.models?.length ? (
              <ul className="item-list" aria-label="实测模型">
                {activeEval.provenance.models.map(m => (
                  <li key={JSON.stringify([m.feature, m.provider, m.model])}>
                    <code>{m.feature}</code> · {m.provider}/{m.model} · {m.requests} 次
                  </li>
                ))}
              </ul>
            ) : null}
            <ul className="item-list">
              {activeEval.cases.map(c => (
                <li key={c.id} className="list-item">
                  <span>
                    <strong>{c.name}</strong> · {c.skipped ? '未评分' : `${c.passed ? '通过' : '未通过'} (${(c.score * 100).toFixed(0)}%)`}
                  </span>
                  <span className="hint">{c.detail} · {c.duration_ms}ms</span>
                </li>
              ))}
            </ul>
          </div>
        ) : (
          <p className="hint">业务评测使用隔离样本运行精修、答疑、辅导和批改。在线模式会发送这些样本并使用模型评分。</p>
        )}

        {evalRuns.length >= 2 ? (
          <div className="stack-sm">
            <h3>跨版本 / 跨 Skill 历史对比面板</h3>
            <div className="inline-form">
              <select value={compareA} onChange={e => { setCompareA(e.target.value); setComparison(null); }} aria-label="基准评测 Run A">
                {evalRuns.map(r => (
                  <option key={r.id} value={r.id}>基准 A: {r.label} ({r.skill_id} · {evalScore(r)})</option>
                ))}
              </select>
              <select value={actualCompareB} onChange={e => { setCompareB(e.target.value); setComparison(null); }} aria-label="对照评测 Run B">
                {compatibleRuns.length === 0 ? <option value="">暂无同套评测记录</option> : null}
                {compatibleRuns.map(r => (
                  <option key={r.id} value={r.id}>对照 B: {r.label} ({r.skill_id} · {evalScore(r)})</option>
                ))}
              </select>
              <button type="button" className="btn secondary small" disabled={busy || !actualCompareB} onClick={() => void handleCompare()}>
                生成差值对比
              </button>
            </div>
            {comparison ? (
              <div className="table-wrap">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>评测维度</th>
                    <th>基准 A ({comparison.run_a.label})</th>
                    <th>对照 B ({comparison.run_b.label})</th>
                    <th>变化 (B - A)</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td><strong>综合得分</strong></td>
                    <td>{evalScore(comparison.run_a)}</td>
                    <td>{evalScore(comparison.run_b)}</td>
                    <td>{comparison.overall_delta >= 0 ? '+' : ''}{comparison.overall_delta.toFixed(1)}%</td>
                  </tr>
                  <tr>
                    <td>Skill 修订</td>
                    <td>{comparison.run_a.provenance?.skill_revision?.slice(0, 12) ?? '未记录'}</td>
                    <td>{comparison.run_b.provenance?.skill_revision?.slice(0, 12) ?? '未记录'}</td>
                    <td />
                  </tr>
                  <tr>
                    <td>模型</td>
                    <td>{comparison.run_a.model}</td>
                    <td>{comparison.run_b.model}</td>
                    <td />
                  </tr>
                  {Object.entries(comparison.metric_deltas).map(([metric, delta]) => (
                    <tr key={metric}>
                      <td><code>{metric}</code></td>
                      <td>{(comparison.run_a.metrics[metric] ?? 0).toFixed(1)}%</td>
                      <td>{(comparison.run_b.metrics[metric] ?? 0).toFixed(1)}%</td>
                      <td>{delta >= 0 ? '+' : ''}{delta.toFixed(1)}%</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              </div>
            ) : null}
          </div>
        ) : null}
      </section>
      ) : null}

      {focus === 'all' || focus === 'eval' ? (
        <GoldenEvalPanel endpoint={endpoint} skillId={evalSkill} onEvalCompleted={() => void loadAll()} />
      ) : null}

      {focus === 'all' || focus === 'rsi' ? (
        <>
          <AccentEvolutionPanel endpoint={endpoint} />
          <RSIPanel endpoint={endpoint} skills={skills} onEvalSaved={() => void loadAll()} />
        </>
      ) : null}

      {focus === 'all' || focus === 'traces' ? (
      <section className="split-two" aria-label="Agent 轨迹追踪器">
        <article className="card">
          <div className="section-head">
            <h2>Agent 运行轨迹列表（Trace Inspector）</h2>
            <select value={agentFilter} onChange={e => setAgentFilter(e.target.value)} aria-label="筛选 Agent 类型">
              <option value="">全部 Agent</option>
              <option value="agentic_rag">跨语言 RAG</option>
              <option value="socratic_tutor">苏格拉底导师</option>
              <option value="codeact_verifier">CodeAct 验算</option>
              <option value="repair_critic">字幕精修校验</option>
              <option value="mcp_server">Codex MCP 服务</option>
              <option value="canvas_sync">Canvas 同步</option>
              <option value="eval_judge">评测裁判</option>
              <option value="rsi_evolve">RSI 自进化</option>
            </select>
          </div>
          <ul className="item-list">
            {traces.map(run => (
              <li key={run.id} className={selectedRun?.id === run.id ? 'list-item active' : 'list-item'}>
                <button type="button" className="link-btn" onClick={() => void handleSelectTrace(run.id)}>
                  <span>
                    <strong>{labelOf(AGENT_TYPE_LABELS, run.agent_type)}</strong> · {labelOf(USAGE_STATUS_LABELS, run.status)} · {run.total_steps} 步 · {run.latency_ms}ms
                  </span>
                  <span className="hint">{run.input_summary}</span>
                </button>
              </li>
            ))}
            {traces.length === 0 ? <li className="hint">暂无运行轨迹，使用 AI 导师、Codex MCP、Canvas 同步或评测台后将实时记录。</li> : null}
          </ul>
        </article>

        <article className="card">
          <h2>Span 瀑布流调用树</h2>
          {traceError ? <p role="alert" className="banner error">{traceError}</p> : null}
          {selectedRun ? (
            <div className="stack-sm">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="hint m-0">
                  Run <code>{selectedRun.id.slice(0, 8)}</code> · Skill: <code>{selectedRun.skill_id || '-'}</code> · Tokens:{' '}
                  {selectedRun.total_tokens} (Cache Hit: {selectedRun.cache_hit_tokens}
                  {selectedRun.cache_hit_ratio !== undefined ? ` / ${Math.round(selectedRun.cache_hit_ratio * 100)}%` : ''}) · 费用: ${selectedRun.estimated_cost.toFixed(5)}
                </p>
                <div className="flex items-center gap-1.5">
                  <Button size="xs" variant="secondary" onClick={() => void handlePromoteTraceToGolden(selectedRun.id)}>
                    <BookmarkPlus className="w-3.5 h-3.5" /> 加为黄金用例
                  </Button>
                  <Button size="xs" variant="secondary" onClick={() => void handleExportTraceOtel(selectedRun.id)}>
                    <Download className="w-3.5 h-3.5" /> 导出 OTel
                  </Button>
                </div>
              </div>

              {traceCalls.length > 0 ? (
                <div className="p-3 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] space-y-2" aria-label="Context Engineering 预算分析">
                  <p className="m-0 text-[12px] font-semibold">Context Engineering 槽位预算与 Prefix Cache</p>
                  {traceCalls.map((call, idx) => {
                    const shares = call.context_budget?.slot_shares ?? {};
                    const slotColors: Record<string, string> = {
                      system: 'bg-blue-500',
                      memory: 'bg-violet-500',
                      evidence: 'bg-emerald-500',
                      history: 'bg-amber-500',
                      output: 'bg-slate-400',
                    };
                    return (
                      <div key={idx} className="space-y-1 text-[11.5px]">
                        <div className="flex flex-wrap items-center justify-between gap-1">
                          <span className="font-medium ll-mono">{call.feature} · {call.provider_route?.provider}/{call.provider_route?.model}</span>
                          <div className="flex items-center gap-1.5">
                            <Badge tone="success">Cache {Math.round((call.cache_hit_ratio ?? 0) * 100)}%</Badge>
                            {call.context_budget?.clipped_fragments ? (
                              <Badge tone="warn">裁剪 {call.context_budget.clipped_fragments} 段</Badge>
                            ) : null}
                            <span className="ll-mono text-[var(--ll-muted)]">{call.prompt_tokens} / {call.context_budget?.max_context_tokens ?? '-'}</span>
                          </div>
                        </div>
                        {Object.keys(shares).length > 0 ? (
                          <div className="h-2 w-full rounded-full bg-[var(--ll-border)] overflow-hidden flex">
                            {Object.entries(shares).map(([slot, ratio]) => (
                              <div
                                key={slot}
                                title={`${slot}: ${Math.round(ratio * 100)}%`}
                                className={slotColors[slot] ?? 'bg-sky-400'}
                                style={{ width: `${Math.max(1, Math.min(100, ratio * 100))}%` }}
                              />
                            ))}
                          </div>
                        ) : null}
                      </div>
                    );
                  })}
                </div>
              ) : null}

              <ol className="span-list">
                {spans.map(sp => (
                  <li key={sp.id} className="span-card">
                    <div className="section-head">
                      <strong>#{sp.seq_index} [{sp.span_type}] {sp.name}</strong>
                      <span className="hint">{sp.status} · {sp.latency_ms}ms · {sp.tokens} tok</span>
                    </div>
                    <details>
                      <summary className="hint cursor-pointer">展开 Input / Output JSON</summary>
                      <JsonPreviewBlock label="Input JSON" raw={sp.input_json} />
                      <JsonPreviewBlock label="Output JSON" raw={sp.output_json} />
                    </details>
                  </li>
                ))}
              </ol>
            </div>
          ) : (
            <p className="hint">在左侧点击任意一次 Agent 运行记录，查看完整的 Plan → Tool → Retrieval → Sandbox → Verify 调用链。</p>
          )}
        </article>
      </section>
      ) : null}
    </div>
  );
}
