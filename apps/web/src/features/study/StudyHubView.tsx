import { citationTarget } from '../../shared/citation';
import { Check, Copy, Eye, Printer, Square } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { streamGroundedQA } from '../../services/streamingApi';
import type { Course } from '../../shared/api';
import type { CoreEndpoint } from '../../shared/desktop';
import { labelOf, REASON_LABELS } from '../../shared/labels';
import type { DocumentItem } from '../../shared/reviewApi';
import {
  askGroundedQuestion,
  draftProfessorEmail,
  fetchAnkiCsvText,
  fetchCheatSheet,
  listCourseDocuments,
  runPreclassPrep,
  type EmailDraftResult,
  type GroundedQAResult,
  type PreclassPrepResult,
} from '../../shared/studyApi';
import { useSyncedCourse } from '../../stores/useSyncedCourse';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { MarkdownMath } from '../../ui/MarkdownMath';
import { Badge, Button } from '../../ui/primitives';

export function StudyHubView({ endpoint }: { endpoint: CoreEndpoint }) {
  const { courses, courseId, setCourseId, courseError } = useSyncedCourse(endpoint);
  return <CourseStudyTools key={JSON.stringify([endpoint.baseUrl, endpoint.token, courseId])} {...{ endpoint, courses, courseId, setCourseId, courseError }} />;
}

