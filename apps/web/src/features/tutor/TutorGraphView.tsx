import { citationTarget, inlineCitationTarget } from '../../shared/citation';
import { BookmarkPlus, Eye, Square } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { createGoldenCase } from '../../services/phase3Api';
import { streamTutorTurn, type RetrievalMeta } from '../../services/streamingApi';
import { listCourses, type Course } from '../../shared/api';
import {
  addCourseMemory,
  AgentApiError,
  askCourseAgent,
  buildCourseGraph,
  completeTutorSession,
  createTutorSession,
  deleteMemoryItem,
  execCodeActSandbox,
  fetchCourseGraph,
  fetchCourseMemory,
  fetchTutorSession,
  fetchRAGIndexCoverage,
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
  type RAGIndexCoverage,
  type PrerequisiteChain,
  type SandboxResult,
  type SkillProfile,
  type TutorMessage,
  type TutorSession,
} from '../../shared/agentApi';
import type { CoreEndpoint } from '../../shared/desktop';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { MarkdownMath } from '../../ui/MarkdownMath';
import { Badge, Button } from '../../ui/primitives';
import { CrossCourseROIPanel } from './CrossCourseROIPanel';

type SubTab = 'socratic' | 'rag_graph' | 'cross_roi' | 'memory_sandbox';

const selfAssessmentLabels = {
  understood: '我懂了',
  still_confused: '仍需巩固',
  partial: '部分理解',
};

export function TutorGraphView({ endpoint }: { endpoint: CoreEndpoint }) {
  const ws = useWorkspace();
  const [courses, setCourses] = useState<Course[]>([]);
  const [skills, setSkills] = useState<SkillProfile[]>([]);
  const [courseId, setCourseId] = useState('');
  const [subTab, setSubTab] = useState<SubTab>('socratic');
  const [launchedSession, setLaunchedSession] = useState<TutorSession | null>(null);
  const [courseError, setCourseError] = useState<string | null>(null);

  useEffect(() => {
    let current = true;
    void Promise.all([ws.hasProvider ? Promise.resolve(ws.courses) : listCourses(endpoint), listSkills(endpoint)])
      .then(([cs, sks]) => {
        if (!current) return;
        setCourses(cs);
        setSkills(sks);
        setCourseError(null);
        setCourseId(prev => {
          if (ws.hasProvider && ws.activeCourseId && cs.some(c => c.id === ws.activeCourseId)) return ws.activeCourseId;
          return prev && cs.some(c => c.id === prev) ? prev : cs[0]?.id ?? '';
        });
      })
      .catch(err => { if (current) setCourseError(err instanceof Error ? err.message : '加载课程失败'); });
    return () => { current = false; };
  }, [endpoint, ws.hasProvider, ws.courses, ws.activeCourseId]);

  const effectiveCourseId = ws.hasProvider && ws.activeCourseId ? ws.activeCourseId : courseId;

  return (
    <CourseTutorGraph
      key={JSON.stringify([endpoint.baseUrl, endpoint.token, effectiveCourseId])}
      {...{ endpoint, courses: ws.hasProvider ? ws.courses : courses, skills, courseId: effectiveCourseId, subTab, setSubTab, courseError }}
      initialSession={launchedSession?.course_id === effectiveCourseId ? launchedSession : null}
      selectCourse={id => {
        setLaunchedSession(null);
        setCourseId(id);
        if (ws.hasProvider) ws.setActiveCourseId(id);
      }}
      updateCourse={updated => setCourses(prev => prev.map(c => c.id === updated.id ? { ...c, skill_id: updated.skill_id } : c))}
      startBridgeSession={sess => {
        setLaunchedSession(sess);
        setCourseId(sess.course_id);
        if (ws.hasProvider) ws.setActiveCourseId(sess.course_id);
        setSubTab('socratic');
      }}
    />
  );
}

