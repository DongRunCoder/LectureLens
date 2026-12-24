import type { CoreEndpoint } from './desktop';

export interface RouteHealthItem {
  capability: string;
  provider: string;
  model: string;
  circuit_state: 'healthy' | 'degraded' | 'open' | string;
  cooldown_until?: string | null;
  last_error?: string;
}

export interface LocalLLMInfo {
  detected: boolean;
  runtime: string;
  mode?: string;
  notice?: string;
  base_url: string;
  models: string[];
}

export interface SystemFeatures {
  streaming_llm?: boolean;
  deepgram_live?: boolean;
  circuit_breaker?: boolean;
  local_ollama?: boolean;
  auto_rag?: boolean;
  reranker?: boolean;
  durable_workflow?: boolean;
  context_engineering?: boolean;
  golden_eval?: boolean;
  otel_export?: boolean;
  model_manager?: boolean;
}

export interface RoutingSettings {
  deepseek_chat_model: string;
  deepseek_reasoner_model: string;
  deepseek_ocr_model: string;
  siliconflow_chat_model: string;
  siliconflow_ocr_model: string;
  dashscope_chat_model: string;
  dashscope_ocr_model: string;
  custom_llm_base_url: string;
  custom_llm_model: string;
  local_llm_base_url: string;
  local_llm_model: string;
  proxy_mode: string;
  proxy_url: string;
  local_llm_enabled: boolean;
  local_llm_num_ctx: number;
  rerank_enabled: boolean;
}

export interface BudgetConfig {
  monthly_hard_cny: number;
  monthly_soft_cny?: number;
  daily_hard_cny?: 0;
  custom_rates?: Array<{
    provider: 'custom' | 'embedding';
    model: string;
    currency: 'USD' | 'CNY';
    input_cache_hit_per_1m: number;
    input_cache_miss_per_1m: number;
    output_per_1m: number;
  }>;
}

export interface SpendGuard extends BudgetConfig {
  billing_month: string;
  tz_offset_min: number;
  fx_version: string;
  cny_per_usd: number;
  used_cny: number;
  reserved_cny: number;
  unresolved: number;
  paused: boolean;
  pause_reason?: string;
  soft_exceeded: boolean;
}

export interface SystemStatus {
  spend_guard?: SpendGuard;
  routing_settings?: RoutingSettings;
  effective_models?: Array<{
    provider: string; capability: string; model: string;
    source: 'override' | 'environment' | 'default' | 'detected' | 'resolved';
  }>;
  deepseek_ocr_disabled?: boolean;
  version: string;
  db: { ok: boolean; journal_mode: string; fts5_enabled: boolean; schema_version: number };
  worker: { state: string; port?: number; pid?: number; capabilities?: Record<string, boolean>; last_error?: string };
  providers: {
    deepseek: boolean;
    custom_llm?: boolean;
    siliconflow?: boolean;
    vision: boolean;
    cloud_asr: boolean;
    bailian_asr_configured?: boolean;
    bailian_asr_reusing_vision?: boolean;
    bailian_asr_reuse_disabled?: boolean;
    siliconflow_reuse_disabled?: boolean;
    bailian_asr_workspace?: string;
    bailian_asr_region?: string;
    embedding?: boolean;
    embedding_via_qwen?: boolean;
    embedding_via_siliconflow?: boolean;
    canvas_token?: boolean;
    embedding_base_url?: string;
    embedding_model?: string;
    canvas_base_url?: string;
    chat_chain?: string[];
    ocr_chain?: string[];
    embedding_chain?: string[];
  };
  features?: SystemFeatures;
  routes_health?: RouteHealthItem[];
  local_llm?: LocalLLMInfo;
  onboarding_needed?: boolean;
  recovered_lectures?: number;
  checked_at: string;
}

export interface Course {
  id: string;
  code: string;
  title: string;
  term: string;
  skill_id?: string;
  canvas_course_id?: string;
  canvas_synced_at?: string;
  lecture_count: number;
  created_at: string;
  updated_at: string;
}

export interface Lecture {
  id: string;
  course_id: string;
  title: string;
  source_type: string;
  status: string;
  duration_ms: number;
  bookmark_count: number;
  confused_count: number;
  created_at: string;
}

