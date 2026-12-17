import type { CoreEndpoint } from './desktop';

export interface AudioChunk {
  id: string;
  lecture_id: string;
  seq_index: number;
  start_ms: number;
  end_ms: number;
  file_path: string;
  asr_status: string;
  sha256: string;
  created_at: string;
}

export interface TranscriptSegment {
  id: string;
  lecture_id: string;
  chunk_id?: string;
  seq_index: number;
  start_ms: number;
  end_ms: number;
  raw_text: string;
  repaired_text?: string;
  zh_translation: string;
  slide_page_id?: string;
  repair_confidence: number;
  is_user_verified: boolean;
  created_at: string;
}

export interface LiveSessionState {
  active: boolean;
  lecture_id?: string;
  course_id?: string;
  lecture_title?: string;
  asr_mode?: string;
  elapsed_ms: number;
  pending_offline: number;
  notice?: string;
  updated_at: string;
}

export interface GlossaryTerm {
  id: string;
  course_id: string;
  term_en: string;
  term_zh: string;
  explanation: string;
  frequency: number;
}

async function liveJson<T>(ep: CoreEndpoint, path: string, init: RequestInit = {}): Promise<T> {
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

export const startLiveLecture = (ep: CoreEndpoint, lectureId: string) =>
  liveJson<LiveSessionState>(ep, `/api/v1/lectures/${lectureId}/live/start`, { method: 'POST' });

export const stopLiveLecture = (ep: CoreEndpoint, lectureId: string, durationMs: number) =>
  liveJson<LiveSessionState>(ep, `/api/v1/lectures/${lectureId}/live/stop`, {
    method: 'POST',
    body: JSON.stringify({ duration_ms: durationMs }),
  });

export const uploadAudioChunk = (
  ep: CoreEndpoint,
  lectureId: string,
  payload: { seqIndex: number; startMs: number; endMs: number; blob: Blob; translate?: boolean },
) => {
  const form = new FormData();
  form.append('seq_index', String(payload.seqIndex));
  form.append('start_ms', String(payload.startMs));
  form.append('end_ms', String(payload.endMs));
  form.append('translate', payload.translate === false ? 'false' : 'true');
  form.append('audio', payload.blob, `chunk-${payload.seqIndex}.wav`);
  return liveJson<{
    chunk: AudioChunk;
    asr_mode: string;
    fallback_notice?: string;
    segments: TranscriptSegment[];
  }>(ep, `/api/v1/lectures/${lectureId}/audio-chunks`, { method: 'POST', body: form });
};

export const fetchLectureTranscripts = (ep: CoreEndpoint, lectureId: string) =>
  liveJson<{ segments: TranscriptSegment[]; chunks: AudioChunk[]; pending_offline: number }>(
    ep,
    `/api/v1/lectures/${lectureId}/transcripts`,
  );

export const reprocessOfflineChunks = (ep: CoreEndpoint, lectureId: string) =>
  liveJson<{ processed: number; remaining: number; asr_mode: string; fallback_notice?: string }>(
    ep,
    `/api/v1/lectures/${lectureId}/reprocess-offline`,
    { method: 'POST' },
  );

export const importTranscriptContent = (ep: CoreEndpoint, lectureId: string, content: string, translate = true) =>
  liveJson<{ imported_count: number; segments: TranscriptSegment[] }>(
    ep,
    `/api/v1/lectures/${lectureId}/import-transcript`,
    { method: 'POST', body: JSON.stringify({ content, translate }) },
  );

export const importAudioFile = (ep: CoreEndpoint, lectureId: string, file: File, translate = true) => {
  const form = new FormData();
  form.append('audio', file, file.name);
  form.append('translate', translate ? 'true' : 'false');
  return liveJson<{
    chunk: AudioChunk;
    asr_mode: string;
    fallback_notice?: string;
    segments: TranscriptSegment[];
  }>(ep, `/api/v1/lectures/${lectureId}/import-audio`, { method: 'POST', body: form });
};

export async function fetchAudioChunkBlobUrl(ep: CoreEndpoint, lectureId: string, chunkId: string): Promise<string> {
  const res = await fetch(`${ep.baseUrl}/api/v1/lectures/${lectureId}/audio/${chunkId}`, {
    headers: { Authorization: `Bearer ${ep.token}` },
  });
  if (!res.ok) {
    throw new Error('本地音频分片无法播放或已被清理。');
  }
  const blob = await res.blob();
  return URL.createObjectURL(blob);
}

export const listGlossary = (ep: CoreEndpoint, courseId: string) =>
  liveJson<{ terms: GlossaryTerm[] }>(ep, `/api/v1/courses/${courseId}/glossary`).then(r => r.terms);

export const upsertGlossary = (
  ep: CoreEndpoint,
  courseId: string,
  body: { term_en: string; term_zh: string; explanation?: string },
) => liveJson<GlossaryTerm>(ep, `/api/v1/courses/${courseId}/glossary`, { method: 'POST', body: JSON.stringify(body) });
