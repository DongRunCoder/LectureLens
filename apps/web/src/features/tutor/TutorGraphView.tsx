import { useCallback, useEffect, useState } from 'react';
import { listCourses, type Course } from '../../shared/api';
import {
  addCourseMemory,
  askCourseAgent,
  buildCourseGraph,
  completeTutorSession,
  createTutorSession,
  deleteMemoryItem,
  execCodeActSandbox,
  fetchCourseGraph,
  fetchCourseMemory,
  fetchTutorSession,
  indexCourseRAG,
  listSkills,
  listTutorSessions,
  sendTutorTurn,
  traceConceptPrerequisites,
  updateCourseSkill,
  type AgentAskResponse,
  type CourseGraph,
  type FSRSMasteryItem,
  type MemoryItem,
  type PrerequisiteChain,
  type SandboxResult,
  type SkillProfile,
  type TutorMessage,
  type TutorSession,
} from '../../shared/agentApi';
import type { CoreEndpoint } from '../../shared/desktop';
import { CrossCourseROIPanel } from './CrossCourseROIPanel';

type SubTab = 'socratic' | 'rag_graph' | 'cross_roi' | 'memory_sandbox';

export function TutorGraphView({ endpoint }: { endpoint: CoreEndpoint }) {
  const [courses, setCourses] = useState<Course[]>([]);
  const [skills, setSkills] = useState<SkillProfile[]>([]);
  const [courseId, setCourseId] = useState('');
  const [subTab, setSubTab] = useState<SubTab>('socratic');
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Socratic state
  const [sessions, setSessions] = useState<TutorSession[]>([]);
  const [activeSession, setActiveSession] = useState<TutorSession | null>(null);
  const [messages, setMessages] = useState<TutorMessage[]>([]);
  const [newTopic, setNewTopic] = useState('');
  const [turnInput, setTurnInput] = useState('');
  const [studentExpr, setStudentExpr] = useState('');
  const [expectedExpr, setExpectedExpr] = useState('');

  // Agentic RAG + Concept Graph state
  const [ragQuery, setRagQuery] = useState('');
  const [ragAnswer, setRagAnswer] = useState<AgentAskResponse | null>(null);
  const [graph, setGraph] = useState<CourseGraph | null>(null);
  const [traceTopic, setTraceTopic] = useState('');
  const [prereqChain, setPrereqChain] = useState<PrerequisiteChain | null>(null);

  // Memory + CodeAct Sandbox state
  const [memories, setMemories] = useState<MemoryItem[]>([]);
  const [mastery, setMastery] = useState<FSRSMasteryItem[]>([]);
  const [dueCount, setDueCount] = useState(0);
  const [memCategory, setMemCategory] = useState('preference');
  const [memContent, setMemContent] = useState('');
  const [sandboxCode, setSandboxCode] = useState("import sympy as sp\nx = sp.Symbol('x')\nprint('d/dx(x^3 + 2x) =', sp.diff(x**3 + 2*x, x))");
  const [sandboxRes, setSandboxRes] = useState<SandboxResult | null>(null);

  const loadBase = useCallback(async () => {
    const [cs, sks] = await Promise.all([listCourses(endpoint), listSkills(endpoint)]);
    setCourses(cs);
    setSkills(sks);
    setCourseId(prev => (prev && cs.some(c => c.id === prev) ? prev : cs[0]?.id ?? ''));
  }, [endpoint]);

  const loadCourseData = useCallback(async (cid: string) => {
    if (!cid) return;
    const [sessList, g, mem] = await Promise.all([
      listTutorSessions(endpoint, cid).catch(() => []),
      fetchCourseGraph(endpoint, cid).catch(() => null),
      fetchCourseMemory(endpoint, cid).catch(() => ({ memories: [], mastery: [], due_count: 0 })),
    ]);
    setSessions(sessList);
    setGraph(g);
    setMemories(mem.memories);
    setMastery(mem.mastery);
    setDueCount(mem.due_count);
    if (sessList[0]) {
      const detail = await fetchTutorSession(endpoint, sessList[0].id).catch(() => null);
      if (detail) {
        setActiveSession(detail.session);
        setMessages(detail.messages);
      }
    } else {
      setActiveSession(null);
      setMessages([]);
    }
  }, [endpoint]);

  useEffect(() => {
    void loadBase();
  }, [loadBase]);

  useEffect(() => {
    if (courseId) void loadCourseData(courseId);
  }, [courseId, loadCourseData]);

  const currentCourse = courses.find(c => c.id === courseId);

  async function handleSkillChange(nextSkillId: string) {
    if (!courseId) return;
    setBusy(true);
    try {
      const updated = await updateCourseSkill(endpoint, courseId, nextSkillId);
      setCourses(prev => prev.map(c => (c.id === updated.id ? { ...c, skill_id: updated.skill_id } : c)));
      setNotice(`已为 ${updated.code} 切换学科 Skill：${nextSkillId}`);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '切换 Skill 失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateSession(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !newTopic.trim()) return;
    setBusy(true);
    try {
      const sess = await createTutorSession(endpoint, courseId, { topic: newTopic.trim(), mode: 'socratic' });
      setNewTopic('');
      setActiveSession(sess);
      setMessages([]);
      setSessions(prev => [sess, ...prev]);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '创建辅导会话失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleSelectSession(id: string) {
    const detail = await fetchTutorSession(endpoint, id);
    setActiveSession(detail.session);
    setMessages(detail.messages);
  }

  async function handleSendTurn(opts: { request_hint?: boolean; request_reveal?: boolean } = {}) {
    if (!activeSession || !turnInput.trim()) return;
    setBusy(true);
    setNotice(null);
    try {
      const resp = await sendTutorTurn(endpoint, activeSession.id, {
        message: turnInput.trim(),
        request_hint: opts.request_hint,
        request_reveal: opts.request_reveal,
        student_expr: studentExpr.trim() || undefined,
        expected_expr: expectedExpr.trim() || undefined,
      });
      setTurnInput('');
      setActiveSession(resp.session);
      setMessages(prev => [...prev, resp.user_message, resp.reply_message]);
      if (resp.compacted_now) {
        setNotice('已自动触发长会话上下文压缩（Context Compaction），历史核心要点已保存。');
      }
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '发送辅导消息失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleCompleteSession(outcome: 'understood' | 'still_confused') {
    if (!activeSession) return;
    setBusy(true);
    try {
      const res = await completeTutorSession(
        endpoint,
        activeSession.id,
        outcome,
        outcome === 'understood' ? '苏格拉底引导下独立完成推导' : '前置概念仍需强化练习',
      );
      setActiveSession(res.session);
      setNotice(`已回写 FSRS 记忆模型：「${res.evolved_topic.topic}」掌握度 ${(res.evolved_topic.mastery_score * 100).toFixed(0)}%，稳定性 S=${res.evolved_topic.fsrs_stability}d`);
      await loadCourseData(courseId);
    } finally {
      setBusy(false);
    }
  }

  async function handleAgentAsk(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !ragQuery.trim()) return;
    setBusy(true);
    setNotice(null);
    try {
      const res = await askCourseAgent(endpoint, courseId, ragQuery.trim());
      setRagAnswer(res);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Agentic RAG 答疑失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleIndexRAG() {
    if (!courseId) return;
    setBusy(true);
    try {
      const rep = await indexCourseRAG(endpoint, courseId);
      setNotice(
        rep.degraded_reason
          ? rep.degraded_reason
          : `云端向量索引完成：新增 ${rep.embedded_new} 条，SHA-256 缓存跳过 ${rep.skipped_cached} 条（总计 ${rep.total_items}）。`,
      );
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '向量索引失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleBuildGraph() {
    if (!courseId) return;
    setBusy(true);
    try {
      const g = await buildCourseGraph(endpoint, courseId);
      setGraph(g);
      setNotice(`前置知识图谱更新完成：${g.nodes.length} 个概念节点，${g.edges.length} 条依赖边。`);
    } finally {
      setBusy(false);
    }
  }

  async function handleTracePrereq(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !traceTopic.trim()) return;
    const chain = await traceConceptPrerequisites(endpoint, courseId, traceTopic.trim());
    setPrereqChain(chain);
  }

  async function handleAddMemory(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !memContent.trim()) return;
    await addCourseMemory(endpoint, courseId, { category: memCategory, content: memContent.trim() });
    setMemContent('');
    await loadCourseData(courseId);
  }

  async function handleRunSandbox() {
    setBusy(true);
    try {
      const res = await execCodeActSandbox(endpoint, sandboxCode);
      setSandboxRes(res);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="workspace-stack">
      <section className="card toolbar-row" aria-label="AI 导师课程与学科 Skill 选择">
        <label className="inline-field">
          当前课程
          <select value={courseId} onChange={e => setCourseId(e.target.value)} aria-label="选择辅导课程">
            {courses.length === 0 ? <option value="">请先创建或从 Canvas 同步课程</option> : null}
            {courses.map(c => (
              <option key={c.id} value={c.id}>{c.code} · {c.title}</option>
            ))}
          </select>
        </label>

        <label className="inline-field">
          学科 Skill（渐进加载）
          <select
            value={currentCourse?.skill_id ?? 'general-academic'}
            onChange={e => void handleSkillChange(e.target.value)}
            disabled={!courseId || busy}
            aria-label="绑定学科 Skill"
          >
            {skills.map(sk => (
              <option key={sk.id} value={sk.id}>{sk.name} ({sk.id})</option>
            ))}
          </select>
        </label>

        <div className="pill-tabs" role="tablist">
          <button type="button" className={subTab === 'socratic' ? 'tab active' : 'tab'} onClick={() => setSubTab('socratic')}>
            苏格拉底多轮辅导
          </button>
          <button type="button" className={subTab === 'rag_graph' ? 'tab active' : 'tab'} onClick={() => setSubTab('rag_graph')}>
            跨语言 RAG 与图谱
          </button>
          <button type="button" className={subTab === 'cross_roi' ? 'tab active' : 'tab'} onClick={() => setSubTab('cross_roi')}>
            跨课性价比 ROI
          </button>
          <button type="button" className={subTab === 'memory_sandbox' ? 'tab active' : 'tab'} onClick={() => setSubTab('memory_sandbox')}>
            FSRS 记忆与 CodeAct 沙盒 {dueCount > 0 ? `(${dueCount} 待复习)` : ''}
          </button>
        </div>
      </section>

      {notice ? <p role="status" className="banner info">{notice}</p> : null}

      {subTab === 'socratic' ? (
        <section className="split-two" aria-label="苏格拉底辅导工作区">
          <article className="card">
            <h2>辅导会话列表</h2>
            <form className="inline-form" onSubmit={e => void handleCreateSession(e)}>
              <input
                value={newTopic}
                onChange={e => setNewTopic(e.target.value)}
                placeholder="输入卡壳考点，如 Dynamic Programming / Black-Scholes"
                aria-label="新辅导主题"
              />
              <button type="submit" className="btn primary small" disabled={!courseId || busy}>开启引导</button>
            </form>
            <ul className="item-list">
              {sessions.map(s => (
                <li key={s.id} className={activeSession?.id === s.id ? 'list-item active' : 'list-item'}>
                  <button type="button" className="link-btn" onClick={() => void handleSelectSession(s.id)}>
                    <strong>{s.topic}</strong>
                    <span className="hint">L{s.hint_level}/3 · {s.status}</span>
                  </button>
                </li>
              ))}
              {sessions.length === 0 ? <li className="hint">暂无会话，输入一个难点开启 4 级苏格拉底引导。</li> : null}
            </ul>
          </article>

          <article className="card">
            <div className="section-head">
              <h2>{activeSession ? `${activeSession.topic} · 脚手架 L${activeSession.hint_level}/3` : '苏格拉底对话区'}</h2>
              {activeSession ? (
                <div className="btn-row">
                  <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleCompleteSession('understood')}>
                    ✅ 我懂了（回写 FSRS）
                  </button>
                  <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleCompleteSession('still_confused')}>
                    ❓ 仍需巩固
                  </button>
                </div>
              ) : null}
            </div>
            {activeSession?.compacted_summary ? (
              <p className="hint">📦 上下文压缩摘要：{activeSession.compacted_summary}</p>
            ) : null}
            <div className="chat-stream">
              {messages.map(m => (
                <div key={m.id} className={m.role === 'user' ? 'chat-bubble user' : 'chat-bubble assistant'}>
                  <div className="hint">{m.role === 'user' ? '你' : `AI 导师 · L${m.hint_level}`}</div>
                  <pre className="pre-wrap">{m.content}</pre>
                  {m.verification ? <p className="badge">{m.verification.diagnostic_zh}</p> : null}
                </div>
              ))}
            </div>
            {activeSession ? (
              <div className="stack-sm">
                <textarea
                  rows={2}
                  value={turnInput}
                  onChange={e => setTurnInput(e.target.value)}
                  placeholder="写出你的思路或第一步推导…"
                  aria-label="辅导回复输入"
                />
                <div className="inline-form">
                  <input value={studentExpr} onChange={e => setStudentExpr(e.target.value)} placeholder="可选：你的公式/数值 (如 (x+1)**2)" />
                  <input value={expectedExpr} onChange={e => setExpectedExpr(e.target.value)} placeholder="可选：目标参考式 (如 x**2+2*x+1)" />
                </div>
                <div className="btn-row">
                  <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleSendTurn()}>提交思路</button>
                  <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleSendTurn({ request_hint: true })}>再给一层提示 (L+1)</button>
                  <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleSendTurn({ request_reveal: true })}>直接揭晓 (L3)</button>
                </div>
              </div>
            ) : null}
          </article>
        </section>
      ) : null}

      {subTab === 'rag_graph' ? (
        <section className="split-two" aria-label="跨语言 Agentic RAG 与知识图谱">
          <article className="card">
            <div className="section-head">
              <h2>自主式跨语言 Agentic RAG</h2>
              <button type="button" className="btn secondary small" disabled={!courseId || busy} onClick={() => void handleIndexRAG()}>
                重建云端向量索引
              </button>
            </div>
            <form className="inline-form" onSubmit={e => void handleAgentAsk(e)}>
              <input
                value={ragQuery}
                onChange={e => setRagQuery(e.target.value)}
                placeholder="用中文问英文课件，例如：为什么梯度消失？/ 期权定价假设？"
                aria-label="跨语言深度提问"
              />
              <button type="submit" className="btn primary small" disabled={!courseId || busy}>Agent 答疑</button>
            </form>
            {ragAnswer ? (
              <div className="stack-sm">
                <p className="hint">
                  模式：<code>{ragAnswer.retrieval_mode}</code> · 工具步：{ragAnswer.tool_steps.join(' → ') || 'direct'} · 引用忠实度：
                  <strong>{(ragAnswer.citation_audit.faithfulness_score * 100).toFixed(0)}%</strong>
                </p>
                <pre className="pre-wrap">{ragAnswer.answer_zh}</pre>
                {ragAnswer.citations.length > 0 ? (
                  <ul className="item-list">
                    {ragAnswer.citations.slice(0, 5).map(c => (
                      <li key={c.citation} className="list-item">
                        <strong>{c.citation}</strong> <span className="hint">RRF={c.rrf_score}{c.vector_score ? ` · Vec=${c.vector_score}` : ''}</span>
                      </li>
                    ))}
                  </ul>
                ) : null}
              </div>
            ) : null}
          </article>

          <article className="card">
            <div className="section-head">
              <h2>课程前置知识图谱（Concept DAG）</h2>
              <button type="button" className="btn secondary small" disabled={!courseId || busy} onClick={() => void handleBuildGraph()}>
                构建/刷新图谱
              </button>
            </div>
            <form className="inline-form" onSubmit={e => void handleTracePrereq(e)}>
              <input value={traceTopic} onChange={e => setTraceTopic(e.target.value)} placeholder="输入高阶考点溯源前置根因，如 Black-Scholes" />
              <button type="submit" className="btn primary small" disabled={!courseId}>溯源前置</button>
            </form>
            {prereqChain ? (
              <div className="stack-sm">
                <p className="hint">命中节点：{prereqChain.matched_node || '未命中（请先构建图谱）'}</p>
                <ul className="item-list">
                  {prereqChain.prerequisites.map(p => (
                    <li key={`${p.depth}-${p.concept}`} className="list-item">
                      <strong>L{p.depth} {p.concept}</strong> {p.weak_root ? <span className="badge warn">⚠️ 薄弱根因</span> : null}
                      <span className="hint">{p.evidence}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
            <ul className="item-list">
              {(graph?.edges ?? []).slice(0, 10).map(ed => (
                <li key={ed.id} className="list-item">
                  <span><strong>{ed.from_name}</strong> → <strong>{ed.to_name}</strong> ({ed.relation})</span>
                  <span className="hint">{ed.evidence}</span>
                </li>
              ))}
              {(!graph || graph.edges.length === 0) ? <li className="hint">暂无概念边，点击「构建/刷新图谱」或从 Canvas Demo 同步。</li> : null}
            </ul>
          </article>
        </section>
      ) : null}

      {subTab === 'cross_roi' ? (
        <CrossCourseROIPanel
          endpoint={endpoint}
          onStartTutorSession={sess => {
            setCourseId(sess.course_id);
            setActiveSession(sess);
            setMessages([]);
            setSessions(prev => [sess, ...prev]);
            setSubTab('socratic');
            setNotice(`已从跨课 ROI 地图启动联合苏格拉底辅导：「${sess.topic}」`);
          }}
        />
      ) : null}

      {subTab === 'memory_sandbox' ? (
        <section className="split-two" aria-label="FSRS 认知记忆与 CodeAct 验算沙盒">
          <article className="card">
            <h2>FSRS 遗忘曲线与长期认知记忆</h2>
            <ul className="item-list">
              {mastery.map(m => (
                <li key={m.id} className="list-item">
                  <span>
                    <strong>{m.topic}</strong> · 掌握 {(m.mastery_score * 100).toFixed(0)}% · 可提取度 R={(m.retrievability * 100).toFixed(0)}%
                    {m.due_for_review ? <span className="badge warn"> 到期需复习</span> : null}
                  </span>
                  <span className="hint">S={m.fsrs_stability}d · D={m.fsrs_difficulty} · Lapses={m.fsrs_lapses}</span>
                </li>
              ))}
              {mastery.length === 0 ? <li className="hint">完成刷题或苏格拉底辅导后自动生成 FSRS 遗忘曲线。</li> : null}
            </ul>

            <h3>个人学习画像记忆</h3>
            <form className="inline-form" onSubmit={e => void handleAddMemory(e)}>
              <select value={memCategory} onChange={e => setMemCategory(e.target.value)}>
                <option value="preference">讲解偏好</option>
                <option value="misconception">易错误区</option>
                <option value="weakness">薄弱专题</option>
                <option value="phonetic_gap">听课口音盲区</option>
              </select>
              <input value={memContent} onChange={e => setMemContent(e.target.value)} placeholder="如：先看几何直觉再看证明" />
              <button type="submit" className="btn primary small" disabled={!courseId}>记住</button>
            </form>
            <ul className="item-list">
              {memories.map(m => (
                <li key={m.id} className="list-item">
                  <span><code>{m.category}</code> {m.content}（置信 {(m.confidence * 100).toFixed(0)}%）</span>
                  <button type="button" className="btn secondary small" onClick={() => void deleteMemoryItem(endpoint, m.id).then(() => loadCourseData(courseId))}>删除</button>
                </li>
              ))}
            </ul>
          </article>

          <article className="card">
            <h2>CodeAct Python 隔离计算沙盒（SymPy / NumPy）</h2>
            <p className="hint">AST 静态白名单拦截危险导入与属性逃逸，5 秒硬超时，专用于微积分、线代、算法与金融定量验算。</p>
            <textarea rows={7} value={sandboxCode} onChange={e => setSandboxCode(e.target.value)} className="mono-input" aria-label="CodeAct 沙盒代码" />
            <div className="btn-row">
              <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleRunSandbox()}>运行沙盒验算</button>
            </div>
            {sandboxRes ? (
              <div className="stack-sm">
                <p className="hint">
                  状态：<strong>{sandboxRes.passed ? '✅ 验证通过' : `❌ 未通过 (${sandboxRes.error_code || 'error'})`}</strong> · {sandboxRes.latency_ms} ms
                </p>
                {sandboxRes.stdout ? <pre className="code-box">{sandboxRes.stdout}</pre> : null}
                {sandboxRes.stderr ? <pre className="code-box error">{sandboxRes.stderr}</pre> : null}
              </div>
            ) : null}
          </article>
        </section>
      ) : null}
    </div>
  );
}
