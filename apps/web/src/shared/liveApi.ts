import type { CoreEndpoint } from './desktop';

export interface AudioChunk {
  capture_id?: string;
  audio_local_only?: boolean;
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
  import_id?: string;
  id: string;
  lecture_id: string;
  chunk_id?: string;
  seq_index: number;
  start_ms: number;
  end_ms: number;
  raw_text: string;
  repaired_text?: string;
  zh_translation: string;
  repair_zh_translation?: string;
  slide_page_id?: string;
  off_slide?: boolean;
  repair_confidence: number;
  repair_revision?: number;
  is_user_verified: boolean;
  created_at: string;
}

export interface LiveSessionState {
  capture_id?: string;
  audio_local_only?: boolean;
  text_cloud_allowed?: boolean;
  paused?: boolean;
  active: boolean;
  lecture_id?: string;
  course_id?: string;
  lecture_title?: string;
  asr_mode?: string;
  elapsed_ms: number;
  pending_offline: number;
  next_seq_index?: number;
  bailian_asr_configured?: boolean;
  notice?: string;
  updated_at: string;
}

export interface LiveASRDraft {
  lecture_id: string;
  sentence_id: string;
  text: string;
  final: boolean;
  start_ms: number;
  end_ms: number;
  cleared?: boolean;
}

export function durableASRDraft(draft: LiveASRDraft, segment: TranscriptSegment): boolean {
  return draft.lecture_id === segment.lecture_id && (draft.sentence_id === segment.id ||
    (segment.start_ms <= draft.start_ms && segment.end_ms > draft.start_ms && segment.end_ms >= draft.end_ms));
}

