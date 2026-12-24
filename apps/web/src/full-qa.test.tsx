import { citationTarget, inlineCitationTarget } from './shared/citation';
import { LiveIntelPanel } from './features/live/LiveIntelPanel';
import { ReviewView } from './features/review/ReviewView';
import { MarkdownMath } from './ui/MarkdownMath';
import { JOB_TYPE_LABELS } from './shared/labels';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { App } from './App';
import type { DesktopBridge } from './shared/desktop';

const ep = { baseUrl: 'http://127.0.0.1:41234', token: 'qa-local' };
const course = { id: 'c', code: 'QA', title: 'Math', skill_id: 'general-academic' };
const job = { id: 'j', job_type: 'document_ocr', state: 'paused', target_id: 'doc', progress_current: 1, progress_total: 27 };

function launch(extra: Partial<DesktopBridge> = {}, jobs: typeof job[] = []) {
  let emit = (_: string) => {};
  const bridge: DesktopBridge = {
    getCoreEndpoint: async () => ep,
    toggleOverlay: async () => ({ visible: true }),
    saveSecrets: async () => ({ saved: true, encryptedWithOS: true, synced: true }),
    onShortcutAction: () => () => {},
    openExternal: async () => ({ opened: true }),
    listProfiles: async () => [],
    ...extra,
  };
  const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
    const path = new URL(String(input)).pathname.slice(7);
    if (path === '/system/status') return Response.json({
      db: {}, worker: {}, providers: { deepseek: true, bailian_asr_reuse_disabled: true, siliconflow_reuse_disabled: true },
    });
    if (path === '/jobs/incomplete') return Response.json({ jobs });
    if (path === '/jobs/j/resume') return Response.json({ error: { message: '任务租约已变更' } }, { status: 409 });
    if (path === '/courses') return Response.json({ courses: [course, { ...course, id: 'd', code: 'Other' }] });
    if (path.endsWith('/lectures')) return Response.json({ lectures: [] });
    if (path === '/live/stream') return new Response(new ReadableStream({
      start(controller) { emit = text => controller.enqueue(new TextEncoder().encode(text)); },
    }));
    if (path === '/mcp/codex-config') return Response.json({ tools: [], codex_cli_cmd: 'fixture', codex_toml: 'fixture' });
    if (path === '/canvas/status') return Response.json({ configured: false });
    if (path === '/skills') return Response.json({ skills: [{ id: 'general-academic', allowed_tools: [] }, { id: 'cs-algorithms-systems', allowed_tools: [] }] });
    if (path === '/agent/traces') return Response.json({ traces: [] });
    if (path === '/evals/runs') return Response.json({ runs: [] });
    if (path === '/evals/golden') return Response.json({ cases: [] });
    return Response.json({});
  });
  render(<App bridge={bridge} />);
  return { fetchSpy, emit: () => emit('data: ' + JSON.stringify({ type: 'job_progress', data: { ...job, job_id: job.id } }) + '\n\n') };
}

const click = async (name: string | RegExp) => fireEvent.click(await screen.findByRole('button', { name }));

afterEach(() => vi.restoreAllMocks());

it('reports rejected job controls inside the drawer', async () => {
  launch({}, [job]);
  await click('查看并管理任务');
  await click('继续执行');
  expect(await within(screen.getByRole('dialog')).findByText(/任务租约已变更/)).toBeVisible();
});

it('shows newly paused jobs without a bootstrap reload', async () => {
  const jobs: typeof job[] = [];
  const ui = launch({}, jobs);
  await screen.findAllByRole('option', { name: /QA/ });
  jobs.push(job);
  act(ui.emit);
  expect(await screen.findByText('查看并管理任务')).toBeVisible();
});

it('resets the wizard and discards a draft key on dismiss', async () => {
  launch();
  await click('设置与系统自检');
  await click('打开首启向导');
  await click('下一步');
  fireEvent.change(within(screen.getByRole('dialog')).getByPlaceholderText('sk-...'), { target: { value: 'draft' } });
  fireEvent.keyDown(document, { key: 'Escape' });
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  await click('打开首启向导');
  await click('下一步');
  expect(within(screen.getByRole('dialog')).getByPlaceholderText('sk-...')).toHaveValue('');
});

