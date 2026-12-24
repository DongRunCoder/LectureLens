import type { CoreEndpoint } from './desktop';
import type { AsyncJobAccepted, Course } from './api';

export class AgentApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

async function req<T>(ep: CoreEndpoint, path: string, init: RequestInit = {}): Promise<T> {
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
    throw new AgentApiError(data?.error?.message ?? `请求失败（HTTP ${res.status}）`, res.status);
  }
  return data as T;
}

export interface SkillProfile {
  id: string;
  name: string;
  domain: string;
  version: string;
  description: string;
  allowed_tools: string[];
  verifier_required: boolean;
  socratic_style: string;
  instructions: string;
  builtin: boolean;
}

export interface HybridHit {
  kind: string;
  doc_type?: string;
  source_id?: string;
  document_id?: string;
  chunk_id?: string;
  citation: string;
  title: string;
  snippet: string;
  page_no?: number;
  lecture_id?: string;
  timestamp_ms?: number;
  fts_rank?: number;
  vector_score?: number;
  rrf_score: number;
  retrieval_mode: string;
}

export interface ConceptNode {
  id: string;
  name: string;
  summary_zh: string;
  source_refs: string[];
  mastery_score?: number;
  mastery_status?: string;
}

export interface ConceptEdge {
  id: string;
  from_name: string;
  to_name: string;
  relation: string;
  evidence: string;
  confidence: number;
}

export interface CourseGraph {
  course_id: string;
  nodes: ConceptNode[];
  edges: ConceptEdge[];
}

export interface PrerequisiteChain {
  target_topic: string;
  matched_node?: string;
  prerequisites: Array<{
    depth: number;
    concept: string;
    summary_zh: string;
    relation: string;
    evidence: string;
    mastery_score?: number;
    mastery_status?: string;
    weak_root: boolean;
  }>;
}

export interface AgentAskResponse {
  question: string;
  answer_zh: string;
  skill_id: string;
  retrieval_mode: string;
  citations: HybridHit[];
  citation_audit: {
    verified_citations: string[];
    unverified_citations: string[];
    faithfulness_score: number;
  };
  prerequisite_chain?: PrerequisiteChain;
  tool_steps: string[];
  trace_run_id: string;
  generated_ai: boolean;
}

export interface SandboxResult {
  passed: boolean;
  stdout: string;
  stderr: string;
  error_code?: string;
  latency_ms: number;
}

export interface StudentVerifyResult {
  equivalent: boolean;
  method: string;
  diagnostic_zh: string;
  sandbox: SandboxResult;
  trace_run_id: string;
}

export interface MemoryItem {
  id: string;
  course_id: string;
  category: string;
  content: string;
  evidence_count: number;
  confidence: number;
  last_seen_at: string;
}

export interface FSRSMasteryItem {
  id: string;
  topic: string;
  mastery_score: number;
  status: string;
  fsrs_stability: number;
  fsrs_difficulty: number;
  fsrs_lapses: number;
  retrievability: number;
  next_review_at: string;
  due_for_review: boolean;
  error_patterns: string[];
}

export type TutorSelfAssessment = 'understood' | 'still_confused' | 'partial';

export interface TutorSession {
  id: string;
  course_id: string;
  topic: string;
  skill_id: string;
  effective_skill_id?: string;
  skill_version?: string;
  skill_revision?: string;
  mode: string;
  hint_level: number;
  compacted_summary?: string;
  status: string;
  self_assessment?: TutorSelfAssessment;
  updated_at: string;
}

export interface TutorMessage {
  id: string;
  session_id: string;
  role: 'user' | 'assistant';
  content: string;
  hint_level: number;
  citations: HybridHit[];
  verification?: StudentVerifyResult;
  trace_run_id?: string;
  created_at: string;
}

export interface CodexMCPConfig {
  server_name: string;
  protocol_version: string;
  binary_path: string;
  data_dir: string;
  codex_cli_cmd: string;
  codex_toml: string;
  tools: Array<{ name: string; description: string }>;
}

export interface CanvasSyncReport {
  mode: string;
  base_url: string;
  courses_synced: number;
  slides_imported: number;
  assignments_synced: number;
  courses_failed?: number;
  graph_edges_added: number;
  notes: string[];
  trace_run_id: string;
}

export interface CanvasStatus {
  connected: boolean;
  mode: string;
  base_url: string;
  has_token: boolean;
  last_sync_at: string;
  last_sync_summary?: CanvasSyncReport;
}

export interface AgentRun {
  id: string;
  agent_type: string;
  course_id: string;
  skill_id: string;
  input_summary: string;
  output_summary: string;
  status: string;
  total_steps: number;
  total_tokens: number;
  cache_hit_tokens: number;
  estimated_cost: number;
  latency_ms: number;
  created_at: string;
}

