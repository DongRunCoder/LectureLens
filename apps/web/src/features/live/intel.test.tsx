import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { FloatingOverlay } from '../../overlay';
import type { DesktopBridge } from '../../shared/desktop';
import { LiveIntelPanel } from './LiveIntelPanel';

describe('Phase 2a Alt+M Catchup, 5-Min Outline & Exam/DDL Radar', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('triggers Alt+M catchup, displays 5-min outline & radar, and saves radar cue to bookmark', async () => {
    let savedBookmark: Record<string, unknown> | null = null;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      const ok = (body: unknown, status = 200) =>
        new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.includes('/api/v1/lectures/l1/intel')) {
        return ok({
          outline: [
            { start_ms: 0, end_ms: 300000, title_zh: '奇异值分解推导', summary_zh: '讲解 SVD 矩阵分解意义。', key_terms: ['SVD'] },
          ],
          radar: [
            { kind: 'exam_cue', timestamp_ms: 120000, quote_en: 'This proof will be on the midterm.', summary_zh: '期中必考证明', urgency: 'high' },
          ],
          segment_count: 3,
          generated_with_ai: true,
        });
      }
      if (url.endsWith('/api/v1/lectures/l1/catchup') && init?.method === 'POST') {
        return ok({
          lecture_id: 'l1',
          window_minutes: 3,
          start_ms: 60000,
          end_ms: 240000,
          summary_zh: '刚才老师解释了奇异值为何非负，并提示该证明会出现在期中考试中。',
          key_points: ['奇异值是特征值的算术平方根', '期中考试重点考察证明步骤'],
          terms: [{ term_en: 'Singular value', term_zh: '奇异值' }],
          suggested_question_en: 'Could you clarify why singular values are non-negative?',
          degraded: false,
        });
      }
      if (url.endsWith('/api/v1/lectures/l1/bookmarks') && init?.method === 'POST') {
        savedBookmark = JSON.parse(String(init.body));
        return ok({ id: 'b9', ...savedBookmark }, 201);
      }
      return ok({});
    });

    const onBookmarksChanged = vi.fn();
    render(
      <LiveIntelPanel
        endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }}
        lectureId="l1"
        segmentCount={3}
        shortcutEvent={null}
        incomingCatchup={null}
        onBookmarksChanged={onBookmarksChanged}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText('奇异值分解推导')).toBeInTheDocument();
      expect(screen.getByText('期中必考证明')).toBeInTheDocument();
    });

    await userEvent.click(screen.getByRole('button', { name: /刚才没听懂/ }));
    expect(await screen.findByText(/刚才老师解释了奇异值为何非负/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: '+ 存为打点' }));
    await waitFor(() => {
      expect(savedBookmark?.tag).toBe('important');
      expect(onBookmarksChanged).toHaveBeenCalled();
    });
  });

  it('displays live catchup rescue card inside FloatingOverlay on ⚡ click', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.endsWith('/api/v1/live/stream')) {
        const enc = new TextEncoder();
        const stream = new ReadableStream({
          start(controller) {
            controller.enqueue(enc.encode(
              'data: {"type":"session","data":{"active":true,"lecture_id":"lec-7","lecture_title":"Week 6 SVD","elapsed_ms":180000,"pending_offline":0,"updated_at":""}}\n\n',
            ));
          },
        });
        return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      if (url.endsWith('/api/v1/lectures/lec-7/catchup') && init?.method === 'POST') {
        return new Response(JSON.stringify({
          lecture_id: 'lec-7',
          window_minutes: 3,
          start_ms: 0,
          end_ms: 180000,
          summary_zh: '悬浮条救场：刚讲完正交基与低秩近似。',
          key_points: [],
          terms: [],
          suggested_question_en: '',
          degraded: false,
        }), { status: 200 });
      }
      return new Response('{}', { status: 200 });
    });

    let dispatch: (action: string) => void = () => {};
    const bridge: DesktopBridge = {
      getCoreEndpoint: vi.fn().mockResolvedValue({ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }),
      toggleOverlay: vi.fn().mockResolvedValue({ visible: false }),
      saveSecrets: vi.fn().mockResolvedValue({ saved: true, encryptedWithOS: true }),
      onShortcutAction: fn => { dispatch = fn; return () => {}; },
    };

    render(<FloatingOverlay bridge={bridge} />);
    await waitFor(() => expect(screen.getByText(/Week 6 SVD/)).toBeInTheDocument());

    dispatch('live:catchup');
    expect(vi.mocked(fetch).mock.calls.some(([url]) => String(url).includes('/catchup'))).toBe(false);
    await userEvent.click(screen.getByTitle('刚才没听懂 (Alt+M)'));
    expect(await screen.findByText('悬浮条救场：刚讲完正交基与低秩近似。')).toBeInTheDocument();
  });
});
