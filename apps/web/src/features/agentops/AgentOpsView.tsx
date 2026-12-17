import { useCallback, useEffect, useState } from 'react';
import {
  compareEvalRuns,
  fetchAgentTraceDetail,
  listAgentTraces,
  listEvalRuns,
  listSkills,
  triggerEvalRun,
  type AgentRun,
  type AgentSpan,
  type EvalComparison,
  type EvalRun,
  type SkillProfile,
} from '../../shared/agentApi';
import type { CoreEndpoint } from '../../shared/desktop';
import { RSIPanel } from './RSIPanel';

export function AgentOpsView({ endpoint }: { endpoint: CoreEndpoint }) {
  const [traces, setTraces] = useState<AgentRun[]>([]);
  const [agentFilter, setAgentFilter] = useState('');
  const [selectedRun, setSelectedRun] = useState<AgentRun | null>(null);
  const [spans, setSpans] = useState<AgentSpan[]>([]);

  const [evalRuns, setEvalRuns] = useState<EvalRun[]>([]);
  const [skills, setSkills] = useState<SkillProfile[]>([]);
  const [evalLabel, setEvalLabel] = useState('v2-stem-check');
  const [evalSkill, setEvalSkill] = useState('cs-algorithms-systems');
  const [activeEval, setActiveEval] = useState<EvalRun | null>(null);
  const [compareA, setCompareA] = useState('');
  const [compareB, setCompareB] = useState('');
  const [comparison, setComparison] = useState<EvalComparison | null>(null);

  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);

  const loadAll = useCallback(async () => {
    const [trList, evList, sks] = await Promise.all([
      listAgentTraces(endpoint, agentFilter).catch(() => []),
      listEvalRuns(endpoint).catch(() => []),
      listSkills(endpoint).catch(() => []),
    ]);
    setTraces(trList);
    setEvalRuns(evList);
    setSkills(sks);
    if (evList[0]) {
      setActiveEval(prev => prev ?? evList[0]);
      setCompareA(prev => prev || evList[Math.min(1, evList.length - 1)]?.id || '');
      setCompareB(prev => prev || evList[0].id);
    }
  }, [endpoint, agentFilter]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  async function handleSelectTrace(runId: string) {
    const detail = await fetchAgentTraceDetail(endpoint, runId);
    setSelectedRun(detail.run);
    setSpans(detail.spans);
  }

  async function handleRunEval(mode: 'offline' | 'live_judge') {
    setBusy(true);
    setNotice(null);
    try {
      const run = await triggerEvalRun(endpoint, {
        mode,
        label: evalLabel.trim() || `${mode}-${evalSkill}`,
        skill_id: evalSkill,
      });
      setActiveEval(run);
      setNotice(`评测完成（${run.label}）：综合得分 ${run.overall_score.toFixed(1)}%，费用 $${run.total_cost.toFixed(5)}`);
      await loadAll();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '运行评测失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleCompare() {
    if (!compareA || !compareB) return;
    setBusy(true);
    try {
      const cmp = await compareEvalRuns(endpoint, compareA, compareB);
      setComparison(cmp);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '对比评测失败');
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="workspace-stack">
      {notice ? <p role="status" className="banner info">{notice}</p> : null}

      <section className="card" aria-label="双层自动化评测台">
        <div className="section-head">
          <h2>双层自动化评测台（Eval Harness）</h2>
          <div className="btn-row">
            <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleRunEval('offline')}>
              运行离线 0-Token 基准（8 项）
            </button>
            <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleRunEval('live_judge')}>
              运行在线 DeepSeek Judge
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
              <strong>{activeEval.label}</strong> · Skill: <code>{activeEval.skill_id}</code> · 模式: <code>{activeEval.mode}</code> · 综合得分:{' '}
              <strong>{activeEval.overall_score.toFixed(1)}%</strong>
            </p>
            <ul className="item-list">
              {activeEval.cases.map(c => (
                <li key={c.id} className="list-item">
                  <span>
                    {c.passed ? '✅' : '❌'} <strong>{c.name}</strong> ({(c.score * 100).toFixed(0)}%)
                  </span>
                  <span className="hint">{c.detail} · {c.duration_ms}ms</span>
                </li>
              ))}
            </ul>
          </div>
        ) : (
          <p className="hint">点击「运行离线 0-Token 基准」立即评测中查英 RAG、引用核验、FSRS、Skill 隔离、Codex MCP 与 CodeAct 沙盒。</p>
        )}

        {evalRuns.length >= 2 ? (
          <div className="stack-sm">
            <h3>跨版本 / 跨 Skill 历史对比面板</h3>
            <div className="inline-form">
              <select value={compareA} onChange={e => setCompareA(e.target.value)} aria-label="基准评测 Run A">
                {evalRuns.map(r => (
                  <option key={r.id} value={r.id}>基准 A: {r.label} ({r.skill_id} · {r.overall_score.toFixed(1)}%)</option>
                ))}
              </select>
              <select value={compareB} onChange={e => setCompareB(e.target.value)} aria-label="对照评测 Run B">
                {evalRuns.map(r => (
                  <option key={r.id} value={r.id}>对照 B: {r.label} ({r.skill_id} · {r.overall_score.toFixed(1)}%)</option>
                ))}
              </select>
              <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleCompare()}>
                生成差值对比
              </button>
            </div>
            {comparison ? (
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
                    <td>{comparison.run_a.overall_score.toFixed(1)}%</td>
                    <td>{comparison.run_b.overall_score.toFixed(1)}%</td>
                    <td>{comparison.overall_delta >= 0 ? '+' : ''}{comparison.overall_delta.toFixed(1)}%</td>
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
            ) : null}
          </div>
        ) : null}
      </section>

      <RSIPanel endpoint={endpoint} skills={skills} />

      <section className="split-two" aria-label="Agent 轨迹追踪器">
        <article className="card">
          <div className="section-head">
            <h2>Agent 运行轨迹列表（Trace Inspector）</h2>
            <select value={agentFilter} onChange={e => setAgentFilter(e.target.value)} aria-label="筛选 Agent 类型">
              <option value="">全部 Agent</option>
              <option value="agentic_rag">agentic_rag</option>
              <option value="socratic_tutor">socratic_tutor</option>
              <option value="codeact_verifier">codeact_verifier</option>
              <option value="repair_critic">repair_critic</option>
              <option value="mcp_server">mcp_server (Codex)</option>
              <option value="canvas_sync">canvas_sync</option>
              <option value="eval_judge">eval_judge</option>
            </select>
          </div>
          <ul className="item-list">
            {traces.map(run => (
              <li key={run.id} className={selectedRun?.id === run.id ? 'list-item active' : 'list-item'}>
                <button type="button" className="link-btn" onClick={() => void handleSelectTrace(run.id)}>
                  <strong>{run.agent_type}</strong> · {run.status} · {run.total_steps} 步 · {run.latency_ms}ms
                  <span className="hint">{run.input_summary}</span>
                </button>
              </li>
            ))}
            {traces.length === 0 ? <li className="hint">暂无运行轨迹，使用 AI 导师、Codex MCP、Canvas 同步或评测台后将实时记录。</li> : null}
          </ul>
        </article>

        <article className="card">
          <h2>Span 瀑布流调用树</h2>
          {selectedRun ? (
            <div className="stack-sm">
              <p className="hint">
                Run <code>{selectedRun.id.slice(0, 8)}</code> · Skill: <code>{selectedRun.skill_id || '-'}</code> · Tokens:{' '}
                {selectedRun.total_tokens} (Cache Hit: {selectedRun.cache_hit_tokens}) · 费用: ${selectedRun.estimated_cost.toFixed(5)}
              </p>
              <ol className="span-list">
                {spans.map(sp => (
                  <li key={sp.id} className="span-card">
                    <div className="section-head">
                      <strong>#{sp.seq_index} [{sp.span_type}] {sp.name}</strong>
                      <span className="hint">{sp.status} · {sp.latency_ms}ms · {sp.tokens} tok</span>
                    </div>
                    <details>
                      <summary className="hint">展开 Input / Output JSON</summary>
                      <pre className="code-box">{sp.input_json}</pre>
                      <pre className="code-box">{sp.output_json}</pre>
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
    </div>
  );
}
