import * as Popover from '@radix-ui/react-popover';
import {
  BookOpen,
  Camera,
  ChevronDown,
  ChevronRight,
  Download,
  Eye,
  FileText,
  Image as ImageIcon,
  Layers,
  Loader2,
  Pause,
  Play,
  RefreshCw,
  ScanLine,
  Search,
  SlidersHorizontal,
  Sparkles,
  Square,
  Upload,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  fetchDocumentPagePreview,
  fetchProtectedImageBlob,
  type DocumentPagePreview,
} from '../../services/streamingApi';
import { getJob, listLectures, type Course, type JobRecord, type Lecture } from '../../shared/api';
import type { CoreEndpoint } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import {
  BOOKMARK_TAG_LABELS,
  JOB_STATE_LABELS,
  labelOf,
  REASON_LABELS,
  VISION_STATUS_LABELS,
} from '../../shared/labels';
import {
  confirmDocumentOCR,
  controlDocumentOCR,
  fetchDocumentProcessing,
  fetchLectureReview,
  queueLectureRepair,
  regenerateLectureSummary,
  rescanDocumentPage,
  resumeDocumentProcessing,
  uploadCourseDocument,
  type DocumentProcessing,
  type LectureReviewData,
  type RepairRunResult,
} from '../../shared/reviewApi';
import { subscribeLiveEvents, type DocumentProgress, type JobProgress } from '../../shared/sse';
import { useSyncedCourse } from '../../stores/useSyncedCourse';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { MarkdownMath, type CitationPillClick } from '../../ui/MarkdownMath';
import { Badge, Button, EmptyState, Modal, Sheet } from '../../ui/primitives';
import { ReviewSnapshots } from '../study/SnapshotTimeline';
import { ReviewTranscriptPane } from './ReviewTranscriptPane';

type MiddleTab = 'page' | 'summary';
type PageViewMode = 'structured' | 'original' | 'raw';

function parsePageSelection(input: string, maxPage: number): number[] {
  const result = new Set<number>();
  for (const part of input.trim().replace(/\s*[-–—]\s*/g, '-').split(/[,，\s]+/)) {
    if (!part) continue;
    const match = part.match(/^(\d+)(?:-(\d+))?$/);
    if (!match) return [];
    const start = Number(match[1]);
    const end = Number(match[2] ?? match[1]);
    if (![start, end].every(n => Number.isSafeInteger(n) && n >= 1 && n <= maxPage)) return [];
    for (let p = Math.min(start, end); p <= Math.max(start, end); p++) result.add(p);
  }
  return [...result].sort((a, b) => a - b);
}

export function ReviewView({ endpoint }: { endpoint: CoreEndpoint }) {
  const { courses, courseId, setCourseId, courseError } = useSyncedCourse(endpoint);
  return (
    <CourseReviewView
      key={JSON.stringify([endpoint.baseUrl, endpoint.token, courseId])}
      {...{ endpoint, courses, courseId, setCourseId, courseError }}
    />
  );
}

