import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { App } from '../App';
import { FloatingOverlay } from '../overlay';
import type { DesktopBridge, OverlayPreferences } from '../shared/desktop';
import { AccentEvolutionPanel } from './agentops/AccentEvolutionPanel';
import { GoldenEvalPanel } from './agentops/GoldenEvalPanel';
import { ExamSprintPanel } from './exam/ExamSprintPanel';

const ep = { baseUrl: 'http://127.0.0.1:41234', token: 'tok-ui' };

function makeBridge(prefs: OverlayPreferences = { opacity: 0.92, fontSize: 'md', clickThrough: false }): DesktopBridge {
  let current = { ...prefs };
  return {
    getCoreEndpoint: vi.fn().mockResolvedValue(ep),
    toggleOverlay: vi.fn().mockResolvedValue({ visible: true }),
    saveSecrets: vi.fn().mockResolvedValue({ saved: true, encryptedWithOS: true, synced: true }),
    onShortcutAction: vi.fn().mockReturnValue(() => {}),
    getPlatformInfo: vi.fn().mockResolvedValue({ platform: 'win32', isMaximized: false, systemTheme: 'light' }),
    getOverlayPreferences: vi.fn().mockImplementation(async () => current),
    setOverlayPreferences: vi.fn().mockImplementation(async patch => {
      current = { ...current, ...patch };
      return current;
    }),
    setOverlayMousePassthrough: vi.fn().mockResolvedValue(undefined),
    windowMinimize: vi.fn().mockResolvedValue(undefined),
    windowToggleMaximize: vi.fn().mockResolvedValue({ maximized: true }),
    windowClose: vi.fn().mockResolvedValue(undefined),
  };
}

