import { Eye } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { listLectures, type Course, type Lecture } from '../../shared/api';
import type { CoreEndpoint } from '../../shared/desktop';
import {
  fetchDocumentProcessing,
  fetchLectureReview,
  resumeDocumentProcessing,
  runLectureRepair,
  uploadCourseDocument,
  type LectureReviewData,
} from '../../shared/reviewApi';
import { useSyncedCourse } from '../../stores/useSyncedCourse';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { MarkdownMath } from '../../ui/MarkdownMath';
import { Button } from '../../ui/primitives';
import { ReviewTranscriptPane } from './ReviewTranscriptPane';
import { ReviewSnapshots } from '../study/SnapshotTimeline';

export function ReviewView({ endpoint }: { endpoint: CoreEndpoint }) {
  const { courses, courseId, setCourseId, courseError } = useSyncedCourse(endpoint);
  return <CourseReviewView key={JSON.stringify([endpoint.baseUrl, endpoint.token, courseId])} {...{ endpoint, courses, courseId, setCourseId, courseError }} />;
}

function CourseReviewView({ endpoint, courses, courseId, setCourseId, courseError }: {
  endpoint: CoreEndpoint;
  courses: Course[];
  courseId: string;
  setCourseId: (id: string) => void;
  courseError: string | null;
}) {
  const { openCitationPreview, hasProvider } = useWorkspace();
  const [lectures, setLectures] = useState<Lecture[]>([]);
  const [lectureId, setLectureId] = useState('');
  const currentLecture = useRef(lectureId);
  currentLecture.current = lectureId;
  const reviewRequest = useRef(0);
  const [review, setReview] = useState<LectureReviewData | null>(null);
  const [activeDocId, setActiveDocId] = useState('');
  const currentDocument = useRef(activeDocId);
  currentDocument.current = activeDocId;
  const [selectedPageId, setSelectedPageId] = useState('');
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const currentReview = review?.active_document_id === activeDocId ? review : null;
  const document = currentReview?.documents.find(item => item.id === activeDocId);
  const documentJob = currentReview?.document_job;
  const documentRunning = documentJob?.state === 'queued' || documentJob?.state === 'running';
  const unfinishedDocument = document && (['pending', 'partial', 'failed'].includes(document.parse_status) ||
    (currentReview && currentReview.pages.length < document.page_count) ||
    currentReview?.pages.some(page => page.needs_vision && !page.enhanced_markdown));

  useEffect(() => {
    if (!courseId) return;
    let current = true;
    void listLectures(endpoint, courseId)
      .then(list => {
        if (!current) return;
        const owned = list.filter(l => l.course_id === courseId);
        setLectures(owned);
        setLectureId(prev => (prev && owned.some(l => l.id === prev) ? prev : owned[0]?.id ?? ''));
      })
      .catch(e => { if (current) setError(e instanceof Error ? e.message : '加载课时失败'); });
    return () => { current = false; };
  }, [endpoint, courseId]);

  const loadReview = useCallback(async (lecId: string, docId = '') => {
    if (!lecId || currentLecture.current !== lecId) return;
    const request = ++reviewRequest.current;
    try {
      const data = await fetchLectureReview(endpoint, lecId, docId);
      if (currentLecture.current !== lecId || request !== reviewRequest.current) return;
      if (data.lecture.id !== lecId || data.lecture.course_id !== courseId) throw new Error('返回的精修数据与当前课时不匹配。');
      setReview(data);
      setActiveDocId(data.active_document_id || '');
      setSelectedPageId(prev => (prev && data.pages.some(p => p.id === prev) ? prev : data.pages[0]?.id ?? ''));
    } catch (err) {
      if (currentLecture.current === lecId && request === reviewRequest.current) {
        setError(err instanceof Error ? err.message : '加载精修工作台失败');
      }
    }
  }, [endpoint, courseId]);

  useEffect(() => {
    void loadReview(lectureId, '');
    return () => { reviewRequest.current++; };
  }, [lectureId, loadReview]);

  useEffect(() => {
    if (!documentRunning || !activeDocId) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function checkProgress() {
      try {
        const progress = await fetchDocumentProcessing(endpoint, activeDocId, request.signal);
        if (request.signal.aborted || currentLecture.current !== lectureId || currentDocument.current !== activeDocId) return;
        if (progress.job?.state !== 'queued' && progress.job?.state !== 'running') {
          await loadReview(lectureId, activeDocId);
          return;
        }
        setReview(previous => previous?.active_document_id === activeDocId ? {
          ...previous,
          document_job: progress.job,
          documents: previous.documents.map(item => item.id === activeDocId ? progress.document : item),
        } : previous);
      } catch {
        if (request.signal.aborted) return;
      }
      if (!request.signal.aborted) timer = setTimeout(() => void checkProgress(), 1500);
    }
    timer = setTimeout(() => void checkProgress(), 1500);
    return () => {
      clearTimeout(timer);
      request.abort();
    };
  }, [endpoint, lectureId, activeDocId, documentRunning, loadReview]);

  function selectLecture(id: string) {
    if (id === lectureId || !lectures.some(lecture => lecture.id === id)) return;
    currentLecture.current = id;
    reviewRequest.current++;
    setLectureId(id);
    setReview(null);
    setActiveDocId('');
    setSelectedPageId('');
    setNotice(null);
    setError(null);
  }

  async function handleUploadSlide(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !courseId || !lectureId) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const res = await uploadCourseDocument(endpoint, courseId, file, { docType: 'slides', lectureId });
      if (currentLecture.current !== lectureId) return;
      const visionPages = res.pages.filter(p => p.vision_status === 'vision_api' || p.vision_status === 'rapidocr').length;
      if (res.document.parse_status === 'partial' || res.document.parse_status === 'pending') {
        setNotice(res.deduplicated ? '已复用原课件和已识别页面，未完成的页面将继续处理。' : '原课件已保存，页面会在后台处理。');
      } else {
        setNotice(res.deduplicated
          ? `已复用相同课件的 ${res.pages.length} 页解析结果。`
          : `课件解析完成，共 ${res.pages.length} 页，其中 ${visionPages} 页完成了图像或公式识别。`);
      }
      await loadReview(lectureId, res.document.id);
    } catch (err) {
      if (currentLecture.current === lectureId) setError(err instanceof Error ? err.message : '上传或解析课件失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleResumeDocument() {
    if (!lectureId || !activeDocId || !unfinishedDocument || busy || documentRunning) return;
    setBusy(true);
    setNotice(null);
    setError(null);
    try {
      await resumeDocumentProcessing(endpoint, activeDocId);
      if (currentLecture.current === lectureId && currentDocument.current === activeDocId) await loadReview(lectureId, activeDocId);
    } catch (err) {
      if (currentLecture.current === lectureId) setError(err instanceof Error ? err.message : '无法继续识别课件。');
    } finally {
      setBusy(false);
    }
  }

  async function handleRunRepair() {
    if (!lectureId || !activeDocId || review?.lecture.id !== lectureId || review.active_document_id !== activeDocId) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const res = await runLectureRepair(endpoint, lectureId, activeDocId);
      if (currentLecture.current !== lectureId) return;
      if (res.job.state === 'paused') {
        const reasons: Record<string, string> = {
          repair_recording_active: '请结束录音后重试。',
          repair_no_pages: '请先上传有可用页的课件。',
          repair_no_transcript: '请先完成转写或导入字幕。',
          repair_missing_api_key: '请配置对话模型 API Key 后重试。',
          repair_inputs_changed: '精修期间新增了转写，请重试以处理新内容。',
          repair_invalid_response: '模型未返回完整的精修结果，请重试。',
          llm_repair_partial: '部分页面的模型请求失败，请重试。',
        };
        const reason = reasons[res.job.error_code ?? ''] ?? '请重试以继续精修。';
        setError(`精修已暂停（${res.job.progress_current}/${res.job.progress_total} 页）。${reason}`);
      } else {
        setNotice(
          `对齐与精修完成：对齐 ${res.aligned_count} 条转写，本次修正 ${res.repaired_count} 处误识（${res.needs_review_count} 处需人工复核）。`,
        );
      }
      await loadReview(lectureId, activeDocId);
    } catch (err) {
      if (currentLecture.current === lectureId) setError(err instanceof Error ? err.message : 'PPT 二次精修失败');
    } finally {
      setBusy(false);
    }
  }

  const activePage = review?.pages.find(p => p.id === selectedPageId) ?? null;

  function pageUnresolvedCount(pageId: string): number {
    if (!review) return 0;
    const segs = review.segments.filter(s => s.slide_page_id === pageId);
    if (segs.length === 0) return 0;
    const minMs = Math.min(...segs.map(s => s.start_ms));
    const maxMs = Math.max(...segs.map(s => s.end_ms));
    return review.bookmarks.filter(b => b.tag === 'confused' && !b.resolved && b.timestamp_ms >= minMs && b.timestamp_ms <= maxMs + 5000).length;
  }

  return (
    <div className="workspace-stack">
      <section className="card">
        <div className="section-row">
          <div>
            <h2>课后三栏精修：PPT 分层解析 · 音画对齐 · 防幻觉二次修复</h2>
            <p className="hint">上传当堂 PPT 或 PDF 课件后可对齐并精修字幕。精修保留原始 ASR 文本和录音，可按句回听。</p>
          </div>
        </div>

        <div className="review-toolbar">
          <select aria-label="选择课程" value={courseId} onChange={e => setCourseId(e.target.value)}>
            {courses.map(c => <option key={c.id} value={c.id}>{c.code} · {c.title}</option>)}
            {courses.length === 0 ? <option value="">暂无课程</option> : null}
          </select>
          <select aria-label="选择课时" value={lectureId} onChange={e => selectLecture(e.target.value)} disabled={lectures.length === 0}>
            {lectures.map(l => <option key={l.id} value={l.id}>{l.title}</option>)}
            {lectures.length === 0 ? <option value="">暂无课时</option> : null}
          </select>
          {review && review.documents.length > 0 ? (
            <select
              aria-label="选择课件"
              value={activeDocId}
              onChange={e => {
                currentDocument.current = e.target.value;
                setActiveDocId(e.target.value);
                void loadReview(lectureId, e.target.value);
              }}
            >
              {review.documents.map(d => <option key={d.id} value={d.id}>{d.title}（{d.page_count} 页）</option>)}
            </select>
          ) : null}

          <label className="btn secondary small file-btn">
            上传当堂 PPT / PDF
            <input type="file" accept=".pptx,.pdf,application/pdf" onChange={e => void handleUploadSlide(e)} disabled={busy || !lectureId} />
          </label>
          <button
            type="button"
            className="btn primary"
            disabled={busy || !lectureId || !activeDocId || !currentReview?.pages.length || document?.parse_status === 'pending'}
            onClick={() => void handleRunRepair()}
          >
            {busy ? '处理中…' : '✨ 一键对齐 PPT 并精修字幕'}
          </button>
          {unfinishedDocument && !documentRunning ? (
            <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleResumeDocument()}>
              继续识别课件
            </button>
          ) : null}
        </div>
        {documentRunning || documentJob?.state === 'paused' || documentJob?.state === 'failed' ? (
          <p role="status" className="hint">
            {documentRunning ? (document?.parse_status === 'pending' ? '正在解析课件' : '正在识别课件')
              : documentJob?.state === 'failed' ? '课件解析失败' : '课件识别已暂停'}
            {documentJob?.progress_total ? `（${documentJob.progress_current}/${documentJob.progress_total} 页）` : ''}
            {documentJob?.error_code === 'ocr_unavailable' ? '。配置视觉服务或本地 OCR 后可继续。' : ''}
          </p>
        ) : null}
      </section>

      {error || courseError ? <p role="alert" className="banner error">{error ?? courseError}</p> : null}
      {notice ? <p role="status" className="banner info">{notice}</p> : null}

      {review ? (
        <div className="review-grid">
          <section className="card pane" aria-label="课件目录">
            <h2>课件大纲（{review.pages.length} 页）</h2>
            <ul className="item-list">
              {review.pages.map(pg => {
                const segCount = review.segments.filter(s => s.slide_page_id === pg.id).length;
                const confused = pageUnresolvedCount(pg.id);
                return (
                  <li key={pg.id} className={pg.id === selectedPageId ? 'item active' : 'item'}>
                    <button type="button" className="item-select" onClick={() => setSelectedPageId(pg.id)}>
                      <strong>Slide {pg.page_no} {confused > 0 ? `· ❓${confused}` : ''}</strong>
                      <small>
                        对齐 {segCount} 段
                        {pg.vision_status === 'vision_api' ? ' · 🖼️ Vision' : pg.vision_status === 'rapidocr' ? ' · 🔍 OCR' : ''}
                      </small>
                    </button>
                  </li>
                );
              })}
              {review.pages.length === 0 ? <li className="hint">请点击上方「上传当堂 PPT / PDF」开始精修。</li> : null}
            </ul>
          </section>

          <section className="card pane" aria-label="课件内容与教授补充总结">
            <div className="flex items-center justify-between gap-2 mb-2">
              <h2 className="m-0">{activePage ? `Slide ${activePage.page_no} 内容与课后总结` : '课件内容与课后总结'}</h2>
              {activePage && activeDocId && hasProvider ? (
                <Button
                  size="xs"
                  variant="secondary"
                  onClick={() => openCitationPreview({
                    kind: 'slide',
                    citation: `Slide ${activePage.page_no}`,
                    title: document?.title,
                    documentId: activeDocId,
                    pageNo: activePage.page_no,
                    snippet: activePage.enhanced_markdown || activePage.raw_text,
                  })}
                >
                  <Eye className="w-3.5 h-3.5" /> 原页双模预览
                </Button>
              ) : null}
            </div>
            {activePage ? (
              <div className="slide-body">
                {activePage.raw_text ? <pre className="slide-pre">{activePage.raw_text}</pre> : null}
                {activePage.enhanced_markdown ? (
                  <div className="vision-box">
                    <strong>🖼️ 扫描/公式增强识别（{activePage.vision_status}）：</strong>
                    <MarkdownMath content={activePage.enhanced_markdown} className="mt-1.5" />
                  </div>
                ) : null}
                {!activePage.raw_text && !activePage.enhanced_markdown ? (
                  <p className="hint">本页只有图像。视觉服务或本地 OCR 可识别扫描文字与公式。</p>
                ) : null}
              </div>
            ) : (
              <p className="hint">选择左侧幻灯片页查看提取内容。</p>
            )}

            {review.summary_markdown ? (
              <div className="summary-box">
                <h3>课后结构化总结（含教授口头补充）</h3>
                <MarkdownMath content={review.summary_markdown} />
              </div>
            ) : null}
          </section>

          <ReviewTranscriptPane
            endpoint={endpoint}
            lectureId={review.lecture.id}
            segments={review.segments}
            selectedPageId={selectedPageId}
            onMutated={() => void loadReview(lectureId, activeDocId)}
          />
        </div>
      ) : (
        <section className="card"><p className="hint">请先在「课程工作区」新建一门课程与课时，再进入课后精修。</p></section>
      )}
      {lectureId ? <ReviewSnapshots key={JSON.stringify([endpoint.baseUrl, endpoint.token, lectureId])} endpoint={endpoint} lectureId={lectureId} /> : null}
    </div>
  );
}
