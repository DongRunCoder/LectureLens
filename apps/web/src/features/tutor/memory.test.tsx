import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { TutorGraphView } from './TutorGraphView';

describe('Tutor memory management', () => {
  afterEach(() => vi.restoreAllMocks());

  it('loads later pages without duplicates and saves an explicitly global memory', async () => {
    const response = (body: unknown) => new Response(JSON.stringify(body));
    const memory = (id: string, content: string, course_id = 'a') => ({
      id, course_id, content, category: 'preference', evidence_count: 1, confidence: 0.75,
    });
    const first = memory('m0', 'Earlier lesson note');
    const second = memory('m1', 'Another lesson note');
    const saved = memory('m2', 'Prefer clear diagrams', '');
    const writes: unknown[] = [];
    const offsets: number[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = new URL(String(input));
      if (url.pathname === '/api/v1/courses') return response({ courses: [{ id: 'a', code: 'A', title: 'Course A' }] });
      if (url.pathname === '/api/v1/skills') return response({ skills: [] });
      if (url.pathname.endsWith('/graph')) return response({ nodes: [], edges: [] });
      if (url.pathname.endsWith('/tutor/sessions')) return response({ sessions: [] });
      if (url.pathname.endsWith('/memory') && init?.method === 'POST') {
        writes.push(JSON.parse(String(init.body)));
        return response(saved);
      }
      if (url.pathname.endsWith('/memory')) {
        const offset = Number(url.searchParams.get('offset') ?? 0);
        offsets.push(offset);
        return response({
          memories: offset ? [first, second] : writes.length ? [first, saved] : [first],
          next_offset: offset ? 0 : 20, mastery: [], due_count: 0,
        });
      }
      throw new Error('Unexpected request: ' + url.pathname);
    });

    const user = userEvent.setup();
    render(<TutorGraphView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);
    await screen.findByRole('option', { name: /Course A/ });
    await user.click(screen.getByRole('button', { name: /FSRS 记忆与 CodeAct 沙盒/ }));
    expect(await screen.findByText(/Earlier lesson note/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '加载更多记忆' }));
    expect(await screen.findByText(/Another lesson note/)).toBeInTheDocument();
    expect(screen.getAllByText(/Earlier lesson note/)).toHaveLength(1);
    expect(screen.queryByRole('button', { name: '加载更多记忆' })).toBeNull();
    await user.type(screen.getByPlaceholderText('如：先看几何直觉再看证明'), saved.content);
    await user.click(screen.getByRole('checkbox', { name: '所有课程通用' }));
    await user.click(screen.getByRole('button', { name: '记住' }));
    expect(await screen.findByText(/通用 · Prefer clear diagrams/)).toBeInTheDocument();
    await waitFor(() => expect(offsets).toEqual([0, 20, 0]));
    expect(writes).toEqual([{ category: 'preference', content: saved.content, global: true }]);
  });
});
