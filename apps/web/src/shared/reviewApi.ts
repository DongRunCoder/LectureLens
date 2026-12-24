import type { Bookmark, JobRecord, Lecture } from './api';
import type { CoreEndpoint } from './desktop';
import type { TranscriptSegment } from './liveApi';

export interface DocumentItem {
  extraction_revision?: number;
  extraction_source?: 'saved' | 'model' | 'local' | 'local_fallback';
  revision?: number;
  is_active?: boolean;
  replace_document_id?: string;
  page_from?: number;
  page_to?: number;
  id: string;
  course_id: string;
  lecture_id?: string;
  doc_type: string;
  title: string;
  year_term: string;
  page_count: number;
  parse_status: string;
  created_at: string;
}

export interface DocumentPage {
  oral_insight_zh?: string;
  clean_text?: string;
  slide_title?: string;
  is_overlay_frame?: boolean;
  representative_page_no?: number;
  id: string;
  document_id: string;
  page_no: number;
  raw_text: string;
  enhanced_markdown: string;
  needs_vision: boolean;
  vision_status: string;
  keywords: string[];
}

export interface RepairDiffItem {
  from: string;
  to: string;
  reason: string;
}

export interface LectureReviewData {
  summary_job?: JobRecord | null;
  summary_structured?: {
    source?: 'local' | 'ai'; document_id?: string;
    chapters?: { page_from: number; page_to: number; title_zh: string; summary_zh: string }[];
  };
  lecture: Lecture;
  summary_markdown: string;
  documents: DocumentItem[];
  active_document_id: string;
  pages: DocumentPage[];
  segments: Array<TranscriptSegment & { repair_diff_json?: string }>;
  bookmarks: Bookmark[];
  latest_job?: JobRecord | null;
  document_job?: JobRecord | null;
}

export interface DocumentProcessing {
  pending_pages?: number;
  pending_page_numbers?: number[] | null;
  estimated_cost_cny?: number | null;
  estimate_unknown?: boolean;
  quote_id?: string;
  ocr_concurrency?: number;
  job_id?: string;
  document: DocumentItem;
  job?: JobRecord | null;
}

export interface RepairRunResult {
  job: JobRecord;
  aligned_count: number;
  repaired_count: number;
  needs_review_count: number;
  summary_markdown: string;
}

