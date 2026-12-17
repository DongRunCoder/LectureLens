import type { Bookmark, JobRecord, Lecture } from './api';
import type { CoreEndpoint } from './desktop';
import type { TranscriptSegment } from './liveApi';

export interface DocumentItem {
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
  lecture: Lecture & { audio_auto_delete?: boolean };
  summary_markdown: string;
  documents: DocumentItem[];
  active_document_id: string;
  pages: DocumentPage[];
  segments: Array<TranscriptSegment & { repair_diff_json?: string }>;
  bookmarks: Bookmark[];
  latest_job?: JobRecord | null;
}

export interface RepairRunResult {
  job: JobRecord;
  aligned_count: number;
  repaired_count: number;
  needs_review_count: number;
  summary_markdown: string;
  audio_cleaned: number;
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
  options: { docType?: string; lectureId?: string; yearTerm?: string } = {},
) => {
  const form = new FormData();
  form.append('file', file, file.name);
  form.append('doc_type', options.docType ?? 'slides');
  if (options.lectureId) form.append('lecture_id', options.lectureId);
  if (options.yearTerm) form.append('year_term', options.yearTerm);
  return revRequest<{ document: DocumentItem; pages: DocumentPage[]; deduplicated: boolean }>(
    ep,
    `/api/v1/courses/${courseId}/documents`,
    { method: 'POST', body: form },
  );
};

export const fetchLectureReview = (ep: CoreEndpoint, lectureId: string, documentId = '') =>
  revRequest<LectureReviewData>(
    ep,
    `/api/v1/lectures/${lectureId}/review${documentId ? `?document_id=${encodeURIComponent(documentId)}` : ''}`,
  );

export const runLectureRepair = (ep: CoreEndpoint, lectureId: string, documentId: string) =>
  revRequest<RepairRunResult>(ep, `/api/v1/lectures/${lectureId}/repair`, {
    method: 'POST',
    body: JSON.stringify({ document_id: documentId }),
  });

export const revertSegmentRepair = (ep: CoreEndpoint, segmentId: string) =>
  revRequest<{ reverted: boolean }>(ep, `/api/v1/segments/${segmentId}/revert`, { method: 'POST' });

export const verifySegmentRepair = (ep: CoreEndpoint, segmentId: string) =>
  revRequest<{ verified: boolean }>(ep, `/api/v1/segments/${segmentId}/verify`, { method: 'POST' });

export const updateLectureSettings = (ep: CoreEndpoint, lectureId: string, audioAutoDelete: boolean) =>
  revRequest<{ updated: boolean; audio_auto_delete: boolean }>(ep, `/api/v1/lectures/${lectureId}/settings`, {
    method: 'PATCH',
    body: JSON.stringify({ audio_auto_delete: audioAutoDelete }),
  });
