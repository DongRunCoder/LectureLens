import { useEffect, useState } from 'react';
import { listCourses, type Course } from '../../shared/api';
import type { CoreEndpoint } from '../../shared/desktop';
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

export function StudyHubView({ endpoint }: { endpoint: CoreEndpoint }) {
  const [courses, setCourses] = useState<Course[]>([]);
  const [courseId, setCourseId] = useState('');
  const [slideDocs, setSlideDocs] = useState<DocumentItem[]>([]);
  const [docId, setDocId] = useState('');

  const [prep, setPrep] = useState<PreclassPrepResult | null>(null);
  const [question, setQuestion] = useState('');
  const [qa, setQa] = useState<GroundedQAResult | null>(null);
  const [emailMode, setEmailMode] = useState<'email' | 'office_hour'>('email');
  const [studentName, setStudentName] = useState('');
  const [emailDraft, setEmailDraft] = useState<EmailDraftResult | null>(null);
  const [cheatSheet, setCheatSheet] = useState('');

  const [busy, setBusy] = useState('');
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    void listCourses(endpoint)
      .then(list => {
        setCourses(list);
        setCourseId(prev => (prev && list.some(c => c.id === prev) ? prev : list[0]?.id ?? ''));
      })
      .catch(e => setError(e instanceof Error ? e.message : '加载课程失败'));
  }, [endpoint]);

  useEffect(() => {
    if (!courseId) {
      setSlideDocs([]);
      setDocId('');
      return;
    }
    void listCourseDocuments(endpoint, courseId, 'slides')
      .then(docs => {
        setSlideDocs(docs);
        setDocId(docs[0]?.id ?? '');
      })
      .catch(() => setSlideDocs([]));
  }, [endpoint, courseId]);

  async function handlePreclassPrep() {
    if (!courseId || !docId) return;
    setBusy('prep');
    setError(null);
    try {
      const res = await runPreclassPrep(endpoint, courseId, docId);
      setPrep(res);
      setNotice(`已生成课前 3 分钟中文导读，并自动注入 ${res.injected_terms.length} 个英文术语至 ASR 热词库！`);
    } catch (err) {
      setError(err instanceof Error ? err.message : '课前预习生成失败');
    } finally {
      setBusy('');
    }
  }

  async function handleAskQA(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !question.trim()) return;
    setBusy('qa');
    setError(null);
    try {
      setQa(await askGroundedQuestion(endpoint, courseId, question));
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
      const csv = await fetchAnkiCsvText(endpoint, courseId);
      const blob = new Blob(['\ufeff' + csv], { type: 'text/csv;charset=utf-8' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `lecturelens-${courseId.slice(0, 8)}-anki.csv`;
      a.click();
      URL.revokeObjectURL(url);
      setNotice('已导出 Anki 闪卡 CSV（UTF-8 带 BOM，可直接导入 Anki）。');
    } catch (err) {
      setError(err instanceof Error ? err.message : '导出 Anki CSV 失败');
    } finally {
      setBusy('');
    }
  }

  return (
    <div className="workspace-stack">
      <section className="card">
        <div className="section-row">
          <div>
            <h2>留学生学习工具箱 · 课前预习 · FTS5 溯源问答 · 教授邮件 · 考前导出</h2>
            <p className="hint">打通课前→课中→课后→考前全流程：提前注入术语热词、有据可查的全课检索、礼貌英文学术沟通与一页纸 Cheat Sheet / Anki 导出。</p>
          </div>
          <select aria-label="选择工具箱课程" value={courseId} onChange={e => setCourseId(e.target.value)} className="term-input">
            {courses.map(c => <option key={c.id} value={c.id}>{c.code} · {c.title}</option>)}
            {courses.length === 0 ? <option value="">暂无课程</option> : null}
          </select>
        </div>
      </section>

      {error ? <p role="alert" className="banner error">{error}</p> : null}
      {notice ? <p role="status" className="banner info">{notice}</p> : null}

      <div className="two-col">
        <section className="card pane" aria-label="课前 3 分钟预习与热词注入">
          <h2>1. 课前 3 分钟预习 & ASR 热词注入</h2>
          <p className="hint">选择已上传的课件 PPT/PDF，自动生成中文导读并将专业术语写入课程热词表，提升上课识别与翻译准确率。</p>
          <div className="live-controls">
            <select aria-label="选择预习课件" value={docId} onChange={e => setDocId(e.target.value)} disabled={slideDocs.length === 0}>
              {slideDocs.map(d => <option key={d.id} value={d.id}>{d.title}（{d.page_count} 页）</option>)}
              {slideDocs.length === 0 ? <option value="">请先在「课后精修」上传课件</option> : null}
            </select>
            <button type="button" className="btn primary small" disabled={!docId || busy === 'prep'} onClick={() => void handlePreclassPrep()}>
              {busy === 'prep' ? '提炼中…' : '⚡ 生成导读并注入热词'}
            </button>
          </div>
          {prep ? (
            <div className="rubric-box">
              <p><strong>核心导读：</strong>{prep.overview_zh}</p>
              {prep.core_concepts.length > 0 ? <ul>{prep.core_concepts.map((c, i) => <li key={i}>{c}</li>)}</ul> : null}
              <div className="glossary-pills">
                {prep.injected_terms.map(t => <span key={t.id} className="pill">{t.term_en}{t.term_zh ? ` · ${t.term_zh}` : ''}</span>)}
              </div>
            </div>
          ) : null}
        </section>

        <section className="card pane" aria-label="FTS5 全课溯源问答">
          <h2>2. FTS5 全课溯源问答（零幻觉引用）</h2>
          <p className="hint">跨课件 PPT 与全部录音转写本地极速检索，每条回答均附 `[Slide X]` / `[录音 mm:ss]` 原始依据。</p>
          <form className="live-controls" onSubmit={e => void handleAskQA(e)}>
            <input
              className="note-input"
              aria-label="输入课程检索问题"
              placeholder="输入英文术语或中文问题（如 Hessian matrix / Eigenvalue）"
              value={question}
              onChange={e => setQuestion(e.target.value)}
            />
            <button type="submit" className="btn primary small" disabled={!courseId || !question.trim() || busy === 'qa'}>
              {busy === 'qa' ? '检索中…' : '🔍 溯源提问'}
            </button>
          </form>
          {qa ? (
            <div className="rubric-box">
              <pre className="slide-pre">{qa.answer_zh}</pre>
              {qa.citations.length > 0 ? (
                <div className="diff-chips" style={{ marginTop: 8 }}>
                  {qa.citations.map((c, i) => (
                    <span key={i} className="diff-chip" title={c.snippet}>{c.citation}</span>
                  ))}
                </div>
              ) : null}
            </div>
          ) : null}
        </section>

        <section className="card pane" aria-label="教授英文邮件与 Office Hour 起草">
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
            <div className="rubric-box">
              <p><strong>Subject：</strong><code>{emailDraft.subject}</code></p>
              <pre className="slide-pre">{emailDraft.body_en}</pre>
              <p className="hint" style={{ marginTop: 6 }}>{emailDraft.notes_zh}</p>
            </div>
          ) : null}
        </section>

        <section className="card pane" aria-label="考前一页纸与 Anki 导出">
          <h2>4. 考前一页纸 Cheat Sheet & Anki 闪卡导出</h2>
          <p className="hint">自动过滤已掌握考点，仅提炼高危薄弱考点、历史错因避坑与专业术语表，支持一键打印 PDF 或导入 Anki 复习。</p>
          <div className="live-controls">
            <button type="button" className="btn primary small" disabled={!courseId || busy === 'export'} onClick={() => void handleLoadCheatSheet()}>
              📄 生成一页纸 Cheat Sheet
            </button>
            {cheatSheet ? (
              <button type="button" className="btn secondary small" onClick={() => window.print()}>
                🖨️ 打印 / 存为 PDF
              </button>
            ) : null}
            <button type="button" className="btn secondary small" disabled={!courseId || busy === 'anki'} onClick={() => void handleDownloadAnki()}>
              🗂️ 导出 Anki 闪卡 (.csv)
            </button>
          </div>
          {cheatSheet ? <pre className="slide-pre">{cheatSheet}</pre> : null}
        </section>
      </div>
    </div>
  );
}
