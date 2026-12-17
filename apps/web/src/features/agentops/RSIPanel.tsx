import { useCallback, useEffect, useState } from 'react';
import {
  fetchRSISignals,
  listRSICycles,
  listRSIRules,
  promoteRSICycle,
  rollbackRSICycle,
  triggerRSIEvolve,
  type RSICycle,
  type RSILearnedRule,
  type RSISignal,
  type SkillProfile,
} from '../../shared/agentApi';
import type { CoreEndpoint } from '../../shared/desktop';

export function RSIPanel({ endpoint, skills }: { endpoint: CoreEndpoint; skills: SkillProfile[] }) {
  const [signals, setSignals] = useState<RSISignal[]>([]);
  const [cycles, setCycles] = useState<RSICycle[]>([]);
  const [rules, setRules] = useState<RSILearnedRule[]>([]);
  const [targetType, setTargetType] = useState<'skill' | 'bilingual_rule' | 'codeact_macro'>('skill');
  const [targetId, setTargetId] = useState('cs-algorithms-systems');
  const [mode, setMode] = useState<'offline' | 'live'>('offline');
  const [maxGen, setMaxGen] = useState(2);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);

  const loadAll = useCallback(async () => {
    const [sigs, cycs, rls] = await Promise.all([
      fetchRSISignals(endpoint).catch(() => []),
      listRSICycles(endpoint).catch(() => []),
      listRSIRules(endpoint).catch(() => []),
    ]);
    setSignals(sigs);
    setCycles(cycs);
    setRules(rls);
  }, [endpoint]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  async function handleEvolve() {
    setBusy(true);
    setNotice(null);
    try {
      const cyc = await triggerRSIEvolve(endpoint, {
        target_type: targetType,
        target_id: targetId,
        mode,
        max_generations: maxGen,
        budget_cap_usd: 0.05,
        auto_promote_low_risk: false,
      });
      setNotice(`RSI 进化完成（${cyc.status}）：${cyc.summary_zh}`);
      await loadAll();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '启动 RSI 进化失败');
    } finally {
      setBusy(false);
    }
  }

  async function handlePromote(id: string) {
    setBusy(true);
    setNotice(null);
    try {
      const res = await promoteRSICycle(endpoint, id);
      setNotice(`✅ 已审批晋升生效：${res.rule.title}（支持随时一键回滚）`);
      await loadAll();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '审批晋升失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleRollback(id: string) {
    setBusy(true);
    setNotice(null);
    try {
      await rollbackRSICycle(endpoint, id);
      setNotice('↩️ 已无损回滚至进化前版本，规则已停用。');
      await loadAll();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '回滚失败');
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card" aria-label="有界可验证 RSI 自我进化引擎">
      <div className="section-head">
        <div>
          <h2>RSI 递归自我进化引擎（Bounded & Eval-Gated）</h2>
          <p className="hint">
            从失败轨迹、人工核验修改与 FSRS 错因中反思生成候选补丁，强制经过安全红线门控 + 帕累托校验，最多 3 代 + $0.05 预算熔断，HITL 审批晋升与一键回滚。
          </p>
        </div>
        <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleEvolve()}>
          启动有界 RSI 进化
        </button>
      </div>

      {notice ? <p role="status" className="banner info">{notice}</p> : null}

      <div className="inline-form">
        <select
          value={targetType}
          onChange={e => setTargetType(e.target.value as 'skill' | 'bilingual_rule' | 'codeact_macro')}
          aria-label="RSI 进化靶点"
        >
          <option value="skill">学科 SKILL.md 策略补丁（HITL）</option>
          <option value="bilingual_rule">跨语言检索/热词双语规则（0-Token 生效）</option>
          <option value="codeact_macro">CodeAct 可复用定量验算宏</option>
        </select>
        {targetType === 'skill' ? (
          <select value={targetId} onChange={e => setTargetId(e.target.value)} aria-label="RSI 目标 Skill">
            {(skills.length > 0 ? skills : [{ id: 'cs-algorithms-systems', name: 'CS 算法与系统工程' }]).map(s => (
              <option key={s.id} value={s.id}>{s.name} ({s.id})</option>
            ))}
          </select>
        ) : null}
        <select value={mode} onChange={e => setMode(e.target.value as 'offline' | 'live')} aria-label="RSI 模式">
          <option value="offline">离线 0-Token 确定性进化</option>
          <option value="live">在线 DeepSeek Reflector（硬熔断 $0.05）</option>
        </select>
        <select value={maxGen} onChange={e => setMaxGen(Number(e.target.value))} aria-label="最大递归代数">
          <option value={1}>最多 1 代</option>
          <option value={2}>最多 2 代</option>
          <option value={3}>最多 3 代（上限）</option>
        </select>
      </div>

      <div className="split-two">
        <div>
          <h3>自动捕获的待优化遥测信号（{signals.length}）</h3>
          <ul className="item-list">
            {signals.slice(0, 6).map((s, i) => (
              <li key={`${s.kind}-${i}`} className="list-item">
                <span><code>{s.kind}</code> {s.summary_zh}</span>
                <span className="hint">{s.detail}</span>
              </li>
            ))}
            {signals.length === 0 ? <li className="hint">当前暂无异常信号，仍可主动运行离线进化以蒸馏安全检查清单或跨语言规则。</li> : null}
          </ul>

          <h3>已沉淀的自进化资产（{rules.filter(r => r.active).length} 生效）</h3>
          <ul className="item-list">
            {rules.slice(0, 6).map(r => (
              <li key={r.id} className="list-item">
                <span>
                  {r.active ? '🟢' : '⚪'} <strong>{r.title}</strong> <code>{r.rule_type}</code>
                </span>
                <span className="hint">v{r.version}</span>
              </li>
            ))}
            {rules.length === 0 ? <li className="hint">审批晋升后，生效的 Skill 版本、双语别名与验算宏将在此列出。</li> : null}
          </ul>
        </div>

        <div>
          <h3>进化周期与多代门控记录（{cycles.length}）</h3>
          <ul className="item-list">
            {cycles.map(c => (
              <li key={c.id} className="list-item">
                <div className="stack-sm">
                  <div>
                    <strong>{c.target_type}:{c.target_id}</strong>{' '}
                    <span className="badge">{c.status}</span>{' '}
                    <span className="hint">{c.baseline_score.toFixed(1)}% → {c.best_score.toFixed(1)}% · ${c.cost_usd.toFixed(4)}</span>
                  </div>
                  <p className="hint">{c.summary_zh}</p>
                  {c.candidates.map(cand => (
                    <div key={cand.id} className="span-card">
                      <strong>Gen {cand.generation}</strong> · {cand.decision === 'accepted' ? '✅ 通过门控' : '⛔ 驳回'} ·{' '}
                      <span className="hint">{cand.decision_reason}</span>
                      {cand.patch_diff ? <pre className="code-box">{cand.patch_diff}</pre> : null}
                    </div>
                  ))}
                  <div className="btn-row">
                    {c.status === 'pending_approval' ? (
                      <button type="button" className="btn primary small" disabled={busy} onClick={() => void handlePromote(c.id)}>
                        ✅ HITL 审批晋升
                      </button>
                    ) : null}
                    {c.status === 'promoted' ? (
                      <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleRollback(c.id)}>
                        ↩️ 一键回滚
                      </button>
                    ) : null}
                  </div>
                </div>
              </li>
            ))}
            {cycles.length === 0 ? <li className="hint">点击「启动有界 RSI 进化」运行首次安全门控自我改进。</li> : null}
          </ul>
        </div>
      </div>
    </section>
  );
}
