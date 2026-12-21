import type { CoreEndpoint } from '../shared/desktop';
import type { AgentRun, AgentSpan, EvalComparison, EvalRun } from '../shared/agentApi';
import { consumeSSEStream } from '../shared/sse';
import type { ContextBudget } from './streamingApi';

async function p3Req<T>(ep: CoreEndpoint, path: string, init: RequestInit = {}): Promise<T> {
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
    const err = new Error(data?.error?.message ?? `请求失败（HTTP ${res.status}）`) as Error & {
      status?: number;
      code?: string;
      comparison?: EvalComparison;
    };
    err.status = res.status;
    err.code = data?.error?.code;
    err.comparison = data?.comparison;
    throw err;
  }
  return data as T;
}

// 1. Context Engineering Trace Detail & OTel Export
export interface TraceCallRecord {
  feature: string;
  context_budget: ContextBudget;
  cache_hit_ratio: number;
  provider_route: { provider: string; model: string; success: boolean };
  prompt_tokens: number;
}

export interface AgentRunV3 extends AgentRun {
  cache_hit_ratio?: number;
}

export interface TraceDetailV3 {
  run: AgentRunV3;
  spans: AgentSpan[];
  calls?: TraceCallRecord[];
}

export const fetchTraceDetailV3 = (ep: CoreEndpoint, runId: string) =>
  p3Req<TraceDetailV3>(ep, `/api/v1/agent/traces/${encodeURIComponent(runId)}`);

export async function downloadOtelJson(ep: CoreEndpoint, kind: 'trace' | 'eval', runId: string): Promise<string> {
  const path = kind === 'trace'
    ? `/api/v1/agent/traces/${encodeURIComponent(runId)}/otel`
    : `/api/v1/evals/runs/${encodeURIComponent(runId)}/otel`;
  const res = await fetch(`${ep.baseUrl}${path}`, {
    headers: { Authorization: `Bearer ${ep.token}` },
  });
  if (!res.ok) throw new Error(`导出 OTel JSON 失败（HTTP ${res.status}）`);
  return res.text();
}

// 2. Durable Exam Sprint Workflow + HITL
export interface WorkflowPlan {
  focus_topics: string[];
  question_types?: Record<string, number>;
  difficulty?: string;
  notes?: string;
  question_count?: number;
  days?: number;
}

export interface WorkflowStartRequest extends WorkflowPlan {
  course_id: string;
  max_cost_usd?: number;
  max_llm_calls?: number;
}

export interface WorkflowStep {
  id: string;
  step: string;
  question_index: number;
  attempt: number;
  input_summary: string;
  output: unknown;
  latency_ms: number;
  tokens: number;
  cost_usd: number;
  trace_id?: string;
}

export interface WorkflowRunSummary {
  run_id: string;
  status: string;
  course_id: string;
}

export interface WorkflowRun {
  run_id: string;
  course_id: string;
  status:
    | 'running'
    | 'waiting_approval'
    | 'paused_recovered'
    | 'paused'
    | 'completed'
    | 'partial'
    | 'verification_failed'
    | 'budget_exhausted'
    | string;
  plan?: WorkflowPlan;
  approval?: WorkflowPlan;
  max_cost_usd: number;
  max_llm_calls: number;
  cost_usd: number;
  llm_calls: number;
  exam_id?: string;
  reason?: string;
  steps: WorkflowStep[];
}

export const startExamSprint = (ep: CoreEndpoint, body: WorkflowStartRequest) =>
  p3Req<{ run_id: string }>(ep, '/api/v1/workflows/exam-sprint', { method: 'POST', body: JSON.stringify(body) });

export const listWorkflowRuns = (ep: CoreEndpoint, courseId = '') =>
  p3Req<{ runs: WorkflowRunSummary[] }>(ep, `/api/v1/workflows${courseId ? `?course_id=${encodeURIComponent(courseId)}` : ''}`).then(r => r.runs ?? []);

export const fetchWorkflowRun = (ep: CoreEndpoint, runId: string) =>
  p3Req<WorkflowRun>(ep, `/api/v1/workflows/${encodeURIComponent(runId)}`);

export const approveWorkflowRun = (ep: CoreEndpoint, runId: string, plan: Partial<WorkflowPlan>) =>
  p3Req<{ run_id: string }>(ep, `/api/v1/workflows/${encodeURIComponent(runId)}/approve`, {
    method: 'POST',
    body: JSON.stringify(plan),
  });

export const resumeWorkflowRun = (ep: CoreEndpoint, runId: string) =>
  p3Req<{ run_id: string }>(ep, `/api/v1/workflows/${encodeURIComponent(runId)}/resume`, { method: 'POST' });