it('displays import failure in the password modal', async () => {
  launch({ importProfile: async () => { throw new Error('口令错误'); } });
  await click('设置与系统自检');
  await click(/导入 .llconfig/);
  const dialog = within(screen.getByRole('dialog'));
  fireEvent.change(dialog.getByPlaceholderText(/口令/), { target: { value: 'wrong-pass' } });
  await click('选择文件并导入');
  expect(await dialog.findByRole('alert')).toHaveTextContent('口令错误');
});

it('reads both saved key reuse opt-outs from the Core status', async () => {
  launch();
  await click('设置与系统自检');
  expect(await screen.findByLabelText(/禁止从独立 Embedding/)).toBeChecked();
  fireEvent.click(screen.getByRole('tab', { name: /语音与转写/ }));
  expect(screen.getByLabelText(/禁止自动复用百炼/)).toBeChecked();
});

it('uses the returned shortcut registration even when push delivery is late', async () => {
  launch({ setShortcutBindings: async () => ({ active: true, conflicts: ['Alt+Z'], registered: [] }) });
  await click('设置与系统自检');
  fireEvent.click(await screen.findByRole('tab', { name: /本地引擎/ }));
  await click('保存快捷键绑定');
  expect(await screen.findByText(/部分全局快捷键.*Alt\+Z/)).toBeVisible();
});

it('uses the active course skill for a new golden case', async () => {
  launch();
  await click('AgentOps 评测');
  await waitFor(() => expect(screen.getByLabelText('评测目标 Skill')).toHaveValue('general-academic'));
});

it('keeps both course selectors in sync without a lecture request loop', async () => {
  const { fetchSpy } = launch();
  await screen.findAllByRole('option', { name: /Other/ });
  const global = screen.getByLabelText('全局切换课程');
  const local = screen.getByLabelText('选择课程');
  fireEvent.change(global, { target: { value: 'd' } });
  expect(local).toHaveValue('d');
  fireEvent.change(local, { target: { value: 'c' } });
  expect(global).toHaveValue('c');
  await waitFor(() => expect(fetchSpy.mock.calls.filter(([url]) => String(url).endsWith('/lectures'))).toHaveLength(3));
});

it('updates the title bar when an overlay hides itself', async () => {
  let notify: (visible: boolean) => void = () => {};
  launch({ onOverlayVisibilityChange: handler => { notify = handler; return () => {}; } });
  await click('开启悬浮字幕条');
  expect(await screen.findByText('隐藏悬浮字幕条')).toBeInTheDocument();
  act(() => notify(false));
  expect(screen.getByText('开启悬浮字幕条')).toBeInTheDocument();
});

it('labels current job types returned by the server', () => {
  for (const type of ['ppt_repair', 'subtitle_translation', 'media_split']) {
    expect(JOB_TYPE_LABELS[type]).toBeTruthy();
  }
});

it('shows an invalid selection inside the OCR dialog and never sends a partial range', async () => {
  const attempts: string[] = [];
  const doc = { id: 'd', title: 'Slides', page_count: 27, parse_status: 'partial' };
  const task = { ...job, state: 'awaiting_confirmation' };
  const lecture = { id: 'l', course_id: course.id, title: 'Lecture' };
  vi.spyOn(globalThis, 'fetch').mockImplementation(async url => {
    const path = new URL(String(url)).pathname;
    if (path.endsWith('/courses')) return Response.json({ courses: [course] });
    if (path.endsWith('/lectures')) return Response.json({ lectures: [lecture] });
    if (path.endsWith('/review')) return Response.json({
      lecture, active_document_id: 'd', documents: [doc], document_job: task,
      pages: [], bookmarks: [], segments: [], latest_job: { ...job, job_type: 'ppt_repair', error_code: 'repair_missing_api_key' },
    });
    if (path.endsWith('/process')) return Response.json({ document: doc, job: task, quote_id: 'quote', pending_pages: 27 });
    if (path.endsWith('/confirm-ocr')) attempts.push(path);
    return new Response(new ReadableStream());
  });
  render(<ReviewView endpoint={ep} />);
  const dialog = within(await screen.findByRole('dialog'));
  fireEvent.change(dialog.getByPlaceholderText(/1-15/), { target: { value: '2, 30-35' } });
  await click('仅识别所选页码');
  expect(await dialog.findByRole('alert')).toHaveTextContent(/页码/);
  expect(attempts).toEqual([]);
  fireEvent.keyDown(document, { key: 'Escape' });
  expect(await screen.findByText(/精修已暂停.*请配置对话模型/)).toBeVisible();
});

