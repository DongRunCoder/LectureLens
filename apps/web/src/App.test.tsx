import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { App } from './App';
import type { DesktopBridge } from './shared/desktop';

function makeBridge(): DesktopBridge {
  return {
    getCoreEndpoint: vi.fn().mockResolvedValue({ baseUrl: 'http://127.0.0.1:41234', token: 'tok-xyz' }),
    toggleOverlay: vi.fn().mockResolvedValue({ visible: true }),
    saveSecrets: vi.fn().mockResolvedValue({ saved: true, encryptedWithOS: true }),
    openExternal: vi.fn().mockResolvedValue({ opened: true }),
    onShortcutAction: vi.fn().mockReturnValue(() => {}),
  };
}

describe('LectureLens Phase 1a Workbench & Usage Monitor', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('shows partial Canvas sync and refreshes the already-mounted course list', async () => {
    const courses = [{ id: 'existing', code: 'LOCAL', title: 'Existing course', lecture_count: 0 }];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input);
      if (url.endsWith('/api/v1/system/status')) {
        return Response.json({ db: { ok: true, journal_mode: 'wal' }, worker: { state: 'ready' }, providers: { deepseek: true }, checked_at: '' });
      }
      if (url.endsWith('/api/v1/jobs/incomplete')) return Response.json({ jobs: [] });
      if (url.endsWith('/api/v1/courses')) return Response.json({ courses });
      if (url.endsWith('/api/v1/courses/existing/lectures')) return Response.json({ lectures: [] });
      if (url.endsWith('/api/v1/skills')) return Response.json({ skills: [] });
      // A local MCP error must not prevent Canvas setup or syncing.
      if (url.endsWith('/api/v1/mcp/codex-config')) return Response.json({}, { status: 503 });
      if (url.endsWith('/api/v1/canvas/status')) {
        return Response.json({ connected: true, mode: 'real', base_url: 'https://school.example', has_token: true, last_sync_at: '' });
      }
      if (url.endsWith('/api/v1/canvas/sync')) {
        courses.push({ id: 'imported', code: 'A', title: 'Canvas applied course', lecture_count: 0 });
        return Response.json({
          mode: 'real', base_url: 'https://school.example', courses_synced: 1, courses_failed: 1,
          slides_imported: 0, assignments_synced: 2, graph_edges_added: 0,
          notes: ['课程 B 同步失败，保留原有作业与截止日期。'], course_ids: ['imported'],
        });
      }
      return Response.json({});
    });
    const user = userEvent.setup();
    render(<App bridge={makeBridge()} />);
    const courseSelect = await screen.findByLabelText('选择课程');
    await waitFor(() => expect(courseSelect).toHaveValue('existing'));

    await user.click(screen.getByRole('button', { name: 'MCP 与生态' }));
    await user.click(screen.getByLabelText('真实高校 Canvas PAT 直连'));
    await waitFor(() => expect(screen.getByLabelText('Canvas 域名')).toHaveValue('https://school.example'));
    await user.click(screen.getByRole('button', { name: '只读同步学校 Canvas' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Canvas 部分同步完成');
    expect(screen.getByText(/课程 B 同步失败/)).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '课程工作区' }));
    await waitFor(() => {
      expect(screen.getAllByRole('option', { name: /Canvas applied course/ }).length).toBeGreaterThan(0);
    });
    expect(screen.getByLabelText('选择课程')).toHaveValue('existing');
  });

  it('passes explicit clearing values only after confirming key revocation', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input);
      const data = url.endsWith('/api/v1/system/status')
        ? { db: { ok: true, journal_mode: 'wal' }, worker: { state: 'ready' }, providers: { deepseek: false, vision: false }, checked_at: '' }
        : url.endsWith('/jobs/incomplete') ? { jobs: [] } : { courses: [] };
      return Response.json(data);
    });
    const bridge = makeBridge();
    vi.mocked(bridge.saveSecrets).mockResolvedValue({ saved: true, encryptedWithOS: true, synced: true });
    const user = userEvent.setup();
    render(<App bridge={bridge} />);
    await user.click(screen.getByRole('button', { name: '设置与系统自检' }));
    await user.selectOptions(await screen.findByLabelText('撤销本机密钥'), 'embedding');
    await user.click(screen.getByRole('button', { name: '撤销密钥' }));
    await user.click(screen.getByRole('button', { name: '取消' }));
    expect(bridge.saveSecrets).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: '撤销密钥' }));
    await user.click(screen.getByRole('button', { name: '确认撤销' }));
    expect(bridge.saveSecrets).toHaveBeenCalledWith({ embedding: '', embedding_base_url: '', embedding_model: '' });
    expect(await screen.findByText('已撤销 独立 Embedding 的本机密钥，Go Core 已同步。')).toBeInTheDocument();
  });

  it('saves and revokes the dedicated Bailian ASR configuration', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input);
      const data = url.endsWith('/api/v1/system/status')
        ? { db: { ok: true, journal_mode: 'wal' }, worker: { state: 'ready' }, providers: { bailian_asr_region: 'cn-beijing' } }
        : url.endsWith('/jobs/incomplete') ? { jobs: [] } : { courses: [] };
      return Response.json(data);
    });
    const bridge = makeBridge();
    vi.mocked(bridge.saveSecrets).mockResolvedValue({ saved: true, encryptedWithOS: true, synced: true });
    const user = userEvent.setup();
    render(<App bridge={bridge} />);
    await user.click(screen.getByRole('button', { name: '设置与系统自检' }));
    await user.click(await screen.findByRole('tab', { name: /语音与转写 ASR/ }));
    const key = await screen.findByLabelText('百炼实时 ASR（Fun-ASR-Realtime）API Key');
    await user.type(key, 'sk-bailian-fixture-only');
    await user.click(screen.getByRole('button', { name: '加密保存并同步' }));
    expect(bridge.saveSecrets).not.toHaveBeenCalled();
    expect(await screen.findByText(/请填写百炼实时 ASR 业务空间 ID/)).toBeInTheDocument();

    await user.type(screen.getByLabelText('百炼实时 ASR 业务空间 ID'), 'llm-fixture');
    await user.selectOptions(screen.getByLabelText('百炼实时 ASR 地域'), 'ap-southeast-1');
    await user.click(screen.getByRole('button', { name: '加密保存并同步' }));
    expect(bridge.saveSecrets).toHaveBeenLastCalledWith({
      bailian_asr: 'sk-bailian-fixture-only', bailian_asr_workspace: 'llm-fixture', bailian_asr_region: 'ap-southeast-1',
    });
    await waitFor(() => expect(key).toHaveValue(''));

    await user.click(screen.getByRole('button', { name: '撤销百炼 ASR 配置' }));
    await user.click(screen.getByRole('button', { name: '确认撤销' }));
    expect(bridge.saveSecrets).toHaveBeenLastCalledWith({ bailian_asr: '', bailian_asr_workspace: '', bailian_asr_region: '' });
    expect(await screen.findByText('已撤销 百炼实时 ASR 的本机密钥，Go Core 已同步。')).toBeInTheDocument();
  });

  it('creates course, lecture, bookmark and renders DeepSeek & Qwen usage dashboard', async () => {
    const courses: Array<Record<string, unknown>> = [];
    const lectures: Array<Record<string, unknown>> = [];
    const bookmarks: Array<Record<string, unknown>> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      const ok = (body: unknown, status = 200) =>
        new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.endsWith('/api/v1/system/status')) {
        return ok({
          version: '0.2.4',
          db: { ok: true, journal_mode: 'wal', fts5_enabled: true, schema_version: 30 },
          worker: { state: 'ready', capabilities: { pptx: true, pdf: true } },
          providers: { deepseek: true, vision: true, cloud_asr: false },
          checked_at: '2026-12-18T00:00:00Z',
        });
      }
      if (url.endsWith('/api/v1/jobs/incomplete')) return ok({ jobs: [] });
      if (url.endsWith('/api/v1/courses') && method === 'GET') return ok({ courses });
      if (url.endsWith('/api/v1/courses') && method === 'POST') {
        const body = JSON.parse(String(init?.body));
        const item = { id: 'c1', code: body.code, title: body.title, term: body.term, lecture_count: 0, created_at: '', updated_at: '' };
        courses.push(item);
        return ok(item, 201);
      }
      if (url.endsWith('/api/v1/courses/c1/lectures') && method === 'GET') return ok({ lectures });
      if (url.endsWith('/api/v1/courses/c1/lectures') && method === 'POST') {
        const body = JSON.parse(String(init?.body));
        const item = { id: 'l1', course_id: 'c1', title: body.title, source_type: 'live', status: 'created', duration_ms: 0, bookmark_count: 0, confused_count: 0, created_at: '' };
        lectures.push(item);
        return ok(item, 201);
      }
      if (url.endsWith('/api/v1/lectures/l1/bookmarks') && method === 'GET') return ok({ bookmarks });
      if (url.endsWith('/api/v1/lectures/l1/bookmarks') && method === 'POST') {
        const body = JSON.parse(String(init?.body));
        const item = { id: 'b1', lecture_id: 'l1', tag: body.tag, timestamp_ms: body.timestamp_ms, note: body.note, resolved: false, created_at: '' };
        bookmarks.push(item);
        return ok(item, 201);
      }
      if (url.endsWith('/api/v1/lectures/l1/transcripts')) {
        return ok({ segments: [], chunks: [], pending_offline: 0 });
      }
      if (url.endsWith('/api/v1/lectures/l1/snapshots')) {
        return ok({ snapshots: [] });
      }
      if (url.includes('/api/v1/lectures/l1/intel')) {
        return ok({ outline: [], radar: [], segment_count: 0, generated_with_ai: false });
      }
      if (url.endsWith('/api/v1/courses/c1/glossary')) {
        return ok({ terms: [] });
      }
      if (url.endsWith('/api/v1/live/stream')) {
        const stream = new ReadableStream({
          start(controller) {
            controller.enqueue(new TextEncoder().encode('data: {"type":"session","data":{"active":false,"elapsed_ms":0,"pending_offline":0,"updated_at":""}}\n\n'));
          },
        });
        return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      if (url.includes('/api/v1/usage/summary')) {
        return ok({
          today: { requests: 2, prompt_tokens: 2000, cache_hit_tokens: 1600, completion_tokens: 400, reasoning_tokens: 120, audio_seconds: 0, estimated_cost: 0.0021, cache_hit_rate: 0.8 },
          month: { requests: 2, prompt_tokens: 2000, cache_hit_tokens: 1600, completion_tokens: 400, reasoning_tokens: 120, audio_seconds: 0, estimated_cost: 0.0021, cache_hit_rate: 0.8 },
          all_time: { requests: 2, prompt_tokens: 2000, cache_hit_tokens: 1600, completion_tokens: 400, reasoning_tokens: 120, audio_seconds: 0, estimated_cost: 0.0021, cache_hit_rate: 0.8 },
          by_provider: [
            { key: 'deepseek', requests: 1, total_tokens: 1200, cache_hit_rate: 0.8, estimated_cost: 0.0009, currency: 'USD' },
            { key: 'qwen', requests: 1, total_tokens: 1200, cache_hit_rate: 0, estimated_cost: 0.0012, currency: 'USD' },
          ],
          by_feature: [],
          recent: [
            { id: 'u1', provider: 'deepseek', model: 'deepseek-chat', feature_tag: 'live_translate', prompt_tokens: 1000, cache_hit_tokens: 800, completion_tokens: 200, reasoning_tokens: 0, estimated_cost: 0.0009, currency: 'USD', latency_ms: 350, status: 'ok', created_at: '' },
          ],
        });
      }
      if (url.includes('/api/v1/usage/balance')) {
        return ok({
          deepseek: {
            configured: true,
            live_balance_supported: true,
            balance: {
              is_available: true,
              balance_infos: [{ currency: 'CNY', total_balance: '42.50', granted_balance: '10.00', topped_up_balance: '32.50' }],
              fetched_at: '2026-12-18T00:00:00Z',
              cached: false,
            },
          },
          qwen: {
            configured: true,
            live_balance_supported: false,
            console_url: 'https://bailian.console.aliyun.com/',
            notice: '阿里云百炼兼容 API Key 不开放账户余额接口。',
          },
        });
      }
      return ok({});
    });

    const bridge = makeBridge();
    render(<App bridge={bridge} />);

    // Open Create Course Modal (D4)
    await userEvent.click(await screen.findByRole('button', { name: '打开新建课程弹窗' }));
    await userEvent.type(await screen.findByLabelText('课程号'), 'CS 229');
    await userEvent.type(screen.getByLabelText('课程名'), 'Machine Learning');
    await userEvent.click(screen.getByRole('button', { name: '新建课程' }));
    await waitFor(() => expect(screen.getByLabelText('选择课程')).toHaveValue('c1'));

    // Open Create Lecture Modal (D4)
    await userEvent.click(screen.getByRole('button', { name: '打开新建课时弹窗' }));
    await userEvent.type(await screen.findByLabelText('课时标题'), 'Week 1 Linear Regression');
    await userEvent.click(screen.getByRole('button', { name: '新建课时' }));
    await waitFor(() => expect(screen.getByLabelText('选择课时')).toHaveValue('l1'));

    await userEvent.type(screen.getByLabelText('打点备注'), 'Hessian matrix');
    await userEvent.click(screen.getByRole('button', { name: /❓ 没听懂/ }));
    expect(await screen.findByText('Hessian matrix')).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: 'API 用量与余额' }));
    await waitFor(() => {
      expect(screen.getByText('CNY 42.50')).toBeInTheDocument();
    });
    expect(screen.getByText('80.0%')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: '前往阿里云百炼控制台查看账单' }));
    expect(bridge.openExternal).toHaveBeenCalledWith('https://bailian.console.aliyun.com/');
  });

  it('shows clear fallback notice when opened outside Electron', async () => {
    render(<App bridge={undefined} />);
    expect(await screen.findByRole('alert')).toHaveTextContent('Electron 桌面端');
  });
});