export function subscribeWorkflowStream(
  ep: CoreEndpoint,
  runId: string,
  handlers: {
    onStep?: (step: WorkflowStep) => void;
    onSnapshot?: (status: string, run: WorkflowRun) => void;
    onError?: (err: Error) => void;
  },
  lastEventId?: string,
): () => void {
  const controller = new AbortController();
  void consumeSSEStream(ep, `/api/v1/workflows/${encodeURIComponent(runId)}/stream`, {
    method: 'GET',
    lastEventId,
    signal: controller.signal,
    onFrame: frame => {
      try {
        const parsed = JSON.parse(frame.data);
        if (frame.event === 'step') {
          handlers.onStep?.(parsed as WorkflowStep);
        } else if (frame.event !== 'meta' && frame.event !== 'error') {
          handlers.onSnapshot?.(frame.event, parsed as WorkflowRun);
        }
      } catch {
        // Ignore malformed frame
      }
    },
  }).catch(err => {
    if (!controller.signal.aborted) {
      handlers.onError?.(err instanceof Error ? err : new Error('工作流事件流断开'));
    }
  });
  return () => controller.abort();
}

// 3. Golden Eval Dataset & Trajectory Comparison
export interface GoldenCase {
  id: string;
  course_id: string;
  skill_id: string;
  source_kind: string;
  source_id: string;
  input_context: unknown;
  expected_citations: string[];
  expected_tool_calls: string[];
  expected_scalar_or_rubric: unknown;
  created_at: string;
}

export interface GoldenCaseInput {
  course_id?: string;
  skill_id?: string;
  trace_run_id?: string;
  message_id?: string;
  segment_id?: string;
  attempt_id?: string;
  input_context?: string;
  expected_citations?: string[];
  expected_tool_calls?: string[];
  expected_scalar_or_rubric?: unknown;
}

export interface EvalChangeItem {
  case_id: string;
  change: string;
  regression: boolean;
}

export interface EvalTrajectoryScores {
  avg_tokens?: number;
  cache_hit_ratio?: number;
  p95_ms?: number;
  avg_cost_usd?: number;
}

export interface EvalRunV3 extends EvalRun {
  trajectory_scores?: EvalTrajectoryScores;
}

export interface EvalComparisonV3 extends EvalComparison {
  run_a: EvalRunV3;
  run_b: EvalRunV3;
  changes?: EvalChangeItem[];
}

export const createGoldenCase = (ep: CoreEndpoint, body: GoldenCaseInput) =>
  p3Req<GoldenCase>(ep, '/api/v1/evals/golden', { method: 'POST', body: JSON.stringify(body) });

export const listGoldenCases = (ep: CoreEndpoint, filter: { courseId?: string; skillId?: string } = {}) => {
  const qs = new URLSearchParams();
  if (filter.courseId) qs.set('course_id', filter.courseId);
  if (filter.skillId) qs.set('skill_id', filter.skillId);
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return p3Req<{ cases: GoldenCase[] }>(ep, `/api/v1/evals/golden${suffix}`).then(r => r.cases ?? []);
};

export const deleteGoldenCase = (ep: CoreEndpoint, id: string) =>
  p3Req<{ deleted: boolean }>(ep, `/api/v1/evals/golden/${encodeURIComponent(id)}`, { method: 'DELETE' });

export const runGoldenEval = (ep: CoreEndpoint, skillId: string, label = 'golden-eval') =>
  p3Req<EvalRunV3>(ep, '/api/v1/evals/run', {
    method: 'POST',
    body: JSON.stringify({ mode: 'golden', skill_id: skillId, label }),
  });

export const runGoldenAB = (ep: CoreEndpoint, cycleId: string, label = 'golden-ab') =>
  p3Req<EvalComparisonV3>(ep, '/api/v1/evals/run', {
    method: 'POST',
    body: JSON.stringify({ mode: 'golden_ab', cycle_id: cycleId, label }),
  });

// 4. RSI Accent Candidates
export interface AccentCandidate {
  id: string;
  course_id: string;
  original: string;
  correction: string;
  frequency: number;
  confidence: number;
  context: string;
  status: string;
  revision: number;
}

export const listAccentCandidates = (ep: CoreEndpoint, courseId = '') =>
  p3Req<{ candidates: AccentCandidate[] }>(
    ep,
    `/api/v1/rsi/accent-candidates${courseId ? `?course_id=${encodeURIComponent(courseId)}` : ''}`,
  ).then(r => r.candidates ?? []);

export const applyAccentCandidate = (ep: CoreEndpoint, id: string, revision: number) =>
  p3Req<{ ok: boolean }>(ep, `/api/v1/rsi/accent-candidates/${encodeURIComponent(id)}/apply`, {
    method: 'POST',
    body: JSON.stringify({ revision }),
  });

export const rollbackAccentCandidate = (ep: CoreEndpoint, id: string, revision: number, restoreRevision = 0) =>
  p3Req<{ ok: boolean }>(ep, `/api/v1/rsi/accent-candidates/${encodeURIComponent(id)}/rollback`, {
    method: 'POST',
    body: JSON.stringify({ revision, restore_revision: restoreRevision }),
  });
