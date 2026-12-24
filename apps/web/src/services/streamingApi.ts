import type { CoreEndpoint } from '../shared/desktop';
import type { CatchupResult } from '../shared/intelApi';
import type { HybridHit, StudentVerifyResult, TutorMessage, TutorSession } from '../shared/agentApi';
import type { GroundedQAResult, KnowledgeHit } from '../shared/studyApi';
import { consumeSSEStream } from '../shared/sse';

export interface ContextBudget {
  scenario: string;
  max_context_tokens: number;
  system_tokens?: number;
  memory_tokens?: number;
  evidence_tokens?: number;
  history_tokens?: number;
  max_output_tokens?: number;
  clipped_fragments?: number;
  slot_shares?: Record<string, number>;
}

export interface RetrievalMeta {
  reranked: boolean;
  provider?: string;
  model?: string;
  candidates: number;
}

export interface LLMStreamCallbacks<TDone> {
  onMeta?: (meta: { feature: string; context_budget?: ContextBudget }) => void;
  onReasoningDelta?: (delta: string) => void;
  onContentDelta?: (delta: string, meta: { provisional?: boolean; replace?: boolean }) => void;
  onCitations?: (citations: Array<HybridHit | KnowledgeHit>) => void;
  onVerification?: (verification: StudentVerifyResult | Record<string, unknown> | null) => void;
  onDone?: (result: TDone) => void;
}

export interface TutorStreamDone {
  retrieval_meta?: RetrievalMeta;
  session: TutorSession;
  user_message: TutorMessage;
  reply_message: TutorMessage;
  compacted_now: boolean;
  generated_ai?: boolean;
}

async function runLLMStream<TDone>(
  ep: CoreEndpoint,
  path: string,
  body: unknown,
  callbacks: LLMStreamCallbacks<TDone>,
  signal?: AbortSignal,
): Promise<TDone> {
  let finalResult: TDone | undefined;
  let streamError: string | undefined;

  await consumeSSEStream(ep, path, {
    method: 'POST',
    body,
    signal,
    onFrame: frame => {
      let parsed: Record<string, unknown>;
      try {
        parsed = JSON.parse(frame.data) as Record<string, unknown>;
      } catch {
        return;
      }
      if (frame.event === 'meta') {
        callbacks.onMeta?.({
          feature: String(parsed.feature ?? ''),
          context_budget: parsed.context_budget as ContextBudget | undefined,
        });
      } else if (frame.event === 'reasoning_delta') {
        if (typeof parsed.delta === 'string') callbacks.onReasoningDelta?.(parsed.delta);
      } else if (frame.event === 'content_delta') {
        if (typeof parsed.delta === 'string') {
          callbacks.onContentDelta?.(parsed.delta, {
            provisional: Boolean(parsed.provisional),
            replace: Boolean(parsed.replace),
          });
        }
      } else if (frame.event === 'citations') {
        if (Array.isArray(parsed.citations)) {
          callbacks.onCitations?.(parsed.citations as Array<HybridHit | KnowledgeHit>);
        }
      } else if (frame.event === 'verification') {
        callbacks.onVerification?.((parsed.verification as StudentVerifyResult | Record<string, unknown> | null) ?? null);
      } else if (frame.event === 'done') {
        finalResult = parsed as unknown as TDone;
        callbacks.onDone?.(finalResult);
      } else if (frame.event === 'error') {
        const nested = parsed.error as { message?: string } | undefined;
        streamError = nested?.message ?? (parsed.code === 'credential_changed' ? '密钥配置已变更，请重试。' : '流式生成中断。');
      }
    },
  });

  if (streamError) throw new Error(streamError);
  if (finalResult === undefined) throw new Error('流式响应提前结束，未收到完成结果。');
  return finalResult;
}

export const streamTutorTurn = (
  ep: CoreEndpoint,
  sessionId: string,
  body: {
    course_id: string;
    message: string;
    request_hint?: boolean;
    request_reveal?: boolean;
    student_expr?: string;
    expected_expr?: string;
  },
  callbacks: LLMStreamCallbacks<TutorStreamDone>,
  signal?: AbortSignal,
) => runLLMStream<TutorStreamDone>(ep, `/api/v1/tutor/sessions/${encodeURIComponent(sessionId)}/messages/stream`, body, callbacks, signal);

export const streamGroundedQA = (
  ep: CoreEndpoint,
  courseId: string,
  question: string,
  callbacks: LLMStreamCallbacks<GroundedQAResult & { trace_run_id?: string; retrieval_meta?: RetrievalMeta }>,
  signal?: AbortSignal,
) => runLLMStream(ep, `/api/v1/courses/${encodeURIComponent(courseId)}/qa/stream`, { question }, callbacks, signal);