export interface AgentSpan {
  id: string;
  seq_index: number;
  parent_span_id?: string;
  span_type: string;
  name: string;
  input_json: string;
  output_json: string;
  status: string;
  tokens: number;
  latency_ms: number;
}

export interface EvalCaseResult {
  id: string;
  metric: string;
  name: string;
  passed: boolean;
  skipped?: boolean;
  score: number;
  detail: string;
  duration_ms: number;
}

export interface EvalRun {
  id: string;
  suite_name: string;
  mode: string;
  label: string;
  skill_id: string;
  model: string;
  overall_score: number | null;
  scored_cases?: number;
  provenance?: {
    skill_version?: string;
    skill_revision?: string;
    models?: Array<{ feature: string; provider: string; model: string; requests: number }>;
  };
  metrics: Record<string, number>;
  cases: EvalCaseResult[];
  total_cost: number;
  created_at: string;
}

export interface EvalComparison {
  run_a: EvalRun;
  run_b: EvalRun;
  overall_delta: number;
  metric_deltas: Record<string, number>;
}

// Skills & Course Skill binding
export const listSkills = (ep: CoreEndpoint) => req<{ skills: SkillProfile[] }>(ep, '/api/v1/skills').then(r => r.skills);
export const saveCustomSkill = (ep: CoreEndpoint, body: Partial<SkillProfile>) =>
  req<SkillProfile>(ep, '/api/v1/skills', { method: 'POST', body: JSON.stringify(body) });
export const deleteCustomSkill = (ep: CoreEndpoint, id: string) =>
  req<{ deleted: boolean }>(ep, `/api/v1/skills/${encodeURIComponent(id)}`, { method: 'DELETE' });
export const updateCourseSkill = (ep: CoreEndpoint, courseId: string, skillId: string) =>
  req<Course>(ep, `/api/v1/courses/${courseId}/skill`, { method: 'PATCH', body: JSON.stringify({ skill_id: skillId }) });

// RAG, Concept Graph & CodeAct Sandbox
export interface RAGIndexCoverage {
  total_items: number;
  indexed_items: number;
  targets: Array<{ provider: string; model: string; indexed_items: number; active?: boolean }>;
}

export const fetchRAGIndexCoverage = (ep: CoreEndpoint, courseId: string) =>
  req<RAGIndexCoverage>(ep, `/api/v1/courses/${courseId}/rag/index`);
export const queueCourseRAGIndex = (ep: CoreEndpoint, courseId: string, requestId?: string) =>
  req<AsyncJobAccepted>(ep, '/api/v1/courses/' + encodeURIComponent(courseId) + '/rag/index',
    { method: 'POST', headers: { Prefer: 'respond-async' }, body: JSON.stringify({ request_id: requestId }) });

export const indexCourseRAG = (ep: CoreEndpoint, courseId: string) =>
  req<{ total_items: number; embedded_new: number; skipped_cached: number; resumed_passages?: number;
    provider?: string; model: string; failover_log?: string[]; degraded_reason?: string }>(
    ep,
    `/api/v1/courses/${courseId}/rag/index`,
    { method: 'POST' },
  );
export const askCourseAgent = (ep: CoreEndpoint, courseId: string, question: string) =>
  req<AgentAskResponse>(ep, `/api/v1/courses/${courseId}/agent/ask`, { method: 'POST', body: JSON.stringify({ question }) });
export const fetchCourseGraph = (ep: CoreEndpoint, courseId: string) =>
  req<CourseGraph>(ep, `/api/v1/courses/${courseId}/graph`);
export const buildCourseGraph = (ep: CoreEndpoint, courseId: string) =>
  req<CourseGraph>(ep, `/api/v1/courses/${courseId}/graph/build`, { method: 'POST' });
export const traceConceptPrerequisites = (ep: CoreEndpoint, courseId: string, topic: string) =>
  req<PrerequisiteChain>(ep, `/api/v1/courses/${courseId}/graph/prerequisites?topic=${encodeURIComponent(topic)}`);
export const execCodeActSandbox = (ep: CoreEndpoint, code: string) =>
  req<SandboxResult>(ep, '/api/v1/agent/sandbox/exec', { method: 'POST', body: JSON.stringify({ code }) });
export const verifyStudentExpr = (ep: CoreEndpoint, courseId: string, body: { question: string; expected_expr: string; student_expr: string }) =>
  req<StudentVerifyResult>(ep, `/api/v1/courses/${courseId}/agent/verify-answer`, { method: 'POST', body: JSON.stringify(body) });

