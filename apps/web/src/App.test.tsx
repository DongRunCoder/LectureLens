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
          version: '0.1.0',
          db: { ok: true, journal_mode: 'wal', fts5_enabled: true, schema_version: 1 },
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

    await userEvent.type(await screen.findByLabelText('课程号'), 'CS 229');
    await userEvent.type(screen.getByLabelText('课程名'), 'Machine Learning');
    await userEvent.click(screen.getByRole('button', { name: '新建课程' }));
    expect(await screen.findByText('CS 229')).toBeInTheDocument();

    await userEvent.type(screen.getByLabelText('课时标题'), 'Week 1 Linear Regression');
    await userEvent.click(screen.getByRole('button', { name: '新建课时' }));
    expect(await screen.findByText('Week 1 Linear Regression')).toBeInTheDocument();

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
