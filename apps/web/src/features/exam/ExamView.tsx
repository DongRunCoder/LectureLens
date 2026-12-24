import { Flame, Rocket, Sparkles } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import type { Course } from '../../shared/api';
import type { CoreEndpoint } from '../../shared/desktop';
import {
  analyzeCourseExam,
  extractDocumentExamItems,
  fetchExamDashboard,
  generateMockExam,
  patchTopicMastery,
  type ExamDashboard,
  type HeatmapReport,
  type PracticeAttempt,
} from '../../shared/examApi';
import { labelOf, PARSE_SOURCE_LABELS, REASON_LABELS } from '../../shared/labels';
import { uploadCourseDocument } from '../../shared/reviewApi';
import { useSyncedCourse } from '../../stores/useSyncedCourse';
import { MarkdownMath } from '../../ui/MarkdownMath';
import { Badge, Button, EmptyState } from '../../ui/primitives';
import { ExamSprintPanel } from './ExamSprintPanel';
import { MockPracticePane } from './MockPracticePane';

type ExamSubTab = 'practice' | 'sprint';

const STATUS_BADGE: Record<string, { label: string; cls: string }> = {
  weak: { label: '🔥 薄弱必练', cls: 'badge-weak' },
  learning: { label: '📘 巩固中', cls: 'badge-learning' },
  mastered: { label: '✅ 已掌握·自动免重', cls: 'badge-mastered' },
};

export function ExamView({ endpoint }: { endpoint: CoreEndpoint }) {
  const { courses, courseId, setCourseId, courseError } = useSyncedCourse(endpoint);
  return <CourseExamView key={JSON.stringify([endpoint.baseUrl, endpoint.token, courseId])} {...{ endpoint, courses, courseId, setCourseId, courseError }} />;
}

