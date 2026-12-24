import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { TutorGraphView } from './TutorGraphView';

describe('Tutor course and session ownership', () => {
  afterEach(() => vi.restoreAllMocks());

  it('ignores delayed course and session responses before posting to the visible session', async () => {
    const response = (body: unknown) => new Response(JSON.stringify(body));
    const session = (courseId: string, id: string) => ({
      id, course_id: courseId, topic: `Topic ${id}`, skill_id: 'general-academic', mode: 'socratic', hint_level: 0, status: 'active',
    });
    const detail = (courseId: string, id: string) => response({ session: session(courseId, id), messages: [] });
    let replyA!: (res: Response) => void;
    const oldCourse = new Promise<Response>(resolve => { replyA = resolve; });
    let replyB2!: (res: Response) => void;
    const oldSession = new Promise<Response>(resolve => { replyB2 = resolve; });
    const writes: Array<{ path: string; course: string; text: string }> = [];
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      if (path === '/api/v1/courses') return response({ courses: ['a', 'b'].map(id => ({ id, code: id, title: id })) });
      if (path === '/api/v1/skills') return response({ skills: [] });
      if (path.endsWith('/graph')) return response({ nodes: [], edges: [] });
      if (path.endsWith('/memory')) return response({ memories: [], mastery: [], due_count: 0 });
      if (path === '/api/v1/courses/a/tutor/sessions') return response({ sessions: [session('a', 'a1')] });
      if (path === '/api/v1/courses/b/tutor/sessions') return response({ sessions: ['b1', 'b2', 'b3'].map(id => session('b', id)) });
      if (path === '/api/v1/tutor/sessions/a1') return oldCourse;
      if (path === '/api/v1/tutor/sessions/b1') return detail('b', 'b1');
      if (path === '/api/v1/tutor/sessions/b2') return oldSession;
      if (path === '/api/v1/tutor/sessions/b3') return detail('b', 'b3');
      if (path.endsWith('/messages')) {
        const { course_id, message } = JSON.parse(String(init?.body));
        const id = path.split('/').at(-2)!;
        writes.push({ path, course: course_id, text: message });
        return response({
          session: session(course_id, id),
          user_message: { id: 'msg-u', session_id: id, role: 'user', content: message },
          reply_message: { id: 'msg-a', session_id: id, role: 'assistant', content: 'B3 feedback' },
        });
      }
      throw new Error(`Unexpected request ${path}`);
    });

    const user = userEvent.setup();
    render(<TutorGraphView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);
    await waitFor(() => expect(fetch.mock.calls.some(([url]) => String(url).endsWith('/tutor/sessions/a1'))).toBe(true));
    await user.selectOptions(screen.getByLabelText('选择辅导课程'), 'b');
    expect(await screen.findByRole('heading', { name: /Topic b1/ })).toBeInTheDocument();
    await user.type(screen.getByLabelText('辅导回复输入'), 'B1 unsent draft');
    await user.click(screen.getByRole('button', { name: /Topic b2/ }));
    expect(screen.queryByLabelText('辅导回复输入')).toBeNull();
    await user.click(screen.getByRole('button', { name: /Topic b3/ }));
    expect(await screen.findByRole('heading', { name: /Topic b3/ })).toBeInTheDocument();
    await act(async () => {
      replyA(detail('a', 'a1'));
      replyB2(detail('b', 'b2'));
    });
    expect(screen.queryByRole('heading', { name: /Topic (a1|b2)/ })).toBeNull();
    expect(screen.getByLabelText('辅导回复输入')).toHaveValue('');
    await user.type(screen.getByLabelText('辅导回复输入'), 'B3 reasoning');
    await user.click(screen.getByRole('button', { name: '提交思路' }));
    expect(await screen.findByText('B3 feedback')).toBeInTheDocument();
    expect(writes).toEqual([{ path: '/api/v1/tutor/sessions/b3/messages', course: 'b', text: 'B3 reasoning' }]);
  });

  it('reports the selected backup provider and then the offline fallback', async () => {
    const response = (body: unknown) => new Response(JSON.stringify(body));
    let rebuilds = 0;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      if (path === '/api/v1/courses') return response({ courses: [{ id: 'a', code: 'A', title: 'Course A' }] });
      if (path === '/api/v1/skills') return response({ skills: [] });
      if (path.endsWith('/tutor/sessions')) return response({ sessions: [] });
      if (path.endsWith('/graph')) return response({ nodes: [], edges: [] });
      if (path.endsWith('/memory')) return response({ memories: [], mastery: [], due_count: 0 });
      if (path === '/api/v1/courses/a/rag/index' && init?.method === 'POST') {
        rebuilds++;
        return response(rebuilds === 1
          ? { provider: 'qwen', model: 'fixture-model', total_items: 2, embedded_new: 2, skipped_cached: 0, resumed_passages: 12, failover_log: ['primary unavailable'] }
          : { total_items: 2, embedded_new: 0, skipped_cached: 0, degraded_reason: '两个端点暂不可用，已保留 FTS5 检索。' });
      }
      if (path === '/api/v1/courses/a/rag/index') {
        const indexed = rebuilds === 0 ? 1 : 2;
        return response({ total_items: 2, indexed_items: indexed,
          targets: [{ provider: 'siliconflow', model: 'dormant-model', indexed_items: 2 }, { provider: 'qwen', model: 'fixture-model', indexed_items: indexed, active: true }] });
      }
      throw new Error(`Unexpected request ${path}`);
    });
    const user = userEvent.setup();
    render(<TutorGraphView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);
    await screen.findByRole('option', { name: /Course A/ });
    await user.click(screen.getByRole('button', { name: '跨语言 RAG 与图谱' }));
    expect(await screen.findByText(/向量索引已覆盖 1\/2 个来源.*当前启用 fixture-model/)).toBeInTheDocument();
    const rebuild = screen.getByRole('button', { name: '重建云端向量索引' });
    await user.click(rebuild);
    expect(await screen.findByText(/已切换至备用服务。阿里云百炼（fixture-model）向量索引已启用.*复用 12 段/)).toBeInTheDocument();
    expect(await screen.findByText(/向量索引已覆盖 2\/2 个来源/)).toBeInTheDocument();
    await user.click(rebuild);
    expect(await screen.findByText(/已保留 FTS5 检索/)).toBeInTheDocument();
    expect(rebuilds).toBe(2);
  });

  it.each(['local completion', 'concurrent completion'])('keeps resolved history readable after %s', async (scenario) => {
    const response = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
    const active = {
      id: 's1', course_id: 'a', topic: 'Optimal substructure', skill_id: 'general-academic',
      mode: 'socratic', hint_level: 1, status: 'active',
    };
    const resolved = { ...active, status: 'resolved', self_assessment: 'understood' };
    const initialExchange = [
      { id: 'm0', session_id: 's1', role: 'user', content: 'How do I identify an optimal subproblem?' },
      { id: 'm1', session_id: 's1', role: 'assistant', content: 'Earlier hint' },
    ];
    let history = scenario === 'local completion' ? [] : initialExchange;
    let current = active;
    let writes = 0;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      if (path === '/api/v1/courses') return response({ courses: [{ id: 'a', code: 'A', title: 'Course A' }] });
      if (path === '/api/v1/skills') return response({ skills: [] });
      if (path.endsWith('/graph')) return response({ nodes: [], edges: [] });
      if (path.endsWith('/memory')) return response({ memories: [], mastery: [], due_count: 0 });
      if (path.endsWith('/tutor/sessions')) return response({ sessions: [active] });
      if (path.endsWith('/tutor/sessions/s1')) {
        return response({ session: current, messages: history });
      }
      if (path.endsWith('/complete') && init?.method === 'POST') {
        writes++;
        expect(JSON.parse(String(init.body)).note).toBe('');
        current = resolved;
        return response({ session: resolved });
      }
      if (path.endsWith('/messages') && init?.method === 'POST') {
        writes++;
        if (scenario === 'local completion') {
          history = initialExchange;
          return response({ session: active, user_message: history[0], reply_message: history[1] });
        }
        current = resolved;
        return response({ error: { message: '该辅导会话已结算。' } }, 409);
      }
      throw new Error(`Unexpected request ${path}`);
    });

    const user = userEvent.setup();
    render(<TutorGraphView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);
    if (scenario === 'local completion') {
      const complete = await screen.findByRole('button', { name: /我懂了/ });
      expect(complete).toBeDisabled();
      expect(screen.getByRole('button', { name: /仍需巩固/ })).toBeDisabled();
      await user.click(complete);
      expect(writes).toBe(0);
      await user.type(screen.getByLabelText('辅导回复输入'), initialExchange[0].content);
      await user.click(screen.getByRole('button', { name: '提交思路' }));
      await screen.findByText('Earlier hint');
      expect(complete).toBeEnabled();
      await user.click(complete);
    } else {
      await screen.findByText('Earlier hint');
      await user.type(screen.getByLabelText('辅导回复输入'), 'Draft');
      await user.click(screen.getByRole('button', { name: '提交思路' }));
    }
    expect(await screen.findByText(/辅导自评 · 我懂了/)).toBeInTheDocument();
    expect(screen.queryByText(/已回写 FSRS/)).toBeNull();
    expect(screen.getByText('Earlier hint')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /我懂了|仍需巩固|提交思路/ })).toBeNull();
    expect(screen.queryByLabelText('辅导回复输入')).toBeNull();
    expect(writes).toBe(scenario === 'local completion' ? 2 : 1);
  });
});

