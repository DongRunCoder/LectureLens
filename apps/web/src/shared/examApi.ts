import type { AsyncJobAccepted } from './api';
import type { CoreEndpoint } from './desktop';
import type { DocumentItem } from './reviewApi';

export interface ExamItem {
  id: string;
  course_id: string;
  document_id: string;
  doc_type?: string;
  question_no: string;
  topic_tags: string[];
  question_type: string;
  weight_score: number;
  extracted_stem: string;
  source_ref: string;
}

export interface HeatmapTopic {
  topic: string;
  exam_weight: number;
  past_exam_hits: number;
  homework_hits: number;
  lecture_cue_hits: number;
  confused_hits: number;
  mastery_score: number;
  mastery_status: 'weak' | 'learning' | 'mastered';
  manual_override: '' | 'force_mastered' | 'force_weak';
  adaptive_priority: number;
  action_tag: 'focus_now' | 'reinforce' | 'mastered_skip';
  attempts: number;
  wrong_count: number;
  consecutive_correct: number;
  due_for_review?: boolean;
  error_patterns: string[];
  source_refs: string[];
}

export interface ProfessorProfile {
  style_summary_zh: string;
  type_breakdown: Record<string, number>;
  top_focus_topics: string[];
  advice_zh: string;
  generated_ai: boolean;
  degraded?: boolean;
  degraded_reason?: string;
}

export interface HeatmapReport {
  topics: HeatmapTopic[];
  professor_profile: ProfessorProfile;
  degraded?: boolean;
  degraded_reason?: string;
  mastered_count: number;
  weak_count: number;
  learning_count: number;
}

export interface MockQuestion {
  id: string;
  question_no: string;
  question_type: string;
  topic_tags: string[];
  difficulty: string;
  prompt_en: string;
  prompt_zh: string;
  options?: string[];
  glossary_hints?: string[];
  targeted_pitfall?: string;
  source_refs: string[];
}

export interface MockFormatOptions {
  multiple_choice?: number;
  true_false?: number;
  long_question?: number;
  mixed_final?: boolean;
}

export interface MockRubric {
  question_id: string;
  answer_summary: string;
  steps_bilingual: string[];
  exact_final_answer?: boolean;
  common_mistakes: string[];
}

export interface MockVariant {
  source_question_id: string;
  question: MockQuestion;
  rubric: MockRubric;
  generated_ai: boolean;
  degraded?: boolean;
  degraded_reason?: string;
}

export interface PracticeAttempt {
  id: string;
  course_id: string;
  mock_exam_id: string;
  question_id: string;
  topic_tags: string[];
  user_answer: string;
  grading_mode: 'self' | 'ai';
  outcome: 'mastered' | 'partial' | 'wrong';
  score: number;
  error_pattern: string;
  ai_feedback: string;
  grading_basis?: 'self' | 'rubric' | 'rubric_codeact' | 'exact_codeact' | 'tolerance_codeact' | 'rubric_only';
  needs_review?: boolean;
  codeact_status?: 'matched' | 'mismatched' | 'unavailable' | 'not_applicable';
  created_at: string;
}

export interface MockExamView {
  id: string;
  course_id: string;
  title: string;
  mode: 'weakness_sprint' | 'full_mock';
  generated_ai?: boolean;
  skipped_mastered_topics: string[];
  targeted_weak_topics: string[];
  questions: MockQuestion[];
  rubric: MockRubric[];
  attempts: PracticeAttempt[];
  variants?: MockVariant[];
  created_at: string;
}

export interface ExamDashboard {
  documents: DocumentItem[];
  exam_items: ExamItem[];
  heatmap: HeatmapReport;
  mock_exams: MockExamView[];
}

export class ExamReviewRequired extends Error {
  constructor(readonly review: Pick<PracticeAttempt, 'grading_basis' | 'codeact_status'> & {
    code: 'ai_grade_exact_unverified'; needs_review: true; rubric_feedback: string; message: string;
  }) { super(review.message); }
}

async function examReq<T>(ep: CoreEndpoint, path: string, init: RequestInit = {}): Promise<T> {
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
    if (data?.error?.code === 'ai_grade_exact_unverified' && data.error.needs_review)
      throw new ExamReviewRequired(data.error);
    throw new Error(data?.error?.message ?? `请求失败（HTTP ${res.status}）`);
  }
  return data as T;
}

export const fetchExamDashboard = (ep: CoreEndpoint, courseId: string) =>
  examReq<ExamDashboard>(ep, `/api/v1/courses/${courseId}/exam/dashboard`);

export const analyzeCourseExam = (ep: CoreEndpoint, courseId: string) =>
  examReq<HeatmapReport>(ep, `/api/v1/courses/${courseId}/exam/analyze`, { method: 'POST' });

export const generateMockExam = (
  ep: CoreEndpoint,
  courseId: string,
  body: { title?: string; mode: 'weakness_sprint' | 'full_mock'; question_count: number; format?: MockFormatOptions },
) => examReq<MockExamView>(ep, `/api/v1/courses/${courseId}/exam/mock`, { method: 'POST', body: JSON.stringify(body) });

export const queueMockExam = (
  ep: CoreEndpoint, courseId: string,
  body: Parameters<typeof generateMockExam>[2] & { request_id?: string },
) => examReq<AsyncJobAccepted>(ep, '/api/v1/courses/' + encodeURIComponent(courseId) + '/exam/mock',
  { method: 'POST', body: JSON.stringify(body), headers: { Prefer: 'respond-async' } });

export const submitMockAttempt = (
  ep: CoreEndpoint,
  mockExamId: string,
  body: {
    course_id: string;
    question_id: string;
    grading_mode: 'self' | 'ai';
    outcome?: 'mastered' | 'partial' | 'wrong';
    user_answer?: string;
    error_pattern?: string;
  },
) => examReq<{ attempt: PracticeAttempt; heatmap: HeatmapReport }>(ep, `/api/v1/mock-exams/${mockExamId}/submit`, {
  method: 'POST',
  body: JSON.stringify(body),
});

export const generateVariantDrill = (ep: CoreEndpoint, courseId: string, mockExamId: string, questionId: string, errorPattern = '') =>
  examReq<MockVariant>(ep, `/api/v1/mock-exams/${mockExamId}/variant`, {
    method: 'POST',
    body: JSON.stringify({ course_id: courseId, question_id: questionId, error_pattern: errorPattern }),
  });

export const patchTopicMastery = (
  ep: CoreEndpoint,
  courseId: string,
  topic: string,
  action: 'force_mastered' | 'force_weak' | 'reset',
) => examReq<{ heatmap: HeatmapReport }>(ep, `/api/v1/courses/${courseId}/mastery`, {
  method: 'PATCH',
  body: JSON.stringify({ topic, action }),
});

export interface ExamExtraction {
  extracted_count: number;
  items: ExamItem[];
  heatmap: HeatmapReport;
  extraction_source?: DocumentItem['extraction_source'];
  degraded?: boolean;
  degraded_reason?: string;
}

export const extractDocumentExamItems = (ep: CoreEndpoint, courseId: string, documentId: string) =>
  examReq<ExamExtraction>(ep, '/api/v1/courses/' + encodeURIComponent(courseId) +
    '/exam/extract/' + encodeURIComponent(documentId), { method: 'POST' });