export const streamLectureCatchup = (
  ep: CoreEndpoint,
  lectureId: string,
  windowMinutes: number,
  callbacks: LLMStreamCallbacks<CatchupResult>,
  signal?: AbortSignal,
) => runLLMStream(ep, `/api/v1/lectures/${encodeURIComponent(lectureId)}/catchup/stream`, { window_minutes: windowMinutes }, callbacks, signal);

// Dual-mode PDF image / PPTX structured page preview
export interface PDFPagePreview {
  render_kind: 'pdf_image';
  page_no: number;
  image_url: string;
  thumbnail_url?: string;
}

export interface PPTXPagePreview {
  render_kind: 'pptx_structured';
  page_no: number;
  title: string;
  bullets: Array<{ level: number; text: string }> | null;
  notes: string;
  tables: string[][][] | null;
  images: string[];
  image_urls: string[];
  formulas?: string[] | null;
  charts?: string[] | null;
  smart_art?: string[] | null;
  missing_reasons?: string[] | null;
}

export type DocumentPagePreview = PDFPagePreview | PPTXPagePreview;

export async function fetchDocumentPagePreview(
  ep: CoreEndpoint,
  docId: string,
  pageNo: number,
  signal?: AbortSignal,
): Promise<DocumentPagePreview> {
  const res = await fetch(`${ep.baseUrl}/api/v1/documents/${encodeURIComponent(docId)}/pages/${pageNo}/preview`, {
    headers: { Authorization: `Bearer ${ep.token}` },
    signal,
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) throw new Error(data?.error?.message ?? `加载课件预览失败（HTTP ${res.status}）`);
  return data as DocumentPagePreview;
}

export async function fetchProtectedImageBlob(ep: CoreEndpoint, relativeOrAbsoluteUrl: string, signal?: AbortSignal): Promise<Blob> {
  const url = relativeOrAbsoluteUrl.startsWith('http') ? relativeOrAbsoluteUrl : `${ep.baseUrl}${relativeOrAbsoluteUrl}`;
  const res = await fetch(url, { headers: { Authorization: `Bearer ${ep.token}` }, signal });
  if (!res.ok) throw new Error(`加载受保护图片失败（HTTP ${res.status}）`);
  return res.blob();
}

// Local Model Manager
export interface LocalModelProgress {
  id: string;
  state: 'available' | 'downloading' | 'paused' | 'failed' | 'installed' | string;
  downloaded_bytes: number;
  total_bytes: number;
  mirror?: string;
  installed: boolean;
}

export interface ModelCatalogResponse {
  models: LocalModelProgress[];
  mirrors: Record<string, string>;
}

async function modelReq<T>(ep: CoreEndpoint, path: string, init: RequestInit = {}): Promise<T> {
  const res = await fetch(`${ep.baseUrl}${path}`, {
    ...init,
    headers: { Authorization: `Bearer ${ep.token}`, ...(init.headers ?? {}) },
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) throw new Error(data?.error?.message ?? `模型操作失败（HTTP ${res.status}）`);
  return data as T;
}

export const fetchModelCatalog = (ep: CoreEndpoint) => modelReq<ModelCatalogResponse>(ep, '/api/v1/models/catalog');
export const startModelDownload = (ep: CoreEndpoint, id: string) =>
  modelReq<{ id: string; ok: boolean }>(ep, `/api/v1/models/${encodeURIComponent(id)}/download`, { method: 'POST' });
export const cancelModelDownload = (ep: CoreEndpoint, id: string) =>
  modelReq<{ id: string; ok: boolean }>(ep, `/api/v1/models/${encodeURIComponent(id)}/cancel`, { method: 'POST' });
export const deleteLocalModel = (ep: CoreEndpoint, id: string) =>
  modelReq<{ id: string; ok: boolean }>(ep, `/api/v1/models/${encodeURIComponent(id)}`, { method: 'DELETE' });

export function subscribeModelProgress(ep: CoreEndpoint, onProgress: (item: LocalModelProgress) => void): () => void {
  const controller = new AbortController();
  void consumeSSEStream(ep, '/api/v1/models/events', {
    method: 'GET',
    signal: controller.signal,
    onFrame: frame => {
      if (frame.event !== 'progress') return;
      try {
        onProgress(JSON.parse(frame.data) as LocalModelProgress);
      } catch {
        // Ignore malformed frame
      }
    },
  }).catch(() => undefined);
  return () => controller.abort();
}
