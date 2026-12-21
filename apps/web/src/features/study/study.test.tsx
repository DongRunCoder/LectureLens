import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { StudyHubView } from './StudyHubView';
import { ReviewSnapshots } from './SnapshotTimeline';

describe('Phase 3 Study Hub (Pre-class Prep, FTS5 QA, Email Draft, Cheat Sheet)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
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
    expect(screen.getByText('何时矩阵可对角化？')).toBeInTheDocument();

    await userEvent.type(screen.getByLabelText('输入课程检索问题'), 'diagonalization');
    await userEvent.click(screen.getByRole('button', { name: /溯源提问/ }));
    await userEvent.click(await screen.findByText('[Slide 4 · Week7.pdf]'));
    expect(screen.getByText('A = PDP^-1')).toBeVisible();

    await userEvent.click(screen.getByRole('button', { name: /一键起草/ }));
    expect(await screen.findByText(/Dear Professor, could you clarify/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: /生成一页纸 Cheat Sheet/ }));
    expect(await screen.findByText(/MATH 210 Cheat Sheet/)).toBeInTheDocument();
  });

  it('uses only the current course document after another course responds late', async () => {
    const response = (body: unknown) => new Response(JSON.stringify(body));
    const slide = (id: string) => ({ id: `slides-${id}`, course_id: id, doc_type: 'slides', title: `Deck ${id}`, page_count: 1, parse_status: 'ready' });
    let replyCourseA!: (res: Response) => void;
    const courseA = new Promise<Response>(resolve => { replyCourseA = resolve; });
    const writes: Array<{ path: string; doc: string }> = [];
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      if (path === '/api/v1/courses') return response({ courses: ['a', 'b'].map(id => ({ id, code: id, title: id })) });
      if (path === '/api/v1/courses/a/documents') return courseA;
      if (path === '/api/v1/courses/b/documents') return response({ documents: [slide('a'), slide('b')] });
      if (path.endsWith('/preclass-prep')) {
        const doc = JSON.parse(String(init?.body)).document_id;
        writes.push({ path, doc });
        return response({ document_id: doc, overview_zh: 'B 导读', core_concepts: [], watch_questions: [], injected_terms: [] });
      }
      throw new Error(`Unexpected request ${path}`);
    });

    const user = userEvent.setup();
    render(<StudyHubView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);
    await waitFor(() => expect(fetch.mock.calls.some(([url]) => String(url).includes('/courses/a/documents'))).toBe(true));
    await user.selectOptions(screen.getByLabelText('选择工具箱课程'), 'b');
    expect(await screen.findByRole('option', { name: /Deck b/ })).toBeInTheDocument();
    await act(async () => replyCourseA(response({ documents: [slide('a')] })));
    expect(screen.queryByRole('option', { name: /Deck a/ })).toBeNull();
    await user.click(screen.getByRole('button', { name: /生成导读并注入热词/ }));
    expect(await screen.findByText('B 导读')).toBeInTheDocument();
    expect(writes).toEqual([{ path: '/api/v1/courses/b/preclass-prep', doc: 'slides-b' }]);
  });

  it('loads the original board image with the local token and releases it on lecture switch', async () => {
    const createObjectURL = vi.fn(() => 'blob:fixture-board');
    const revokeObjectURL = vi.fn();
    vi.stubGlobal('URL', class extends URL {
      static createObjectURL = createObjectURL;
      static revokeObjectURL = revokeObjectURL;
    });
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      expect(init?.headers).toMatchObject({ Authorization: 'Bearer fixture-token' });
      if (path === '/api/v1/lectures/a/snapshots') {
        return new Response(JSON.stringify({ snapshots: [{ id: 'snap-a', lecture_id: 'a', timestamp_ms: 12000, parse_source: 'saved_only' }] }));
      }
      if (path === '/api/v1/lectures/a/snapshots/snap-a/image') {
        return new Response(new Uint8Array([137, 80, 78, 71]), { headers: { 'content-type': 'image/png' } });
      }
      return new Response(JSON.stringify({ snapshots: [] }));
    });
    const endpoint = { baseUrl: 'http://127.0.0.1:41234', token: 'fixture-token' };
    const view = render(<ReviewSnapshots key="a" endpoint={endpoint} lectureId="a" />);
    const button = await screen.findByRole('button', { name: '查看板书原图' });
    expect(fetch).toHaveBeenCalledTimes(1);
    await userEvent.click(button);
    expect(await screen.findByRole('img', { name: '00:12 的板书原图' })).toHaveAttribute('src', 'blob:fixture-board');
    view.rerender(<ReviewSnapshots key="b" endpoint={endpoint} lectureId="b" />);
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(3));
    expect(screen.queryByRole('img')).toBeNull();
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:fixture-board');
  });
});