it('makes a blocked clipboard visible to the reader', async () => {
  const descriptor = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
  try {
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: async () => { throw new Error('denied'); } }, configurable: true });
    render(<MarkdownMath content={'```js\nlet x = 1;\n```'} />);
    await click('复制');
    expect(await screen.findByText(/复制失败/)).toBeVisible();
  } finally {
    if (descriptor) Object.defineProperty(navigator, 'clipboard', descriptor);
    else Reflect.deleteProperty(navigator, 'clipboard');
  }
});

it('does not carry a draft key across wizard providers', async () => {
  launch();
  await click('设置与系统自检');
  await click('打开首启向导');
  await click('下一步');
  const modal = within(screen.getByRole('dialog'));
  fireEvent.change(modal.getByPlaceholderText('sk-...'), { target: { value: 'draft' } });
  fireEvent.click(modal.getByRole('button', { name: /硅基流动/ }));
  expect(modal.getByPlaceholderText('sk-...')).toHaveValue('');
});

it('keeps a catchup card through new subtitles without replaying Alt+M on window change', async () => {
  const calls = vi.spyOn(globalThis, 'fetch').mockImplementation(async url => Response.json(
    String(url).endsWith('/catchup')
      ? { lecture_id: 'lec', summary_zh: '救场结果', key_points: [], terms: [], window_minutes: 3 }
      : { outline: [], radar: [] },
  ));
  const props = { endpoint: ep, lectureId: 'lec', onBookmarksChanged: vi.fn(), incomingCatchup: null,
    shortcutEvent: { action: 'live:catchup', seq: 7 } };
  const panel = render(<LiveIntelPanel {...props} segmentCount={3} />);
  await screen.findByText('救场结果');
  fireEvent.change(screen.getByLabelText('回溯时间窗口'), { target: { value: '5' } });
  expect(calls.mock.calls.filter(([url]) => String(url).endsWith('/catchup'))).toHaveLength(1);
  panel.rerender(<LiveIntelPanel {...props} segmentCount={4} />);
  expect(screen.getByText('救场结果')).toBeVisible();
});

it('ignores an older usage failure after a newer filter succeeds', async () => {
  const { fetchSpy } = launch();
  await screen.findAllByRole('option', { name: /Other/ });
  const fallback = fetchSpy.getMockImplementation()!;
  let rejectStale!: (e: Error) => void;
  let done = false;
  fetchSpy.mockImplementation(async (url, init) => {
    const path = new URL(String(url));
    if (path.pathname.endsWith('/usage/summary')) {
      if (!path.searchParams.has('status')) return new Promise<Response>((_, reject) => { rejectStale = reject; });
      done = true;
      return Response.json({ total: 123, today: {}, month: {}, all_time: {}, by_provider: [], by_feature: [], recent: [] });
    }
    if (path.pathname.endsWith('/usage/balance')) return Response.json({ services: {}, deepseek: {}, qwen: {} });
    return fallback(url, init);
  });
  await click('API 用量与余额');
  fireEvent.change(await screen.findByLabelText('按状态筛选账本'), { target: { value: 'ok' } });
  await waitFor(() => expect(done).toBe(true));
  await act(async () => rejectStale(new Error('过期账本错误')));
  expect(screen.queryByText(/过期账本错误/)).toBeNull();
  expect(await screen.findByText(/共 123 条记录/)).toBeVisible();
});

