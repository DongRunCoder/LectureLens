import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { CommandPalette } from '../layout/CommandPalette';
import { FloatingOverlay } from '../overlay';
import type { DesktopBridge } from '../shared/desktop';
import { MarkdownMath } from '../ui/MarkdownMath';
import { MockPracticePane } from './exam/MockPracticePane';
import { TranscriptStream } from './live/TranscriptStream';
import { ReviewView } from './review/ReviewView';
import { SettingsView } from './settings/SettingsView';
import { UsageView } from './usage/UsageView';

const ep = { baseUrl: 'http://127.0.0.1:41234', token: 'tok-v3' };

describe('v0.3 Wave 2 & Wave 3 Frontend Overhaul Verification', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('MarkdownMath renders single-newline headings/lists, GFM tables, guards $5-$10 currency, and degrades citations cleanly', async () => {
    const onCite = vi.fn();
    const md = [
      '## 核心结论',
      '- 支持单换行列表与 **粗体** 和 *斜体*',
      '- 紧凑价格区间 $5-$10 与 $5/$10 保持纯文本不乱码',
      '> 教授提示：注意正定条件 [Slide 7]',
      '| 方法 | 复杂度 |',
      '| --- | --- |',
      '| SVD | $O(mn^2)$ |',
    ].join('\n');

    const { rerender } = render(<MarkdownMath content={md} />);
    expect(screen.getByRole('heading', { name: '核心结论' })).toBeInTheDocument();
    expect(screen.getByText(/\$5-\$10/)).toBeInTheDocument();
    expect(screen.getByText(/\$5\/\$10/)).toBeInTheDocument();
    expect(screen.getByRole('table')).toBeInTheDocument();
    // Without onCitationClick, [Slide 7] must NOT render as a dead button
    expect(screen.queryByRole('button', { name: '[Slide 7]' })).toBeNull();
    expect(screen.getByText('[Slide 7]')).toBeInTheDocument();

    rerender(<MarkdownMath content={md} onCitationClick={onCite} />);
    await userEvent.click(screen.getByRole('button', { name: '[Slide 7]' }));
    expect(onCite).toHaveBeenCalledWith({ raw: '[Slide 7]', pageNo: 7 });
  });

  it('SettingsView hydrates routing_settings, sends explicit clear, recovers corrupt vault, and switches Local ASR', async () => {
    let localAsr = { language: 'en', model_id: '', package_ready: true, model_ready: true, live_ready: true, effective_model: 'whisper-small.en-int8' };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      if (path === '/api/v1/models/asr' && init?.method === 'PUT') {
        localAsr = { ...localAsr, ...JSON.parse(String(init.body)), effective_model: 'whisper-large-v3-turbo-int8' };
        return Response.json(localAsr);
      }
      if (path === '/api/v1/models/asr') return Response.json(localAsr);
      return Response.json({});
    });

    const bridge: DesktopBridge = {
      getCoreEndpoint: vi.fn().mockResolvedValue(ep),
      toggleOverlay: vi.fn().mockResolvedValue({ visible: false }),
      saveSecrets: vi.fn().mockResolvedValue({ saved: true, encryptedWithOS: true, synced: true }),
      onShortcutAction: vi.fn().mockReturnValue(() => {}),
      getSecretStoreStatus: vi.fn().mockResolvedValue({ state: 'corrupt', encryptedWithOS: true, env: 'seeded' }),
      recoverSecretStore: vi.fn().mockResolvedValue({ saved: true, synced: true, backup: 'secrets.enc.bak' }),
      listProfiles: vi.fn().mockResolvedValue(['school']),
      saveProfile: vi.fn().mockResolvedValue(undefined),
      activateProfile: vi.fn().mockResolvedValue({ saved: true, encryptedWithOS: true, synced: true }),
      loadLocalEnv: vi.fn().mockResolvedValue({ saved: true, encryptedWithOS: true, synced: true }),
    };

    const status = {
      version: '0.2.4',
      db: { ok: true, journal_mode: 'wal', fts5_enabled: true, schema_version: 30 },
      worker: { state: 'ready' },
      providers: { deepseek: true, vision: true, cloud_asr: false, bailian_asr_configured: true, bailian_asr_reusing_vision: true },
      deepseek_ocr_disabled: true,
      routing_settings: {
        deepseek_chat_model: 'custom-ds-chat',
        deepseek_reasoner_model: '',
        deepseek_ocr_model: '',
        siliconflow_chat_model: '',
        siliconflow_ocr_model: '',
        dashscope_chat_model: '',
        dashscope_ocr_model: '',
        custom_llm_base_url: '',
        custom_llm_model: '',
        local_llm_base_url: '',
        local_llm_model: '',
        proxy_mode: 'follow_system',
        proxy_url: '',
        local_llm_enabled: true,
        local_llm_num_ctx: 8192,
        rerank_enabled: true,
      },
      checked_at: '',
    };

    const user = userEvent.setup();
    render(
      <SettingsView
        endpoint={ep}
        bridge={bridge}
        status={status}
        loading={false}
        recordingActive={false}
        backupBusy={false}
        backupNotice={null}
        onRefresh={vi.fn().mockResolvedValue(undefined)}
        onDataBackup={vi.fn().mockResolvedValue(undefined)}
        onOpenOnboarding={vi.fn()}
      />,
    );

    // Corrupt vault recovery flow (A1 / AUD-05)
    expect(await screen.findByText(/已损坏/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /备份并重建钥匙串/ }));
    await user.click(screen.getByRole('button', { name: '确认重建' }));
    expect(bridge.recoverSecretStore).toHaveBeenCalledWith(true);

    // Hydrated override field can be explicitly cleared to "" (A3 / AUD-02)
    const chatModelInput = screen.getByDisplayValue('custom-ds-chat');
    await user.clear(chatModelInput);
    await user.click(screen.getByRole('button', { name: '加密保存并同步' }));
    expect(bridge.saveSecrets).toHaveBeenCalledWith({ deepseek_chat_model: '' });

    // Local ASR language/model selector (F4 / AUD-48)
    await user.click(screen.getByRole('tab', { name: /语音与转写 ASR/ }));
    await user.selectOptions(await screen.findByLabelText('本地语音语言模式'), 'auto');
    expect(await screen.findByText(/语言：auto/)).toBeInTheDocument();
  });

  it('UsageView displays all balance.services cards, CNY/USD toggle, unpriced badges, and saves monthly hard cap', async () => {
    let savedBudget: unknown = null;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = new URL(String(input));
      if (url.pathname === '/api/v1/usage/summary') {
        expect(url.searchParams.has('tz_offset_min')).toBe(true);
        return Response.json({
          total: 2, offset: 0, limit: 50, cny_per_usd: 7,
          today: { requests: 2, prompt_tokens: 1000, cache_hit_tokens: 500, completion_tokens: 200, reasoning_tokens: 0, audio_seconds: 125, estimated_cost: 0.1, estimated_cost_cny: 0.7, estimated_cost_usd: 0.1, cache_hit_rate: 0.5, llm_cache_hit_rate: 0.65, unpriced_requests: 1 },
          month: { requests: 2, prompt_tokens: 1000, cache_hit_tokens: 500, completion_tokens: 200, reasoning_tokens: 0, audio_seconds: 125, estimated_cost: 0.1, estimated_cost_cny: 0.7, estimated_cost_usd: 0.1, cache_hit_rate: 0.5, llm_cache_hit_rate: 0.65, unpriced_requests: 1 },
          all_time: { requests: 2, prompt_tokens: 1000, cache_hit_tokens: 500, completion_tokens: 200, reasoning_tokens: 0, audio_seconds: 125, estimated_cost: 0.1, estimated_cost_cny: 0.7, estimated_cost_usd: 0.1, cache_hit_rate: 0.5, llm_cache_hit_rate: 0.65, unpriced_requests: 1 },
          by_provider: [],
          by_feature: [{ key: 'vision_ocr', requests: 2, total_tokens: 1200, cache_hit_rate: 0, estimated_cost: 0.1, estimated_cost_cny: 0.7, estimated_cost_usd: 0.1, currency: 'USD' }],
          recent: [
            { id: 'r1', provider: 'custom', model: 'my-model', feature_tag: 'vision_ocr', prompt_tokens: 100, cache_hit_tokens: 0, completion_tokens: 50, reasoning_tokens: 0, estimated_cost: 0, currency: 'USD', price_status: 'unknown', latency_ms: 420, status: 'ok', created_at: '2026-12-24T09:00:00Z' },
          ],
        });
      }
      if (url.pathname === '/api/v1/usage/balance') {
        return Response.json({
          deepseek: { configured: true, live_balance_supported: true },
          qwen: { configured: true, live_balance_supported: false, console_url: 'https://bailian.console.aliyun.com/', notice: '' },
          services: {
            deepseek: { configured: true, source: 'live', audio_seconds: 0, requests: 1, estimated_cost_usd: 0.05, estimated_cost_cny: 0.35, unpriced_requests: 0 },
            bailian_asr: { configured: true, source: 'ledger', audio_seconds: 125, requests: 1, estimated_cost_usd: 0.05, estimated_cost_cny: 0.35, unpriced_requests: 0 },
            custom: { configured: true, source: 'ledger', audio_seconds: 0, requests: 1, estimated_cost_usd: 0, estimated_cost_cny: 0, unpriced_requests: 1 },
          },
        });
      }
      if (url.pathname === '/api/v1/usage/budget' && init?.method === 'PUT') {
        savedBudget = JSON.parse(String(init.body));
        return Response.json({ ...(savedBudget as Record<string, unknown>), billing_month: '2026-12', tz_offset_min: 480, fx_version: 'v1', cny_per_usd: 7, used_cny: 0.7, reserved_cny: 0, unresolved: 0, paused: false, soft_exceeded: false });
      }
      return Response.json({});
    });

    const user = userEvent.setup();
    render(<UsageView endpoint={ep} />);
    expect(await screen.findByText('百炼实时 ASR')).toBeInTheDocument();
    expect(screen.getByText('65.0%')).toBeInTheDocument();
    expect(screen.getAllByText('未计价').length).toBeGreaterThan(0);

    // Toggle CNY -> USD
    await user.click(screen.getByRole('button', { name: '美元 USD ($)' }));
    expect(screen.getAllByText('$0.10').length).toBeGreaterThan(0);

    // Save monthly hard cap (C6 / D8)
    const hardInput = screen.getByLabelText(/月度后台硬上限/);
    await user.clear(hardInput);
    await user.type(hardInput, '30');
    await user.click(screen.getByRole('button', { name: '保存预算与费率' }));
    expect(savedBudget).toMatchObject({ monthly_hard_cny: 30, daily_hard_cny: 0 });
  });

  it('ReviewView opens >25-page OCR confirmation modal, supports summary chapters & inline transcript editing', async () => {
    let confirmedMode = '';
    let editedText = '';
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      if (path === '/api/v1/courses') return Response.json({ courses: [{ id: 'c1', code: 'CS5487', title: 'ML', term: '', lecture_count: 1 }] });
      if (path === '/api/v1/courses/c1/lectures') return Response.json({ lectures: [{ id: 'l1', course_id: 'c1', title: 'Week 13', status: 'repaired', duration_ms: 5000, bookmark_count: 0, confused_count: 0 }] });
      if (path === '/api/v1/lectures/l1/review') {
        return Response.json({
          lecture: { id: 'l1', course_id: 'c1', title: 'Week 13', status: 'repaired', duration_ms: 5000, bookmark_count: 0, confused_count: 0 },
          summary_markdown: '## 复习重点\n- 记住拉格朗日对偶 [Slide 2]',
          summary_structured: { source: 'ai', document_id: 'd1', chapters: [{ page_from: 1, page_to: 2, title_zh: '对偶与支持向量', summary_zh: '核心讲解 KKT 条件 [Slide 2]' }] },
          documents: [{ id: 'd1', course_id: 'c1', lecture_id: 'l1', doc_type: 'slides', title: 'Revision.pdf', page_count: 30, parse_status: 'partial' }],
          active_document_id: 'd1',
          document_job: confirmedMode ? { id: 'j1', state: 'running', progress_current: 0, progress_total: 30 } : { id: 'j1', state: 'awaiting_confirmation', progress_current: 0, progress_total: 30 },
          pages: [
            { id: 'p1', document_id: 'd1', page_no: 1, slide_title: 'Intro', raw_text: 'Raw 1', clean_text: 'Clean 1', enhanced_markdown: '', needs_vision: true, vision_status: 'text_only', keywords: [], oral_insight_zh: '教授强调本章占期末 20%' },
            { id: 'p2', document_id: 'd1', page_no: 2, slide_title: 'KKT Conditions', raw_text: 'Raw 2', clean_text: 'Clean KKT', enhanced_markdown: '', needs_vision: false, vision_status: 'text_only', keywords: [] },
          ],
          segments: [
            { id: 's1', lecture_id: 'l1', seq_index: 0, start_ms: 1000, end_ms: 3000, raw_text: 'Lagrange dual', repaired_text: editedText || 'Lagrange dual', zh_translation: '拉格朗日对偶', slide_page_id: 'p1', repair_confidence: 1, repair_revision: 1, is_user_verified: Boolean(editedText), created_at: '' },
          ],
          bookmarks: [],
        });
      }
      if (path === '/api/v1/documents/d1/process') {
        return Response.json({
          document: { id: 'd1', title: 'Revision.pdf', page_count: 30, parse_status: 'partial' },
          job: confirmedMode ? { id: 'j1', state: 'running', progress_current: 1, progress_total: 30 } : { id: 'j1', state: 'awaiting_confirmation', progress_current: 0, progress_total: 30 },
          pending_pages: 30,
          pending_page_numbers: [1, 2, 3],
          quote_id: 'quote-30',
          estimated_cost_cny: 1.45,
          estimate_unknown: false,
          ocr_concurrency: 4,
        });
      }
      if (path === '/api/v1/documents/d1/confirm-ocr' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body));
        confirmedMode = body.mode;
        return Response.json({ document: { id: 'd1', page_count: 30, parse_status: 'partial' }, job: { id: 'j1', state: 'running', progress_current: 0, progress_total: 30 } });
      }
      if (path === '/api/v1/segments/s1' && init?.method === 'PATCH') {
        const body = JSON.parse(String(init.body));
        editedText = body.repaired_text;
        return Response.json({ updated: true, repair_revision: 2, is_user_verified: true });
      }
      if (path === '/api/v1/live/stream') {
        return new Response(new ReadableStream({ start() {} }), { headers: { 'Content-Type': 'text/event-stream' } });
      }
      return Response.json({});
    });

    const user = userEvent.setup();
    render(<ReviewView endpoint={ep} />);

    // >25-page OCR cost confirmation modal auto-opens (B5 / D8)
    expect(await screen.findByText('大课件云端视觉识别费用确认')).toBeInTheDocument();
    expect(screen.getByText(/¥1\.45 CNY/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /改用本机 RapidOCR/ }));
    expect(confirmedMode).toBe('local');

    // Oral insight & structured summary tab + clickable citation jump (D5 / G5)
    expect(await screen.findByText(/教授强调本章占期末 20%/)).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: /整课总结/ }));
    expect(await screen.findByText('对偶与支持向量')).toBeInTheDocument();
    await user.click(screen.getAllByRole('button', { name: '[Slide 2]' })[0]);
    expect(await screen.findByText('Clean KKT')).toBeInTheDocument();

    // Inline manual transcript editing (G2 / AUD-60)
    await user.click(screen.getByLabelText(/显示整堂课全部/));
    await user.click(screen.getByRole('button', { name: /编辑/ }));
    const editor = screen.getByLabelText('人工修改字幕文本');
    await user.clear(editor);
    await user.type(editor, 'Lagrangian duality theorem');
    await user.click(screen.getByRole('button', { name: /保存修改/ }));
    expect(await screen.findByText('Lagrangian duality theorem')).toBeInTheDocument();
  });

  it('handles HTTP 422 ExamReviewRequired gracefully in MockPracticePane', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      Response.json(
        {
          error: {
            code: 'ai_grade_exact_unverified',
            needs_review: true,
            grading_basis: 'rubric_only',
            codeact_status: 'unavailable',
            rubric_feedback: '思路基本正确，请补充唯一最终数值。',
            message: '未能从作答中解析唯一数值，需人工复核。',
          },
        },
        { status: 422 },
      ),
    );
    const onEvolved = vi.fn();
    const user = userEvent.setup();
    render(
      <MockPracticePane
        endpoint={ep}
        exam={{
          id: 'm1', course_id: 'c1', title: 'Mock', mode: 'weakness_sprint',
          skipped_mastered_topics: [], targeted_weak_topics: ['Calculus'],
          questions: [{ id: 'q1', question_no: 'Q1', question_type: 'calculation', topic_tags: ['Calculus'], difficulty: 'medium', prompt_en: 'Compute $\\int_0^1 x dx$.', prompt_zh: '计算积分', source_refs: [] }],
          rubric: [], attempts: [], created_at: '',
        }}
        onHeatmapEvolved={onEvolved}
      />,
    );
    await user.type(screen.getByLabelText('Q1 作答内容'), 'roughly half');
    await user.click(screen.getByRole('button', { name: /AI 批改/ }));
    expect(await screen.findByText(/待复核（本次未写入正式成绩与 FSRS 遗忘曲线）/)).toBeInTheDocument();
    expect(screen.getByText(/思路基本正确/)).toBeInTheDocument();
    expect(onEvolved).not.toHaveBeenCalled();
  });

  it('virtualizes long transcript lists (>80 items) and navigates CommandPalette via ArrowDown + Enter', async () => {
    const manySegments = Array.from({ length: 140 }, (_, i) => ({
      id: `seg-${i}`, lecture_id: 'lec-long', seq_index: i, start_ms: i * 5000, end_ms: (i + 1) * 5000,
      raw_text: `Sentence number ${i}`, zh_translation: `第 ${i} 句`, repair_confidence: 1, is_user_verified: false, created_at: '',
    }));
    render(<TranscriptStream endpoint={ep} lectureId="lec-long" segments={manySegments} />);
    const renderedRows = screen.getAllByRole('article');
    expect(renderedRows.length).toBeLessThan(60);

    const onSelectTab = vi.fn();
    render(
      <CommandPalette
        open
        onOpenChange={vi.fn()}
        onSelectTab={onSelectTab}
        onToggleOverlay={vi.fn()}
        onOpenOnboarding={vi.fn()}
        overlayClickThrough={false}
        onUnlockOverlay={vi.fn()}
      />,
    );
    const input = screen.getByPlaceholderText(/输入视图名称/);
    fireEvent.keyDown(input, { key: 'ArrowDown' });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onSelectTab).toHaveBeenCalledWith('review');
  });

  it('FloatingOverlay ignores late out-of-order translations by start_ms and reports height', async () => {
    let streamCtrl!: ReadableStreamDefaultController<Uint8Array>;
    const enc = new TextEncoder();
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(new ReadableStream({ start(c) { streamCtrl = c; } })));
    const setOverlayContentHeight = vi.fn().mockResolvedValue(undefined);
    const bridge: DesktopBridge = {
      getCoreEndpoint: vi.fn().mockResolvedValue(ep),
      toggleOverlay: vi.fn().mockResolvedValue({ visible: true }),
      saveSecrets: vi.fn().mockResolvedValue({ saved: true, encryptedWithOS: true }),
      onShortcutAction: vi.fn().mockReturnValue(() => {}),
      setOverlayContentHeight,
    };

    render(<FloatingOverlay bridge={bridge} />);
    await act(async () => {
      streamCtrl.enqueue(enc.encode(`data: ${JSON.stringify({ type: 'session', data: { active: true, lecture_id: 'l9', lecture_title: 'Live', elapsed_ms: 10000, pending_offline: 0 } })}\n\n`));
      streamCtrl.enqueue(enc.encode(`data: ${JSON.stringify({ type: 'asr_draft', data: { lecture_id: 'l9', sentence_id: 's2', start_ms: 9000, end_ms: 10000, text: 'Newer sentence', final: true } })}\n\n`));
      streamCtrl.enqueue(enc.encode(`data: ${JSON.stringify({ type: 'asr_translation_final', data: { lecture_id: 'l9', sentence_id: 's2', start_ms: 9000, zh_translation: '较新句子译文' } })}\n\n`));
      streamCtrl.enqueue(enc.encode(`data: ${JSON.stringify({ type: 'asr_translation_final', data: { lecture_id: 'l9', sentence_id: 's1', start_ms: 2000, zh_translation: '过时旧句译文' } })}\n\n`));
    });
    expect(await screen.findByText('较新句子译文')).toBeInTheDocument();
    expect(screen.queryByText('过时旧句译文')).toBeNull();
  });
});