export interface GlossaryTerm {
  id: string;
  course_id: string;
  term_en: string;
  term_zh: string;
  explanation: string;
  phonetic_hint?: string;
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

export interface CaptureOptions {
  capture_id?: string;
  audio_local_only?: boolean;
  provider?: 'auto' | 'local_vad' | 'deepgram' | 'bailian';
  paused?: boolean;
}
export const startLiveLecture = (ep: CoreEndpoint, lectureId: string, options?: CaptureOptions) =>
  liveJson<LiveSessionState>(ep, `/api/v1/lectures/${lectureId}/live/start`, { method: 'POST', body: JSON.stringify(options), signal: AbortSignal.timeout(5000) });

export const pauseLiveLecture = (ep: CoreEndpoint, lectureId: string, durationMs: number, captureId?: string) =>
  liveJson<LiveSessionState>(ep, `/api/v1/lectures/${lectureId}/live/pause`, {
    method: 'POST', body: JSON.stringify({ duration_ms: durationMs, capture_id: captureId }), signal: AbortSignal.timeout(5000),
  });
export const resumeLiveLecture = (ep: CoreEndpoint, lectureId: string, captureId?: string) =>
  liveJson<LiveSessionState>(ep, `/api/v1/lectures/${lectureId}/live/resume`, {
    method: 'POST', body: JSON.stringify({ capture_id: captureId }), signal: AbortSignal.timeout(5000),
  });
export const stopLiveLecture = (ep: CoreEndpoint, lectureId: string, durationMs: number, captureId?: string) =>
  liveJson<LiveSessionState>(ep, `/api/v1/lectures/${lectureId}/live/stop`, {
    method: 'POST',
    body: JSON.stringify({ duration_ms: durationMs, capture_id: captureId }),
    signal: AbortSignal.timeout(5000),
  });

export const uploadAudioChunk = (
  ep: CoreEndpoint,
  lectureId: string,
  payload: { seqIndex: number; startMs: number; endMs: number; blob: Blob; translate?: boolean; captureId?: string; audioLocalOnly?: boolean },
) => {
  const form = new FormData();
  form.append('seq_index', String(payload.seqIndex));
  form.append('start_ms', String(payload.startMs));
  form.append('end_ms', String(payload.endMs));
  if (payload.captureId) form.append('capture_id', payload.captureId);
  if (payload.audioLocalOnly !== undefined) form.append('audio_local_only', String(payload.audioLocalOnly));
  form.append('translate', payload.translate === false ? 'false' : 'true');
  form.append('audio', payload.blob, `chunk-${payload.seqIndex}.wav`);
  return liveJson<{
    chunk: AudioChunk;
    asr_mode: string;
    fallback_notice?: string;
    segments: TranscriptSegment[];
  }>(ep, `/api/v1/lectures/${lectureId}/audio-chunks`, { method: 'POST', body: form, signal: AbortSignal.timeout(6000) });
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

export type SubtitleOptions = { request_id?: string; async?: boolean } & (
  { mode?: 'append' } | { mode: 'replace'; replace_import_id: string }
);
export const importTranscriptContent = (ep: CoreEndpoint, lectureId: string, content: string, translate = true, options: SubtitleOptions = {}) =>
  liveJson<{ imported_count: number; segments: TranscriptSegment[]; import_id?: string; job_id?: string; duplicate?: boolean }>(
    ep,
    `/api/v1/lectures/${lectureId}/import-transcript`,
    { method: 'POST', headers: options.async ? { Prefer: 'respond-async' } : undefined,
      body: JSON.stringify({ content, translate, ...options, async: undefined }) },
  );

export const importAudioFile = (ep: CoreEndpoint, lectureId: string, file: File, translate = true, audioLocalOnly = false) => {
  const form = new FormData();
  form.append('audio', file, file.name);
  form.append('translate', translate ? 'true' : 'false');
  form.append('audio_local_only', String(audioLocalOnly));
  return liveJson<{
    chunk: AudioChunk;
    asr_mode: string;
    fallback_notice?: string;
    segments: TranscriptSegment[];
  }>(ep, `/api/v1/lectures/${lectureId}/import-audio`, { method: 'POST', body: form });
};

export async function fetchAudioChunkBlob(ep: CoreEndpoint, lectureId: string, chunkId: string, signal: AbortSignal) {
  const res = await fetch(`${ep.baseUrl}/api/v1/lectures/${lectureId}/audio/${chunkId}`, {
    headers: { Authorization: `Bearer ${ep.token}` },
    signal,
  });
  if (!res.ok) {
    throw new Error('本地音频分片无法播放或已被清理。');
  }
  const position = res.headers.get('X-Audio-Start-Ms');
  const startMs = Number(position);
  if (!position || !/^\d+$/.test(position) || !Number.isSafeInteger(startMs)) {
    await res.body?.cancel();
    throw new Error('原声时间轴缺失，无法定位到这一句。');
  }
  return { blob: await res.blob(), startMs };
}

export const listGlossary = (ep: CoreEndpoint, courseId: string) =>
  liveJson<{ terms: GlossaryTerm[] }>(ep, `/api/v1/courses/${courseId}/glossary`).then(r => r.terms);

export const upsertGlossary = (
  ep: CoreEndpoint,
  courseId: string,
  body: { term_en: string; term_zh: string; explanation?: string; phonetic_hint?: string },
) => liveJson<GlossaryTerm>(ep, `/api/v1/courses/${courseId}/glossary`, { method: 'POST', body: JSON.stringify(body) });

export interface ASRPreference {
  language: 'en' | 'zh' | 'auto';
  model_id: '' | 'whisper-small.en-int8' | 'whisper-large-v3-turbo-int8';
}
export interface LocalASRStatus extends ASRPreference {
  package_ready: boolean;
  model_ready: boolean;
  live_ready: boolean;
  effective_model: string;
}
export const getLocalASR = (ep: CoreEndpoint) => liveJson<LocalASRStatus>(ep, '/api/v1/models/asr', { method: 'GET' });
export const setLocalASR = (ep: CoreEndpoint, preference: ASRPreference) =>
  liveJson<LocalASRStatus>(ep, '/api/v1/models/asr', { method: 'PUT', body: JSON.stringify(preference) });

export const importMedia = (ep: CoreEndpoint, lectureId: string, file: File,
  options: { request_id?: string; translate?: boolean; audio_local_only?: boolean } = {}) => {
  const form = new FormData();
  form.append('audio', file, file.name);
  if (options.request_id) form.append('request_id', options.request_id);
  form.append('translate', String(options.translate !== false));
  form.append('audio_local_only', String(options.audio_local_only === true));
  return liveJson<{ job_id: string; import_id: string }>(
    ep, `/api/v1/lectures/${lectureId}/import-media`,
    { method: 'POST', headers: { Prefer: 'respond-async' }, body: form },
  );
};
