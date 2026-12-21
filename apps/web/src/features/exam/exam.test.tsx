import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { ExamView } from './ExamView';
import type { MockVariant, PracticeAttempt } from '../../shared/examApi';

describe('Phase 2b Adaptive Mastery Heatmap & Self-Evolving Mock Exam UI', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('shows review due separately from fresh mastery and evolves on feedback', async () => {
    let bayesStatus: 'learning' | 'mastered' = 'learning';
    const mockExams: Array<Record<string, unknown>> = [];
    const attempts: PracticeAttempt[] = [];
    let variant: MockVariant | undefined;
    const submissions: Array<Record<string, string>> = [];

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
        {
          topic: 'Conditional expectation',
          exam_weight: 70,
          past_exam_hits: 1,
          homework_hits: 0,
          lecture_cue_hits: 0,
          confused_hits: 0,
          mastery_score: 0.92,
          mastery_status: 'mastered',
          manual_override: '',
          adaptive_priority: 35,
          action_tag: 'reinforce',
          attempts: 2,
          wrong_count: 0,
          consecutive_correct: 2,
          due_for_review: true,
          error_patterns: [],
          source_refs: ['2025 Final · Q3'],
        },
      ],
      professor_profile: {
        style_summary_zh: '教授偏好推导证明与马尔可夫链稳态计算。',
        type_breakdown: { proof: 1, calculation: 1 },
        top_focus_topics: ['Markov Chains'],
        advice_zh: '已掌握 Bayes Theorem，重点攻克 Markov Chains。',
        generated_ai: true,
      },
      mastered_count: bayesStatus === 'mastered' ? 2 : 1,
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
        return ok({
          documents: [], exam_items: [], heatmap: makeHeatmap(),
          mock_exams: mockExams.map(exam => ({ ...exam, attempts, variants: variant ? [variant] : [] })),
        });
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
          generated_ai: false,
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
        const body = JSON.parse(String(init?.body));
        submissions.push(body);
        const ai = body.grading_mode === 'ai';
        const attempt: PracticeAttempt = {
          id: `a${attempts.length + 1}`, course_id: 'c1', mock_exam_id: 'm1', question_id: body.question_id,
          topic_tags: ['Markov Chains'], user_answer: body.user_answer, grading_mode: body.grading_mode,
          outcome: ai ? 'mastered' : body.outcome, score: ai ? 95 : body.outcome === 'partial' ? 60 : 20,
          error_pattern: ai ? '' : '归一化漏算', ai_feedback: ai ? '变式计算和归一化均正确' : '', created_at: '',
          codeact_status: ai ? 'not_applicable' : undefined,
        };
        attempts.unshift(attempt);
        return ok({ attempt, heatmap: makeHeatmap() });
      }
      if (url.endsWith('/api/v1/mock-exams/m1/variant') && method === 'POST') {
        variant = {
          source_question_id: 'q1',
          generated_ai: true,
          question: {
            id: 'q1-variant', question_no: 'Q1 变式', question_type: 'multiple_choice', topic_tags: ['Markov Chains'],
            difficulty: 'medium', prompt_en: 'Variant stationary distribution check.', prompt_zh: '变式稳态检验。', source_refs: ['2025 Final · Q2'],
            options: ['A. (1, 0)', 'B. (0.5, 0.5)', 'C. (0, 1)', 'D. (1, 1)'],
          },
          rubric: { question_id: 'q1-variant', answer_summary: '验证 Σπ_i=1', steps_bilingual: [], common_mistakes: [] },
        };
        return ok(variant);
      }
      return ok({});
    });

    const endpoint = { baseUrl: 'http://127.0.0.1:41234', token: 'tok' };
    const page = render(<ExamView endpoint={endpoint} />);

    await waitFor(() => {
      expect(screen.getByText('Markov Chains')).toBeInTheDocument();
      expect(screen.getByText('Bayes Theorem')).toBeInTheDocument();
    });

    const masterBtns = screen.getAllByRole('button', { name: '标已掌握' });
    await userEvent.click(masterBtns[1]);
    expect(await screen.findByText('✅ 已掌握·自动免重')).toBeInTheDocument();
    expect(screen.getByText('✅ 已掌握 · 到期复习')).toBeInTheDocument();
    expect(screen.getByText('1 个已到复习时间')).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: /生成自进化预测卷/ }));
    expect(await screen.findByRole('status')).toHaveTextContent('已用本地模板生成「薄弱项靶向冲刺卷」');
    expect(await screen.findByText(/已自动跳过 1 个已掌握考点（Bayes Theorem）/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: '❌ 不会/做错' }));
    expect(await screen.findByRole('button', { name: /生成同考点错题变式巩固/ })).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: /生成同考点错题变式巩固/ }));
    expect(await screen.findByText('Variant stationary distribution check.')).toBeInTheDocument();
    const panel = within(screen.getByRole('group', { name: 'Q1 变式' }));
    expect(panel.getByText('B. (0.5, 0.5)')).toBeInTheDocument();
    expect(panel.queryByText('验证 Σπ_i=1')).toBeNull();
    await userEvent.type(panel.getByLabelText('Q1 变式 作答内容'), 'I choose B and checked normalization.');
    await userEvent.click(panel.getByRole('button', { name: '🟡 半懂/蒙对' }));
    expect(await panel.findByText(/60 分 · 一键自评/)).toBeInTheDocument();
    await userEvent.click(panel.getByRole('button', { name: /AI 批改并进化画像/ }));
    expect(await panel.findByText('变式计算和归一化均正确')).toBeInTheDocument();
    expect(panel.getByText(/CodeAct 仅核对可比较的单一数值/)).toBeInTheDocument();
    expect(screen.getByLabelText('Q1 作答内容')).toHaveValue('');
    expect(submissions.slice(1)).toEqual([
      { course_id: 'c1', question_id: 'q1-variant', grading_mode: 'self', outcome: 'partial', user_answer: 'I choose B and checked normalization.', error_pattern: '' },
      { course_id: 'c1', question_id: 'q1-variant', grading_mode: 'ai', user_answer: 'I choose B and checked normalization.', error_pattern: '' },
    ]);
    await userEvent.click(panel.getByRole('button', { name: /展开双语分步评分标准/ }));
    expect(panel.getByText('验证 Σπ_i=1')).toBeInTheDocument();
    page.unmount();
    render(<ExamView endpoint={endpoint} />);
    const restored = within(await screen.findByRole('group', { name: 'Q1 变式' }));
    expect(restored.getByText('变式计算和归一化均正确')).toBeInTheDocument();
    expect(restored.getByText(/CodeAct 仅核对可比较的单一数值/)).toBeInTheDocument();
  });

  it('keeps drafts and delayed grading tied to the original course and exam when question IDs repeat', async () => {
    const response = (body: unknown) => new Response(JSON.stringify(body));
    const heatmap = {
      topics: [], professor_profile: { style_summary_zh: '', type_breakdown: {}, top_focus_topics: [], advice_zh: '' },
      mastered_count: 0, weak_count: 0, learning_count: 0,
    };
    const exam = (courseId: string, id: string) => ({
      id, course_id: courseId, title: `Exam ${id}`, mode: 'full_mock', skipped_mastered_topics: [], targeted_weak_topics: [],
      questions: [{ id: 'q1', question_no: 'Q1', question_type: 'proof', topic_tags: [id], difficulty: 'medium', prompt_en: `Question for ${id}`, prompt_zh: '', source_refs: [] }],
      rubric: [], attempts: [], created_at: '',
    });
    const requests: Array<{ exam: string; course: string; answer: string; mistake: string }> = [];
    let replyFirst!: (res: Response) => void;
    const firstAnswer = new Promise<Response>(resolve => { replyFirst = resolve; });
    let replyCourseB!: (res: Response) => void;
    const courseB = new Promise<Response>(resolve => { replyCourseB = resolve; });
    const graded = (examId: string, courseId: string, feedback: string) => response({
      attempt: { id: `attempt-${examId}`, course_id: courseId, mock_exam_id: examId, question_id: 'q1', topic_tags: [examId],
        user_answer: '', grading_mode: 'self', outcome: 'wrong', score: 20, error_pattern: feedback, ai_feedback: '', created_at: '' },
      heatmap,
    });
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      if (path === '/api/v1/courses') return response({ courses: ['a', 'b'].map(id => ({ id, code: id, title: id })) });
      if (path === '/api/v1/courses/a/exam/dashboard') return response({ documents: [], exam_items: [], heatmap, mock_exams: [exam('a', 'a1'), exam('a', 'a2')] });
      if (path === '/api/v1/courses/b/exam/dashboard') return courseB;
      const submission = path.match(/^\/api\/v1\/mock-exams\/([^/]+)\/submit$/);
      if (!submission) throw new Error(`Unexpected request ${path}`);
      const body = JSON.parse(String(init?.body));
      const examId = submission[1];
      requests.push({ exam: examId, course: body.course_id, answer: body.user_answer, mistake: body.error_pattern });
      return examId === 'a1' ? firstAnswer : graded(examId, body.course_id, `feedback-${examId}`);
    });

    const user = userEvent.setup();
    render(<ExamView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);
    await user.type(await screen.findByLabelText('Q1 作答内容'), 'proof A1');
    await user.type(screen.getByLabelText('Q1 错因备注'), 'mistake A1');
    await user.click(screen.getByRole('button', { name: '❌ 不会/做错' }));
    await user.selectOptions(screen.getByLabelText('选择模拟卷'), 'a2');
    expect(screen.getByLabelText('Q1 作答内容')).toHaveValue('');
    expect(screen.getByLabelText('Q1 错因备注')).toHaveValue('');
    await user.type(screen.getByLabelText('Q1 作答内容'), 'proof A2');
    await user.click(screen.getByRole('button', { name: '❌ 不会/做错' }));
    expect(await screen.findByText(/feedback-a2/)).toBeInTheDocument();
    await act(async () => replyFirst(graded('a1', 'a', 'feedback-a1')));
    expect(screen.queryByText(/feedback-a1/)).toBeNull();
    await user.selectOptions(screen.getByLabelText('选择模拟卷'), 'a1');
    expect(screen.getByLabelText('Q1 作答内容')).toHaveValue('proof A1');
    expect(screen.getByText(/feedback-a1/)).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText('选择备考课程'), 'b');
    expect(screen.queryByLabelText('Q1 作答内容')).toBeNull();
    expect(screen.queryByRole('button', { name: '❌ 不会/做错' })).toBeNull();
    await act(async () => replyCourseB(response({ documents: [], exam_items: [], heatmap, mock_exams: [exam('b', 'b1')] })));
    await user.type(await screen.findByLabelText('Q1 作答内容'), 'proof B');
    await user.click(screen.getByRole('button', { name: '❌ 不会/做错' }));
    expect(await screen.findByText(/feedback-b1/)).toBeInTheDocument();
    expect(requests).toEqual([
      { exam: 'a1', course: 'a', answer: 'proof A1', mistake: 'mistake A1' },
      { exam: 'a2', course: 'a', answer: 'proof A2', mistake: '' },
      { exam: 'b1', course: 'b', answer: 'proof B', mistake: '' },
    ]);
  });
});