function CourseStudyTools({ endpoint, courses, courseId, setCourseId, courseError }: {
  endpoint: CoreEndpoint;
  courses: Course[];
  courseId: string;
  setCourseId: (id: string) => void;
  courseError: string | null;
}) {
  const [slideDocs, setSlideDocs] = useState<DocumentItem[]>([]);
  const [docId, setDocId] = useState('');
  const [preparing, setPreparing] = useState(false);
  const mounted = useRef(false);

  const ws = useWorkspace();
  const [prep, setPrep] = useState<PreclassPrepResult | null>(null);
  const [question, setQuestion] = useState('');
  const [qa, setQa] = useState<GroundedQAResult | null>(null);
  const [qaStreamText, setQaStreamText] = useState('');
  const qaAbortRef = useRef<AbortController | null>(null);
  const [emailMode, setEmailMode] = useState<'email' | 'office_hour'>('email');
  const [studentName, setStudentName] = useState('');
  const [emailDraft, setEmailDraft] = useState<EmailDraftResult | null>(null);
  const [copiedEmail, setCopiedEmail] = useState(false);
  const [cheatSheet, setCheatSheet] = useState('');
  const [copiedCheat, setCopiedCheat] = useState(false);
  const [ankiMathJax, setAnkiMathJax] = useState(false);

  const [busy, setBusy] = useState('');
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  useEffect(() => {
    if (!courseId) return;
    let current = true;
    void listCourseDocuments(endpoint, courseId, 'slides')
      .then(docs => {
        if (!current) return;
        const slides = docs.filter(doc => doc.course_id === courseId && doc.parse_status === 'ready' && doc.page_count > 0);
        setSlideDocs(slides);
        setDocId(slides[0]?.id ?? '');
      })
      .catch(err => {
        if (!current) return;
        setSlideDocs([]);
        setDocId('');
        setError(err instanceof Error ? err.message : '加载预习课件失败');
      });
    return () => { current = false; };
  }, [endpoint, courseId]);

  async function handlePreclassPrep() {
    if (!courseId || preparing || !slideDocs.some(doc => doc.id === docId && doc.course_id === courseId)) return;
    setPreparing(true);
    setError(null);
    try {
      const res = await runPreclassPrep(endpoint, courseId, docId);
      if (res.document_id !== docId) throw new Error('返回的预习导读与当前课件不匹配。');
      setPrep(res);
      setNotice(res.injected_terms.length > 0
        ? `已生成预习导读，并将 ${res.injected_terms.length} 个英文术语写入课程热词库。`
        : '已生成预习导读。课件没有新增可用热词。');
    } catch (err) {
      setError(err instanceof Error ? err.message : '课前预习生成失败');
    } finally {
      setPreparing(false);
    }
  }

  async function handleAskQA(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !question.trim()) return;
    setBusy('qa');
    setError(null);
    setQaStreamText('');
    try {
      if (ws.hasProvider) {
        const controller = new AbortController();
        qaAbortRef.current = controller;
        try {
          const res = await streamGroundedQA(endpoint, courseId, question, {
            onContentDelta: (delta, meta) => setQaStreamText(prev => (meta.replace ? delta : prev + delta)),
          }, controller.signal);
          setQa(res);
          setQaStreamText('');
        } catch {
          if (!controller.signal.aborted) {
            setQa(await askGroundedQuestion(endpoint, courseId, question));
          }
        } finally {
          qaAbortRef.current = null;
        }
      } else {
        setQa(await askGroundedQuestion(endpoint, courseId, question));
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '溯源问答失败');
    } finally {
      setBusy('');
    }
  }

  async function handleDraftEmail() {
    if (!courseId) return;
    setBusy('email');
    setError(null);
    try {
      setEmailDraft(await draftProfessorEmail(endpoint, courseId, { mode: emailMode, student_name: studentName }));
    } catch (err) {
      setError(err instanceof Error ? err.message : '邮件起草失败');
    } finally {
      setBusy('');
    }
  }

  async function handleCopyEmail() {
    if (!emailDraft) return;
    try {
      await navigator.clipboard.writeText(`Subject: ${emailDraft.subject}\n\n${emailDraft.body_en}`);
      setCopiedEmail(true);
      setTimeout(() => setCopiedEmail(false), 1800);
    } catch {
      setNotice('请手动复制上方邮件内容。');
    }
  }

  async function handleCopyCheatSheet() {
    if (!cheatSheet) return;
    try {
      await navigator.clipboard.writeText(cheatSheet);
      setCopiedCheat(true);
      setTimeout(() => setCopiedCheat(false), 1800);
    } catch {
      setNotice('请手动复制上方 Cheat Sheet 内容。');
    }
  }

  async function handleLoadCheatSheet() {
    if (!courseId) return;
    setBusy('export');
    setError(null);
    try {
      const res = await fetchCheatSheet(endpoint, courseId);
      setCheatSheet(res.markdown);
    } catch (err) {
      setError(err instanceof Error ? err.message : '生成一页纸 Cheat Sheet 失败');
    } finally {
      setBusy('');
    }
  }

  async function handleDownloadAnki() {
    if (!courseId) return;
    setBusy('anki');
    setError(null);
    try {
      // G10: fetchAnkiCsvText strips raw BOM; browser Blob adds single UTF-8 BOM once
      const csv = await fetchAnkiCsvText(endpoint, courseId, { format: ankiMathJax ? 'mathjax' : 'plain' });
      if (!mounted.current) return;
      const blob = new Blob(['\ufeff' + csv], { type: 'text/csv;charset=utf-8' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `lecturelens-${courseId.slice(0, 8)}-anki.csv`;
      a.click();
      URL.revokeObjectURL(url);
      setNotice(`已导出 Anki 闪卡 CSV（UTF-8 带 BOM${ankiMathJax ? ' · MathJax 公式格式' : ''}，可直接导入 Anki）。`);
    } catch (err) {
      setError(err instanceof Error ? err.message : '导出 Anki CSV 失败');
    } finally {
      setBusy('');
    }
  }

  return (
    <div className="workspace-stack">
      <section className="card ll-no-print">
        <div className="section-row">
          <div>
            <h2>留学生学习工具箱 · 课前预习 · 全课溯源问答 · 教授邮件 · 考前导出</h2>
            <p className="hint">打通课前→课中→课后→考前全流程：提前注入术语热词、课件+转写+板书全源检索、礼貌英文学术沟通与可打印 Cheat Sheet / Anki 导出。</p>
          </div>
          <select aria-label="选择工具箱课程" value={courseId} onChange={e => setCourseId(e.target.value)} className="term-input">
            {courses.map(c => <option key={c.id} value={c.id}>{c.code} · {c.title}</option>)}
            {courses.length === 0 ? <option value="">暂无课程</option> : null}
          </select>
        </div>
      </section>

      {error || courseError ? <p role="alert" className="banner error ll-no-print">{error ?? courseError}</p> : null}
      {notice ? <p role="status" className="banner info ll-no-print">{notice}</p> : null}

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-3.5 items-start">
        <section className="card pane ll-no-print" aria-label="课前 3 分钟预习与热词注入">
          <h2>1. 课前 3 分钟预习 & ASR 热词注入</h2>
          <p className="hint">选择已上传的课件 PPT/PDF，自动生成中文导读并将专业术语写入课程热词表，提升上课识别与翻译准确率。</p>
          <div className="live-controls">
            <select aria-label="选择预习课件" value={docId} onChange={e => { setDocId(e.target.value); setPrep(null); }} disabled={slideDocs.length === 0 || preparing}>
              {slideDocs.map(d => <option key={d.id} value={d.id}>{d.title}（{d.page_count} 页）</option>)}
              {slideDocs.length === 0 ? <option value="">请先在「课后精修」上传课件</option> : null}
            </select>
            <button type="button" className="btn primary small" disabled={!docId || preparing} onClick={() => void handlePreclassPrep()}>
              {preparing ? '提炼中…' : '⚡ 生成导读并注入热词'}
            </button>
          </div>
          {prep ? (
            <div className="rubric-box space-y-2">
              {prep.degraded ? (
                <Badge tone="warn">本地降级：{labelOf(REASON_LABELS, prep.degraded_reason, '未调用云端模型')}</Badge>
              ) : null}
              <div>
                <strong>核心导读：</strong>
                <MarkdownMath content={prep.overview_zh} className="mt-1" />
              </div>
              {prep.core_concepts.length > 0 ? (
                <ul>{prep.core_concepts.map((c, i) => <li key={i}><MarkdownMath content={c} /></li>)}</ul>
              ) : null}
              {prep.watch_questions.length > 0 ? (
                <>
                  <p><strong>预习问题</strong></p>
                  <ul>{prep.watch_questions.map((q, i) => <li key={i}><MarkdownMath content={q} /></li>)}</ul>
                </>
              ) : null}
              <div className="glossary-pills">
                {prep.injected_terms.map(t => <span key={t.id} className="pill">{t.term_en}{t.term_zh ? ` · ${t.term_zh}` : ''}</span>)}
              </div>
            </div>
          ) : null}
        </section>

        <section className="card pane ll-no-print" aria-label="FTS5 全课溯源问答">
          <h2>2. 全课溯源问答（课件 + 录音 + 板书）</h2>
          <p className="hint">支持中文短词与英文专业词检索，自动关联课件原页、课堂原声与黑板快照原图。</p>
          <form className="live-controls" onSubmit={e => void handleAskQA(e)}>
            <input
              className="note-input"
              aria-label="输入课程检索问题"
              placeholder="输入英文术语或中文问题（如 Hessian matrix / 特征值）"
              value={question}
              onChange={e => setQuestion(e.target.value)}
            />
            <button type="submit" className="btn primary small" disabled={!courseId || !question.trim() || busy === 'qa'}>
              {busy === 'qa' ? '检索中…' : '🔍 溯源提问'}
            </button>
            {busy === 'qa' && qaAbortRef.current ? (
              <Button size="xs" variant="danger" onClick={() => qaAbortRef.current?.abort()}>
                <Square className="w-3 h-3" /> 停止
              </Button>
            ) : null}
          </form>
          {qaStreamText && busy === 'qa' ? (
            <div className="rubric-box">
              <p className="hint">正在流式生成溯源回答…</p>
              <MarkdownMath content={qaStreamText} />
            </div>
          ) : null}
          {qa ? (
            <div className="rubric-box space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                <span className="hint">资料摘录来自本地课程检索。</span>
                {qa.degraded ? (
                  <Badge tone="warn">本地降级：{labelOf(REASON_LABELS, qa.degraded_reason, '未调用云端模型')}</Badge>
                ) : null}
              </div>
              <MarkdownMath content={qa.answer_zh} />
              {qa.citations.length > 0 ? (
                <div className="space-y-1.5 pt-1">
                  {qa.citations.map((c, idx) => (
                    <details key={c.source_id ?? `${c.citation}-${idx}`} className="rounded-lg border border-[var(--ll-border)] bg-[var(--ll-surface)] p-2">
                      <summary className="cursor-pointer text-[12px] font-medium text-[var(--ll-accent)]">{c.citation}</summary>
                      <div className="mt-2 space-y-2">
                        <MarkdownMath content={c.snippet} className="text-[12.5px]" />
                        {ws.hasProvider ? (
                          <Button
                            size="xs"
                            variant="secondary"
                            onClick={() => ws.openCitationPreview(citationTarget(c))}
                          >
                            <Eye className="w-3 h-3" /> {c.kind === 'snapshot' ? '查看板书原图' : '打开原页/原声预览'}
                          </Button>
                        ) : null}
                      </div>
                    </details>
                  ))}
                </div>
              ) : null}
            </div>
          ) : null}
        </section>

        <section className="card pane ll-no-print" aria-label="教授英文邮件与 Office Hour 起草">
          <h2>3. ❓ 一键起草英文教授邮件 / Office Hour 提纲</h2>
          <p className="hint">自动汇总本课程尚未解决的 `❓ 没听懂` 打点，生成地道礼貌的学术英文邮件或 3 分钟口语提问提纲。</p>
          <div className="live-controls">
            <select aria-label="起草场景" value={emailMode} onChange={e => setEmailMode(e.target.value as 'email' | 'office_hour')}>
              <option value="email">礼貌英文邮件 (Professor Email)</option>
              <option value="office_hour">Office Hour 3 分钟口语提纲</option>
            </select>
            <input className="term-input" aria-label="署名姓名" placeholder="你的英文名（可选）" value={studentName} onChange={e => setStudentName(e.target.value)} />
            <button type="button" className="btn primary small" disabled={!courseId || busy === 'email'} onClick={() => void handleDraftEmail()}>
              {busy === 'email' ? '起草中…' : '✉️ 一键起草'}
            </button>
          </div>
          {emailDraft ? (
            <div className="rubric-box space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="m-0"><strong>Subject：</strong><code>{emailDraft.subject}</code></p>
                <Button size="xs" variant="secondary" onClick={() => void handleCopyEmail()}>
                  {copiedEmail ? <Check className="w-3 h-3 text-[var(--ll-success)]" /> : <Copy className="w-3 h-3" />}
                  {copiedEmail ? '已复制全文' : '一键复制邮件'}
                </Button>
              </div>
              {emailDraft.degraded ? (
                <Badge tone="warn">本地模板：{labelOf(REASON_LABELS, emailDraft.degraded_reason, '未调用云端模型')}</Badge>
              ) : null}
              <div className="p-3 rounded-lg bg-[var(--ll-surface)] border border-[var(--ll-border)]">
                <MarkdownMath content={emailDraft.body_en} />
              </div>
              <p className="hint">{emailDraft.notes_zh}</p>
            </div>
          ) : null}
        </section>

        <section className="card pane" aria-label="考前一页纸与 Anki 导出">
          <div className="ll-no-print space-y-2">
            <h2>4. 考前一页纸 Cheat Sheet & Anki 闪卡导出</h2>
            <p className="hint">汇总薄弱考点、到期考点、历史错因与专业术语，支持纯净 A4 打印或导入 Anki 复习。</p>
            <div className="live-controls">
              <button type="button" className="btn primary small" disabled={!courseId || busy === 'export'} onClick={() => void handleLoadCheatSheet()}>
                📄 生成一页纸 Cheat Sheet
              </button>
              {cheatSheet ? (
                <>
                  <Button size="xs" variant="secondary" onClick={() => window.print()}>
                    <Printer className="w-3.5 h-3.5" /> 打印 / 存为 PDF
                  </Button>
                  <Button size="xs" variant="secondary" onClick={() => void handleCopyCheatSheet()}>
                    {copiedCheat ? <Check className="w-3 h-3 text-[var(--ll-success)]" /> : <Copy className="w-3 h-3" />}
                    {copiedCheat ? '已复制' : '复制 Markdown'}
                  </Button>
                </>
              ) : null}
              <button type="button" className="btn secondary small" disabled={!courseId || busy === 'anki'} onClick={() => void handleDownloadAnki()}>
                🗂️ 导出 Anki 闪卡 (.csv)
              </button>
            </div>
            <label className="inline-check text-[12px]">
              <input type="checkbox" checked={ankiMathJax} onChange={e => setAnkiMathJax(e.target.checked)} />
              Anki 公式转为 MathJax 语法（`\( ... \)`，兼容 Anki 桌面与手机端）
            </label>
          </div>
          {cheatSheet ? (
            <div className="ll-printable-sheet p-4 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)]">
              <MarkdownMath content={cheatSheet} />
            </div>
          ) : null}
        </section>
      </div>
    </div>
  );
}
