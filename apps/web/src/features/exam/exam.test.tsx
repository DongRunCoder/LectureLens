import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { ExamView } from './ExamView';

describe('Phase 2b Adaptive Mastery Heatmap & Self-Evolving Mock Exam UI', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('shows 4D heatmap, allows manual override, generates weakness sprint skipping mastered topics, and evolves on feedback', async () => {
    let bayesStatus: 'learning' | 'mastered' = 'learning';
    const mockExams: Array<Record<string, unknown>> = [];

    const makeHeatmap = () => ({
      topics: [
        {
          topic: 'Markov Chains',
          exam_weight: 100,
          past_exam_hits: 2,
          homework_hits: 1,
          lecture_cue_hits: 1,
          confused_hits: 1,
          mastery_score: 0.3,
          mastery_status: 'weak',
          manual_override: '',
          adaptive_priority: 95,
          action_tag: 'focus_now',
          attempts: 1,
          wrong_count: 1,
          consecutive_correct: 0,
          error_patterns: ['忘记概率和为 1'],
          source_refs: ['2025 Final · Q2'],
        },
        {
          topic: 'Bayes Theorem',
          exam_weight: 80,
          past_exam_hits: 1,
          homework_hits: 1,
          lecture_cue_hits: 0,
          confused_hits: 0,
          mastery_score: bayesStatus === 'mastered' ? 0.92 : 0.55,
          mastery_status: bayesStatus,
          manual_override: bayesStatus === 'mastered' ? 'force_mastered' : '',
          adaptive_priority: bayesStatus === 'mastered' ? 12 : 52,
          action_tag: bayesStatus === 'mastered' ? 'mastered_skip' : 'reinforce',
          attempts: 2,
          wrong_count: 0,
          consecutive_correct: 2,
          error_patterns: [],
          source_refs: ['2025 Final · Q1'],
        },
      ],
      professor_profile: {
        style_summary_zh: '教授偏好推导证明与马尔可夫链稳态计算。',
        type_breakdown: { proof: 1, calculation: 1 },
        top_focus_topics: ['Markov Chains'],
        advice_zh: '已掌握 Bayes Theorem，重点攻克 Markov Chains。',
        generated_ai: true,
      },
      mastered_count: bayesStatus === 'mastered' ? 1 : 0,
      weak_count: 1,
      learning_count: bayesStatus === 'mastered' ? 0 : 1,
    });

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      const ok = (body: unknown, status = 200) =>
        new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.endsWith('/api/v1/courses')) {
        return ok({ courses: [{ id: 'c1', code: 'STAT 110', title: 'Probability', term: '2026 Fall', lecture_count: 1, created_at: '', updated_at: '' }] });
      }
      if (url.endsWith('/api/v1/courses/c1/exam/dashboard')) {
        return ok({ documents: [], exam_items: [], heatmap: makeHeatmap(), mock_exams: mockExams });
      }
      if (url.endsWith('/api/v1/courses/c1/mastery') && method === 'PATCH') {
        bayesStatus = 'mastered';
        return ok({ heatmap: makeHeatmap() });
      }
      if (url.endsWith('/api/v1/courses/c1/exam/mock') && method === 'POST') {
        const created = {
          id: 'm1',
          course_id: 'c1',
          title: '薄弱项靶向冲刺卷',
          mode: 'weakness_sprint',
          skipped_mastered_topics: ['Bayes Theorem'],
          targeted_weak_topics: ['Markov Chains'],
          questions: [
            {
              id: 'q1',
              question_no: 'Q1',
              question_type: 'proof',
              topic_tags: ['Markov Chains'],
              difficulty: 'medium',
              prompt_en: 'Find the stationary distribution of transition matrix P.',
              prompt_zh: '求状态转移矩阵 P 的平稳分布。',
              targeted_pitfall: '针对历史易错点：忘记概率和为 1',
              source_refs: ['2025 Final · Q2'],
            },
          ],
          rubric: [{ question_id: 'q1', answer_summary: '解 πP = π 且 Σπ_i = 1', steps_bilingual: ['Step 1: 列出稳态方程'], common_mistakes: ['漏掉归一化方程'] }],
          attempts: [],
          created_at: '',
        };
        mockExams.unshift(created);
        return ok(created, 201);
      }
      if (url.endsWith('/api/v1/mock-exams/m1/submit') && method === 'POST') {
        return ok({
          attempt: {
            id: 'a1', course_id: 'c1', mock_exam_id: 'm1', question_id: 'q1',
            topic_tags: ['Markov Chains'], user_answer: '', grading_mode: 'self',
            outcome: 'wrong', score: 20, error_pattern: '归一化漏算', ai_feedback: '', created_at: '',
          },
          heatmap: makeHeatmap(),
        });
      }
      if (url.endsWith('/api/v1/mock-exams/m1/variant') && method === 'POST') {
        return ok({
          question: {
            id: 'q1-variant', question_no: 'Q1 变式', question_type: 'proof', topic_tags: ['Markov Chains'],
            difficulty: 'medium', prompt_en: 'Variant stationary distribution check.', prompt_zh: '变式稳态检验。', source_refs: ['2025 Final · Q2'],
          },
          rubric: { question_id: 'q1-variant', answer_summary: '验证 Σπ_i=1', steps_bilingual: [], common_mistakes: [] },
        });
      }
      return ok({});
    });

    render(<ExamView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);

    await waitFor(() => {
      expect(screen.getByText('Markov Chains')).toBeInTheDocument();
      expect(screen.getByText('Bayes Theorem')).toBeInTheDocument();
    });

    const masterBtns = screen.getAllByRole('button', { name: '标已掌握' });
    await userEvent.click(masterBtns[1]);
    expect(await screen.findByText('✅ 已掌握·自动免重')).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: /生成自进化预测卷/ }));
    expect(await screen.findByText(/已自动跳过 1 个已掌握考点（Bayes Theorem）/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: '❌ 不会/做错' }));
    expect(await screen.findByRole('button', { name: /生成同考点错题变式巩固/ })).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: /生成同考点错题变式巩固/ }));
    expect(await screen.findByText('Variant stationary distribution check.')).toBeInTheDocument();
  });
});
