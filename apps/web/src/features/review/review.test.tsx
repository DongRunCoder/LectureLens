import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { App } from '../../App';
import type { DesktopBridge } from '../../shared/desktop';
import { ReviewView } from './ReviewView';

describe('Phase 1c Onboarding & Phase 1d 3-Column Review Workbench', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('displays 3-column slide review, Diff Guard warning, one-click revert, and privacy auto-delete toggle', async () => {
    let reverted = false;
    let autoDelete = false;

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
          lecture: { id: 'l1', course_id: 'c1', title: 'Week 3 Hessian', source_type: 'live', status: 'repaired', duration_ms: 12000, audio_auto_delete: autoDelete, bookmark_count: 1, confused_count: 1, created_at: '' },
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
              is_user_verified: reverted,
              created_at: '',
            },
          ],
          bookmarks: [{ id: 'b1', lecture_id: 'l1', tag: 'confused', timestamp_ms: 7000, note: '推导没懂', resolved: false, created_at: '' }],
        });
      }
      if (url.endsWith('/api/v1/segments/s1/revert') && method === 'POST') {
        reverted = true;
        return ok({ reverted: true });
      }
      if (url.endsWith('/api/v1/lectures/l1/settings') && method === 'PATCH') {
        autoDelete = JSON.parse(String(init?.body)).audio_auto_delete;
        return ok({ updated: true, audio_auto_delete: autoDelete });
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

    await userEvent.click(screen.getByLabelText(/精修后自动清理原声录音/));
    await waitFor(() => {
      expect(autoDelete).toBe(true);
    });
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
});