// Socratic Tutor & FSRS Cognitive Memory
export const fetchCourseMemory = (ep: CoreEndpoint, courseId: string, offset = 0) =>
  req<{ memories: MemoryItem[]; mastery: FSRSMasteryItem[]; due_count: number; next_offset?: number }>(
    ep, `/api/v1/courses/${courseId}/memory${offset > 0 ? `?offset=${offset}` : ''}`,
  );
export const addCourseMemory = (ep: CoreEndpoint, courseId: string, body: { category: string; content: string; global?: boolean }) =>
  req<MemoryItem>(ep, `/api/v1/courses/${courseId}/memory`, { method: 'POST', body: JSON.stringify(body) });
export const deleteMemoryItem = (ep: CoreEndpoint, id: string) =>
  req<{ deleted: boolean }>(ep, `/api/v1/memory/${id}`, { method: 'DELETE' });
export const listTutorSessions = (ep: CoreEndpoint, courseId: string) =>
  req<{ sessions: TutorSession[] }>(ep, `/api/v1/courses/${courseId}/tutor/sessions`).then(r => r.sessions);
export const createTutorSession = (ep: CoreEndpoint, courseId: string, body: { topic: string; mode?: string }) =>
  req<TutorSession>(ep, `/api/v1/courses/${courseId}/tutor/sessions`, { method: 'POST', body: JSON.stringify(body) });
export const fetchTutorSession = (ep: CoreEndpoint, sessionId: string) =>
  req<{ session: TutorSession; messages: TutorMessage[] }>(ep, `/api/v1/tutor/sessions/${sessionId}`);
export const sendTutorTurn = (
  ep: CoreEndpoint,
  sessionId: string,
  body: { course_id: string; message: string; request_hint?: boolean; request_reveal?: boolean; student_expr?: string; expected_expr?: string },
) =>
  req<{ session: TutorSession; user_message: TutorMessage; reply_message: TutorMessage; compacted_now: boolean }>(
    ep,
    `/api/v1/tutor/sessions/${sessionId}/messages`,
    { method: 'POST', body: JSON.stringify(body) },
  );
export const completeTutorSession = (ep: CoreEndpoint, sessionId: string, outcome: TutorSelfAssessment, note: string, courseId: string) =>
  req<{ session: TutorSession }>(
    ep,
    `/api/v1/tutor/sessions/${sessionId}/complete`,
    { method: 'POST', body: JSON.stringify({ course_id: courseId, outcome, note }) },
  );

// MCP Codex & Canvas LMS
export const fetchCodexMCPConfig = (ep: CoreEndpoint) => req<CodexMCPConfig>(ep, '/api/v1/mcp/codex-config');
export const runMCPSelfTest = (ep: CoreEndpoint) =>
  req<{ ok: boolean; protocol_version: string; tool_count: number }>(ep, '/api/v1/mcp/self-test', { method: 'POST' });
export const fetchCanvasStatus = (ep: CoreEndpoint) => req<CanvasStatus>(ep, '/api/v1/canvas/status');
export const triggerCanvasSync = (ep: CoreEndpoint, body: { mode: 'demo' | 'real'; base_url?: string }) =>
  req<CanvasSyncReport>(ep, '/api/v1/canvas/sync', { method: 'POST', body: JSON.stringify(body) });

// AgentOps Traces & Evals
export const listAgentTraces = (ep: CoreEndpoint, agentType = '') =>
  req<{ runs?: AgentRun[] | null }>(ep, `/api/v1/agent/traces${agentType ? `?agent_type=${encodeURIComponent(agentType)}` : ''}`).then(r => r.runs ?? []);
export const fetchAgentTraceDetail = (ep: CoreEndpoint, runId: string) =>
  req<{ run: AgentRun; spans: AgentSpan[] }>(ep, `/api/v1/agent/traces/${runId}`);
export const listEvalRuns = (ep: CoreEndpoint) =>
  req<{ runs?: EvalRun[] | null }>(ep, '/api/v1/evals/runs').then(r => r.runs ?? []);
export const triggerEvalRun = (ep: CoreEndpoint, body: { mode: 'offline' | 'workflow' | 'live_judge'; label: string; skill_id: string }) =>
  req<EvalRun>(ep, '/api/v1/evals/run', { method: 'POST', body: JSON.stringify(body) });
export const compareEvalRuns = (ep: CoreEndpoint, runA: string, runB: string) =>
  req<EvalComparison>(ep, `/api/v1/evals/compare?run_a=${encodeURIComponent(runA)}&run_b=${encodeURIComponent(runB)}`);

// Cross-Course Shared Knowledge & Study ROI
export interface CrossCourseMember {
  id: string;
  course_id: string;
  course_code: string;
  course_title: string;
  local_name: string;
  exam_weight: number;
  mastery_score: number;
  mastery_status: string;
  due_for_review: boolean;
  retrievability: number;
  similarity: number;
}

