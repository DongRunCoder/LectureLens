import { useCallback, useEffect, useState } from 'react';
import { listCourses, listLectures, type Course, type Lecture } from '../../shared/api';
import type { CoreEndpoint } from '../../shared/desktop';
import {
  fetchLectureReview,
  runLectureRepair,
  updateLectureSettings,
  uploadCourseDocument,
  type LectureReviewData,
} from '../../shared/reviewApi';
import { ReviewTranscriptPane } from './ReviewTranscriptPane';

export function ReviewView({ endpoint }: { endpoint: CoreEndpoint }) {
  const [courses, setCourses] = useState<Course[]>([]);
  const [courseId, setCourseId] = useState('');
  const [lectures, setLectures] = useState<Lecture[]>([]);
  const [lectureId, setLectureId] = useState('');
  const [review, setReview] = useState<LectureReviewData | null>(null);
  const [activeDocId, setActiveDocId] = useState('');
  const [selectedPageId, setSelectedPageId] = useState('');
  const [busy, setBusy] = useState(false);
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
      setLectures([]);
      setLectureId('');
      return;
    }
    void listLectures(endpoint, courseId)
      .then(list => {
        setLectures(list);
        setLectureId(prev => (prev && list.some(l => l.id === prev) ? prev : list[0]?.id ?? ''));
      })
      .catch(e => setError(e instanceof Error ? e.message : '加载课时失败'));
  }, [endpoint, courseId]);

  const loadReview = useCallback(async (lecId: string, docId = '') => {
    if (!lecId) {
      setReview(null);
      return;
    }
    try {
      const data = await fetchLectureReview(endpoint, lecId, docId);
      setReview(data);
      setActiveDocId(data.active_document_id || '');
      setSelectedPageId(prev => (prev && data.pages.some(p => p.id === prev) ? prev : data.pages[0]?.id ?? ''));
    } catch (err) {
      setError(err instanceof Error ? err.message : '加载精修工作台失败');
    }
  }, [endpoint]);

  useEffect(() => {
    void loadReview(lectureId, '');
  }, [lectureId, loadReview]);

  async function handleUploadSlide(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !courseId || !lectureId) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const res = await uploadCourseDocument(endpoint, courseId, file, { docType: 'slides', lectureId });
      const visionPages = res.pages.filter(p => p.vision_status === 'vision_api' || p.vision_status === 'rapidocr').length;
      setNotice(
        res.deduplicated
          ? `检测到相同课件（SHA-256 去重命中，零额外消耗），已直接复用 ${res.pages.length} 页解析结果。`
          : `课件解析完成：共 ${res.pages.length} 页（其中 ${visionPages} 页触发了公式/图像增强识别）。`,
      );
      await loadReview(lectureId, res.document.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '上传或解析课件失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleRunRepair() {
    if (!lectureId || !activeDocId) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const res = await runLectureRepair(endpoint, lectureId, activeDocId);
      const cleanupMsg = res.audio_cleaned > 0 ? `，并按隐私设置自动清理了 ${res.audio_cleaned} 个原声分片` : '';
      setNotice(
        `对齐与精修完成：对齐 ${res.aligned_count} 条转写，修正 ${res.repaired_count} 处误识（${res.needs_review_count} 处需人工复核）${cleanupMsg}。`,
      );
      await loadReview(lectureId, activeDocId);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'PPT 二次精修失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleAutoDelete(checked: boolean) {
    if (!lectureId) return;
    try {
      await updateLectureSettings(endpoint, lectureId, checked);
      await loadReview(lectureId, activeDocId);
    } catch (err) {
      setError(err instanceof Error ? err.message : '更新隐私设置失败');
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
            <p className="hint">上传当堂 `.pptx` / `.pdf` 课件，系统先纯文本极速提取，再对扫描/公式页自动分层 Vision/OCR 兜底，并永久保留原始 ASR 文本支持一键还原。</p>
          </div>
        </div>

        <div className="review-toolbar">
          <select aria-label="选择课程" value={courseId} onChange={e => setCourseId(e.target.value)}>
            {courses.map(c => <option key={c.id} value={c.id}>{c.code} · {c.title}</option>)}
            {courses.length === 0 ? <option value="">暂无课程</option> : null}
          </select>
          <select aria-label="选择课时" value={lectureId} onChange={e => setLectureId(e.target.value)} disabled={lectures.length === 0}>
            {lectures.map(l => <option key={l.id} value={l.id}>{l.title}</option>)}
            {lectures.length === 0 ? <option value="">暂无课时</option> : null}
          </select>
          {review && review.documents.length > 0 ? (
            <select
              aria-label="选择课件"
              value={activeDocId}
              onChange={e => {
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
            disabled={busy || !lectureId || !activeDocId}
            onClick={() => void handleRunRepair()}
          >
            {busy ? '处理中…' : '✨ 一键对齐 PPT 并精修字幕'}
          </button>
          <label className="inline-check">
            <input
              type="checkbox"
              checked={Boolean(review?.lecture.audio_auto_delete)}
              disabled={!lectureId}
              onChange={e => void handleToggleAutoDelete(e.target.checked)}
            />
            精修后自动清理原声录音（隐私模式）
          </label>
        </div>
      </section>

      {error ? <p role="alert" className="banner error">{error}</p> : null}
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
            <h2>{activePage ? `Slide ${activePage.page_no} 内容与课后总结` : '课件内容与课后总结'}</h2>
            {activePage ? (
              <div className="slide-body">
                {activePage.raw_text ? <pre className="slide-pre">{activePage.raw_text}</pre> : null}
                {activePage.enhanced_markdown ? (
                  <div className="vision-box">
                    <strong>🖼️ 扫描/公式增强识别（{activePage.vision_status}）：</strong>
                    <pre className="slide-pre">{activePage.enhanced_markdown}</pre>
                  </div>
                ) : null}
                {!activePage.raw_text && !activePage.enhanced_markdown ? (
                  <p className="hint">本页无纯文本，配置 Qwen 视觉 Key 或本地 RapidOCR 后可自动解析图表/公式。</p>
                ) : null}
              </div>
            ) : (
              <p className="hint">选择左侧幻灯片页查看提取内容。</p>
            )}

            {review.summary_markdown ? (
              <div className="summary-box">
                <h3>课后结构化总结（含教授口头补充）</h3>
                <pre className="slide-pre">{review.summary_markdown}</pre>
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
    </div>
  );
}
