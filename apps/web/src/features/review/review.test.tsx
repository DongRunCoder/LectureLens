import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { App } from '../../App';
import type { DesktopBridge } from '../../shared/desktop';
import { ReviewView } from './ReviewView';

describe('Phase 1c Onboarding & Phase 1d 3-Column Review Workbench', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('displays the review with original playback, Diff Guard warning and one-click revert', async () => {
    let reverted = false;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      const ok = (body: unknown, status = 200) =>
        new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.endsWith('/api/v1/courses')) {
        return ok({ courses: [{ id: 'c1', code: 'CS 229', title: 'ML', term: '2026 Fall', lecture_count: 1, created_at: '', updated_at: '' }] });
      }
      if (url.endsWith('/api/v1/courses/c1/lectures')) {
        return ok({ lectures: [{ id: 'l1', course_id: 'c1', title: 'Week 3 Hessian', source_type: 'live', status: 'repaired', duration_ms: 12000, bookmark_count: 1, confused_count: 1, created_at: '' }] });
      }
      if (url.includes('/api/v1/lectures/l1/review')) {
        return ok({
          lecture: { id: 'l1', course_id: 'c1', title: 'Week 3 Hessian', source_type: 'live', status: 'repaired', duration_ms: 12000, audio_auto_delete: true, bookmark_count: 1, confused_count: 1, created_at: '' },
          summary_markdown: '# 课后精修总结\n- 教授强调二阶正定条件',
          documents: [{ id: 'd1', course_id: 'c1', lecture_id: 'l1', doc_type: 'slides', title: 'Week3.pptx', year_term: '', page_count: 1, parse_status: 'ready', created_at: '' }],
          active_document_id: 'd1',
          pages: [{ id: 'p1', document_id: 'd1', page_no: 1, raw_text: 'Hessian Matrix & Curvature', enhanced_markdown: '$$H = \\nabla^2 f$$', needs_vision: true, vision_status: 'vision_api', keywords: ['hessian'] }],
          segments: [
            {
              id: 's1',
              lecture_id: 'l1',
              chunk_id: 'ch1',
              seq_index: 0,
              start_ms: 6000,
              end_ms: 10000,
              raw_text: 'The Hesian matrix is symmetric.',
              repaired_text: reverted ? '' : 'The Hessian matrix is symmetric.',
              zh_translation: '海森矩阵是对称的。',
              slide_page_id: 'p1',
              repair_diff_json: reverted ? '[]' : JSON.stringify([{ from: 'Hesian', to: 'Hessian', reason: '依据 Slide 1 修正' }]),
              repair_confidence: reverted ? 1.0 : 0.65,
              repair_revision: reverted ? 2 : 1,
              is_user_verified: false,
              created_at: '',
            },
          ],
          bookmarks: [{ id: 'b1', lecture_id: 'l1', tag: 'confused', timestamp_ms: 7000, note: '推导没懂', resolved: false, created_at: '' }],
        });
      }
      if (url.endsWith('/api/v1/segments/s1/revert') && method === 'POST') {
        expect(JSON.parse(String(init?.body))).toEqual({ repair_revision: 1 });
        reverted = true;
        return ok({ reverted: true });
      }
      if (url.endsWith('/api/v1/lectures/l1/repair') && method === 'POST') {
        return ok({
          job: { state: 'paused', progress_current: 0, progress_total: 1, error_code: 'repair_missing_api_key' },
          aligned_count: 1, repaired_count: 0, needs_review_count: 0, summary_markdown: '', audio_cleaned: 0,
        });
      }
      return ok({});
    });

    render(<ReviewView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);

    await waitFor(() => {
      expect(screen.getByText('Hessian Matrix & Curvature')).toBeInTheDocument();
      expect(screen.getByText('The Hessian matrix is symmetric.')).toBeInTheDocument();
      expect(screen.getByText(/Diff Guard 建议人工复核/)).toBeInTheDocument();
    });

    await userEvent.click(screen.getByRole('button', { name: '还原原声词' }));
    await waitFor(() => {
      expect(screen.getByText('The Hesian matrix is symmetric.')).toBeInTheDocument();
    });

    expect(screen.getByRole('button', { name: '▶ 听原声' })).toBeVisible();
    expect(screen.queryByLabelText(/精修后自动清理原声录音/)).toBeNull();

    await userEvent.click(screen.getByRole('button', { name: /一键对齐 PPT 并精修字幕/ }));
    expect(await screen.findByRole('alert')).toHaveTextContent(/精修已暂停.*请配置对话模型 API Key/);
    expect(screen.queryByText(/对齐与精修完成/)).not.toBeInTheDocument();
  });

  it('shows 30-second Keychain onboarding banner when DeepSeek key is not configured yet', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input);
      const ok = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
      if (url.endsWith('/api/v1/system/status')) {
        return ok({
          version: '0.1.0',
          db: { ok: true, journal_mode: 'wal', fts5_enabled: true, schema_version: 1 },
          worker: { state: 'ready', capabilities: { pptx: true, pdf: true } },
          providers: { deepseek: false, vision: false, cloud_asr: false },
          checked_at: '',
        });
      }
      if (url.endsWith('/api/v1/jobs/incomplete')) return ok({ jobs: [] });
      if (url.endsWith('/api/v1/courses')) return ok({ courses: [] });
      return ok({});
    });

    const bridge: DesktopBridge = {
      getCoreEndpoint: vi.fn().mockResolvedValue({ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }),
      toggleOverlay: vi.fn().mockResolvedValue({ visible: false }),
      saveSecrets: vi.fn().mockResolvedValue({ saved: true, encryptedWithOS: true }),
      onShortcutAction: vi.fn().mockReturnValue(() => {}),
    };

    render(<App bridge={bridge} />);
    expect(await screen.findByText(/30 秒完成首启配置/)).toBeInTheDocument();
  });

  it('shows partial OCR progress, resumes the saved document and refreshes the recognized page', async () => {
    const lecture = { id: 'l1', course_id: 'c1', title: 'Lecture' };
    const document = { id: 'd1', lecture_id: 'l1', title: 'Scan.pdf', page_count: 2 };
    const paused = { state: 'paused', target_id: 'd1', progress_current: 1, progress_total: 2, error_code: 'ocr_unavailable' };
    const done = { ...paused, state: 'done', progress_current: 2, error_code: '' };
    let resumed = false;
    let reads = 0;
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      const response = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
      if (path === '/api/v1/courses') return response({ courses: [{ id: 'c1', code: 'SCAN', title: 'Scans' }] });
      if (path === '/api/v1/courses/c1/lectures') return response({ lectures: [lecture] });
      if (path === '/api/v1/lectures/l1/review') {
        return response({
          lecture, bookmarks: [], segments: [], active_document_id: 'd1',
          documents: [{ ...document, parse_status: reads ? 'ready' : 'partial' }],
          document_job: reads ? done : resumed ? { ...paused, state: 'running' } : paused,
          pages: [{ id: 'p2', page_no: 2, raw_text: '', enhanced_markdown: reads ? 'Recognized from existing scan' : '',
            needs_vision: true, vision_status: reads ? 'vision_api' : 'text_only' }],
        });
      }
      if (path === '/api/v1/documents/d1/process' && init?.method === 'POST') {
        resumed = true;
        return response({ document, job: { ...paused, state: 'queued' } }, 202);
      }
      if (path === '/api/v1/documents/d1/process') {
        reads++;
        return response({ document: { ...document, parse_status: 'ready' }, job: done });
      }
      if (path === '/api/v1/lectures/l1/snapshots') return response({ snapshots: [] });
      throw new Error(`Unexpected request ${path}`);
    });
    render(<ReviewView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);
    expect(await screen.findByText(/课件识别已暂停.*1\/2/)).toBeVisible();
    await userEvent.click(screen.getByRole('button', { name: '继续识别课件' }));
    expect(await screen.findByText('Recognized from existing scan', {}, { timeout: 4500 })).toBeVisible();
    expect(fetch.mock.calls.filter(([url, init]) => String(url).endsWith('d1/process') && init?.method === 'POST')).toHaveLength(1);
  });

  it('ignores a stale lecture review after switching courses', async () => {
    const response = (body: unknown) => new Response(JSON.stringify(body));
    const lecture = (id: string) => ({ id: `lecture-${id}`, course_id: id, title: `Lecture ${id}`, audio_auto_delete: false });
    const review = (id: string) => response({ lecture: lecture(id), documents: [], pages: [], segments: [], bookmarks: [], active_document_id: '', summary_markdown: `Summary ${id}` });
    let replyA!: (res: Response) => void;
    const courseA = new Promise<Response>(resolve => { replyA = resolve; });
    let replyB!: (res: Response) => void;
    const courseB = new Promise<Response>(resolve => { replyB = resolve; });
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const path = new URL(String(input)).pathname;
      if (path === '/api/v1/courses') return response({ courses: ['a', 'b'].map(id => ({ id, code: id, title: id })) });
      if (path === '/api/v1/courses/a/lectures') return response({ lectures: [lecture('a')] });
      if (path === '/api/v1/courses/b/lectures') return response({ lectures: [lecture('b')] });
      if (path === '/api/v1/lectures/lecture-a/review') return courseA;
      if (path === '/api/v1/lectures/lecture-b/review') return (await courseB).clone();
      throw new Error(`Unexpected request ${path}`);
    });

    const user = userEvent.setup();
    render(<ReviewView endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }} />);
    await waitFor(() => expect(fetch.mock.calls.some(([url]) => String(url).endsWith('/lecture-a/review'))).toBe(true));
    await user.selectOptions(screen.getByLabelText('选择课程'), 'b');
    await waitFor(() => expect(fetch.mock.calls.some(([url]) => String(url).endsWith('/lecture-b/review'))).toBe(true));
    await act(async () => replyA(review('a')));
    expect(screen.queryByText('Summary a')).toBeNull();
    await act(async () => replyB(review('b')));
    expect(await screen.findByText('Summary b')).toBeVisible();
  });
});