function CourseTutorGraph({ endpoint, courses, skills, courseId, selectCourse, subTab, setSubTab, updateCourse,
  initialSession, startBridgeSession, courseError }: {
  endpoint: CoreEndpoint;
  courses: Course[];
  skills: SkillProfile[];
  courseId: string;
  selectCourse: (courseId: string) => void;
  subTab: SubTab;
  setSubTab: (tab: SubTab) => void;
  updateCourse: (course: Course) => void;
  initialSession: TutorSession | null;
  startBridgeSession: (session: TutorSession) => void;
  courseError: string | null;
}) {
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const mounted = useRef(false);
  const sessionRequest = useRef(0);
  const graphRequest = useRef(0);
  const coverageRequest = useRef(0);
  const traceRequest = useRef(0);
  const memoryRequest = useRef(0);

  // Socratic state
  const [sessions, setSessions] = useState<TutorSession[]>([]);
  const [activeSession, setActiveSession] = useState<TutorSession | null>(null);
  const [messages, setMessages] = useState<TutorMessage[]>([]);
  const [newTopic, setNewTopic] = useState('');
  const [turnInput, setTurnInput] = useState('');
  const [studentExpr, setStudentExpr] = useState('');
  const [expectedExpr, setExpectedExpr] = useState('');
  const canRecordSelfAssessment = messages.some(message => message.role === 'user' && message.content.trim()) &&
    messages.some(message => message.role === 'assistant' && message.content.trim());

  // Agentic RAG + Concept Graph state
  const [ragQuery, setRagQuery] = useState('');
  const [ragAnswer, setRagAnswer] = useState<AgentAskResponse | null>(null);
  const [indexCoverage, setIndexCoverage] = useState<RAGIndexCoverage | null>(null);
  const [indexCoverageError, setIndexCoverageError] = useState(false);
  const [graph, setGraph] = useState<CourseGraph | null>(null);
  const [traceTopic, setTraceTopic] = useState('');
  const [prereqChain, setPrereqChain] = useState<PrerequisiteChain | null>(null);

  // Memory + CodeAct Sandbox state
  const [memories, setMemories] = useState<MemoryItem[]>([]);
  const [nextMemoryOffset, setNextMemoryOffset] = useState(0);
  const [loadingMemory, setLoadingMemory] = useState(false);
  const [mastery, setMastery] = useState<FSRSMasteryItem[]>([]);
  const [dueCount, setDueCount] = useState(0);
  const [memCategory, setMemCategory] = useState('preference');
  const [memContent, setMemContent] = useState('');
  const [memGlobal, setMemGlobal] = useState(false);
  const [sandboxCode, setSandboxCode] = useState("import sympy as sp\nx = sp.Symbol('x')\nprint('d/dx(x^3 + 2x) =', sp.diff(x**3 + 2*x, x))");
  const [sandboxRes, setSandboxRes] = useState<SandboxResult | null>(null);

  const loadIndexCoverage = useCallback(async () => {
    if (!courseId) return;
    const request = ++coverageRequest.current;
    setIndexCoverageError(false);
    try {
      const coverage = await fetchRAGIndexCoverage(endpoint, courseId);
      if (mounted.current && request === coverageRequest.current) setIndexCoverage(coverage);
    } catch {
      if (mounted.current && request === coverageRequest.current) setIndexCoverageError(true);
    }
  }, [courseId, endpoint]);

  useEffect(() => {
    if (subTab === 'rag_graph') void loadIndexCoverage();
  }, [subTab, loadIndexCoverage]);

  const loadMemory = useCallback(async (offset = 0) => {
    if (!courseId) return;
    const request = ++memoryRequest.current;
    setLoadingMemory(true);
    try {
      const mem = await fetchCourseMemory(endpoint, courseId, offset);
      if (!mounted.current || request !== memoryRequest.current) return;
      setMemories(prev => offset === 0 ? mem.memories : [...prev, ...mem.memories.filter(item => !prev.some(existing => existing.id === item.id))]);
      setNextMemoryOffset(mem.next_offset ?? 0);
      setMastery(mem.mastery);
      setDueCount(mem.due_count);
    } catch (err) {
      if (mounted.current && request === memoryRequest.current) {
        setNotice(err instanceof Error ? err.message : '加载学习记忆失败');
      }
    } finally {
      if (mounted.current && request === memoryRequest.current) setLoadingMemory(false);
    }
  }, [endpoint, courseId]);

  const handleSelectSession = useCallback(async (id: string, preserveDraft = false) => {
    const request = ++sessionRequest.current;
    if (!preserveDraft) {
      setActiveSession(null);
      setMessages([]);
      setTurnInput('');
      setStudentExpr('');
      setExpectedExpr('');
    }
    try {
      const detail = await fetchTutorSession(endpoint, id);
      if (request === sessionRequest.current && detail.session.id === id && detail.session.course_id === courseId) {
        setActiveSession(detail.session);
        setMessages(detail.messages.filter(message => message.session_id === id));
        setSessions(prev => prev.map(session => session.id === id ? detail.session : session));
      }
    } catch (err) {
      if (request === sessionRequest.current) setNotice(err instanceof Error ? err.message : '加载辅导会话失败');
    }
  }, [endpoint, courseId]);

  useEffect(() => {
    mounted.current = true;
    void loadMemory();
    if (courseId) {
      const request = ++graphRequest.current;
      void fetchCourseGraph(endpoint, courseId).then(g => {
        if (mounted.current && request === graphRequest.current) setGraph(g);
      }).catch(() => undefined);
    }
    return () => { mounted.current = false; };
  }, [courseId, endpoint, loadMemory]);

  useEffect(() => {
    if (!courseId) return;
    let current = true;
    if (initialSession) {
      setSessions(prev => [initialSession, ...prev.filter(s => s.id !== initialSession.id)]);
      setNotice(`已从跨课 ROI 地图启动联合苏格拉底辅导：「${initialSession.topic}」`);
      void handleSelectSession(initialSession.id);
    }
    const request = sessionRequest.current;
    void listTutorSessions(endpoint, courseId).then(list => {
      if (!current) return;
      const owned = list.filter(session => session.course_id === courseId);
      setSessions(prev => [...prev.filter(session => !owned.some(s => s.id === session.id)), ...owned]);
      if (!initialSession && request === sessionRequest.current && owned[0]) void handleSelectSession(owned[0].id);
    }).catch(err => { if (current) setNotice(err instanceof Error ? err.message : '加载辅导会话列表失败'); });
    return () => { current = false; sessionRequest.current++; };
  }, [courseId, endpoint, initialSession, handleSelectSession]);

  const currentCourse = courses.find(c => c.id === courseId);

  async function handleSkillChange(nextSkillId: string) {
    if (!courseId) return;
    setBusy(true);
    try {
      const updated = await updateCourseSkill(endpoint, courseId, nextSkillId);
      if (updated.id !== courseId) return;
      updateCourse(updated);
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
    const request = ++sessionRequest.current;
    setBusy(true);
    try {
      const sess = await createTutorSession(endpoint, courseId, { topic: newTopic.trim(), mode: 'socratic' });
      if (sess.course_id !== courseId) return;
      setNewTopic('');
      setSessions(prev => [sess, ...prev.filter(s => s.id !== sess.id)]);
      if (request === sessionRequest.current) {
        setTurnInput('');
        setStudentExpr('');
        setExpectedExpr('');
        setActiveSession(sess);
        setMessages([]);
      }
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '创建辅导会话失败');
    } finally {
      setBusy(false);
    }
  }

  const ws = useWorkspace();
  const [streamContent, setStreamContent] = useState('');
  const [streamReasoning, setStreamReasoning] = useState('');
  const [lastRetrievalMeta, setLastRetrievalMeta] = useState<RetrievalMeta | null>(null);
  const streamAbortRef = useRef<AbortController | null>(null);

  async function handleSaveMessageGolden(messageId: string) {
    try {
      await createGoldenCase(endpoint, { message_id: messageId, course_id: courseId });
      setNotice('已将该条导师回复沉淀至黄金评测集。');
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '保存黄金用例失败');
    }
  }

  async function handleSendTurn(opts: { request_hint?: boolean; request_reveal?: boolean } = {}) {
    if (busy || activeSession?.status !== 'active' || activeSession.course_id !== courseId) return;
    const message = turnInput.trim() || (opts.request_reveal ? '请直接揭晓答案。' : opts.request_hint ? '请再给一层提示。' : '');
    if (!message) return;
    const request = sessionRequest.current;
    setBusy(true);
    setNotice(null);
    setStreamContent('');
    setStreamReasoning('');
    const payload = {
      course_id: courseId,
      message,
      request_hint: opts.request_hint,
      request_reveal: opts.request_reveal,
      student_expr: studentExpr.trim() || undefined,
      expected_expr: expectedExpr.trim() || undefined,
    };
    try {
      let resp: { session: TutorSession; user_message: TutorMessage; reply_message: TutorMessage; compacted_now: boolean; retrieval_meta?: RetrievalMeta };
      if (ws.hasProvider) {
        const controller = new AbortController();
        streamAbortRef.current = controller;
        try {
          resp = await streamTutorTurn(endpoint, activeSession.id, payload, {
            onReasoningDelta: d => setStreamReasoning(prev => prev + d),
            onContentDelta: (d, meta) => setStreamContent(prev => (meta.replace ? d : prev + d)),
          }, controller.signal);
        } catch (streamErr) {
          if (controller.signal.aborted) {
            setNotice('已停止流式生成。');
            return;
          }
          resp = await sendTutorTurn(endpoint, activeSession.id, payload);
        } finally {
          streamAbortRef.current = null;
        }
      } else {
        resp = await sendTutorTurn(endpoint, activeSession.id, payload);
      }
      if (request !== sessionRequest.current || resp.session.id !== activeSession.id || resp.session.course_id !== courseId) return;
      setTurnInput('');
      setStreamContent('');
      setStreamReasoning('');
      if (resp.retrieval_meta) setLastRetrievalMeta(resp.retrieval_meta);
      setActiveSession(resp.session);
      setMessages(prev => [...prev, ...[resp.user_message, resp.reply_message].filter(message => message.session_id === activeSession.id)]);
      if (resp.compacted_now) {
        setNotice('已自动触发长会话上下文压缩（Context Compaction），历史核心要点已保存。');
      }
    } catch (err) {
      if (request === sessionRequest.current) {
        setNotice(err instanceof Error ? err.message : '发送辅导消息失败');
        if (err instanceof AgentApiError && err.status === 409) await handleSelectSession(activeSession.id, true);
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleCompleteSession(outcome: 'understood' | 'still_confused') {
    if (busy || !canRecordSelfAssessment || activeSession?.status !== 'active' || activeSession.course_id !== courseId) return;
    const request = sessionRequest.current;
    setBusy(true);
    try {
      const res = await completeTutorSession(
        endpoint,
        activeSession.id,
        outcome,
        '',
        courseId,
      );
      if (request !== sessionRequest.current || res.session.id !== activeSession.id || res.session.course_id !== courseId) return;
      setActiveSession(res.session);
      setSessions(prev => prev.map(s => s.id === res.session.id ? res.session : s));
      setNotice(res.session.self_assessment ? '已保存辅导自评。' : '已结束辅导会话。');
    } catch (err) {
      if (request === sessionRequest.current) {
        setNotice(err instanceof Error ? err.message : '结算辅导会话失败');
        if (err instanceof AgentApiError && err.status === 409) await handleSelectSession(activeSession.id, true);
      }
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
      void loadIndexCoverage();
      if (rep.degraded_reason) {
        setNotice(rep.degraded_reason);
      } else if (!rep.total_items) {
        setNotice('当前课程暂无可建立向量索引的资料。');
      } else {
        const provider = rep.provider === 'siliconflow' ? '硅基流动' : rep.provider === 'qwen' ? '阿里云百炼' : '自定义端点';
        const fallback = rep.failover_log?.length ? '已切换至备用服务。' : '';
        const resumed = rep.resumed_passages ? `从上次重建进度继续，复用 ${rep.resumed_passages} 段已编码内容。` : '';
        setNotice(`${fallback}${provider}（${rep.model}）向量索引已启用。新写入 ${rep.embedded_new} 条，复用 ${rep.skipped_cached} 条。${resumed}`);
      }
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '向量索引失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleBuildGraph() {
    if (!courseId) return;
    const request = ++graphRequest.current;
    setBusy(true);
    try {
      const g = await buildCourseGraph(endpoint, courseId);
      if (request !== graphRequest.current) return;
      setGraph(g);
      traceRequest.current++;
      setPrereqChain(null);
      setNotice(`前置知识图谱更新完成，共 ${g.nodes.length} 个概念节点和 ${g.edges.length} 条关系。`);
    } catch (err) {
      if (request === graphRequest.current) setNotice(err instanceof Error ? err.message : '图谱更新失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleTracePrereq(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !traceTopic.trim()) return;
    const request = ++traceRequest.current;
    try {
      const chain = await traceConceptPrerequisites(endpoint, courseId, traceTopic.trim());
      if (request === traceRequest.current) setPrereqChain(chain);
    } catch (err) {
      if (request === traceRequest.current) setNotice(err instanceof Error ? err.message : '溯源前置失败');
    }
  }

  async function handleAddMemory(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !memContent.trim()) return;
    try {
      await addCourseMemory(endpoint, courseId, { category: memCategory, content: memContent.trim(), global: memGlobal });
      setMemContent('');
      await loadMemory();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '保存学习记忆失败');
    }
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
      <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-hidden">
      <section className="shrink-0 card toolbar-row py-2.5" aria-label="AI 导师课程与学科 Skill 选择">
        <label className="inline-field">
          当前课程
          <select value={courseId} onChange={e => selectCourse(e.target.value)} aria-label="选择辅导课程">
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

      {courseError ? <p role="alert" className="banner error shrink-0">{courseError}</p> : null}
      {notice ? <p role="status" className="banner info shrink-0">{notice}</p> : null}

      {subTab === 'socratic' ? (
        <section className="grid grid-cols-1 max-lg:auto-rows-[minmax(360px,1fr)] max-lg:overflow-y-auto lg:grid-cols-[minmax(250px,0.72fr)_minmax(0,1.48fr)] gap-3 flex-1 min-h-0 overflow-hidden" aria-label="苏格拉底辅导工作区">
          <article className="ll-pane-scroll min-h-0">
            <div className="ll-pane-header">
              <h2 className="m-0 text-[14.5px] font-semibold">辅导会话列表</h2>
            </div>
            <div className="ll-pane-body ll-scrollbar space-y-2.5">
              <form className="inline-form mt-0" onSubmit={e => void handleCreateSession(e)}>
                <input
                  value={newTopic}
                  onChange={e => setNewTopic(e.target.value)}
                  placeholder="输入卡壳考点，如 Dynamic Programming / Black-Scholes"
                  aria-label="新辅导主题"
                />
                <button type="submit" className="btn primary small" disabled={!courseId || busy || !newTopic.trim()}>开启引导</button>
              </form>
              <ul className="item-list">
                {sessions.map(s => (
                  <li key={s.id} className={activeSession?.id === s.id ? 'list-item active' : 'list-item'}>
                    <button type="button" className="link-btn" disabled={busy} onClick={() => {
                      if (s.id !== activeSession?.id) void handleSelectSession(s.id);
                    }}>
                      <strong>{s.topic}</strong>
                      <span className="hint">L{s.hint_level}/3 · {s.status === 'active' ? '进行中' : '已结算'}</span>
                    </button>
                  </li>
                ))}
                {sessions.length === 0 ? <li className="hint">暂无会话，输入一个难点开启 4 级苏格拉底引导。</li> : null}
              </ul>
            </div>
          </article>

          <article className="ll-pane-scroll min-h-0">
            <div className="ll-pane-header">
              <h2 className="m-0 text-[14.5px] font-semibold truncate">{activeSession ? `${activeSession.topic} · 脚手架 L${activeSession.hint_level}/3` : '苏格拉底对话区'}</h2>
              {activeSession?.status === 'active' ? (
                <div className="flex items-center gap-1.5">
                  <button type="button" className="btn secondary small" disabled={busy || !canRecordSelfAssessment} onClick={() => void handleCompleteSession('understood')}>
                    ✅ 我懂了（自评）
                  </button>
                  <button type="button" className="btn secondary small" disabled={busy || !canRecordSelfAssessment} onClick={() => void handleCompleteSession('still_confused')}>
                    ❓ 仍需巩固
                  </button>
                </div>
              ) : null}
            </div>
            <div className="ll-pane-body flex flex-col gap-2 overflow-hidden">
            {activeSession?.skill_revision ? (
              <p className="hint shrink-0">
                本会话 Skill <code>{activeSession.effective_skill_id ?? activeSession.skill_id}</code>{' '}
                v{activeSession.skill_version} · <code>{activeSession.skill_revision.slice(0, 10)}</code>
                {activeSession.effective_skill_id && activeSession.effective_skill_id !== activeSession.skill_id
                  ? '。原 Skill 已找不到，已为后续回合固定通用策略。'
                  : null}
              </p>
            ) : activeSession ? (
              <p className="hint shrink-0">
                此旧会话未记录 Skill 修订。{activeSession.status === 'active' ? '下一轮将固定当时使用的版本。' : null}
              </p>
            ) : null}
            {activeSession?.status === 'active' && !canRecordSelfAssessment ? (
              <p className="hint shrink-0">完成一轮辅导对话后可记录自评。</p>
            ) : null}
            {activeSession?.compacted_summary ? (
              <p className="hint shrink-0">📦 上下文压缩摘要：{activeSession.compacted_summary}</p>
            ) : null}
            <div className="chat-stream ll-scrollbar flex-1 min-h-0 pr-1">
              {messages.map(m => (
                <div key={m.id} className={m.role === 'user' ? 'chat-bubble user' : 'chat-bubble assistant'}>
                  <div className="flex items-center justify-between gap-2 mb-1">
                    <span className="hint">{m.role === 'user' ? '你' : `AI 导师 · L${m.hint_level}`}</span>
                    {m.role === 'assistant' && ws.hasProvider ? (
                      <Button size="xs" variant="ghost" onClick={() => void handleSaveMessageGolden(m.id)}>
                        <BookmarkPlus className="w-3 h-3" /> 加为黄金用例
                      </Button>
                    ) : null}
                  </div>
                  <MarkdownMath
                    content={m.content}
                    onCitationClick={hit => {
                      if (!ws.hasProvider) return;
                      ws.openCitationPreview(inlineCitationTarget(hit, m.citations ?? []));
                    }}
                  />
                  {m.citations?.length > 0 && ws.hasProvider ? (
                    <div className="flex flex-wrap gap-1.5 mt-2">
                      {m.citations.slice(0, 6).map((c, idx) => (
                        <button
                          key={`${c.citation}-${idx}`}
                          type="button"
                          onClick={() => ws.openCitationPreview(citationTarget(c))}
                          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] bg-[var(--ll-accent-soft)] text-[var(--ll-accent)] border-0 cursor-pointer hover:opacity-85"
                        >
                          <Eye className="w-3 h-3" /> {c.citation}
                        </button>
                      ))}
                    </div>
                  ) : null}
                  {m.verification ? <p className="badge mt-1.5">{m.verification.diagnostic_zh}</p> : null}
                </div>
              ))}
              {busy && (streamReasoning || streamContent) ? (
                <div className="chat-bubble assistant">
                  <div className="flex items-center justify-between gap-2 mb-1">
                    <span className="hint">AI 导师 · 实时流式生成中…</span>
                    <Button size="xs" variant="danger" onClick={() => streamAbortRef.current?.abort()}>
                      <Square className="w-3 h-3" /> 停止生成
                    </Button>
                  </div>
                  {streamReasoning ? (
                    <details open className="mb-2 p-2 rounded-lg bg-[var(--ll-surface)] border border-[var(--ll-border)] text-[12px]">
                      <summary className="cursor-pointer font-medium text-[var(--ll-muted)]">DeepSeek 深度思考过程</summary>
                      <p className="mt-1 mb-0 whitespace-pre-wrap text-[var(--ll-muted)]">{streamReasoning}</p>
                    </details>
                  ) : null}
                  {streamContent ? <MarkdownMath content={streamContent} /> : null}
                </div>
              ) : null}
            </div>
            {lastRetrievalMeta ? (
              <div className="flex flex-wrap gap-1.5 mt-1">
                <Badge tone={lastRetrievalMeta.reranked ? 'success' : 'neutral'}>
                  {lastRetrievalMeta.reranked ? `Reranker 精排 (${lastRetrievalMeta.model ?? 'bge-reranker'})` : 'RRF 混合检索'}
                </Badge>
                <Badge>召回候选 {lastRetrievalMeta.candidates} 条</Badge>
              </div>
            ) : null}
            {activeSession?.status === 'resolved' ? (
              <p className="hint">
                {activeSession.self_assessment ? `辅导自评 · ${selfAssessmentLabels[activeSession.self_assessment]}。` : '此会话已结算。'}
                可开启新会话继续辅导。
              </p>
            ) : null}
            {activeSession?.status === 'active' ? (
              <div className="stack-sm shrink-0 pt-2 border-t border-[var(--ll-border)]">
                <p className="hint">辅导自评仅保存到会话。刷题记录用于更新掌握度和复习安排。</p>
                <textarea
                  rows={2}
                  value={turnInput}
                  onChange={e => setTurnInput(e.target.value)}
                  placeholder="写出你的思路或第一步推导…"
                  aria-label="辅导回复输入"
                />
                <div className="inline-form my-0">
                  <input value={studentExpr} onChange={e => setStudentExpr(e.target.value)} placeholder="可选：你的公式/数值 (如 (x+1)**2)" />
                  <input value={expectedExpr} onChange={e => setExpectedExpr(e.target.value)} placeholder="可选：目标参考式 (如 x**2+2*x+1)" />
                </div>
                <div className="btn-row mt-0">
                  <button type="button" className="btn primary small" disabled={busy || !turnInput.trim()} onClick={() => void handleSendTurn()}>提交思路</button>
                  <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleSendTurn({ request_hint: true })}>再给一层提示 (L+1)</button>
                  <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleSendTurn({ request_reveal: true })}>直接揭晓 (L3)</button>
                </div>
              </div>
            ) : null}
            </div>
          </article>
        </section>
      ) : null}

      {subTab === 'rag_graph' ? (
        <section className="grid grid-cols-1 max-lg:auto-rows-[minmax(360px,1fr)] max-lg:overflow-y-auto lg:grid-cols-2 gap-3 flex-1 min-h-0 overflow-hidden" aria-label="跨语言 Agentic RAG 与知识图谱">
          <article className="ll-pane-scroll min-h-0">
            <div className="ll-pane-header">
              <h2 className="m-0 text-[14.5px] font-semibold">自主式跨语言 Agentic RAG</h2>
              <button type="button" className="btn secondary small" disabled={!courseId || busy} onClick={() => void handleIndexRAG()}>
                重建云端向量索引
              </button>
            </div>
            <div className="ll-pane-body ll-scrollbar space-y-2.5">
            {courseId && (
              <p className="hint" aria-live="polite">
                {indexCoverageError ? '暂时无法读取向量索引覆盖率。'
                  : !indexCoverage ? '正在读取向量索引覆盖率…'
                  : indexCoverage.targets.length === 0 ? '未配置云端向量服务，当前使用本地检索。'
                  : <>向量索引已覆盖 {indexCoverage.indexed_items}/{indexCoverage.total_items} 个来源（课件页、录音片段或板书快照）
                    {indexCoverage.targets.find(target => target.active)?.model
                      ? `，当前启用 ${indexCoverage.targets.find(target => target.active)?.model}` : ''}
                    {indexCoverage.indexed_items < indexCoverage.total_items ? '。重建索引可补齐未覆盖内容，本地关键词检索仍可用。' : '。'}</>}
              </p>
            )}
            <form className="inline-form" onSubmit={e => void handleAgentAsk(e)}>
              <input
                value={ragQuery}
                onChange={e => setRagQuery(e.target.value)}
                placeholder="用中文问英文课件与板书，例如：为什么梯度消失？/ 期权定价假设？"
                aria-label="跨语言深度提问"
              />
              <button type="submit" className="btn primary small" disabled={!courseId || busy || !ragQuery.trim()}>Agent 答疑</button>
            </form>
            {ragAnswer ? (
              <div className="stack-sm">
                <p className="hint">
                  模式：<code>{ragAnswer.retrieval_mode}</code> · 工具步：{ragAnswer.tool_steps.join(' → ') || '直答'} · 引用标签匹配率：
                  <strong>{ragAnswer.citation_audit.verified_citations.length + ragAnswer.citation_audit.unverified_citations.length > 0
                    ? `${(ragAnswer.citation_audit.faithfulness_score * 100).toFixed(0)}%`
                    : '无行内引用'}</strong>
                </p>
                <div className="p-3 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)]">
                  <MarkdownMath
                    content={ragAnswer.answer_zh}
                    onCitationClick={hit => {
                      if (!ws.hasProvider) return;
                      ws.openCitationPreview(inlineCitationTarget(hit, ragAnswer.citations));
                    }}
                  />
                </div>
                {ragAnswer.citations.length > 0 ? (
                  <ul className="item-list" aria-label="本次检索材料">
                    {ragAnswer.citations.slice(0, 6).map((c, idx) => (
                      <li key={c.source_id ?? `${c.citation}-${idx}`} className="list-item items-center">
                        <div className="min-w-0">
                          <strong>{c.citation}</strong>{' '}
                          <span className="hint">RRF={c.rrf_score}{c.vector_score ? ` · Vec=${c.vector_score}` : ''}</span>
                        </div>
                        {ws.hasProvider ? (
                          <Button
                            size="xs"
                            variant="secondary"
                            onClick={() => ws.openCitationPreview(citationTarget(c))}
                          >
                            <Eye className="w-3 h-3" /> 预览
                          </Button>
                        ) : null}
                      </li>
                    ))}
                  </ul>
                ) : null}
              </div>
            ) : null}
            </div>
          </article>

          <article className="ll-pane-scroll min-h-0">
            <div className="ll-pane-header">
              <h2 className="m-0 text-[14.5px] font-semibold">课程前置知识图谱（Concept DAG）</h2>
              <button type="button" className="btn secondary small" disabled={!courseId || busy} onClick={() => void handleBuildGraph()}>
                构建/刷新图谱
              </button>
            </div>
            <div className="ll-pane-body ll-scrollbar space-y-2.5">
            <form className="inline-form mt-0" onSubmit={e => void handleTracePrereq(e)}>
              <input value={traceTopic} onChange={e => setTraceTopic(e.target.value)} placeholder="输入高阶考点溯源前置根因，如 Black-Scholes" />
              <button type="submit" className="btn primary small" disabled={!courseId || !traceTopic.trim()}>溯源前置</button>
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
              {(graph?.edges ?? []).slice(0, 14).map(ed => (
                <li key={ed.id} className="list-item">
                  <span><strong>{ed.from_name}</strong> → <strong>{ed.to_name}</strong> ({ed.relation})</span>
                  <span className="hint">{ed.evidence}</span>
                </li>
              ))}
              {(!graph || graph.edges.length === 0) ? <li className="hint">暂无概念边，点击「构建/刷新图谱」或从 Canvas Demo 同步。</li> : null}
            </ul>
            </div>
          </article>
        </section>
      ) : null}

      {subTab === 'cross_roi' ? (
        <div className="flex-1 min-h-0 overflow-y-auto ll-scrollbar pr-1">
          <CrossCourseROIPanel
            endpoint={endpoint}
            onStartTutorSession={sess => {
              if (mounted.current && courses.some(course => course.id === sess.course_id)) startBridgeSession(sess);
            }}
          />
        </div>
      ) : null}

      {subTab === 'memory_sandbox' ? (
        <section className="grid grid-cols-1 max-lg:auto-rows-[minmax(360px,1fr)] max-lg:overflow-y-auto lg:grid-cols-2 gap-3 flex-1 min-h-0 overflow-hidden" aria-label="FSRS 认知记忆与 CodeAct 验算沙盒">
          <article className="ll-pane-scroll min-h-0">
            <div className="ll-pane-header">
              <h2 className="m-0 text-[14.5px] font-semibold">FSRS 遗忘曲线与长期认知记忆</h2>
            </div>
            <div className="ll-pane-body ll-scrollbar space-y-3">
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
              {mastery.length === 0 ? <li className="hint">完成刷题后自动生成 FSRS 遗忘曲线。</li> : null}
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
              <label><input type="checkbox" checked={memGlobal} onChange={e => setMemGlobal(e.target.checked)} /> 所有课程通用</label>
              <button type="submit" className="btn primary small" disabled={!courseId || !memContent.trim()}>记住</button>
            </form>
            <ul className="item-list">
              {memories.map(m => (
                <li key={m.id} className="list-item">
                  <span><code>{m.category}</code> {!m.course_id ? '通用 · ' : ''}{m.content}（置信 {(m.confidence * 100).toFixed(0)}%）</span>
                  <button type="button" className="btn secondary small" onClick={() => void deleteMemoryItem(endpoint, m.id).then(() => loadMemory()).catch(err => setNotice(err instanceof Error ? err.message : '删除学习记忆失败'))}>删除</button>
                </li>
              ))}
            </ul>
            {nextMemoryOffset > 0 ? (
              <button type="button" className="btn secondary small" disabled={loadingMemory} onClick={() => void loadMemory(nextMemoryOffset)}>加载更多记忆</button>
            ) : null}
            </div>
          </article>

          <article className="ll-pane-scroll min-h-0">
            <div className="ll-pane-header">
              <h2 className="m-0 text-[14.5px] font-semibold">CodeAct Python 隔离计算沙盒（SymPy / NumPy）</h2>
            </div>
            <div className="ll-pane-body ll-scrollbar space-y-2.5">
            <p className="hint">AST 静态白名单 + 审计钩子拦截文件/网络/进程逃逸，512MB 内存与 5 秒超时上限，专用于微积分、线代与定量验算。</p>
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
            </div>
          </article>
        </section>
      ) : null}
    </div>
  );
}
