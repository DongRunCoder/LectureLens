import type { CoreEndpoint } from './desktop';
import type { GlossaryTerm } from './liveApi';
import type { DocumentItem } from './reviewApi';

export interface SnapshotItem {
  job_id?: string;
  revision?: number;
  processing_status?: 'saved' | 'queued' | 'running' | 'paused' | 'cancelled' | 'ready' | 'failed';
  error_code?: string;
  id: string;
  lecture_id: string;
  timestamp_ms: number;
  image_path: string;
  ocr_markdown: string;
  parse_source: string;
  degraded?: boolean;
  degraded_reason?: string;
  created_at: string;
}

export interface PreclassPrepResult {
  document_id: string;
  overview_zh: string;
  core_concepts: string[];
  watch_questions: string[];
  injected_terms: GlossaryTerm[];
  generated_ai: boolean;
  degraded?: boolean;
  degraded_reason?: string;
}

export interface KnowledgeHit {
  kind: 'slide' | 'transcript' | 'snapshot';
  source_id?: string;
  document_id?: string;
  chunk_id?: string;
  doc_type?: string;
  citation: string;
  title: string;
  snippet: string;
  page_no?: number;
  lecture_id?: string;
  timestamp_ms?: number;
}

export interface GroundedQAResult {
  question: string;
  answer_zh: string;
  citations: KnowledgeHit[];
  generated_ai: boolean;
  degraded?: boolean;
  degraded_reason?: string;
}

export interface EmailDraftResult {
  mode: 'email' | 'office_hour';
  subject: string;
  body_en: string;
  notes_zh: string;
  source_count: number;
  generated_ai: boolean;
  degraded?: boolean;
  degraded_reason?: string;
}

async function studyReq<T>(ep: CoreEndpoint, path: string, init: RequestInit = {}): Promise<T> {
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

export const listCourseDocuments = (ep: CoreEndpoint, courseId: string, docType = 'slides') =>
  studyReq<{ documents: DocumentItem[] }>(
    ep,
    `/api/v1/courses/${courseId}/documents${docType ? `?doc_type=${encodeURIComponent(docType)}` : ''}`,
  ).then(r => r.documents);

export const listLectureSnapshots = (ep: CoreEndpoint, lectureId: string, signal?: AbortSignal) =>
  studyReq<{ snapshots: SnapshotItem[] }>(ep, `/api/v1/lectures/${lectureId}/snapshots`, { signal }).then(r => r.snapshots ?? []);

export async function fetchSnapshotImage(ep: CoreEndpoint, lectureId: string, snapshotId: string, signal: AbortSignal): Promise<Blob> {
  const res = await fetch(`${ep.baseUrl}/api/v1/lectures/${lectureId}/snapshots/${snapshotId}/image`, {
    headers: { Authorization: `Bearer ${ep.token}` },
    signal,
  });
  if (!res.ok) throw new Error(res.status === 404 ? '板书原图文件已找不到。' : '加载板书原图失败。');
  return res.blob();
}

export const uploadLectureSnapshot = (ep: CoreEndpoint, lectureId: string, blob: Blob, timestampMs: number, fileName = 'board.png', asyncOCR = false, requestId?: string) => {
  const form = new FormData();
  form.append('timestamp_ms', String(Math.max(0, Math.round(timestampMs))));
  form.append('image', blob, fileName);
  if (requestId) form.append('request_id', requestId);
  return studyReq<SnapshotItem>(ep, `/api/v1/lectures/${lectureId}/snapshots`, { method: 'POST', body: form, headers: asyncOCR ? { Prefer: 'respond-async' } : undefined });
};

export const runPreclassPrep = (ep: CoreEndpoint, courseId: string, documentId: string) =>
  studyReq<PreclassPrepResult>(ep, `/api/v1/courses/${courseId}/preclass-prep`, {
    method: 'POST',
    body: JSON.stringify({ document_id: documentId }),
  });

export const askGroundedQuestion = (ep: CoreEndpoint, courseId: string, question: string) =>
  studyReq<GroundedQAResult>(ep, `/api/v1/courses/${courseId}/qa`, {
    method: 'POST',
    body: JSON.stringify({ question }),
  });

export const draftProfessorEmail = (
  ep: CoreEndpoint,
  courseId: string,
  body: { lecture_id?: string; mode: 'email' | 'office_hour'; student_name?: string },
) => studyReq<EmailDraftResult>(ep, `/api/v1/courses/${courseId}/email-draft`, { method: 'POST', body: JSON.stringify(body) });

export const fetchCheatSheet = (ep: CoreEndpoint, courseId: string) =>
  studyReq<{ markdown: string }>(ep, `/api/v1/courses/${courseId}/export/cheatsheet`);

// The browser download adds its own BOM. Return decoded text even when
// the raw endpoint was asked to include the Excel-compatible marker.
export async function fetchAnkiCsvText(
  ep: CoreEndpoint, courseId: string, options: { format?: 'plain' | 'mathjax'; bom?: boolean } = {},
): Promise<string> {
  const query = new URLSearchParams();
  if (options.format === 'mathjax') query.set('format', 'mathjax');
  if (options.bom) query.set('bom', '1');
  const suffix = query.toString();
  const res = await fetch(`${ep.baseUrl}/api/v1/courses/${courseId}/export/anki.csv` + (suffix ? "?" + suffix : ""), {
    headers: { Authorization: `Bearer ${ep.token}` },
  });
  if (!res.ok) {
    throw new Error('导出 Anki 闪卡失败');
  }
  return (await res.text()).replace(/^\uFEFF+/, '');
}
