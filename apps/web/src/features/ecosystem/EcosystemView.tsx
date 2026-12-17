import { useCallback, useEffect, useState } from 'react';
import {
  deleteCustomSkill,
  fetchCanvasStatus,
  fetchCodexMCPConfig,
  listSkills,
  runMCPSelfTest,
  saveCustomSkill,
  triggerCanvasSync,
  type CanvasStatus,
  type CanvasSyncReport,
  type CodexMCPConfig,
  type SkillProfile,
} from '../../shared/agentApi';
import type { CoreEndpoint } from '../../shared/desktop';

export function EcosystemView({ endpoint }: { endpoint: CoreEndpoint }) {
  const [codexCfg, setCodexCfg] = useState<CodexMCPConfig | null>(null);
  const [mcpTestMsg, setMcpTestMsg] = useState<string | null>(null);
  const [canvasStatus, setCanvasStatus] = useState<CanvasStatus | null>(null);
  const [canvasMode, setCanvasMode] = useState<'demo' | 'real'>('demo');
  const [canvasUrl, setCanvasUrl] = useState('');
  const [syncReport, setSyncReport] = useState<CanvasSyncReport | null>(null);
  const [skills, setSkills] = useState<SkillProfile[]>([]);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);

  // Custom skill creator
  const [newSkillId, setNewSkillId] = useState('');
  const [newSkillName, setNewSkillName] = useState('');
  const [newSkillDesc, setNewSkillDesc] = useState('');
  const [newSkillInstr, setNewSkillInstr] = useState('');
  const [newSkillVerify, setNewSkillVerify] = useState(true);

  const loadAll = useCallback(async () => {
    const [cfg, cst, sks] = await Promise.all([
      fetchCodexMCPConfig(endpoint),
      fetchCanvasStatus(endpoint),
      listSkills(endpoint),
    ]);
    setCodexCfg(cfg);
    setCanvasStatus(cst);
    if (cst.base_url && !cst.base_url.startsWith('sandbox://')) {
      setCanvasUrl(cst.base_url);
    }
    setSkills(sks);
  }, [endpoint]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  async function handleMCPSelfTest() {
    setBusy(true);
    try {
      const res = await runMCPSelfTest(endpoint);
      setMcpTestMsg(
        res.ok
          ? `✅ MCP 协议握手正常（${res.protocol_version}），已就绪 ${res.tool_count} 个 Codex 工具与课程资源。`
          : '❌ MCP 自检未通过，请查看 Go Core 状态。',
      );
    } catch (err) {
      setMcpTestMsg(err instanceof Error ? err.message : 'MCP 自检失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleCopy(text: string, label: string) {
    try {
      await navigator.clipboard.writeText(text);
      setNotice(`已复制 ${label} 到剪贴板。`);
    } catch {
      setNotice(`请手动复制上方 ${label} 内容。`);
    }
  }

  async function handleCanvasSync() {
    setBusy(true);
    setNotice(null);
    try {
      const rep = await triggerCanvasSync(endpoint, {
        mode: canvasMode,
        base_url: canvasMode === 'real' ? canvasUrl.trim() : undefined,
      });
      setSyncReport(rep);
      setNotice(`Canvas 同步成功（${rep.mode}）：同步 ${rep.courses_synced} 门课、${rep.assignments_synced} 项作业/DDL、${rep.graph_edges_added} 条概念边。`);
      await loadAll();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Canvas 同步失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveSkill(e: React.FormEvent) {
    e.preventDefault();
    if (!newSkillId.trim() || !newSkillName.trim() || !newSkillInstr.trim()) return;
    setBusy(true);
    setNotice(null);
    try {
      await saveCustomSkill(endpoint, {
        id: newSkillId.trim(),
        name: newSkillName.trim(),
        description: newSkillDesc.trim(),
        instructions: newSkillInstr.trim(),
        verifier_required: newSkillVerify,
        allowed_tools: newSkillVerify
          ? ['hybrid_search', 'get_lecture_window', 'trace_prerequisites', 'check_mastery', 'run_python_verify']
          : ['hybrid_search', 'get_lecture_window', 'trace_prerequisites', 'check_mastery'],
      });
      setNewSkillId('');
      setNewSkillName('');
      setNewSkillDesc('');
      setNewSkillInstr('');
      setNotice('自定义学科 SKILL.md 已保存，现可在任意课程中切换绑定。');
      await loadAll();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '保存自定义 Skill 失败');
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="workspace-stack">
      {notice ? <p role="status" className="banner info">{notice}</p> : null}

      <section className="split-two" aria-label="Codex MCP 与 Canvas LMS">
        <article className="card">
          <div className="section-head">
            <h2>Codex MCP Server 一键接入向导</h2>
            <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleMCPSelfTest()}>
              运行 MCP 协议自检
            </button>
          </div>
          <p className="hint">
            LectureLens 通过 <code>--mcp-stdio</code> 直读本地 SQLite WAL（即使关闭主窗口，Codex 也能在写作业/调代码时查询课件、教授口头限制与你的错因）。
          </p>
          {mcpTestMsg ? <p role="status" className="badge">{mcpTestMsg}</p> : null}
          {codexCfg ? (
            <div className="stack-sm">
              <div className="section-head">
                <strong>方式 1：Codex CLI 一键注册命令</strong>
                <button type="button" className="btn secondary small" onClick={() => void handleCopy(codexCfg.codex_cli_cmd, 'Codex CLI 命令')}>
                  复制命令
                </button>
              </div>
              <pre className="code-box">{codexCfg.codex_cli_cmd}</pre>

              <div className="section-head">
                <strong>方式 2：写入 ~/.codex/config.toml</strong>
                <button type="button" className="btn secondary small" onClick={() => void handleCopy(codexCfg.codex_toml, 'TOML 配置')}>
                  复制 TOML
                </button>
              </div>
              <pre className="code-box">{codexCfg.codex_toml}</pre>

              <strong>已暴露给 Codex 的 MCP Tools（{codexCfg.tools.length} 个）</strong>
              <ul className="item-list">
                {codexCfg.tools.map(t => (
                  <li key={t.name} className="list-item">
                    <code>{t.name}</code> <span className="hint">{t.description}</span>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </article>

        <article className="card">
          <h2>Canvas LMS 只读同步（MCP Bridge）</h2>
          <p className="hint">
            强制只读 GET + HTTPS 防 SSRF；PAT 仅托管在系统钥匙串与 Go Core 内存，绝不落库。无学校 Token 时可一键启用内置 STEM/商科定量 Demo 沙盒。
          </p>
          <div className="btn-row">
            <label className="inline-field">
              <input type="radio" name="canvasMode" checked={canvasMode === 'demo'} onChange={() => setCanvasMode('demo')} />
              内置 Demo Canvas 沙盒（推荐演示）
            </label>
            <label className="inline-field">
              <input type="radio" name="canvasMode" checked={canvasMode === 'real'} onChange={() => setCanvasMode('real')} />
              真实高校 Canvas PAT 直连
            </label>
          </div>
          {canvasMode === 'real' ? (
            <label className="stack-sm">
              学校 Canvas 域名（HTTPS）
              <input
                value={canvasUrl}
                onChange={e => setCanvasUrl(e.target.value)}
                placeholder="https://canvas.university.edu"
                aria-label="Canvas 域名"
              />
              <span className="hint">Token 状态：{canvasStatus?.has_token ? '✅ 已在设置页配置 PAT' : '⚠️ 未配置 PAT，请先到「设置与系统自检」保存'}</span>
            </label>
          ) : null}
          <div className="btn-row">
            <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleCanvasSync()}>
              {canvasMode === 'demo' ? '一键同步 Demo Canvas 沙盒' : '只读同步学校 Canvas'}
            </button>
          </div>
          {(syncReport || canvasStatus?.last_sync_summary) ? (
            <div className="stack-sm">
              <p className="hint">
                上次同步：{canvasStatus?.last_sync_at || '刚刚'} · 模式：<code>{(syncReport ?? canvasStatus?.last_sync_summary)?.mode}</code>
              </p>
              <p>
                课程 {(syncReport ?? canvasStatus?.last_sync_summary)?.courses_synced} 门 · 讲义页{' '}
                {(syncReport ?? canvasStatus?.last_sync_summary)?.slides_imported} 页 · 作业/DDL{' '}
                {(syncReport ?? canvasStatus?.last_sync_summary)?.assignments_synced} 项 · 知识图谱边{' '}
                {(syncReport ?? canvasStatus?.last_sync_summary)?.graph_edges_added} 条
              </p>
            </div>
          ) : null}
        </article>
      </section>

      <section className="card" aria-label="学科可插拔 Skills 管理">
        <h2>学科可插拔 Skills 架构（SKILL.md 渐进披露）</h2>
        <div className="split-two">
          <ul className="item-list">
            {skills.map(sk => (
              <li key={sk.id} className="list-item">
                <div>
                  <strong>{sk.name}</strong> <code>{sk.id}</code>{' '}
                  <span className="badge">{sk.builtin ? '内置' : '自定义'}</span>{' '}
                  {sk.verifier_required ? <span className="badge">CodeAct 验算</span> : null}
                  <p className="hint">{sk.description}</p>
                  <p className="hint">允许工具：{sk.allowed_tools.join(', ')}</p>
                </div>
                {!sk.builtin ? (
                  <button
                    type="button"
                    className="btn secondary small"
                    onClick={() => void deleteCustomSkill(endpoint, sk.id).then(() => loadAll())}
                  >
                    删除
                  </button>
                ) : null}
              </li>
            ))}
          </ul>

          <form className="stack-sm" onSubmit={e => void handleSaveSkill(e)}>
            <h3>新建自定义学科 Skill</h3>
            <input value={newSkillId} onChange={e => setNewSkillId(e.target.value)} placeholder="Skill ID（小写连字符，如 ee-signals）" aria-label="自定义 Skill ID" />
            <input value={newSkillName} onChange={e => setNewSkillName(e.target.value)} placeholder="名称（如 信号与系统）" aria-label="自定义 Skill 名称" />
            <input value={newSkillDesc} onChange={e => setNewSkillDesc(e.target.value)} placeholder="一句话适用范围" />
            <textarea rows={4} value={newSkillInstr} onChange={e => setNewSkillInstr(e.target.value)} placeholder="填写领域推理规范、评分关注点与避坑提示…" aria-label="自定义 Skill 指令" />
            <label className="inline-field">
              <input type="checkbox" checked={newSkillVerify} onChange={e => setNewSkillVerify(e.target.checked)} />
              允许调用 CodeAct Python 验算沙盒
            </label>
            <button type="submit" className="btn primary small" disabled={busy}>保存为 SKILL.md</button>
          </form>
        </div>
      </section>
    </div>
  );
}