function CourseExamView({ endpoint, courses, courseId, setCourseId, courseError }: {
  endpoint: CoreEndpoint;
  courses: Course[];
  courseId: string;
  setCourseId: (id: string) => void;
  courseError: string | null;
}) {
  const [subTab, setSubTab] = useState<ExamSubTab>('practice');
  const [dashboard, setDashboard] = useState<ExamDashboard | null>(null);
  const [selectedMockId, setSelectedMockId] = useState('');
  const dashboardRequest = useRef(0);

  const [docType, setDocType] = useState<'past_exam' | 'homework' | 'study_guide'>('past_exam');
  const [yearTerm, setYearTerm] = useState('2025 Fall Midterm');
  const [mode, setMode] = useState<'weakness_sprint' | 'full_mock'>('weakness_sprint');
  const [mixedFinal, setMixedFinal] = useState(false);
  const [questionCount, setQuestionCount] = useState(4);

  const [busy, setBusy] = useState(false);
  const [extractingDocId, setExtractingDocId] = useState('');
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const loadDashboard = useCallback(async () => {
    if (!courseId) return;
    const request = ++dashboardRequest.current;
    try {
      const data = await fetchExamDashboard(endpoint, courseId);
      if (request !== dashboardRequest.current) return;
      const mockExams = data.mock_exams.filter(m => m.course_id === courseId);
      setDashboard({
        ...data,
        documents: data.documents.filter(doc => doc.course_id === courseId),
        exam_items: data.exam_items.filter(item => item.course_id === courseId),
        mock_exams: mockExams,
      });
      setSelectedMockId(prev => (prev && mockExams.some(m => m.id === prev) ? prev : mockExams[0]?.id ?? ''));
    } catch (err) {
      if (request !== dashboardRequest.current) return;
      setError(err instanceof Error ? err.message : '加载考点看板失败');
    }
  }, [endpoint, courseId]);

  useEffect(() => {
    void loadDashboard();
    return () => { dashboardRequest.current++; };
  }, [loadDashboard]);

  async function handleUploadExamDoc(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !courseId) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const res = await uploadCourseDocument(endpoint, courseId, file, { docType, yearTerm });
      if (res.document.course_id !== courseId) throw new Error('返回的备考资料与当前课程不匹配。');
      if (res.document.parse_status === 'pending' || res.document.parse_status === 'partial') {
        setNotice('备考资料已保存。课件识别完成后可点击「AI 抽取考点」或刷新热力图。');
      } else if (res.document.parse_status === 'failed') {
        setError('资料原件已保留，解析尚未成功。请检查文件后重新上传。');
      } else {
        setNotice(res.deduplicated ? '已复用相同资料的解析结果。' : `资料已解析（${res.pages.length} 页），可查看考点热力图。`);
      }
      await loadDashboard();
    } catch (err) {
      setError(err instanceof Error ? err.message : '上传备考资料失败');
    } finally {
      setBusy(false);
    }
  }

  // B6: Explicit opt-in cloud exam extraction per document
  async function handleCloudExtractDoc(documentId: string) {
    if (!courseId || extractingDocId) return;
    setExtractingDocId(documentId);
    setError(null);
    setNotice(null);
    try {
      const res = await extractDocumentExamItems(endpoint, courseId, documentId);
      setNotice(
        `已完成考点抽取（共 ${res.extracted_count} 题，来源：${labelOf(PARSE_SOURCE_LABELS, res.extraction_source, '本地')}）` +
        (res.degraded ? ` · 降级原因：${labelOf(REASON_LABELS, res.degraded_reason)}` : '。'),
      );
      await loadDashboard();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'AI 抽取考题失败');
    } finally {
      setExtractingDocId('');
    }
  }

  async function handleAnalyzeProfile() {
    if (!courseId) return;
    setBusy(true);
    setError(null);
    try {
      const report = await analyzeCourseExam(endpoint, courseId);
      setDashboard(prev => (prev ? { ...prev, heatmap: report } : prev));
      setNotice('已刷新教授出题风格画像与四维溯源考点权重。');
    } catch (err) {
      setError(err instanceof Error ? err.message : '生成出题画像失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleGenerateMock() {
    if (!courseId) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const created = await generateMockExam(endpoint, courseId, {
        mode,
        question_count: questionCount,
        format: mixedFinal ? { mixed_final: true } : undefined,
      });
      if (created.course_id !== courseId) throw new Error('返回的试卷与当前课程不匹配。');
      const generated = created.generated_ai === false ? '已用本地模板生成' : '已生成';
      const skipped = created.skipped_mastered_topics.length;
      setNotice(
        `${generated}「${created.title}」（共 ${created.questions.length} 题）${skipped > 0 ? `，暂时跳过 ${skipped} 个未到期的已掌握考点` : ''}。`,
      );
      await loadDashboard();
      setSelectedMockId(prev => (prev && selectedMockId && prev !== selectedMockId ? prev : created.id));
    } catch (err) {
      setError(err instanceof Error ? err.message : '生成模拟预测卷失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleManualOverride(topic: string, action: 'force_mastered' | 'force_weak' | 'reset') {
    if (!courseId) return;
    setError(null);
    try {
      const res = await patchTopicMastery(endpoint, courseId, topic, action);
      setDashboard(prev => (prev ? { ...prev, heatmap: res.heatmap } : prev));
    } catch (err) {
      setError(err instanceof Error ? err.message : '更新掌握度失败');
    }
  }

  function handleHeatmapEvolved(nextHeatmap: HeatmapReport, attempt: PracticeAttempt) {
    setDashboard(prev => {
      if (!prev || attempt.course_id !== courseId || !prev.mock_exams.some(m => m.id === attempt.mock_exam_id)) return prev;
      return {
        ...prev,
        heatmap: nextHeatmap,
        mock_exams: prev.mock_exams.map(m => (m.id === attempt.mock_exam_id ? { ...m, attempts: [attempt, ...m.attempts] } : m)),
      };
    });
  }

  const activeMock = dashboard?.mock_exams.find(m => m.id === selectedMockId) ?? null;
  const hm = dashboard?.heatmap;

  return (
    <div className="workspace-stack">
      <section className="card space-y-2.5">
        <div className="section-row">
          <div>
            <h2>期中/期末考点预测与自进化刷题教练</h2>
            <p className="hint">融合 4 维溯源权重（往年真题 40% + 作业 30% + 课堂口头考点 20% + 个人 ❓ 10%）与动态掌握度，精准靶向攻克薄弱项。</p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="nav-tabs" role="tablist" aria-label="备考视图切换">
              <button type="button" role="tab" aria-selected={subTab === 'practice'} onClick={() => setSubTab('practice')} className={`tab inline-flex items-center gap-1 ${subTab === 'practice' ? 'active' : ''}`}>
                <Flame className="w-3.5 h-3.5" /> 考点热力图与刷题
              </button>
              <button type="button" role="tab" aria-selected={subTab === 'sprint'} onClick={() => setSubTab('sprint')} className={`tab inline-flex items-center gap-1 ${subTab === 'sprint' ? 'active' : ''}`}>
                <Rocket className="w-3.5 h-3.5" /> 多 Agent 期末冲刺流
              </button>
            </div>
            <button type="button" className="btn secondary small" disabled={busy || !courseId} onClick={() => void handleAnalyzeProfile()}>
              🧠 刷新教授出题画像
            </button>
          </div>
        </div>

        <div className="review-toolbar">
          <select aria-label="选择备考课程" value={courseId} onChange={e => setCourseId(e.target.value)}>
            {courses.map(c => <option key={c.id} value={c.id}>{c.code} · {c.title}</option>)}
            {courses.length === 0 ? <option value="">暂无课程</option> : null}
          </select>
          <select aria-label="备考资料类型" value={docType} onChange={e => setDocType(e.target.value as typeof docType)}>
            <option value="past_exam">往年真题 (Past Exam)</option>
            <option value="homework">平时作业 (Homework)</option>
            <option value="study_guide">复习提纲 (Study Guide)</option>
          </select>
          <input
            className="term-input"
            aria-label="资料年份学期"
            placeholder="如 2025 Fall Midterm"
            value={yearTerm}
            onChange={e => setYearTerm(e.target.value)}
          />
          <label className="btn primary small file-btn">
            上传作业/真题 PDF
            <input type="file" accept=".pdf,.pptx,application/pdf" onChange={e => void handleUploadExamDoc(e)} disabled={busy || !courseId} />
          </label>
        </div>
      </section>

      {error || courseError ? <p role="alert" className="banner error">{error ?? courseError}</p> : null}
      {notice ? <p role="status" className="banner info">{notice}</p> : null}

      {dashboard && hm ? (
        subTab === 'sprint' ? (
          <ExamSprintPanel
            endpoint={endpoint}
            courseId={courseId}
            suggestedTopics={hm.topics.filter(t => t.mastery_status !== 'mastered' || t.due_for_review).map(t => t.topic)}
            onExamReady={examId => {
              void loadDashboard().then(() => {
                setSelectedMockId(examId);
                setSubTab('practice');
              });
            }}
          />
        ) : (
          <>
            <section className="grid" aria-label="知识掌握度自进化概览">
              <article className="card">
                <h2>已解析考题样本</h2>
                <p className="metric">{dashboard.exam_items.length} 道</p>
                <p className="hint">来自 {dashboard.documents.length} 份作业/真题资料</p>
              </article>
              <article className="card">
                <h2>🔥 薄弱必练考点</h2>
                <p className="metric" style={{ color: 'var(--ll-danger)' }}>{hm.weak_count} 个</p>
                <p className="hint">下次刷题将优先靶向主攻</p>
              </article>
              <article className="card">
                <h2>📘 巩固中考点</h2>
                <p className="metric">{hm.learning_count} 个</p>
                <p className="hint">连续做对 2 次将晋升为已掌握</p>
              </article>
              <article className="card">
                <h2>✅ 已掌握考点</h2>
                <p className="metric" style={{ color: 'var(--ll-success)' }}>{hm.mastered_count} 个</p>
                <p className="hint">{hm.topics.filter(t => t.mastery_status === 'mastered' && t.due_for_review).length} 个已到复习时间</p>
              </article>
            </section>

            {/* Uploaded Exam Docs with explicit cloud extraction opt-in (B6) */}
            {dashboard.documents.length > 0 ? (
              <section className="card space-y-2" aria-label="已上传备考资料">
                <h2 className="m-0 text-[14.5px]">已上传真题 / 作业资料（{dashboard.documents.length} 份）</h2>
                <div className="flex flex-wrap gap-2">
                  {dashboard.documents.map(doc => (
                    <div key={doc.id} className="px-3 py-1.5 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] flex flex-wrap items-center gap-2 text-[12px]">
                      <strong>{doc.title}</strong>
                      <span className="text-[var(--ll-muted)]">{doc.page_count} 页</span>
                      {doc.extraction_source ? <Badge>{labelOf(PARSE_SOURCE_LABELS, doc.extraction_source)}</Badge> : null}
                      <Button
                        size="xs"
                        variant="secondary"
                        disabled={Boolean(extractingDocId) || doc.parse_status !== 'ready'}
                        onClick={() => void handleCloudExtractDoc(doc.id)}
                      >
                        <Sparkles className="w-3 h-3" /> {extractingDocId === doc.id ? '抽题中…' : 'AI 精抽考点'}
                      </Button>
                    </div>
                  ))}
                </div>
              </section>
            ) : null}

            <section className="card space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="m-0">教授出题画像与备考建议</h2>
                {(hm.degraded || hm.professor_profile.degraded) ? (
                  <Badge tone="warn">
                    本地统计：{labelOf(REASON_LABELS, hm.professor_profile.degraded_reason || hm.degraded_reason, '未调用云端模型')}
                  </Badge>
                ) : null}
              </div>
              <MarkdownMath content={hm.professor_profile.style_summary_zh} />
              <MarkdownMath content={hm.professor_profile.advice_zh} className="text-[var(--ll-accent)]" />
            </section>

            <section className="card" aria-label="四维考点热力图与掌握度画像">
              <div className="section-row">
                <h2>四维溯源考点热力图 & 个人掌握度演进</h2>
                <div className="live-controls">
                  <select aria-label="模拟卷出题模式" value={mode} onChange={e => setMode(e.target.value as typeof mode)}>
                    <option value="weakness_sprint">🎯 薄弱与到期考点冲刺</option>
                    <option value="full_mock">📝 全真模拟（未到期的已掌握考点 ≤10%）</option>
                  </select>
                  <select aria-label="模拟卷题型组合" value={mixedFinal ? 'mixed' : 'adaptive'} onChange={e => setMixedFinal(e.target.value === 'mixed')}>
                    <option value="adaptive">默认题型（按历年分布）</option>
                    <option value="mixed">🇬🇧 全英文期末组合（选择+判断+大题）</option>
                  </select>
                  <select aria-label="模拟卷题量" value={questionCount} onChange={e => setQuestionCount(Number(e.target.value))}>
                    <option value={3}>3 题速刷</option>
                    <option value={4}>4 题精练</option>
                    <option value={6}>6 题标准</option>
                    <option value={10}>10 题全真</option>
                  </select>
                  <button type="button" className="btn primary" disabled={busy || hm.topics.length === 0} onClick={() => void handleGenerateMock()}>
                    {busy ? '生成中…' : '✨ 生成自进化预测卷'}
                  </button>
                </div>
              </div>

              <div className="table-wrap" style={{ marginTop: 10 }}>
                <table className="usage-table">
                  <thead>
                    <tr>
                      <th>考点主题</th>
                      <th>4 维考试权重</th>
                      <th>个人掌握度</th>
                      <th>状态与历史错因</th>
                      <th>溯源依据</th>
                      <th>手动覆盖</th>
                    </tr>
                  </thead>
                  <tbody>
                    {hm.topics.map(t => {
                      const badge = STATUS_BADGE[t.mastery_status] ?? STATUS_BADGE.learning;
                      return (
                        <tr key={t.topic}>
                          <td>
                            <strong>{t.topic}</strong>
                            <div><small className="hint">自进化优先级 {t.adaptive_priority.toFixed(0)}</small></div>
                          </td>
                          <td>
                            <strong>{t.exam_weight.toFixed(0)}%</strong>
                            <div><small className="hint">真题 {t.past_exam_hits} · 作业 {t.homework_hits} · 口头 {t.lecture_cue_hits} · ❓{t.confused_hits}</small></div>
                          </td>
                          <td>
                            <strong>{Math.round(t.mastery_score * 100)}%</strong>
                            <div className="mastery-bar"><div className={`mastery-fill ${t.mastery_status}`} style={{ width: `${Math.round(t.mastery_score * 100)}%` }} /></div>
                            <small className="hint">作答 {t.attempts} 次 · 连对 {t.consecutive_correct}</small>
                          </td>
                          <td>
                            <span className={`status-pill ${badge.cls}`}>{t.mastery_status === 'mastered' && t.due_for_review ? '✅ 已掌握 · 到期复习' : badge.label}</span>
                            {t.error_patterns.length > 0 ? (
                              <div className="diff-chips">
                                {t.error_patterns.map((ep, i) => <span key={i} className="diff-chip warn">错因：{ep}</span>)}
                              </div>
                            ) : null}
                          </td>
                          <td><small className="hint">{t.source_refs.slice(0, 3).join(' · ') || '-'}</small></td>
                          <td>
                            <div className="override-group">
                              <button type="button" className="btn secondary small" onClick={() => void handleManualOverride(t.topic, 'force_mastered')}>标已掌握</button>
                              <button type="button" className="btn secondary small" onClick={() => void handleManualOverride(t.topic, 'force_weak')}>标薄弱</button>
                              <button type="button" className="btn secondary small" onClick={() => void handleManualOverride(t.topic, 'reset')}>重置</button>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                    {hm.topics.length === 0 ? (
                      <tr><td colSpan={6} className="hint">请先上传本课程的作业或往年真题 PDF，系统会自动抽取考点并建立可自进化的掌握度画像。</td></tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
            </section>

            {dashboard.mock_exams.length > 1 ? (
              <div className="review-toolbar">
                <span className="hint">历史模拟卷切换：</span>
                <select aria-label="选择模拟卷" value={selectedMockId} onChange={e => setSelectedMockId(e.target.value)}>
                  {dashboard.mock_exams.map(m => (
                    <option key={m.id} value={m.id}>{m.title}（{m.questions.length} 题 · {m.mode === 'weakness_sprint' ? '靶向冲刺' : '全真模拟'}）</option>
                  ))}
                </select>
              </div>
            ) : null}

            {activeMock ? (
              <MockPracticePane endpoint={endpoint} exam={activeMock} onHeatmapEvolved={handleHeatmapEvolved} />
            ) : null}
          </>
        )
      ) : (
        <EmptyState
          title="尚未选择课程"
          description="请先在「课程工作区」新建一门课程，再上传作业/往年真题开启自进化考点预测。"
        />
      )}
    </div>
  );
}