it('submits hint and reveal actions after the previous turn cleared the composer', async () => {
  const session = { id: 's', course_id: 'c', topic: 'Vectors', mode: 'socratic', hint_level: 0, status: 'active' };
  const writes: Array<{ message: string; request_hint?: boolean; request_reveal?: boolean }> = [];
  const spy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (url, init) => {
    const path = new URL(String(url)).pathname;
    if (path.endsWith('/courses')) return Response.json({ courses: [{ id: 'c', code: 'QA', title: 'Vectors' }] });
    if (path.endsWith('/tutor/sessions')) return Response.json({ sessions: [session] });
    if (path.endsWith('/tutor/sessions/s')) return Response.json({ session, messages: [] });
    if (path.endsWith('/messages')) {
      const turn = JSON.parse(String(init?.body));
      writes.push(turn);
      return Response.json({
        session,
        user_message: { id: 'u' + writes.length, session_id: 's', role: 'user', content: turn.message },
        reply_message: { id: 'r' + writes.length, session_id: 's', role: 'assistant', content: 'Reply ' + writes.length },
      });
    }
    return Response.json({ skills: [], nodes: [], edges: [], memories: [], mastery: [], due_count: 0 });
  });
  try {
    const user = userEvent.setup();
    render(<TutorGraphView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);
    const composer = await screen.findByLabelText('辅导回复输入');
    await user.type(composer, 'My first idea');
    await user.click(screen.getByRole('button', { name: '提交思路' }));
    await screen.findByText('Reply 1');
    expect(composer).toHaveValue('');
    await user.click(screen.getByRole('button', { name: /再给一层提示/ }));
    await screen.findByText('Reply 2');
    await user.click(screen.getByRole('button', { name: /直接揭晓/ }));
    await screen.findByText('Reply 3');
    expect(writes.map(turn => turn.message.trim().length > 0)).toEqual([true, true, true]);
    expect(writes[1].request_hint).toBe(true);
    expect(writes[2].request_reveal).toBe(true);
    for (const name of ['开启引导', '提交思路']) expect(screen.getByRole('button', { name })).toBeDisabled();
  } finally {
    spy.mockRestore();
  }
});