export type BookmarkTag = 'confused' | 'important' | 'ddl' | 'idea';

export interface Bookmark {
  id: string;
  lecture_id: string;
  tag: BookmarkTag;
  timestamp_ms: number;
  note: string;
  resolved: boolean;
  created_at: string;
}

export interface AsyncJobAccepted {
  job_id: string;
  job?: JobRecord;
}

export interface JobRecord {
  generation?: number;
  lease_until_ms?: number;
  retry_at_ms?: number;
  attempts?: number;
  input_revision?: string;
  result_ref?: string;
  pause_reason?: string;
  id: string;
  job_type: string;
  target_id: string;
  state: string;
  progress_current: number;
  progress_total: number;
  error_code?: string;
}

export interface CurrencySummary {
  currency_totals?: Record<string, number>;
  estimated_cost_cny?: number;
  estimated_cost_usd?: number;
  llm_cache_hit_rate?: number;
  unpriced_requests?: number;
}

export interface UsageTotals extends CurrencySummary {
  requests: number;
  prompt_tokens: number;
  cache_hit_tokens: number;
  completion_tokens: number;
  reasoning_tokens: number;
  audio_seconds: number;
  estimated_cost: number;
  cache_hit_rate: number;
}

export interface BreakdownItem extends CurrencySummary {
  audio_seconds?: number;
  key: string;
  requests: number;
  total_tokens: number;
  cache_hit_rate: number;
  estimated_cost: number;
  currency: string;
}

export interface UsageLogRow {
  audio_seconds?: number;
  attempt_id?: string;
  capability?: string;
  request_kind?: string;
  is_probe?: boolean;
  usage_source?: string;
  price_status?: string;
  rate_source?: string;
  rate_version?: string;
  id: string;
  provider: string;
  model: string;
  feature_tag: string;
  prompt_tokens: number;
  cache_hit_tokens: number;
  completion_tokens: number;
  reasoning_tokens: number;
  estimated_cost: number;
  currency: string;
  latency_ms: number;
  status: string;
  created_at: string;
}

export interface UsageSummary extends CurrencySummary {
  total?: number;
  offset?: number;
  limit?: number;
  cny_per_usd?: number;
  write_failures?: number;
  today: UsageTotals;
  month: UsageTotals;
  all_time: UsageTotals;
  by_provider: BreakdownItem[];
  by_feature: BreakdownItem[];
  recent: UsageLogRow[];
}

export interface BalanceInfo {
  currency: string;
  total_balance: string;
  granted_balance: string;
  topped_up_balance: string;
}

export type ProbeProvider = 'deepseek' | 'siliconflow' | 'qwen' | 'dashscope' | 'bailian_asr'
  | 'cloud_asr' | 'custom' | 'embedding' | 'local_llm' | 'canvas';

export interface ServiceUsage {
  configured: boolean;
  source: 'live' | 'ledger' | 'unsupported';
  console_url?: string;
  audio_seconds: number;
  requests: number;
  estimated_cost_usd: number;
  estimated_cost_cny: number;
  unpriced_requests: number;
}

export interface UsageBalanceResponse {
  services?: Record<string, ServiceUsage>;
  deepseek: {
    configured: boolean;
    live_balance_supported: boolean;
    balance?: { is_available: boolean; balance_infos: BalanceInfo[]; fetched_at: string; cached: boolean };
    error_code?: string;
    error_message?: string;
  };
  qwen: {
    configured: boolean;
    live_balance_supported: boolean;
    console_url: string;
    notice: string;
  };
}

