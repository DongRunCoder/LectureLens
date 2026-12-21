import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { AgentOpsView } from './AgentOpsView';
import { EcosystemView } from '../ecosystem/EcosystemView';
import { CrossCourseROIPanel } from '../tutor/CrossCourseROIPanel';
import { TutorGraphView } from '../tutor/TutorGraphView';

const endpoint = { baseUrl: 'http://127.0.0.1:41234', token: 'tok-agentic' };

describe('LectureLens v2 Agentic UI Views', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('scopes alias proposals to the selected course and discards older trace responses', async () => {
    const reply = (data: unknown) => Response.json(data);
    const traces = ['first', 'second'].map(id => ({
      id, agent_type: 'rsi_evolve', input_summary: `trace request ${id}`,
      status: 'ok', total_steps: 1, latency_ms: 1, estimated_cost: 0,
    }));
    const detail = (i: number) => reply({
      run: traces[i],
      spans: [{ id: `span-${i}`, seq_index: 1, name: `trace result ${i}`, span_type: 'verify', status: 'ok', latency_ms: 0 }],
    });
    let respondFirst!: (res: Response) => void;
    const delayed = new Promise<Response>(resolve => { respondFirst = resolve; });
    let evolvedRequest: unknown;
    const draft = {
      id: 'draft', status: 'draft', target_type: 'codeact_macro', target_id: '',
      summary_zh: '草稿已保存。', baseline_score: 0, best_score: 0, cost_usd: 0,
      candidates: [{ id: 'draft-gen', generation: 1, decision: 'draft', decision_reason: '等待行为评测', patch_diff: 'print(1)' }],
    };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const path = new URL(String(input)).pathname;
      switch (path) {
        case '/api/v1/agent/traces': return reply({ runs: traces });
        case '/api/v1/agent/traces/first': return delayed;
        case '/api/v1/agent/traces/second': return detail(1);
        case '/api/v1/evals/runs': return reply({ runs: [] });
        case '/api/v1/skills': return reply({ skills: [{ id: 'custom-academic', name: 'Custom' }] });
        case '/api/v1/courses': return reply({ courses: [{ id: 'c1', code: 'FIN401', title: 'Alpha' }, { id: 'c2', code: 'FIN402', title: 'Beta' }] });
        case '/api/v1/rsi/cycles': return reply({ cycles: [draft] });
        case '/api/v1/rsi/signals': return reply({ signals: [] });
        case '/api/v1/rsi/rules': return reply({ rules: [] });
        case '/api/v1/rsi/evolve':
          evolvedRequest = JSON.parse(String(init?.body));
          return reply(draft);
        default: return new Response(null, { status: 404 });
      }
    });

    render(<AgentOpsView endpoint={endpoint} />);
    await userEvent.click(await screen.findByText('trace request first'));
    await userEvent.click(screen.getByText('trace request second'));
    expect(await screen.findByText(/trace result 1/)).toBeInTheDocument();
    await act(async () => respondFirst(detail(0)));
    expect(screen.queryByText(/trace result 0/)).not.toBeInTheDocument();

    await userEvent.selectOptions(screen.getByLabelText('RSI 进化靶点'), 'bilingual_rule');
    await userEvent.selectOptions(screen.getByLabelText('RSI 目标课程'), 'c2');
    await userEvent.click(screen.getByRole('button', { name: '启动有界 RSI 进化' }));
    await waitFor(() => expect(evolvedRequest).toMatchObject({ target_type: 'bilingual_rule', target_id: 'c2', mode: 'offline' }));
    expect(screen.getByText('print(1)')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /审批晋升/ })).not.toBeInTheDocument();
  });

  it('renders Codex MCP wizard, runs self-test, and syncs Demo Canvas sandbox', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input);
      const ok = (body: unknown) =>
        new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });

      if (url.endsWith('/api/v1/mcp/codex-config')) {
        return ok({
          server_name: 'lecturelens',
          protocol_version: '2024-11-05',
          binary_path: 'C:\\bin\\lecture-lens-core.exe',
          data_dir: 'C:\\data',
          codex_cli_cmd: 'codex mcp add lecturelens -- "C:\\bin\\lecture-lens-core.exe" --mcp-stdio',
          codex_toml: '[mcp_servers.lecturelens]\ncommand = "lecture-lens-core.exe"',
          tools: [{ name: 'search_course_materials', description: 'Cross-lingual course search' }],
        });
      }
      if (url.endsWith('/api/v1/mcp/self-test')) {
        return ok({ ok: true, protocol_version: '2024-11-05', tool_count: 7 });
      }
      if (url.endsWith('/api/v1/canvas/status')) {
        return ok({ connected: false, mode: 'demo', base_url: '', has_token: false, last_sync_at: '' });
      }
      if (url.endsWith('/api/v1/canvas/sync')) {
        return ok({
          mode: 'demo',
          base_url: 'sandbox://canvas-demo.lecturelens.local',
          courses_synced: 2,
          slides_imported: 5,
          assignments_synced: 4,
          graph_edges_added: 6,
          notes: ['ok'],
          trace_run_id: 'run-canvas-1',
        });
      }
      if (url.endsWith('/api/v1/skills')) {
        return ok({
          skills: [
            {
              id: 'cs-algorithms-systems',
              name: 'CS 算法与系统工程',
              domain: 'stem-cs',
              version: '1.0',
              description: '复杂度与算法证明',
              allowed_tools: ['hybrid_search', 'run_python_verify'],
              verifier_required: true,
              socratic_style: 'trace_invariants_first',
              instructions: 'Check invariants',
              builtin: true,
            },
          ],
        });
      }
      return ok({});
    });

    render(<EcosystemView endpoint={endpoint} />);
    expect(await screen.findByText(/codex mcp add lecturelens/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: '运行 MCP 协议自检' }));
    expect(await screen.findByText(/MCP 协议握手正常/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: '一键同步 Demo Canvas 沙盒' }));
    expect(await screen.findByText(/Canvas 同步成功/)).toBeInTheDocument();
  });

  it('runs offline eval suite, inspects agent trace spans, and runs Socratic tutor turn', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      const ok = (body: unknown, status = 200) =>
        new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

      if (url.includes('/api/v1/agent/traces/run-1')) {
        return ok({
          run: {
            id: 'run-1',
            agent_type: 'agentic_rag',
            course_id: 'c1',
            skill_id: 'cs-algorithms-systems',
            input_summary: '动态规划状态转移',
            output_summary: 'ok',
            status: 'ok',
            total_steps: 2,
            total_tokens: 320,
            cache_hit_tokens: 180,
            estimated_cost: 0.0004,
            latency_ms: 420,
            created_at: '',
          },
          spans: [
            { id: 'sp1', seq_index: 1, span_type: 'tool', name: 'hybrid_search', input_json: '{}', output_json: '{"hits":3}', status: 'ok', tokens: 0, latency_ms: 12 },
          ],
        });
      }
      if (url.includes('/api/v1/agent/traces')) {
        return ok({
          runs: [
            {
              id: 'run-1',
              agent_type: 'agentic_rag',
              course_id: 'c1',
              skill_id: 'cs-algorithms-systems',
              input_summary: '动态规划状态转移',
              output_summary: 'ok',
              status: 'ok',
              total_steps: 2,
              total_tokens: 320,
              cache_hit_tokens: 180,
              estimated_cost: 0.0004,
              latency_ms: 420,
              created_at: '',
            },
          ],
        });
      }
      if (url.endsWith('/api/v1/evals/runs')) {
        return ok({ runs: [] });
      }
      if (url.endsWith('/api/v1/evals/run')) {
        const body = JSON.parse(String(init?.body));
        if (body.mode === 'workflow') {
          return ok({
            id: 'business-1',
            suite_name: 'business_workflow_v1',
            mode: 'workflow',
            label: 'business fixture',
            skill_id: 'cs-algorithms-systems',
            model: 'local-fixtures',
            overall_score: 100,
            metrics: { exam_grade: 100 },
            cases: [{ id: 'business-grading', metric: 'exam_grade', name: '变式作答、AI 批改与掌握度', passed: true, score: 1, detail: 'CodeAct 确认 1/2 与 0.5 等价', duration_ms: 22 }],
            total_cost: 0,
            created_at: '',
          });
        }
        return ok({
          id: 'ev-1',
          suite_name: 'offline_core_v2',
          mode: 'offline',
          label: 'v2-stem-check',
          skill_id: 'cs-algorithms-systems',
          model: 'deterministic-ci',
          overall_score: 100,
          metrics: { cross_lingual_recall: 100, mcp_compliance: 100 },
          cases: [{ id: 'c1', metric: 'cross_lingual_recall', name: '中查英混合 RRF 检索 Recall@3', passed: true, score: 1, detail: '4/4', duration_ms: 15 }],
          total_cost: 0,
          created_at: '',
        });
      }
      if (url.endsWith('/api/v1/skills')) {
        return ok({
          skills: [
            { id: 'cs-algorithms-systems', name: 'CS 算法与系统工程', domain: 'stem-cs', version: '1.0', description: '', allowed_tools: ['hybrid_search'], verifier_required: true, socratic_style: 'trace_invariants_first', instructions: '', builtin: true },
          ],
        });
      }
      if (url.endsWith('/api/v1/courses')) {
        return ok({ courses: [{ id: 'c1', code: 'CS 320', title: 'Algorithms', term: 'Fall 2026', skill_id: 'cs-algorithms-systems', lecture_count: 1, created_at: '', updated_at: '' }] });
      }
      if (url.includes('/tutor/sessions') && method === 'GET') return ok({ sessions: [] });
      if (url.includes('/tutor/sessions') && method === 'POST') {
        return ok({ id: 'sess-1', course_id: 'c1', topic: 'Dijkstra', skill_id: 'cs-algorithms-systems', mode: 'socratic', hint_level: 0, status: 'active', updated_at: '' }, 201);
      }
      if (url.endsWith('/api/v1/rsi/signals')) return ok({ signals: [] });
      if (url.endsWith('/api/v1/rsi/cycles')) return ok({ cycles: [] });
      if (url.endsWith('/api/v1/rsi/rules')) return ok({ rules: [] });
      if (url.endsWith('/api/v1/rsi/evolve')) {
        return ok({
          id: 'cyc-1',
          target_type: 'skill',
          target_id: 'cs-algorithms-systems',
          mode: 'offline',
          max_generations: 2,
          generations_run: 2,
          baseline_score: 86,
          best_score: 96.5,
          status: 'pending_approval',
          summary_zh: '通过门控，等待人工审批晋升。',
          cost_usd: 0,
          budget_cap_usd: 0.05,
          candidates: [],
          created_at: '',
        });
      }
      if (url.endsWith('/api/v1/cross-course/clusters')) return ok({ clusters: [], transfer_shortcuts: [] });
      if (url.endsWith('/api/v1/cross-course/analyze')) {
        return ok({
          scanned_courses: 3,
          scanned_concepts: 14,
          used_semantic_vectors: false,
          transfer_shortcuts: [],
          clusters: [
            {
              id: 'cl-1',
              canonical_name: 'Eigenvalues, Hessian & Covariance Spectrum',
              essence_zh: '横跨三门课的谱分解内核',
              bridge_type: 'exact_same',
              course_count: 3,
              roi_score: 96.0,
              total_exam_weight: 210,
              unlock_count: 4,
              transfer_ready: false,
              notation_map: [],
              transfer_tip_zh: '一鱼多吃覆盖 3 门课',
              members: [
                { id: 'm1', course_id: 'c1', course_code: 'MATH 240', course_title: 'Linear Algebra', local_name: 'Spectral Decomposition', exam_weight: 80, mastery_score: 0.4, mastery_status: 'weak', due_for_review: false, retrievability: 0.9, similarity: 0.94 },
              ],
              updated_at: '',
            },
          ],
        });
      }
      if (url.endsWith('/graph')) return ok({ course_id: 'c1', nodes: [], edges: [] });
      if (url.endsWith('/memory')) return ok({ memories: [], mastery: [], due_count: 0 });
      return ok({});
    });

    const { unmount } = render(<AgentOpsView endpoint={endpoint} />);
    await userEvent.click(await screen.findByRole('button', { name: '运行离线 0-Token 基准（8 项）' }));
    expect(await screen.findByText(/中查英混合 RRF 检索 Recall@3/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: '运行本地业务评测（4 项）' }));
    expect(await screen.findByText(/CodeAct 确认 1\/2 与 0.5 等价/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: '启动有界 RSI 进化' }));
    expect(await screen.findByText(/RSI 进化完成/)).toBeInTheDocument();

    await userEvent.click(screen.getByText(/动态规划状态转移/));
    expect(await screen.findByText(/hybrid_search/)).toBeInTheDocument();
    unmount();

    const { unmount: unmountROI } = render(<CrossCourseROIPanel endpoint={endpoint} />);
    await userEvent.click(await screen.findByRole('button', { name: '扫描多课公共知识点' }));
    expect(await screen.findByText(/Eigenvalues, Hessian & Covariance Spectrum/)).toBeInTheDocument();
    unmountROI();

    render(<TutorGraphView endpoint={endpoint} />);
    await waitFor(() => expect(screen.getByLabelText('新辅导主题')).toBeInTheDocument());
    await userEvent.type(screen.getByLabelText('新辅导主题'), 'Dijkstra');
    await userEvent.click(screen.getByRole('button', { name: '开启引导' }));
    expect(await screen.findByText(/Dijkstra · 脚手架 L0\/3/)).toBeInTheDocument();
  });
});