function CourseReviewView({
  endpoint,
  courses,
  courseId,
  setCourseId,
  courseError,
}: {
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

  // Structured middle pane state (D5)
  const [middleTab, setMiddleTab] = useState<MiddleTab>('page');
  const [pageViewMode, setPageViewMode] = useState<PageViewMode>('structured');
  const [slideSearch, setSlideSearch] = useState('');
  const [hideOverlays, setHideOverlays] = useState(true);
  const [expandedChapters, setExpandedChapters] = useState<Record<number, boolean>>({ 0: true });
  const [snapshotsSheetOpen, setSnapshotsSheetOpen] = useState(false);

  // Inline original page preview (D5)
  const [inlinePreview, setInlinePreview] = useState<DocumentPagePreview | null>(null);
  const [inlinePdfUrl, setInlinePdfUrl] = useState<string | null>(null);
  const [inlinePptxUrls, setInlinePptxUrls] = useState<string[]>([]);
  const [inlinePreviewLoading, setInlinePreviewLoading] = useState(false);
  const [inlinePreviewError, setInlinePreviewError] = useState<string | null>(null);

  // Upload & Repair options (B1, G4)
  const [uploadPageFrom, setUploadPageFrom] = useState('');
  const [uploadPageTo, setUploadPageTo] = useState('');
  const [replaceCurrentDoc, setReplaceCurrentDoc] = useState(false);
  const [repairPageFrom, setRepairPageFrom] = useState('');
  const [repairPageTo, setRepairPageTo] = useState('');

  // Document OCR confirmation & async jobs (B5, D8, G4, G5)
  const [docProc, setDocProc] = useState<DocumentProcessing | null>(null);
  const [quoteRetry, setQuoteRetry] = useState(0);
  const [ocrConfirmOpen, setOcrConfirmOpen] = useState(false);
  const [selectedPagesInput, setSelectedPagesInput] = useState('');
  const [activeRepairJob, setActiveRepairJob] = useState<JobRecord | null>(null);
  const [activeSummaryJob, setActiveSummaryJob] = useState<JobRecord | null>(null);

  const [busy, setBusy] = useState(false);
  const [rescanBusy, setRescanBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const currentReview = review?.active_document_id === activeDocId ? review : null;
  const documentItem = currentReview?.documents.find(item => item.id === activeDocId);
  const documentJob = docProc?.document.id === activeDocId ? (docProc.job ?? currentReview?.document_job) : currentReview?.document_job;
  const documentRunning = documentJob?.state === 'queued' || documentJob?.state === 'running';
  const awaitingOCRConfirm = documentJob?.state === 'awaiting_confirmation';
  const unfinishedDocument = Boolean(
    documentItem && documentJob?.state !== 'done' &&
      (['pending', 'partial', 'failed'].includes(documentItem.parse_status) ||
        (currentReview && currentReview.pages.length < documentItem.page_count) ||
        currentReview?.pages.some(page => page.needs_vision && !page.enhanced_markdown)),
  );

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
      .catch(e => {
        if (current) setError(e instanceof Error ? e.message : '加载课时失败');
      });
    return () => { current = false; };
  }, [endpoint, courseId]);

  const loadReview = useCallback(async (lecId: string, docId = '') => {
    if (!lecId || currentLecture.current !== lecId) return;
    const request = ++reviewRequest.current;
    try {
      const data = await fetchLectureReview(endpoint, lecId, docId);
      if (currentLecture.current !== lecId || request !== reviewRequest.current) return;
      if (data.lecture.id !== lecId || data.lecture.course_id !== courseId) {
        throw new Error('返回的精修数据与当前课时不匹配。');
      }
      setReview(data);
      setActiveDocId(data.active_document_id || '');
      setActiveSummaryJob(data.summary_job ?? null);
      if (data.pages.length === 0 && (data.summary_markdown || data.summary_structured?.chapters?.length)) {
        setMiddleTab('summary');
      }
      setActiveRepairJob(data.latest_job ?? null);
      setDocProc(prev => prev && prev.document.id === data.active_document_id && data.document_job
        && (prev.job?.generation ?? 0) <= (data.document_job.generation ?? 0)
        ? { ...prev, job: data.document_job } : prev);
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

  // Fetch detailed OCR quote when awaiting confirmation
  useEffect(() => {
    if (!activeDocId || !awaitingOCRConfirm) return;
    const ctrl = new AbortController();
    void fetchDocumentProcessing(endpoint, activeDocId, ctrl.signal)
      .then(proc => {
        if (ctrl.signal.aborted || currentDocument.current !== activeDocId) return;
        if (!proc.quote_id) throw new Error('未取得费用报价，请重新确认。');
        setDocProc(proc);
        if (proc.pending_page_numbers?.length) {
          setSelectedPagesInput(proc.pending_page_numbers.slice(0, 15).join(', '));
        }
        setOcrConfirmOpen(true);
      })
      .catch(err => {
        if (!ctrl.signal.aborted) setError(err instanceof Error ? err.message : '读取费用报价失败');
      });
    return () => ctrl.abort();
  }, [endpoint, activeDocId, awaitingOCRConfirm, quoteRetry]);

  // Fallback polling for running document / repair / summary jobs
  useEffect(() => {
    if (!documentRunning || !activeDocId) return;
    const request = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function checkProgress() {
      try {
        const progress = await fetchDocumentProcessing(endpoint, activeDocId, request.signal);
        if (request.signal.aborted || currentLecture.current !== lectureId || currentDocument.current !== activeDocId) return;
        setDocProc(progress);
        if (progress.job?.state === 'awaiting_confirmation') {
          if (progress.pending_page_numbers?.length) {
            setSelectedPagesInput(progress.pending_page_numbers.slice(0, 15).join(', '));
          }
          setOcrConfirmOpen(true);
          await loadReview(lectureId, activeDocId);
          return;
        }
        if (progress.job?.state !== 'queued' && progress.job?.state !== 'running') {
          await loadReview(lectureId, activeDocId);
          return;
        }
        setReview(previous => previous?.active_document_id === activeDocId ? {
          ...previous,
          document_job: progress.job,
          documents: previous.documents.map(item => (item.id === activeDocId ? progress.document : item)),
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

  // Poll async repair/summary jobs when SSE isn't mocked or drops
  useEffect(() => {
    const pendingJobs = [activeRepairJob, activeSummaryJob].filter(
      (j): j is JobRecord => Boolean(j?.id && (j.state === 'queued' || j.state === 'running')),
    );
    if (pendingJobs.length === 0) return;
    let active = true;
    const timer = setInterval(() => {
      void Promise.all(
        pendingJobs.map(async j => {
          try {
            const latest = await getJob(endpoint, j.id);
            if (!active) return;
            if (j.id === activeRepairJob?.id) setActiveRepairJob(latest);
            if (j.id === activeSummaryJob?.id) setActiveSummaryJob(latest);
            if (latest.state !== 'queued' && latest.state !== 'running') {
              void loadReview(lectureId, activeDocId);
            }
          } catch {
            // ignore transient polling error
          }
        }),
      );
    }, 1800);
    return () => { active = false; clearInterval(timer); };
  }, [endpoint, activeRepairJob, activeSummaryJob, lectureId, activeDocId, loadReview]);

  // SSE subscription for real-time document_progress & job_progress (K2, B5)
  useEffect(() => {
    if (!lectureId) return;
    return subscribeLiveEvents(endpoint, ev => {
      if (ev.type === 'document_progress') {
        const dp = ev.data as DocumentProgress;
        if (dp.document_id !== currentDocument.current) return;
        const jobUpdate: JobRecord = {
          id: dp.job_id,
          job_type: dp.job_type,
          target_id: dp.target_id,
          state: dp.state,
          progress_current: dp.progress_current,
          progress_total: dp.progress_total,
          generation: dp.generation,
          error_code: dp.error_code,
          pause_reason: dp.pause_reason,
          result_ref: dp.result_ref,
        };
        setDocProc(prev => prev?.document.id === dp.document_id && (prev.job?.generation ?? 0) <= dp.generation
          ? { ...prev, job: jobUpdate } : prev);
        setReview(prev => prev?.active_document_id === dp.document_id && (prev.document_job?.generation ?? 0) <= dp.generation
          ? { ...prev, document_job: jobUpdate } : prev);
        if (dp.state === 'cancelled' || dp.state === 'paused') setNotice(null);
        if (dp.state === 'awaiting_confirmation' || dp.state === 'done' || dp.state === 'failed' || dp.state === 'paused' || dp.state === 'cancelled') {
          void loadReview(currentLecture.current, dp.document_id);
        }
      } else if (ev.type === 'job_progress') {
        const jp = ev.data as JobProgress;
        if (jp.target_id !== currentLecture.current) return;
        const nextJob: JobRecord = {
          id: jp.job_id,
          job_type: jp.job_type,
          target_id: jp.target_id,
          state: jp.state,
          progress_current: jp.progress_current,
          progress_total: jp.progress_total,
          generation: jp.generation,
          error_code: jp.error_code,
          pause_reason: jp.pause_reason,
          result_ref: jp.result_ref,
        };
        if (jp.job_type.includes('repair')) {
          setActiveRepairJob(prev => (prev?.generation && jp.generation < prev.generation ? prev : nextJob));
        } else if (jp.job_type.includes('summary')) {
          setActiveSummaryJob(prev => (prev?.generation && jp.generation < prev.generation ? prev : nextJob));
        }
        if (jp.state === 'done' || jp.state === 'failed' || jp.state === 'paused' || jp.state === 'cancelled') {
          void loadReview(currentLecture.current, currentDocument.current);
        }
      } else if (ev.type === 'resync_required') {
        void loadReview(currentLecture.current, currentDocument.current);
      }
    });
  }, [endpoint, lectureId, loadReview]);

  const activePage = review?.pages.find(p => p.id === selectedPageId) ?? null;

  // Load inline original page preview when user switches to 'original' mode (D5)
  useEffect(() => {
    const urlsToRevoke: string[] = [];
    const ctrl = new AbortController();
    setInlinePreview(null);
    setInlinePdfUrl(null);
    setInlinePptxUrls([]);
    setInlinePreviewError(null);

    if (middleTab !== 'page' || pageViewMode !== 'original' || !activeDocId || !activePage) {
      setInlinePreviewLoading(false);
      return;
    }

    setInlinePreviewLoading(true);
    void (async () => {
      try {
        const res = await fetchDocumentPagePreview(endpoint, activeDocId, activePage.page_no, ctrl.signal);
        if (ctrl.signal.aborted) return;
        setInlinePreview(res);
        if (res.render_kind === 'pdf_image' && res.image_url) {
          const blob = await fetchProtectedImageBlob(endpoint, res.image_url, ctrl.signal);
          if (ctrl.signal.aborted) return;
          const url = URL.createObjectURL(blob);
          urlsToRevoke.push(url);
          setInlinePdfUrl(url);
        } else if (res.render_kind === 'pptx_structured' && res.image_urls?.length) {
          const loaded: string[] = [];
          for (const rel of res.image_urls.slice(0, 6)) {
            if (ctrl.signal.aborted) break;
            try {
              const blob = await fetchProtectedImageBlob(endpoint, rel, ctrl.signal);
              const url = URL.createObjectURL(blob);
              urlsToRevoke.push(url);
              loaded.push(url);
            } catch {
              // Skip broken slide asset
            }
          }
          if (!ctrl.signal.aborted) setInlinePptxUrls(loaded);
        }
      } catch (err) {
        if (!ctrl.signal.aborted) {
          setInlinePreviewError(err instanceof Error ? err.message : '加载原页预览失败');
        }
      } finally {
        if (!ctrl.signal.aborted) setInlinePreviewLoading(false);
      }
    })();

    return () => {
      ctrl.abort();
      for (const u of urlsToRevoke) URL.revokeObjectURL(u);
    };
  }, [endpoint, activeDocId, activePage, middleTab, pageViewMode]);

  function selectLecture(id: string) {
    if (id === lectureId || !lectures.some(lecture => lecture.id === id)) return;
    currentLecture.current = id;
    reviewRequest.current++;
    setLectureId(id);
    setReview(null);
    setActiveDocId('');
    setSelectedPageId('');
    setDocProc(null);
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
      const pf = Number(uploadPageFrom);
      const pt = Number(uploadPageTo);
      const res = await uploadCourseDocument(endpoint, courseId, file, {
        docType: 'slides',
        lectureId,
        pageFrom: pf > 0 ? pf : undefined,
        pageTo: pt > 0 ? pt : undefined,
        replaceDocumentId: replaceCurrentDoc && activeDocId ? activeDocId : undefined,
        async: true,
      });
      if (currentLecture.current !== lectureId) return;
      setDocProc(res);
      setReplaceCurrentDoc(false);
      if (res.job?.state === 'awaiting_confirmation') {
        if (res.pending_page_numbers?.length) {
          setSelectedPagesInput(res.pending_page_numbers.slice(0, 15).join(', '));
        }
        setOcrConfirmOpen(true);
        setNotice(`课件已快速完成基础文本入库（共 ${res.document.page_count} 页），其中 ${res.pending_pages ?? 0} 页待云端视觉识别，请先确认费用。`);
      } else if (res.document.parse_status === 'partial' || res.document.parse_status === 'pending') {
        setNotice(res.deduplicated ? '已复用原课件和已识别页面，未完成的页面将在后台并发识别。' : '课件基础文本已秒级入库，图像/公式页正在后台并发视觉识别。');
      } else {
        const visionPages = (res.pages ?? []).filter(p => p.vision_status === 'vision_api' || p.vision_status === 'rapidocr').length;
        setNotice(
          res.deduplicated
            ? `已复用相同课件的 ${(res.pages ?? []).length || res.document.page_count} 页解析结果。`
            : `课件解析完成，共 ${(res.pages ?? []).length || res.document.page_count} 页，其中 ${visionPages} 页完成了图像或公式识别。`,
        );
      }
      await loadReview(lectureId, res.document.id);
    } catch (err) {
      if (currentLecture.current === lectureId) setError(err instanceof Error ? err.message : '上传或解析课件失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleConfirmOCR(mode: 'all' | 'selected' | 'local') {
    if (!activeDocId || !docProc?.quote_id || busy) return;
    setBusy(true);
    setError(null);
    try {
      const pending = new Set(docProc.pending_page_numbers);
      const maxPage = Math.max(docProc.document.page_count, ...pending);
      const selectedPages = mode === 'selected'
        ? parsePageSelection(selectedPagesInput, maxPage)
        : [];
      if (mode === 'selected' && (!selectedPages.length || (pending.size && selectedPages.some(p => !pending.has(p))))) {
        setError('请只输入待识别的有效页码（例如 1-10, 15）。');
        setBusy(false);
        return;
      }
      const approval = mode === 'selected'
        ? { quote_id: docProc.quote_id, mode: 'selected' as const, page_numbers: selectedPages }
        : { quote_id: docProc.quote_id, mode };
      const res = await confirmDocumentOCR(endpoint, activeDocId, approval);
      setDocProc(res);
      setOcrConfirmOpen(false);
      setNotice(
        mode === 'local'
          ? '已切换至本机 RapidOCR 进行识别（0 云端费用）。'
          : mode === 'selected'
            ? `已确认仅识别选中的 ${selectedPages.length} 页。`
            : '已确认开始后台并发视觉识别。',
      );
      await loadReview(lectureId, activeDocId);
    } catch (err) {
      setError(err instanceof Error ? err.message : '确认 OCR 失败（若报价已更新请重新打开确认框）');
      setQuoteRetry(n => n + 1);
    } finally {
      setBusy(false);
    }
  }

  async function handleControlOCR(action: 'pause' | 'cancel') {
    if (!activeDocId || busy) return;
    setBusy(true);
    setError(null);
    try {
      const res = await controlDocumentOCR(endpoint, activeDocId, action);
      setDocProc(res);
      setNotice(action === 'pause' ? '已暂停后台视觉识别，已完成页面已保留。' : '已取消剩余视觉识别任务。');
      await loadReview(lectureId, activeDocId);
    } catch (err) {
      setError(err instanceof Error ? err.message : '操作视觉识别任务失败');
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
      const res = await resumeDocumentProcessing(endpoint, activeDocId);
      setDocProc(res);
      if (res.job?.state === 'awaiting_confirmation') {
        if (res.pending_page_numbers?.length) {
          setSelectedPagesInput(res.pending_page_numbers.slice(0, 15).join(', '));
        }
        setOcrConfirmOpen(true);
      }
      if (currentLecture.current === lectureId && currentDocument.current === activeDocId) {
        await loadReview(lectureId, activeDocId);
      }
    } catch (err) {
      if (currentLecture.current === lectureId) setError(err instanceof Error ? err.message : '无法继续识别课件。');
    } finally {
      setBusy(false);
    }
  }

  async function handleRescanPage() {
    if (!activeDocId || !activePage || rescanBusy) return;
    setRescanBusy(true);
    setError(null);
    try {
      const res = await rescanDocumentPage(endpoint, activeDocId, activePage.page_no);
      setDocProc(res);
      setNotice(`已提交 Slide ${activePage.page_no} 高清视觉重扫任务。`);
      await loadReview(lectureId, activeDocId);
    } catch (err) {
      setError(err instanceof Error ? err.message : '单页高清重扫失败');
    } finally {
      setRescanBusy(false);
    }
  }

  async function handleRunRepair() {
    if (!lectureId || !activeDocId || review?.lecture.id !== lectureId || review.active_document_id !== activeDocId) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const pf = Number(repairPageFrom);
      const pt = Number(repairPageTo);
      const range = {
        ...(pf > 0 ? { page_from: pf } : {}),
        ...(pt > 0 ? { page_to: pt } : {}),
      };
      const raw = (await queueLectureRepair(endpoint, lectureId, activeDocId, range)) as unknown as
        | { job_id: string; job: JobRecord }
        | RepairRunResult;
      if (currentLecture.current !== lectureId) return;
      if ('aligned_count' in raw) {
        if (raw.job.state === 'paused') {
          const reason = labelOf(REASON_LABELS, raw.job.error_code, '请重试以继续精修。');
          setError(`精修已暂停（${raw.job.progress_current}/${raw.job.progress_total} 页）。${reason}`);
        } else {
          setNotice(
            `对齐与精修完成：对齐 ${raw.aligned_count} 条转写，本次修正 ${raw.repaired_count} 处误识（${raw.needs_review_count} 处需人工复核）。`,
          );
        }
        await loadReview(lectureId, activeDocId);
      } else {
        setActiveRepairJob(raw.job);
      }
    } catch (err) {
      if (currentLecture.current === lectureId) setError(err instanceof Error ? err.message : 'PPT 二次精修失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleRegenerateSummary() {
    if (!lectureId || busy) return;
    setBusy(true);
    setError(null);
    try {
      const res = await regenerateLectureSummary(endpoint, lectureId);
      setActiveSummaryJob(res.job);
      setNotice(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : '重新生成总结失败');
    } finally {
      setBusy(false);
    }
  }

  function handleExportSummaryMarkdown() {
    if (!review) return;
    const chaptersMd = review.summary_structured?.chapters?.length
      ? review.summary_structured.chapters
          .map(ch => `## Slide ${ch.page_from}${ch.page_to !== ch.page_from ? `–${ch.page_to}` : ''} · ${ch.title_zh}\n\n${ch.summary_zh}`)
          .join('\n\n')
      : '';
    const full = chaptersMd || review.summary_markdown;
    if (!full) return;
    const blob = new Blob([full], { type: 'text/markdown;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = window.document.createElement('a');
    a.href = url;
    a.download = `${review.lecture.title.replace(/[\\/:*?"<>|]/g, '_')}-summary.md`;
    a.click();
    URL.revokeObjectURL(url);
  }

  function handleCitationClick(hit: CitationPillClick) {
    if (!review) return;
    if (hit.pageNo) {
      const found = review.pages.find(p => p.page_no === hit.pageNo);
      if (found) {
        setSelectedPageId(found.id);
        setMiddleTab('page');
      }
    }
  }

  function pageUnresolvedCount(pageId: string): number {
    if (!review) return 0;
    const segs = review.segments.filter(s => s.slide_page_id === pageId);
    if (segs.length === 0) return 0;
    const minMs = Math.min(...segs.map(s => s.start_ms));
    const maxMs = Math.max(...segs.map(s => s.end_ms));
    return review.bookmarks.filter(b => b.tag === 'confused' && !b.resolved && b.timestamp_ms >= minMs && b.timestamp_ms <= maxMs + 5000).length;
  }

  const activePageBookmarks = useMemo(() => {
    if (!review || !activePage) return [];
    const segs = review.segments.filter(s => s.slide_page_id === activePage.id);
    if (segs.length === 0) return [];
    const minMs = Math.min(...segs.map(s => s.start_ms));
    const maxMs = Math.max(...segs.map(s => s.end_ms));
    return review.bookmarks.filter(b => b.timestamp_ms >= minMs - 5000 && b.timestamp_ms <= maxMs + 5000);
  }, [review, activePage]);

  const overlayCount = useMemo(() => (review?.pages ?? []).filter(p => p.is_overlay_frame).length, [review?.pages]);

  const filteredPages = useMemo(() => {
    const pages = review?.pages ?? [];
    const q = slideSearch.trim().toLowerCase();
    return pages.filter(pg => {
      if (hideOverlays && pg.is_overlay_frame && pg.id !== selectedPageId) return false;
      if (!q) return true;
      return `slide ${pg.page_no} ${pg.slide_title ?? ''} ${pg.clean_text ?? pg.raw_text}`.toLowerCase().includes(q);
    });
  }, [review?.pages, slideSearch, hideOverlays, selectedPageId]);

  const docProgressPct = documentJob?.progress_total
    ? Math.min(100, Math.round((documentJob.progress_current / documentJob.progress_total) * 100))
    : 0;

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-hidden">
      {/* Pinned Compact Review Toolbar */}
      <section className="shrink-0 rounded-2xl bg-[var(--ll-surface)] border border-[var(--ll-border)] shadow-[var(--ll-shadow-sm)] px-3.5 py-2.5 space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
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
                  setDocProc(null);
                  void loadReview(lectureId, e.target.value);
                }}
              >
                {review.documents.map(d => (
                  <option key={d.id} value={d.id}>
                    {d.title}（{d.page_count} 页{d.revision && d.revision > 1 ? ` · v${d.revision}` : ''}）
                  </option>
                ))}
              </select>
            ) : null}

            <label className="btn secondary small file-btn">
              <Upload className="w-3.5 h-3.5" />
              上传当堂 PPT / PDF
              <input type="file" accept=".pptx,.pdf,application/pdf" onChange={e => void handleUploadSlide(e)} disabled={busy || !lectureId} />
            </label>

            {/* Range & Replace Options Popover (B1, G4) */}
            <Popover.Root>
              <Popover.Trigger asChild>
                <Button size="xs" variant="secondary" aria-label="导入与精修高级范围">
                  <SlidersHorizontal className="w-3.5 h-3.5" /> 范围/版本
                </Button>
              </Popover.Trigger>
              <Popover.Portal>
                <Popover.Content
                  align="start"
                  sideOffset={6}
                  className="z-50 w-[300px] rounded-2xl bg-[var(--ll-surface)] border border-[var(--ll-border-strong)] shadow-[var(--ll-shadow-lg)] p-3.5 space-y-3 text-[12px]"
                >
                  <div className="space-y-1.5">
                    <strong className="text-[12.5px]">大教材选页导入（下次上传生效）</strong>
                    <div className="grid grid-cols-2 gap-2">
                      <input type="number" min={1} placeholder="起始页（默认 1）" value={uploadPageFrom} onChange={e => setUploadPageFrom(e.target.value)} className="px-2 py-1 rounded border ll-mono" />
                      <input type="number" min={1} placeholder="结束页（留空末页）" value={uploadPageTo} onChange={e => setUploadPageTo(e.target.value)} className="px-2 py-1 rounded border ll-mono" />
                    </div>
                    {activeDocId ? (
                      <label className="inline-check">
                        <input type="checkbox" checked={replaceCurrentDoc} onChange={e => setReplaceCurrentDoc(e.target.checked)} />
                        作为当前课件的新修订版替换
                      </label>
                    ) : null}
                  </div>
                  <div className="pt-2 border-t border-[var(--ll-border)] space-y-1.5">
                    <strong className="text-[12.5px]">本节讲授页码范围（半份 PPT 精准对齐）</strong>
                    <div className="grid grid-cols-2 gap-2">
                      <input type="number" min={1} placeholder="讲授起始页" value={repairPageFrom} onChange={e => setRepairPageFrom(e.target.value)} className="px-2 py-1 rounded border ll-mono" />
                      <input type="number" min={1} placeholder="讲授结束页" value={repairPageTo} onChange={e => setRepairPageTo(e.target.value)} className="px-2 py-1 rounded border ll-mono" />
                    </div>
                  </div>
                </Popover.Content>
              </Popover.Portal>
            </Popover.Root>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {lectureId ? (
              <Button size="xs" variant="secondary" onClick={() => setSnapshotsSheetOpen(true)}>
                <Camera className="w-3.5 h-3.5" /> 板书快照
              </Button>
            ) : null}
            <Button
              size="sm"
              variant="primary"
              disabled={busy || !lectureId || !activeDocId || !currentReview?.pages.length || documentItem?.parse_status === 'pending'}
              onClick={() => void handleRunRepair()}
            >
              <Sparkles className="w-3.5 h-3.5" />
              {busy ? '处理中…' : '✨ 一键对齐 PPT 并精修字幕'}
            </Button>
          </div>
        </div>

        {/* Live Document OCR / Repair / Summary Progress Bar */}
        {(documentRunning || awaitingOCRConfirm || documentJob?.state === 'paused' || documentJob?.state === 'failed' || unfinishedDocument) && activeDocId ? (
          <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-1.5 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] text-[12px]">
            <div className="flex flex-wrap items-center gap-2 flex-1 min-w-[220px]">
              <span role="status" className="font-medium">
                {awaitingOCRConfirm
                  ? '待费用确认：超过 25 页需云端视觉识别'
                  : documentRunning
                    ? (documentItem?.parse_status === 'pending' ? '正在解析课件' : '正在并发视觉识别课件')
                    : documentJob?.state === 'failed'
                      ? '课件解析失败'
                      : documentJob?.state === 'paused'
                        ? '课件识别已暂停'
                        : documentJob?.state === 'cancelled' ? '课件识别已取消' : '课件存在未完成的视觉识别页'}
                {documentJob?.progress_total ? `（${documentJob.progress_current}/${documentJob.progress_total} 页）` : ''}
                {documentJob?.error_code === 'ocr_unavailable' ? '。配置视觉服务或本地 OCR 后可继续。' : ''}
              </span>
              {docProc?.ocr_concurrency ? <Badge>{docProc.ocr_concurrency} 并发</Badge> : null}
              {documentRunning && documentJob?.progress_total ? (
                <div className="w-32 h-1.5 rounded-full bg-[var(--ll-border-strong)] overflow-hidden">
                  <div className="h-full bg-[var(--ll-accent)] rounded-full transition-all" style={{ width: `${docProgressPct}%` }} />
                </div>
              ) : null}
            </div>
            <div className="flex items-center gap-1.5">
              {awaitingOCRConfirm ? (
                <Button size="xs" variant="primary" onClick={() => {
                    setError(null);
                    setQuoteRetry(n => n + 1);
                  }}>
                  确认费用并开始识别
                </Button>
              ) : null}
              {documentRunning ? (
                <>
                  <Button size="xs" variant="secondary" disabled={busy} onClick={() => void handleControlOCR('pause')}>
                    <Pause className="w-3 h-3" /> 暂停
                  </Button>
                  <Button size="xs" variant="danger" disabled={busy} onClick={() => void handleControlOCR('cancel')}>
                    <Square className="w-3 h-3" /> 取消
                  </Button>
                </>
              ) : unfinishedDocument && !awaitingOCRConfirm ? (
                <Button size="xs" variant="primary" disabled={busy} onClick={() => void handleResumeDocument()}>
                  <Play className="w-3 h-3" /> 继续识别课件
                </Button>
              ) : null}
            </div>
          </div>
        ) : null}

        {activeRepairJob && (activeRepairJob.state === 'queued' || activeRepairJob.state === 'running') ? (
          <div role="status" className="flex items-center gap-2 text-[12px] text-[var(--ll-accent)]">
            <Loader2 className="w-3.5 h-3.5 animate-spin" />
            <span>
              正在对齐并精修字幕：{labelOf(JOB_STATE_LABELS, activeRepairJob.state)}
              {activeRepairJob.progress_total > 0 ? `（${activeRepairJob.progress_current}/${activeRepairJob.progress_total} 页）` : ''}
            </span>
          </div>
        ) : null}
      </section>

      {activeRepairJob && ['paused', 'failed'].includes(activeRepairJob.state) && !error ? (
        <p role="alert" className="banner error shrink-0">
          精修{labelOf(JOB_STATE_LABELS, activeRepairJob.state)}。{labelOf(REASON_LABELS, activeRepairJob.error_code, '请重试以继续精修。')}
        </p>
      ) : null}
      {activeSummaryJob && ['paused', 'failed'].includes(activeSummaryJob.state) ? (
        <p role="alert" className="banner error shrink-0">
          整课总结{labelOf(JOB_STATE_LABELS, activeSummaryJob.state)}。{labelOf(REASON_LABELS, activeSummaryJob.error_code, '请重新生成。')}
        </p>
      ) : null}
      {error || courseError ? <p role="alert" className="banner error shrink-0">{error ?? courseError}</p> : null}
      {notice ? <p role="status" className="banner info shrink-0">{notice}</p> : null}

      {/* Viewport-Locked 3-Column Independent-Scroll Review Workbench */}
      {review ? (
        <div className="review-grid">
          {/* Column 1: Slide Outline (Independent Scroll) */}
          <section className="ll-pane-scroll min-h-0" aria-label="课件目录">
            <div className="ll-pane-header flex-col items-stretch gap-2">
              <div className="flex items-center justify-between gap-2">
                <h2 className="m-0 text-[14.5px] font-semibold">课件大纲（{review.pages.length} 页）</h2>
                {overlayCount > 0 ? (
                  <button
                    type="button"
                    onClick={() => setHideOverlays(v => !v)}
                    className="text-[11px] px-2 py-0.5 rounded-full bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] text-[var(--ll-text-secondary)] cursor-pointer"
                  >
                    {hideOverlays ? `已折叠 ${overlayCount} 渐进帧` : '显示全部渐进帧'}
                  </button>
                ) : null}
              </div>
              {review.pages.length > 6 ? (
                <div className="flex items-center gap-1.5 px-2 py-1 rounded-lg border bg-[var(--ll-surface-subtle)]">
                  <Search className="w-3.5 h-3.5 text-[var(--ll-muted)] shrink-0" />
                  <input
                    value={slideSearch}
                    onChange={e => setSlideSearch(e.target.value)}
                    placeholder="筛选页码或标题…"
                    aria-label="筛选课件大纲"
                    className="w-full bg-transparent border-0 text-[12px] focus:outline-none focus:shadow-none"
                  />
                </div>
              ) : null}
            </div>

            <div className="ll-pane-body ll-scrollbar">
              {filteredPages.length === 0 ? (
                <EmptyState
                  icon={<Layers className="w-6 h-6" />}
                  title={review.pages.length === 0 ? '尚未上传课件' : '无匹配页面'}
                  description={review.pages.length === 0 ? '点击上方「上传当堂 PPT / PDF」开始秒级解析与精修。' : '尝试清空筛选关键词。'}
                />
              ) : (
                <ul className="item-list">
                  {filteredPages.map(pg => {
                    const segCount = review.segments.filter(s => s.slide_page_id === pg.id).length;
                    const confused = pageUnresolvedCount(pg.id);
                    return (
                      <li key={pg.id} className={pg.id === selectedPageId ? 'item active' : 'item'}>
                        <button type="button" className="item-select" onClick={() => setSelectedPageId(pg.id)}>
                          <div className="flex items-center justify-between gap-1.5 w-full">
                            <strong className="text-[13px] truncate">
                              Slide {pg.page_no}{pg.slide_title ? ` · ${pg.slide_title}` : ''}
                            </strong>
                            {confused > 0 ? <Badge tone="warn">❓{confused}</Badge> : null}
                          </div>
                          <small className="truncate">
                            对齐 {segCount} 段
                            {pg.is_overlay_frame
                              ? ` · 渐进帧 (→P${pg.representative_page_no ?? pg.page_no})`
                              : pg.vision_status === 'vision_api'
                                ? ' · 云端视觉'
                                : pg.vision_status === 'rapidocr'
                                  ? ' · 本地 OCR'
                                  : ''}
                          </small>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          </section>

          {/* Column 2: Structured Slide Study & Whole-Lecture Summary (Independent Scroll, D5) */}
          <section className="ll-pane-scroll min-h-0" aria-label="课件内容与教授补充总结">
            <div className="ll-pane-header py-2">
              <div className="nav-tabs" role="tablist" aria-label="内容与总结切换">
                <button
                  type="button"
                  role="tab"
                  aria-selected={middleTab === 'page'}
                  onClick={() => setMiddleTab('page')}
                  className={`tab inline-flex items-center gap-1 ${middleTab === 'page' ? 'active' : ''}`}
                >
                  <FileText className="w-3.5 h-3.5" />
                  <span>{activePage ? `本页精读 · Slide ${activePage.page_no}` : '本页精读'}</span>
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={middleTab === 'summary'}
                  onClick={() => setMiddleTab('summary')}
                  className={`tab inline-flex items-center gap-1 ${middleTab === 'summary' ? 'active' : ''}`}
                >
                  <BookOpen className="w-3.5 h-3.5" />
                  <span>整课总结</span>
                  {activeSummaryJob?.state === 'running' || activeSummaryJob?.state === 'queued' ? (
                    <Loader2 className="w-3 h-3 animate-spin" />
                  ) : null}
                </button>
              </div>

              {middleTab === 'page' && activePage && activeDocId ? (
                <div className="flex items-center gap-1">
                  <Button size="xs" variant="secondary" disabled={rescanBusy} onClick={() => void handleRescanPage()} title="对该页单独执行高清视觉 OCR 重扫">
                    <ScanLine className="w-3.5 h-3.5" /> {rescanBusy ? '重扫中…' : '高清重扫'}
                  </Button>
                  {hasProvider ? (
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => openCitationPreview({
                        kind: 'slide',
                        citation: `Slide ${activePage.page_no}`,
                        title: documentItem?.title,
                        documentId: activeDocId,
                        pageNo: activePage.page_no,
                        maxPageNo: documentItem?.page_count,
                        snippet: activePage.enhanced_markdown || activePage.clean_text || activePage.raw_text,
                      })}
                    >
                      <Eye className="w-3.5 h-3.5" /> 抽屉预览
                    </Button>
                  ) : null}
                </div>
              ) : null}

              {middleTab === 'summary' ? (
                <div className="flex items-center gap-1">
                  <Button size="xs" variant="secondary" disabled={busy} onClick={() => void handleRegenerateSummary()}>
                    <RefreshCw className="w-3 h-3" /> 重生成总结
                  </Button>
                  {review.summary_markdown || review.summary_structured?.chapters?.length ? (
                    <Button size="xs" variant="ghost" onClick={handleExportSummaryMarkdown}>
                      <Download className="w-3 h-3" /> 导出 MD
                    </Button>
                  ) : null}
                </div>
              ) : null}
            </div>

            <div className="ll-pane-body ll-scrollbar space-y-3">
              {middleTab === 'page' ? (
                activePage ? (
                  <>
                    {/* Inline View Switcher: Structured / Original Page / Raw Text */}
                    <div className="flex flex-wrap items-center justify-between gap-2 pb-2 border-b border-[var(--ll-border)]">
                      <div className="nav-tabs" role="group" aria-label="本页视图模式">
                        <button type="button" onClick={() => setPageViewMode('structured')} className={`tab ${pageViewMode === 'structured' ? 'active' : ''}`}>
                          结构化讲义
                        </button>
                        <button type="button" onClick={() => setPageViewMode('original')} className={`tab inline-flex items-center gap-1 ${pageViewMode === 'original' ? 'active' : ''}`}>
                          <ImageIcon className="w-3 h-3" /> 原页高清图
                        </button>
                        <button type="button" onClick={() => setPageViewMode('raw')} className={`tab ${pageViewMode === 'raw' ? 'active' : ''}`}>
                          原始文本
                        </button>
                      </div>
                      <Badge tone={activePage.vision_status === 'vision_api' ? 'accent' : activePage.vision_status === 'rapidocr' ? 'success' : 'neutral'}>
                        {labelOf(VISION_STATUS_LABELS, activePage.vision_status)}
                      </Badge>
                    </div>

                    {activePage.is_overlay_frame ? (
                      <p className="banner info text-[12px]">
                        本页属于 Beamer / 动画渐进帧，核心内容已归并至代表页{' '}
                        <button
                          type="button"
                          className="underline bg-transparent border-0 text-inherit cursor-pointer font-semibold"
                          onClick={() => {
                            const rep = review.pages.find(p => p.page_no === activePage.representative_page_no);
                            if (rep) setSelectedPageId(rep.id);
                          }}
                        >
                          Slide {activePage.representative_page_no ?? activePage.page_no}
                        </button>
                        ，自动跳过重复视觉计费。
                      </p>
                    ) : null}

                    {pageViewMode === 'structured' ? (
                      <div className="space-y-3">
                        {activePage.slide_title ? (
                          <h3 className="m-0 text-[15.5px] font-semibold text-[var(--ll-text)]">{activePage.slide_title}</h3>
                        ) : null}

                        {/* Prioritize Vision / LaTeX Enhanced Markdown first (AUD-28) */}
                        {activePage.enhanced_markdown ? (
                          <div className="vision-box">
                            <strong className="text-[12.5px]">
                              ✨ 视觉与公式结构化识别（{labelOf(VISION_STATUS_LABELS, activePage.vision_status)}）
                            </strong>
                            <MarkdownMath content={activePage.enhanced_markdown} onCitationClick={handleCitationClick} />
                          </div>
                        ) : null}

                        {/* Clean text rendered via MarkdownMath (no raw <pre>!) */}
                        {(activePage.clean_text || activePage.raw_text) ? (
                          <div className="p-3.5 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)]">
                            <p className="m-0 mb-1.5 text-[11px] font-semibold uppercase tracking-wide text-[var(--ll-muted)]">
                              {activePage.clean_text ? '讲义正文（已去除重复页眉页脚）' : '讲义提取文本'}
                            </p>
                            <MarkdownMath content={activePage.clean_text || activePage.raw_text} onCitationClick={handleCitationClick} />
                          </div>
                        ) : null}

                        {!activePage.clean_text && !activePage.raw_text && !activePage.enhanced_markdown ? (
                          <p className="hint">本页为纯图像页。点击右上角「高清重扫」或配置视觉/RapidOCR 服务即可识别公式与文字。</p>
                        ) : null}

                        {/* Professor Oral Insight (G5) */}
                        {activePage.oral_insight_zh ? (
                          <div className="p-3.5 rounded-xl bg-[var(--ll-warn-soft)] border border-[var(--ll-border-strong)] space-y-1">
                            <strong className="text-[12.5px] text-[var(--ll-warn)]">🎙️ 本页教授口头补充要点</strong>
                            <MarkdownMath content={activePage.oral_insight_zh} onCitationClick={handleCitationClick} />
                          </div>
                        ) : null}

                        {/* Bookmarks linked to this slide */}
                        {activePageBookmarks.length > 0 ? (
                          <div className="p-3 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] space-y-1.5">
                            <strong className="text-[12px] text-[var(--ll-text-secondary)]">本页关联课堂打点（{activePageBookmarks.length}）</strong>
                            <ul className="item-list">
                              {activePageBookmarks.map(bm => (
                                <li key={bm.id} className="text-[12.5px] flex items-center gap-2">
                                  <span>{BOOKMARK_TAG_LABELS[bm.tag]?.icon}</span>
                                  <code className="ll-mono text-[11.5px]">{formatClock(bm.timestamp_ms)}</code>
                                  <span className="truncate">{bm.note || BOOKMARK_TAG_LABELS[bm.tag]?.label}</span>
                                </li>
                              ))}
                            </ul>
                          </div>
                        ) : null}
                      </div>
                    ) : null}

                    {pageViewMode === 'original' ? (
                      <div className="space-y-3">
                        {inlinePreviewLoading ? (
                          <div className="flex items-center justify-center gap-2 py-10 text-[var(--ll-muted)]">
                            <Loader2 className="w-4 h-4 animate-spin" />
                            <span>正在加载原页高清图…</span>
                          </div>
                        ) : null}
                        {inlinePreviewError ? <p role="alert" className="banner error">{inlinePreviewError}</p> : null}
                        {inlinePreview?.render_kind === 'pdf_image' && inlinePdfUrl ? (
                          <div className="rounded-xl overflow-hidden border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)]">
                            <img src={inlinePdfUrl} alt={`Slide ${activePage.page_no} 原页高清图`} className="w-full h-auto block" />
                          </div>
                        ) : null}
                        {inlinePreview?.render_kind === 'pptx_structured' ? (
                          <div className="p-4 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] space-y-3">
                            {inlinePreview.title ? <h3 className="m-0 text-[15px] font-semibold">{inlinePreview.title}</h3> : null}
                            {inlinePreview.bullets?.length ? (
                              <ul className="m-0 pl-4 space-y-1">
                                {inlinePreview.bullets.map((b, i) => (
                                  <li key={i} style={{ marginLeft: `${Math.min(b.level, 3) * 12}px` }}>
                                    <MarkdownMath content={b.text} />
                                  </li>
                                ))}
                              </ul>
                            ) : null}
                            {inlinePreview.formulas?.length ? (
                              <div className="space-y-1 pt-2 border-t border-[var(--ll-border)]">
                                <p className="m-0 text-[11.5px] font-semibold text-[var(--ll-muted)]">PPT 原生公式</p>
                                {inlinePreview.formulas.map((f, i) => <MarkdownMath key={i} content={f.includes('$') ? f : `$$${f}$$`} />)}
                              </div>
                            ) : null}
                            {inlinePreview.charts?.length ? (
                              <div className="space-y-1 pt-2 border-t border-[var(--ll-border)]">
                                <p className="m-0 text-[11.5px] font-semibold text-[var(--ll-muted)]">图表数据</p>
                                {inlinePreview.charts.map((c, i) => <MarkdownMath key={i} content={c} />)}
                              </div>
                            ) : null}
                            {inlinePreview.smart_art?.length ? (
                              <div className="space-y-1 pt-2 border-t border-[var(--ll-border)]">
                                <p className="m-0 text-[11.5px] font-semibold text-[var(--ll-muted)]">SmartArt 结构</p>
                                {inlinePreview.smart_art.map((s, i) => <MarkdownMath key={i} content={s} />)}
                              </div>
                            ) : null}
                            {inlinePreview.tables?.map((tbl, tIdx) => (
                              <div key={tIdx} className="table-wrap">
                                <table className="data-table">
                                  <tbody>
                                    {tbl.map((row, rIdx) => (
                                      <tr key={rIdx}>{row.map((cell, cIdx) => (rIdx === 0 ? <th key={cIdx}>{cell}</th> : <td key={cIdx}>{cell}</td>))}</tr>
                                    ))}
                                  </tbody>
                                </table>
                              </div>
                            ))}
                            {inlinePptxUrls.map((src, i) => (
                              <img key={i} src={src} alt={`幻灯片插图 ${i + 1}`} className="w-full rounded-lg border border-[var(--ll-border)]" />
                            ))}
                            {inlinePreview.notes ? (
                              <div className="pt-2 border-t border-[var(--ll-border)]">
                                <p className="m-0 text-[11.5px] font-semibold text-[var(--ll-muted)]">演讲者备注</p>
                                <MarkdownMath content={inlinePreview.notes} />
                              </div>
                            ) : null}
                          </div>
                        ) : null}
                      </div>
                    ) : null}

                    {pageViewMode === 'raw' ? (
                      <pre className="slide-pre">{activePage.raw_text || '（本页无原始文本层）'}</pre>
                    ) : null}
                  </>
                ) : (
                  <EmptyState title="请选择左侧幻灯片页" description="支持结构化讲义、原页高清图与原始文本一键切换。" />
                )
              ) : (
                /* Whole-Lecture Structured Summary Tab (D5, G5) */
                <div className="space-y-3">
                  {activeSummaryJob && (activeSummaryJob.state === 'queued' || activeSummaryJob.state === 'running') ? (
                    <div role="status" className="banner info flex items-center gap-2">
                      <Loader2 className="w-4 h-4 animate-spin shrink-0" />
                      <span>正在后台分窗生成整课 AI 章节总结（已可先阅读下方本地摘要）…</span>
                    </div>
                  ) : null}

                  {review.summary_structured?.chapters && review.summary_structured.chapters.length > 0 ? (
                    <div className="space-y-2">
                      <div className="flex items-center justify-between">
                        <strong className="text-[13px]">章节化核心笔记（{review.summary_structured.chapters.length} 节）</strong>
                        <Badge tone={review.summary_structured.source === 'ai' ? 'accent' : 'neutral'}>
                          {review.summary_structured.source === 'ai' ? 'AI 分窗总结' : '本地结构化汇总'}
                        </Badge>
                      </div>
                      {review.summary_structured.chapters.map((ch, idx) => {
                        const open = expandedChapters[idx] ?? idx < 2;
                        return (
                          <div key={idx} className="rounded-xl border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] overflow-hidden">
                            <div className="flex items-center justify-between gap-2 px-3 py-2">
                              <button
                                type="button"
                                onClick={() => setExpandedChapters(prev => ({ ...prev, [idx]: !open }))}
                                className="flex items-center gap-2 text-left bg-transparent border-0 cursor-pointer text-[13px] font-semibold text-[var(--ll-text)] flex-1 min-w-0 p-0"
                              >
                                {open ? <ChevronDown className="w-4 h-4 shrink-0 text-[var(--ll-muted)]" /> : <ChevronRight className="w-4 h-4 shrink-0 text-[var(--ll-muted)]" />}
                                <span className="truncate">{ch.title_zh}</span>
                              </button>
                              <button
                                type="button"
                                onClick={() => handleCitationClick({ raw: `[Slide ${ch.page_from}]`, pageNo: ch.page_from })}
                                className="px-2 py-0.5 rounded-md bg-[var(--ll-accent-soft)] text-[var(--ll-accent)] text-[11px] font-medium border-0 cursor-pointer shrink-0"
                              >
                                Slide {ch.page_from}{ch.page_to !== ch.page_from ? `–${ch.page_to}` : ''}
                              </button>
                            </div>
                            {open ? (
                              <div className="px-3.5 pb-3 pt-1 border-t border-[var(--ll-border)] bg-[var(--ll-surface)]">
                                <MarkdownMath content={ch.summary_zh} onCitationClick={handleCitationClick} />
                              </div>
                            ) : null}
                          </div>
                        );
                      })}
                    </div>
                  ) : null}

                  {review.summary_markdown ? (
                    <div className="p-3.5 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] space-y-2">
                      <strong className="text-[13px]">整课精修综述</strong>
                      <MarkdownMath content={review.summary_markdown} onCitationClick={handleCitationClick} />
                    </div>
                  ) : !review.summary_structured?.chapters?.length ? (
                    <EmptyState
                      icon={<BookOpen className="w-7 h-7" />}
                      title="暂无整课结构化总结"
                      description="点击顶部「一键对齐 PPT 并精修字幕」或右上角「重生成总结」，将自动按章节整合课件与教授口头补充。"
                    />
                  ) : null}
                </div>
              )}
            </div>
          </section>

          {/* Column 3: Diff Transcript & Inline Manual Edit (Independent Scroll) */}
          <ReviewTranscriptPane
            endpoint={endpoint}
            lectureId={review.lecture.id}
            segments={review.segments}
            selectedPageId={selectedPageId}
            onMutated={() => void loadReview(lectureId, activeDocId)}
          />
        </div>
      ) : (
        <div className="ll-pane-scroll flex-1">
          <div className="ll-pane-body flex items-center justify-center">
            <EmptyState
              icon={<Layers className="w-8 h-8" />}
              title="请先选择课程与课时"
              description="在「课程工作区」新建课程与课时后，即可在此上传当堂 PPT/PDF 并启动三栏并发精修。"
            />
          </div>
        </div>
      )}

      {/* >25-Page Vision OCR Cost Confirmation Modal (D8 / B5 / AUD-43) */}
      <Modal
        open={ocrConfirmOpen && awaitingOCRConfirm && Boolean(docProc?.quote_id && docProc.document.id === activeDocId)}
        onOpenChange={open => { setOcrConfirmOpen(open); if (!open) setError(null); }}
        title="大课件云端视觉识别费用确认"
        description="检测到待上云视觉 OCR 页数超过 25 页，为避免意外消耗额度，请确认处理方式。"
      >
        <div className="space-y-4">
          <div className="p-3.5 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] space-y-1.5 text-[13px]">
            <p className="m-0">
              待识别图像/公式页数：<strong>{docProc?.pending_pages ?? documentJob?.progress_total ?? 0} 页</strong>
            </p>
            <p className="m-0">
              预估云端费用：
              {docProc?.estimate_unknown || docProc?.estimated_cost_cny == null ? (
                <Badge tone="warn" className="ml-1">当前视觉模型费率未知（未计价，非免费）</Badge>
              ) : (
                <strong className="ll-mono text-[var(--ll-accent)] ml-1">约 ¥{docProc.estimated_cost_cny.toFixed(2)} CNY</strong>
              )}
            </p>
            {docProc?.ocr_concurrency ? (
              <p className="m-0 text-[12px] text-[var(--ll-muted)]">将使用 {docProc.ocr_concurrency} 路并发池处理，可随时暂停或取消。</p>
            ) : null}
          </div>

          <label className="flex flex-col gap-1 text-[12.5px]">
            <span>按需仅识别指定页码（可选，逗号或区间如 1-10, 15, 22）</span>
            <input
              value={selectedPagesInput}
              onChange={e => { setSelectedPagesInput(e.target.value); setError(null); }}
              placeholder="如 1-15, 22"
              className="px-2.5 py-1.5 rounded-lg border ll-mono"
            />
          </label>

          {error ? <p role="alert" className="banner error">{error}</p> : null}
          <div className="flex flex-wrap justify-end gap-2">
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => void handleConfirmOCR('local')}>
              改用本机 RapidOCR（0 云端费）
            </Button>
            <Button size="sm" variant="secondary" disabled={busy || !selectedPagesInput.trim()} onClick={() => void handleConfirmOCR('selected')}>
              仅识别所选页码
            </Button>
            <Button size="sm" variant="primary" disabled={busy} onClick={() => void handleConfirmOCR('all')}>
              确认全部并发上云识别
            </Button>
          </div>
        </div>
      </Modal>

      {/* Board Snapshots Drawer for this lecture */}
      <Sheet
        open={snapshotsSheetOpen}
        onOpenChange={setSnapshotsSheetOpen}
        title="本节课板书与公式快照"
        description="课上截取或上传的黑板原图与公式识别结果"
      >
        {lectureId ? (
          <ReviewSnapshots key={JSON.stringify([endpoint.baseUrl, endpoint.token, lectureId])} endpoint={endpoint} lectureId={lectureId} />
        ) : null}
      </Sheet>
    </div>
  );
}