async function request<T>(ep: CoreEndpoint, path: string, init: RequestInit = {}): Promise<T> {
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

export const fetchSystemStatus = (ep: CoreEndpoint) => request<SystemStatus>(ep, '/api/v1/system/status');
export const listCourses = (ep: CoreEndpoint) => request<{ courses: Course[] }>(ep, '/api/v1/courses').then(r => r.courses);
export const createCourse = (ep: CoreEndpoint, body: { code: string; title: string; term: string }) =>
  request<Course>(ep, '/api/v1/courses', { method: 'POST', body: JSON.stringify(body) });
type DeletionResult = { deleted: boolean; cleanup_pending?: boolean };

export const deleteCourse = (ep: CoreEndpoint, id: string) => request<DeletionResult>(ep, `/api/v1/courses/${id}`, { method: 'DELETE' });

export const listLectures = (ep: CoreEndpoint, courseId: string) =>
  request<{ lectures: Lecture[] }>(ep, `/api/v1/courses/${courseId}/lectures`).then(r => r.lectures);
export const createLecture = (ep: CoreEndpoint, courseId: string, body: { title: string; source_type?: string }) =>
  request<Lecture>(ep, `/api/v1/courses/${courseId}/lectures`, { method: 'POST', body: JSON.stringify(body) });
export const deleteLecture = (ep: CoreEndpoint, id: string) => request<DeletionResult>(ep, `/api/v1/lectures/${id}`, { method: 'DELETE' });

export const listBookmarks = (ep: CoreEndpoint, lectureId: string) =>
  request<{ bookmarks: Bookmark[] }>(ep, `/api/v1/lectures/${lectureId}/bookmarks`).then(r => r.bookmarks);
export const createBookmark = (
  ep: CoreEndpoint,
  lectureId: string,
  body: { tag: BookmarkTag; timestamp_ms: number; note: string },
) => request<Bookmark>(ep, `/api/v1/lectures/${lectureId}/bookmarks`, { method: 'POST', body: JSON.stringify(body) });
export const setBookmarkResolved = (ep: CoreEndpoint, id: string, resolved: boolean) =>
  request(ep, `/api/v1/bookmarks/${id}`, { method: 'PATCH', body: JSON.stringify({ resolved }) });
export const deleteBookmark = (ep: CoreEndpoint, id: string) => request(ep, `/api/v1/bookmarks/${id}`, { method: 'DELETE' });

export const getJob = (ep: CoreEndpoint, id: string) =>
  request<{ job: JobRecord }>(ep, '/api/v1/jobs/' + encodeURIComponent(id)).then(r => r.job);

export const controlJob = (ep: CoreEndpoint, id: string, action: 'pause' | 'resume' | 'cancel') =>
  request<{ job: JobRecord }>(ep, '/api/v1/jobs/' + encodeURIComponent(id) + '/' + action,
    { method: 'POST' }).then(r => r.job);

export const listIncompleteJobs = (ep: CoreEndpoint) =>
  request<{ jobs: JobRecord[] }>(ep, '/api/v1/jobs/incomplete').then(r => r.jobs);
export interface UsageFilter {
  tz_offset_min?: number;
  provider?: string;
  feature?: string;
  status?: string;
  limit?: number;
  offset?: number;
}

export const fetchUsageSummary = (ep: CoreEndpoint, courseId = '', filter: UsageFilter = {}) => {
  const query = new URLSearchParams();
  if (courseId) query.set('course_id', courseId);
  for (const [key, value] of Object.entries(filter)) {
    if (value !== undefined) query.set(key, String(value));
  }
  return request<UsageSummary>(ep, '/api/v1/usage/summary' + (query.size ? '?' + query.toString() : ''));
};
export const setUsageBudget = (ep: CoreEndpoint, config: BudgetConfig) =>
  request<SpendGuard>(ep, '/api/v1/usage/budget', { method: 'PUT', body: JSON.stringify(config) });

export const fetchUsageBalance = (ep: CoreEndpoint, force = false) =>
  request<UsageBalanceResponse>(ep, `/api/v1/usage/balance${force ? '?force=true' : ''}`);
export interface ProviderTestResult {
  is_probe?: boolean;
  supported?: boolean;
  reachable?: boolean;
  authenticated?: boolean;
  ok: boolean;
  provider?: string;
  model?: string;
  base_url?: string;
  latency_ms?: number;
  dimensions?: number;
  detail?: string;
  fallback_used?: boolean;
  attempts?: string[];
  balance?: { is_available: boolean; balance_infos: BalanceInfo[]; fetched_at: string; cached: boolean };
  error_code?: string;
  error_message?: string;
}

export const testProviderConnection = (
  ep: CoreEndpoint,
  provider: ProbeProvider,
) =>
  request<ProviderTestResult>(ep, '/api/v1/providers/test', {
    method: 'POST',
    body: JSON.stringify({ provider }),
  });
