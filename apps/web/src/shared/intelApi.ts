import type { CoreEndpoint } from './desktop';

export interface CatchupResult {
  lecture_id: string;
  window_minutes: number;
  start_ms: number;
  end_ms: number;
  summary_zh: string;
  key_points: string[];
  terms: Array<{ term_en: string; term_zh: string }>;
  suggested_question_en: string;
  degraded: boolean;
  degraded_reason?: string;
  notice?: string;
}

export interface OutlineBucket {
  start_ms: number;
  end_ms: number;
  title_zh: string;
  summary_zh: string;
  key_terms: string[];
}

export interface RadarItem {
  kind: 'exam_cue' | 'ddl' | 'admin' | string;
  timestamp_ms: number;
  quote_en: string;
  summary_zh: string;
  urgency: 'high' | 'medium' | string;
}

export interface LiveIntelResult {
  outline: OutlineBucket[];
  radar: RadarItem[];
  segment_count: number;
  generated_with_ai: boolean;
  degraded?: boolean;
  degraded_reason?: string;
}

async function intelReq<T>(ep: CoreEndpoint, path: string, init: RequestInit = {}): Promise<T> {
  const res = await fetch(`${ep.baseUrl}${path}`, {
    ...init,
    headers: {
      Authorization: `Bearer ${ep.token}`,
      ...(init.body ? { 'Content-Type': 'application/json' } : {}),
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

export const requestLectureCatchup = (ep: CoreEndpoint, lectureId: string, windowMinutes = 3) =>
  intelReq<CatchupResult>(ep, `/api/v1/lectures/${lectureId}/catchup`, {
    method: 'POST',
    body: JSON.stringify({ window_minutes: windowMinutes }),
  });

export const requestActiveLiveCatchup = (ep: CoreEndpoint, windowMinutes = 3) =>
  intelReq<CatchupResult>(ep, '/api/v1/live/catchup', {
    method: 'POST',
    body: JSON.stringify({ window_minutes: windowMinutes }),
  });

export const fetchLectureIntel = (ep: CoreEndpoint, lectureId: string, useAI = false) =>
  intelReq<LiveIntelResult>(ep, `/api/v1/lectures/${lectureId}/intel?use_ai=${useAI ? 'true' : 'false'}`);