it('surfaces a declined official billing link in the usage view', async () => {
  const openExternal = vi.fn().mockResolvedValue({ opened: false });
  const { fetchSpy } = launch({ openExternal });
  await screen.findAllByRole('option', { name: /Other/ });
  const fallback = fetchSpy.getMockImplementation()!;
  fetchSpy.mockImplementation(async (url, init) => {
    const path = new URL(String(url)).pathname;
    if (path.endsWith('/usage/balance')) return Response.json({
      services: { cloud_asr: { console_url: 'https://console.deepgram.com/', configured: true, requests: 0, estimated_cost_cny: 0 } },
      deepseek: {}, qwen: {},
    });
    if (path.endsWith('/usage/summary')) return Response.json({
      today: {}, month: {}, all_time: {}, by_provider: [], by_feature: [], recent: [],
    });
    return fallback(url, init);
  });
  await click('API 用量与余额');
  await click('打开官方账单');
  expect(openExternal).toHaveBeenCalledWith('https://console.deepgram.com/');
  expect(await screen.findByText(/无法打开官方账单/)).toBeVisible();
});

it('requires an id, name and instructions before enabling a custom skill save', async () => {
  launch();
  await click('MCP 与生态');
  const save = await screen.findByRole('button', { name: '保存为 SKILL.md' });
  expect(save).toBeDisabled();
  fireEvent.change(screen.getByLabelText('自定义 Skill ID'), { target: { value: 'vectors' } });
  fireEvent.change(screen.getByLabelText('自定义 Skill 名称'), { target: { value: 'Vectors' } });
  expect(save).toBeDisabled();
  fireEvent.change(screen.getByLabelText('自定义 Skill 指令'), { target: { value: 'Explain each transformation.' } });
  await waitFor(() => expect(save).toBeEnabled());
});

it('opens tutor evidence by document id, never by the page row id', async () => {
  const { fetchSpy } = launch();
  await screen.findAllByRole('option', { name: /Other/ });
  const fallback = fetchSpy.getMockImplementation()!;
  const session = { id: 'session', course_id: 'c', topic: 'Vectors', status: 'active', hint_level: 0 };
  const previews: string[] = [];
  fetchSpy.mockImplementation(async (url, init) => {
    const path = new URL(String(url)).pathname;
    if (path.endsWith('/tutor/sessions')) return Response.json({ sessions: [session] });
    if (path.endsWith('/tutor/sessions/session')) return Response.json({
      session, messages: [{ id: 'm', session_id: 'session', role: 'assistant', content: 'Evidence',
        citations: [{ kind: 'slide', source_id: 'page-row', document_id: 'file', page_no: 2, citation: '[Slide 2 · Vectors]' }] }],
    });
    if (path.endsWith('/graph')) return Response.json({ nodes: [], edges: [] });
    if (path.endsWith('/memory')) return Response.json({ memories: [], mastery: [], due_count: 0 });
    if (path.endsWith('/preview')) {
      previews.push(path);
      return Response.json({ page_no: 2, title: 'Vectors', render_kind: 'pptx_structured', bullets: [], images: [], tables: [] });
    }
    return fallback(url, init);
  });
  await click('AI 导师与图谱');
  await click(/Slide 2 · Vectors/);
  await waitFor(() => expect(previews).toEqual(['/api/v1/documents/file/pages/2/preview']));
});

it('preserves audio and snapshot ids when resolving an inline timestamp near slide zero', () => {
  const slide = { kind: 'slide', page_no: 1, source_id: 'page', document_id: 'doc', timestamp_ms: 0, title: 'PDF', citation: '[Slide 1]', snippet: '' };
  const audio = { kind: 'transcript', lecture_id: 'lec', chunk_id: 'wav', source_id: 'segment', timestamp_ms: 3000, title: 'T', citation: '[录音 00:03]', snippet: '' };
  expect(inlineCitationTarget({ raw: '[00:04]', timestampMs: 4000 }, [slide, audio]))
    .toMatchObject({ kind: 'transcript', lectureId: 'lec', chunkId: 'wav', timestampMs: 4000 });
  expect(citationTarget({ ...audio, kind: 'snapshot', source_id: 'board' }).snapshotId).toBe('board');
  expect(inlineCitationTarget({ raw: '[Slide 1]', pageNo: 1 }, [slide]).documentId).toBe('doc');
});