describe('LectureLens macOS UI & Phase 1–3 Integration', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    document.documentElement.classList.remove('dark');
  });

  it('renders circuit breaker health lights, local model center, and theme toggle in AppShell', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input);
      if (url.endsWith('/api/v1/system/status')) {
        return Response.json({
          version: '0.2.4',
          db: { ok: true, journal_mode: 'wal', fts5_enabled: true, schema_version: 23 },
          worker: { state: 'ready', capabilities: { pptx: true, pdf: true, rapidocr: true, faster_whisper: true, sympy: true } },
          providers: { deepseek: true, vision: false, cloud_asr: false, chat_chain: ['DeepSeek 官方'] },
          features: { streaming_llm: true, circuit_breaker: true, local_ollama: true, model_manager: true, durable_workflow: true },
          routes_health: [{ capability: 'chat', provider: 'deepseek', model: 'deepseek-chat', circuit_state: 'healthy', last_error: '' }],
          local_llm: { detected: true, runtime: 'ollama', base_url: 'http://127.0.0.1:11434/v1', models: ['qwen3:8b'] },
          onboarding_needed: false,
          checked_at: '2026-12-21T14:00:00Z',
        });
      }
      if (url.endsWith('/api/v1/models/catalog')) {
        return Response.json({
          models: [{ id: 'whisper-small.en-int8', state: 'available', downloaded_bytes: 0, total_bytes: 240_000_000, installed: false }],
          mirrors: { hf_mirror: 'https://hf-mirror.com' },
        });
      }
      if (url.endsWith('/api/v1/models/events')) {
        return new Response('', { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      if (url.endsWith('/api/v1/jobs/incomplete')) return Response.json({ jobs: [] });
      if (url.endsWith('/api/v1/courses')) return Response.json({ courses: [{ id: 'c1', code: 'CS229', title: 'ML', term: '2026', lecture_count: 0 }] });
      return Response.json({ lectures: [] });
    });

    const user = userEvent.setup();
    render(<App bridge={makeBridge()} />);
    await user.click(await screen.findByRole('button', { name: '设置与系统自检' }));
    await user.click(await screen.findByRole('tab', { name: /系统自检与备份/ }));
    expect(await screen.findByText('实时路由与熔断器健康状态')).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: /本地引擎与代理/ }));
    expect(await screen.findByText('whisper-small.en-int8')).toBeInTheDocument();
    expect(screen.getByText(/qwen3:8b/)).toBeInTheDocument();

    const themeBtn = screen.getByRole('button', { name: '切换浅色或深色主题' });
    await user.click(themeBtn); // system -> light
    await user.click(themeBtn); // light -> dark
    expect(document.documentElement.classList.contains('dark')).toBe(true);
  });

  it('keeps previous subtitle visible during new draft and toggles anti-deadlock click-through in Overlay v2', async () => {
    const encoder = new TextEncoder();
    const stream = new ReadableStream({
      start(controller) {
        controller.enqueue(encoder.encode(`data: ${JSON.stringify({ type: 'session', data: { active: true, lecture_id: 'l1', lecture_title: 'Week 4', elapsed_ms: 12000, pending_offline: 0 } })}\n\n`));
        controller.enqueue(encoder.encode(`data: ${JSON.stringify({ type: 'segment', data: { id: 's1', lecture_id: 'l1', seq_index: 0, start_ms: 1000, end_ms: 4000, raw_text: 'Eigenvalues define principal directions.', zh_translation: '特征值定义了主方向。', repair_confidence: 1, is_user_verified: false, created_at: '' } })}\n\n`));
        controller.enqueue(encoder.encode(`data: ${JSON.stringify({ type: 'asr_draft', data: { lecture_id: 'l1', sentence_id: 'sent-2', start_ms: 5000, end_ms: 7000, text: 'Now consider singular value decomposition', final: true } })}\n\n`));
        controller.enqueue(encoder.encode(`data: ${JSON.stringify({ type: 'asr_translation_delta', data: { lecture_id: 'l1', sentence_id: 'sent-2', delta: '现在考虑奇异值分解', latency_ms: 680 } })}\n\n`));
      },
    });
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } }));
    const bridge = makeBridge();
    const user = userEvent.setup();
    render(<FloatingOverlay bridge={bridge} />);

    expect(await screen.findByText(/Eigenvalues define principal directions\./)).toBeInTheDocument();
    expect(await screen.findByText('Now consider singular value decomposition')).toBeInTheDocument();
    expect(await screen.findByText('现在考虑奇异值分解')).toBeInTheDocument();
    expect(screen.getByText('680ms')).toBeInTheDocument();

    await user.click(screen.getByTitle('锁定点击穿透（按 Ctrl+Shift+U 解锁）'));
    expect(bridge.setOverlayPreferences).toHaveBeenCalledWith({ clickThrough: true });
    expect(await screen.findByText(/解锁 \(Ctrl\+Shift\+U\)/)).toBeInTheDocument();
  });

  it('runs ExamSprintPanel HITL approval and GoldenEval / AccentEvolution panels', async () => {
    let runState = 'waiting_approval';
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      if (url.includes('/api/v1/workflows/exam-sprint') && method === 'POST') return Response.json({ run_id: 'wf-001' }, { status: 202 });
      if (url.includes('/api/v1/workflows/wf-001/approve') && method === 'POST') {
        runState = 'completed';
        return Response.json({ run_id: 'wf-001' }, { status: 202 });
      }
      if (url.includes('/api/v1/workflows/wf-001/stream')) {
        const snapshot = {
          run_id: 'wf-001', course_id: 'c1', status: runState, max_cost_usd: 0.15, max_llm_calls: 25, cost_usd: 0.02, llm_calls: 3,
          plan: { focus_topics: ['Bayes theorem'], question_count: 4 },
          steps: [{ id: 'st1', step: 'planner', question_index: 0, attempt: 0, input_summary: 'plan', output: { focus_topics: ['Bayes theorem'], question_count: 4 }, latency_ms: 420, tokens: 300, cost_usd: 0.002 }],
        };
        return new Response(`event: ${runState}\ndata: ${JSON.stringify(snapshot)}\n\n`, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      if (url.includes('/api/v1/workflows/wf-001')) {
        return Response.json({
          run_id: 'wf-001', course_id: 'c1', status: runState, max_cost_usd: 0.15, max_llm_calls: 25, cost_usd: 0.02, llm_calls: 3,
          plan: { focus_topics: ['Bayes theorem'], question_count: 4 },
          steps: [{ id: 'st1', step: 'planner', question_index: 0, attempt: 0, input_summary: 'plan', output: { focus_topics: ['Bayes theorem'], question_count: 4 }, latency_ms: 420, tokens: 300, cost_usd: 0.002 }],
        });
      }
      if (url.includes('/api/v1/workflows')) return Response.json({ runs: [{ run_id: 'wf-001', status: runState, course_id: 'c1' }] });
      if (url.includes('/api/v1/evals/golden') && method === 'GET') {
        return Response.json({
          cases: [
            { id: 'g1', course_id: 'c1', skill_id: 'math', source_kind: 'manual', source_id: '', input_context: 'Calculate 2+2', expected_citations: [], expected_tool_calls: [], expected_scalar_or_rubric: '4', created_at: '' },
            { id: 'g2', course_id: 'c1', skill_id: 'math', source_kind: 'qa', source_id: 'm1', input_context: { question: 'Prove PSD Hessian implies convexity' }, expected_citations: [], expected_tool_calls: ['hybrid_rag'], expected_scalar_or_rubric: { rubric: 'Check eigenvalues >= 0' }, created_at: '' },
          ],
        });
      }
      if (url.includes('/api/v1/rsi/accent-candidates') && method === 'GET') {
        return Response.json({ candidates: [{ id: 'ac1', course_id: 'c1', original: 'I can value', correction: 'Eigenvalue', frequency: 3, confidence: 0.91, context: 'linear algebra', status: 'pending', revision: 1 }] });
      }
      if (url.includes('/apply')) return Response.json({ ok: true });
      return Response.json({});
    });

    const user = userEvent.setup();
    render(
      <>
        <ExamSprintPanel endpoint={ep} courseId="c1" suggestedTopics={['Bayes theorem']} />
        <GoldenEvalPanel endpoint={ep} skillId="math" />
        <AccentEvolutionPanel endpoint={ep} />
      </>,
    );

    await user.click(screen.getByRole('button', { name: /启动冲刺包/ }));
    expect(await screen.findByText(/HITL 人工审批/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /按原规划直接执行/ }));
    await waitFor(() => expect(screen.getByText('已完成')).toBeInTheDocument());

    expect(await screen.findByText('Calculate 2+2')).toBeInTheDocument();
    expect(await screen.findByText('I can value')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /应用/ }));
    expect(await screen.findByText(/沉淀至本课实时热词库/)).toBeInTheDocument();
  });
});
