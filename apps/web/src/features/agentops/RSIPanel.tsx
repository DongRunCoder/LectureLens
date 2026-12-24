import { useCallback, useEffect, useRef, useState } from 'react';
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
import { listCourses, type Course } from '../../shared/api';
import { labelOf, RSI_STATUS_LABELS } from '../../shared/labels';

export function RSIPanel({ endpoint, skills, onEvalSaved }: { endpoint: CoreEndpoint; skills: SkillProfile[]; onEvalSaved: () => void }) {
  const [signals, setSignals] = useState<RSISignal[]>([]);
  const [cycles, setCycles] = useState<RSICycle[]>([]);
  const [rules, setRules] = useState<RSILearnedRule[]>([]);
  const [targetType, setTargetType] = useState<'skill' | 'bilingual_rule' | 'codeact_macro'>('skill');
  const [targetId, setTargetId] = useState('cs-algorithms-systems');
  const [courses, setCourses] = useState<Course[]>([]);
  const [courseId, setCourseId] = useState('');
  const [mode, setMode] = useState<'offline' | 'live'>('offline');
  const [maxGen, setMaxGen] = useState(2);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const loadRequest = useRef(0);
  const selectedSkill = skills.some(s => s.id === targetId) ? targetId : skills[0]?.id ?? '';
  const selectedCourse = courses.some(c => c.id === courseId) ? courseId : courses[0]?.id ?? '';

  const loadAll = useCallback(async () => {
    const request = ++loadRequest.current;
    try {
      const [sigs, cycs, rls, courseList] = await Promise.all([
        fetchRSISignals(endpoint), listRSICycles(endpoint), listRSIRules(endpoint), listCourses(endpoint),
      ]);
      if (request !== loadRequest.current) return;
      setSignals(sigs);
      setCycles(cycs);
      setRules(rls);
      setCourses(courseList);
      setLoadError(null);
    } catch (err) {
      if (request === loadRequest.current) setLoadError(err instanceof Error ? err.message : '读取 RSI 记录失败');
    }
  }, [endpoint]);

  useEffect(() => {
    void loadAll();
    return () => { loadRequest.current++; };
  }, [loadAll]);

  async function handleEvolve() {
    setBusy(true);
    setNotice(null);
    try {
      const cyc = await triggerRSIEvolve(endpoint, {
        target_type: targetType,
        target_id: targetType === 'bilingual_rule' ? selectedCourse : targetType === 'skill' ? selectedSkill : '',
        mode: targetType === 'skill' ? mode : 'offline',
        max_generations: maxGen,
        budget_cap_usd: 0.05,
        auto_promote_low_risk: false,
      });
      setNotice(`RSI 进化完成（${cyc.status}）：${cyc.summary_zh}`);
      if (cyc.candidates.some(c => c.eval_run_id)) onEvalSaved();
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
      setNotice(`已发布 ${res.rule.title}`);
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
      setNotice('已回滚当前版本。');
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
          <h2>RSI 候选、评测与审批</h2>
          <p className="hint">
            Skill 通过在线行为对照后可审批。双语规则通过本地检索评测后可应用到所选课程。
          </p>
        </div>
        <button type="button" className="btn primary small"
          disabled={busy || (targetType === 'skill' && !selectedSkill) || (targetType === 'bilingual_rule' && !selectedCourse)}
          onClick={() => void handleEvolve()}>
          启动有界 RSI 进化
        </button>
      </div>

      {notice ? <p role="status" className="banner info">{notice}</p> : null}
      {loadError ? <p role="alert" className="banner error">{loadError} <button type="button" className="btn secondary small ml-2" onClick={() => void loadAll()}>重试</button></p> : null}

      <div className="inline-form">
        <select
          value={targetType}
          onChange={e => setTargetType(e.target.value as 'skill' | 'bilingual_rule' | 'codeact_macro')}
          aria-label="RSI 进化靶点"
        >
          <option value="skill">学科 SKILL.md 策略补丁（HITL）</option>
          <option value="bilingual_rule">课程双语检索规则</option>
          <option value="codeact_macro">CodeAct 验算脚本草稿</option>
        </select>
        {targetType === 'skill' ? (
          <select value={selectedSkill} onChange={e => setTargetId(e.target.value)} aria-label="RSI 目标 Skill">
            {skills.map(s => (
              <option key={s.id} value={s.id}>{s.name} ({s.id})</option>
            ))}
          </select>
        ) : null}
        {targetType === 'bilingual_rule' ? (
          <select value={selectedCourse} onChange={e => setCourseId(e.target.value)} aria-label="RSI 目标课程">
            {courses.length === 0 ? <option value="">暂无课程</option> : null}
            {courses.map(course => <option key={course.id} value={course.id}>{course.code} {course.title}</option>)}
          </select>
        ) : null}
        {targetType === 'skill' ? (
          <select value={mode} onChange={e => setMode(e.target.value as 'offline' | 'live')} aria-label="RSI 模式">
            <option value="offline">离线生成草稿</option>
            <option value="live">在线行为对照（估算预算 $0.05）</option>
          </select>
        ) : null}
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
            {rules.length === 0 ? <li className="hint">审批后可在这里查看发布记录。</li> : null}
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
                    <span className="badge">{labelOf(RSI_STATUS_LABELS, c.status)}</span>{' '}
                    {c.candidates.some(cand => cand.eval_run_id) ? (
                      <span className="hint">{c.baseline_score.toFixed(1)}% → {c.best_score.toFixed(1)}% · ${c.cost_usd.toFixed(4)}</span>
                    ) : null}
                  </div>
                  <p className="hint">{c.summary_zh}</p>
                  {c.candidates.map(cand => (
                    <div key={cand.id} className="span-card">
                      <strong>第 {cand.generation} 代</strong> · {cand.decision === 'accepted' ? '通过行为对照' : cand.decision === 'draft' ? '草稿' : '未通过'} ·{' '}
                      <span className="hint">{cand.decision_reason}</span>
                      {cand.patch_diff ? <pre className="code-box">{cand.patch_diff}</pre> : null}
                    </div>
                  ))}
                  <div className="btn-row">
                    {c.status === 'pending_approval' && c.candidates.some(cand => cand.decision === 'accepted' && cand.eval_run_id) ? (
                      <button type="button" className="btn primary small" disabled={busy} onClick={() => void handlePromote(c.id)}>
                        ✅ HITL 审批晋升
                      </button>
                    ) : null}
                    {c.status === 'promoted' && c.can_rollback ? (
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