async function revRequest<T>(ep: CoreEndpoint, path: string, init: RequestInit = {}): Promise<T> {
  const res = await fetch(`${ep.baseUrl}${path}`, {
    ...init,
    headers: {
      Authorization: `Bearer ${ep.token}`,
      ...(init.body && !(init.body instanceof FormData) ? { 'Content-Type': 'application/json' } : {}),
      ...(init.headers ?? {}),
    },
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) {
    throw new Error(data?.error?.message ?? `请求失败（HTTP ${res.status}）`);
  }
  return data as T;
}

export const uploadCourseDocument = (
  ep: CoreEndpoint,
  courseId: string,
  file: File,
  options: { docType?: string; lectureId?: string; yearTerm?: string; pageFrom?: number; pageTo?: number; replaceDocumentId?: string; async?: boolean } = {},
) => {
  const form = new FormData();
  form.append('file', file, file.name);
  form.append('doc_type', options.docType ?? 'slides');
  if (options.lectureId) form.append('lecture_id', options.lectureId);
  if (options.pageFrom !== undefined) form.append('page_from', String(options.pageFrom));
  if (options.pageTo !== undefined) form.append('page_to', String(options.pageTo));
  if (options.replaceDocumentId) form.append('replace_document_id', options.replaceDocumentId);
  if (options.yearTerm) form.append('year_term', options.yearTerm);
  return revRequest<DocumentProcessing & { pages: DocumentPage[]; deduplicated: boolean }>(
    ep,
    `/api/v1/courses/${courseId}/documents`,
    { method: 'POST', body: form, headers: options.async ? { Prefer: 'respond-async' } : undefined },
  );
};

export const fetchDocumentProcessing = (ep: CoreEndpoint, documentId: string, signal?: AbortSignal) =>
  revRequest<DocumentProcessing>(ep, `/api/v1/documents/${encodeURIComponent(documentId)}/process`, { signal });

export const resumeDocumentProcessing = (ep: CoreEndpoint, documentId: string) =>
  revRequest<DocumentProcessing>(ep, `/api/v1/documents/${encodeURIComponent(documentId)}/process`, { method: 'POST' });

export const regenerateLectureSummary = (ep: CoreEndpoint, lectureId: string) =>
  revRequest<{ job_id: string; job: JobRecord }>(ep, `/api/v1/lectures/${lectureId}/summary`, { method: 'POST' });

export const fetchLectureReview = (ep: CoreEndpoint, lectureId: string, documentId = '') =>
  revRequest<LectureReviewData>(
    ep,
    `/api/v1/lectures/${lectureId}/review${documentId ? `?document_id=${encodeURIComponent(documentId)}` : ''}`,
  );

export interface RepairRange { page_from?: number; page_to?: number }
export const queueLectureRepair = (ep: CoreEndpoint, lectureId: string, documentId: string, range: RepairRange = {}) =>
  revRequest<{ job_id: string; job: JobRecord }>(ep, `/api/v1/lectures/${lectureId}/repair`, {
    method: 'POST', headers: { Prefer: 'respond-async' }, body: JSON.stringify({ document_id: documentId, ...range }),
  });
export const runLectureRepair = (ep: CoreEndpoint, lectureId: string, documentId: string, range: RepairRange = {}) =>
  revRequest<RepairRunResult>(ep, `/api/v1/lectures/${lectureId}/repair`, {
    method: 'POST',
    body: JSON.stringify({ document_id: documentId, ...range }),
  });

export const editSegment = (ep: CoreEndpoint, segmentId: string, revision: number, text: string) =>
  revRequest<{ updated: boolean; repair_revision: number; is_user_verified: true }>(ep, `/api/v1/segments/${segmentId}`, {
    method: 'PATCH', body: JSON.stringify({ repair_revision: revision, repaired_text: text }),
  });

export const revertSegmentRepair = (ep: CoreEndpoint, segmentId: string, revision: number) =>
  revRequest<{ reverted: boolean }>(ep, `/api/v1/segments/${segmentId}/revert`, {
    method: 'POST', body: JSON.stringify({ repair_revision: revision }),
  });

export const verifySegmentRepair = (ep: CoreEndpoint, segmentId: string, revision: number) =>
  revRequest<{ verified: boolean }>(ep, `/api/v1/segments/${segmentId}/verify`, {
    method: 'POST', body: JSON.stringify({ repair_revision: revision }),
  });

export interface PdfPagePreview {
  render_kind: 'pdf_image';
  page_no: number;
  image_url: string;
  thumbnail_url?: string;
}

export interface SlidePagePreview {
  render_kind: 'pptx_structured';
  page_no: number;
  title: string;
  notes: string;
  bullets: { level: number; text: string }[] | null;
  tables: string[][][] | null;
  images: string[];
  image_urls: string[];
  formulas?: string[] | null;
  charts?: string[] | null;
  smart_art?: string[] | null;
  missing_reasons?: string[] | null;
}

export type OcrApproval = { quote_id: string } & (
  { mode: 'all' | 'local' } | { mode: 'selected'; page_numbers: number[] }
);

export const confirmDocumentOCR = (ep: CoreEndpoint, id: string, approval: OcrApproval) =>
  revRequest<DocumentProcessing>(ep, '/api/v1/documents/' + encodeURIComponent(id) + '/confirm-ocr',
    { method: 'POST', body: JSON.stringify(approval) });

export const controlDocumentOCR = (ep: CoreEndpoint, id: string, action: 'pause' | 'cancel') =>
  revRequest<DocumentProcessing>(ep, '/api/v1/documents/' + encodeURIComponent(id) + '/' + action, { method: 'POST' });

export const rescanDocumentPage = (ep: CoreEndpoint, id: string, page: number) =>
  revRequest<DocumentProcessing>(ep, '/api/v1/documents/' + encodeURIComponent(id) + '/pages/' + page + '/rescan', { method: 'POST' });
