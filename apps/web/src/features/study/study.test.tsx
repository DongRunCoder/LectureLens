import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { StudyHubView } from './StudyHubView';

describe('Phase 3 Study Hub (Pre-class Prep, FTS5 QA, Email Draft, Cheat Sheet)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('runs pre-class prep, grounded FTS5 QA, professor email draft, and Cheat Sheet export', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      const ok = (body: unknown) =>
        new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });

      if (url.endsWith('/api/v1/courses')) {
        return ok({ courses: [{ id: 'c1', code: 'MATH 210', title: 'Linear Algebra', term: '2026 Fall', lecture_count: 1, created_at: '', updated_at: '' }] });
      }
      if (url.includes('/api/v1/courses/c1/documents')) {
        return ok({ documents: [{ id: 'd1', course_id: 'c1', doc_type: 'slides', title: 'Week7.pdf', year_term: '', page_count: 12, parse_status: 'ready', created_at: '' }] });
      }
      if (url.endsWith('/api/v1/courses/c1/preclass-prep') && method === 'POST') {
        return ok({
          document_id: 'd1',
          overview_zh: '本节课讲解特征多项式与对角化条件。',
          core_concepts: ['Characteristic Polynomial'],
          watch_questions: ['何时矩阵可对角化？'],
          injected_terms: [{ id: 'g1', course_id: 'c1', term_en: 'Diagonalization', term_zh: '对角化', explanation: '', frequency: 1 }],
          generated_ai: true,
        });
      }
      if (url.endsWith('/api/v1/courses/c1/qa') && method === 'POST') {
        return ok({
          question: 'What is diagonalization?',
          answer_zh: '当矩阵有 n 个线性无关的特征向量时可对角化 [Slide 4 · Week7.pdf]。',
          citations: [{ kind: 'slide', citation: '[Slide 4 · Week7.pdf]', title: 'Week7.pdf', snippet: 'A = PDP^-1', page_no: 4 }],
          generated_ai: true,
        });
      }
      if (url.endsWith('/api/v1/courses/c1/email-draft') && method === 'POST') {
        return ok({
          mode: 'email',
          subject: '[MATH 210] Question on diagonalization multiplicity',
          body_en: 'Dear Professor, could you clarify geometric vs algebraic multiplicity?',
          notes_zh: '已按北美教授习惯精简篇幅。',
          source_count: 1,
          generated_ai: true,
        });
      }
      if (url.endsWith('/api/v1/courses/c1/export/cheatsheet')) {
        return ok({ markdown: '# MATH 210 Cheat Sheet\n- Diagonalization 避坑清单' });
      }
      return ok({});
    });

    render(<StudyHubView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);

    await waitFor(() => expect(screen.getByText(/Week7\.pdf/)).toBeInTheDocument());

    await userEvent.click(screen.getByRole('button', { name: /生成导读并注入热词/ }));
    expect(await screen.findByText('本节课讲解特征多项式与对角化条件。')).toBeInTheDocument();
    expect(screen.getByText('Diagonalization · 对角化')).toBeInTheDocument();

    await userEvent.type(screen.getByLabelText('输入课程检索问题'), 'diagonalization');
    await userEvent.click(screen.getByRole('button', { name: /溯源提问/ }));
    expect(await screen.findByText('[Slide 4 · Week7.pdf]')).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: /一键起草/ }));
    expect(await screen.findByText(/Dear Professor, could you clarify/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: /生成一页纸 Cheat Sheet/ }));
    expect(await screen.findByText(/MATH 210 Cheat Sheet/)).toBeInTheDocument();
  });
});