export interface CrossCourseTransferHint {
  source_course_id: string;
  source_course_code: string;
  source_topic: string;
  target_course_id: string;
  target_course_code: string;
  target_topic: string;
  created_at: string;
}

export interface SharedCourseCluster {
  id: string;
  canonical_name: string;
  essence_zh: string;
  bridge_type: string;
  course_count: number;
  roi_score: number;
  total_exam_weight: number;
  unlock_count: number;
  transfer_ready: boolean;
  notation_map: Array<{ course_code: string; local_term: string; perspective_zh: string }>;
  transfer_tip_zh: string;
  members: CrossCourseMember[];
  transfer_hints?: CrossCourseTransferHint[];
  updated_at: string;
}

export const analyzeCrossCourseROI = (ep: CoreEndpoint, courseIds: string[] = []) =>
  req<{
    clusters: SharedCourseCluster[];
    transfer_shortcuts: SharedCourseCluster[];
    persisted: boolean;
    scanned_courses: number;
    scanned_concepts: number;
    used_semantic_vectors: boolean;
    degraded?: boolean;
    degraded_reason?: string;
  }>(ep, '/api/v1/cross-course/analyze', { method: 'POST', body: JSON.stringify({ course_ids: courseIds }) });

export const listCrossCourseClusters = (ep: CoreEndpoint) =>
  req<{ clusters: SharedCourseCluster[]; transfer_shortcuts: SharedCourseCluster[] }>(ep, '/api/v1/cross-course/clusters');

export const applyCrossCourseBridge = (
  ep: CoreEndpoint,
  clusterId: string,
  body: { action: 'soft_sync'; primary_course_id: string } | { action: 'start_tutor'; primary_course_id?: string },
) =>
  req<{ note_zh?: string; session?: TutorSession; transfer_hints?: CrossCourseTransferHint[]; created_count?: number }>(ep, `/api/v1/cross-course/clusters/${clusterId}/study-bridge`, {
    method: 'POST',
    body: JSON.stringify(body),
  });

// Bounded Eval-Gated RSI Self-Improvement
export interface RSISignal {
  kind: string;
  scope: string;
  summary_zh: string;
  detail: string;
  severity: number;
}

export interface RSICandidate {
  id: string;
  generation: number;
  hypothesis_zh: string;
  patch_diff: string;
  score_before: number;
  score_after: number;
  safety_passed: boolean;
  decision: string;
  decision_reason: string;
  eval_run_id?: string;
}

export interface RSICycle {
  id: string;
  target_type: string;
  target_id: string;
  mode: string;
  max_generations: number;
  generations_run: number;
  baseline_score: number;
  best_score: number;
  status: string;
  can_rollback?: boolean;
  summary_zh: string;
  cost_usd: number;
  budget_cap_usd: number;
  candidates: RSICandidate[];
  created_at: string;
}

export interface RSILearnedRule {
  id: string;
  rule_type: string;
  scope_key: string;
  version: number;
  active: boolean;
  title: string;
  source_cycle_id: string;
  created_at: string;
}

export const fetchRSISignals = (ep: CoreEndpoint) =>
  req<{ signals?: RSISignal[] | null }>(ep, '/api/v1/rsi/signals').then(r => r.signals ?? []);
export const triggerRSIEvolve = (
  ep: CoreEndpoint,
  body: {
    target_type: 'skill' | 'bilingual_rule' | 'codeact_macro';
    target_id: string;
    mode: 'offline' | 'live';
    max_generations: number;
    budget_cap_usd?: number;
    auto_promote_low_risk?: boolean;
  },
) => req<RSICycle>(ep, '/api/v1/rsi/evolve', { method: 'POST', body: JSON.stringify(body) });
export const listRSICycles = (ep: CoreEndpoint) =>
  req<{ cycles?: RSICycle[] | null }>(ep, '/api/v1/rsi/cycles').then(r => r.cycles ?? []);
export const promoteRSICycle = (ep: CoreEndpoint, id: string) =>
  req<{ cycle: RSICycle; rule: RSILearnedRule }>(ep, `/api/v1/rsi/cycles/${id}/promote`, { method: 'POST' });
export const rollbackRSICycle = (ep: CoreEndpoint, id: string) =>
  req<{ cycle: RSICycle }>(ep, `/api/v1/rsi/cycles/${id}/rollback`, { method: 'POST' });
export const listRSIRules = (ep: CoreEndpoint) =>
  req<{ rules?: RSILearnedRule[] | null }>(ep, '/api/v1/rsi/rules').then(r => r.rules ?? []);
