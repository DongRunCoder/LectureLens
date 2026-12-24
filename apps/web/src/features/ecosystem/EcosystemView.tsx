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

export function EcosystemView({ endpoint, onCanvasSync }: { endpoint: CoreEndpoint; onCanvasSync?: () => void }) {
  const [codexCfg, setCodexCfg] = useState<CodexMCPConfig | null>(null);
  const [mcpTestMsg, setMcpTestMsg] = useState<string | null>(null);
  const [canvasStatus, setCanvasStatus] = useState<CanvasStatus | null>(null);
  const [canvasMode, setCanvasMode] = useState<'demo' | 'real'>('demo');
  const [canvasUrl, setCanvasUrl] = useState('');
  const [syncReport, setSyncReport] = useState<CanvasSyncReport | null>(null);
  const [canvasNotice, setCanvasNotice] = useState<{ message: string; error?: boolean } | null>(null);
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
    const [cfg, cst, sks] = await Promise.allSettled([
      fetchCodexMCPConfig(endpoint),
      fetchCanvasStatus(endpoint),
      listSkills(endpoint),
    ]);
    if (cfg.status === 'fulfilled') setCodexCfg(cfg.value);
    if (cst.status === 'fulfilled') {
      setCanvasStatus(cst.value);
      setCanvasUrl(current => current || cst.value.base_url);
    }
    if (sks.status === 'fulfilled') setSkills(sks.value);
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
          ? `✅ MCP 协议握手正常（${res.protocol_version}）。独立进程可读取 ${res.tool_count} 个 Codex 工具与课程资源。`
          : '❌ MCP 自检未通过。请查看独立进程能否启动并读取本地课程。',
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
    setCanvasNotice(null);
    try {
      const rep = await triggerCanvasSync(endpoint, {
        mode: canvasMode,
        base_url: canvasMode === 'real' ? canvasUrl.trim() : undefined,
      });
      setSyncReport(rep);
      if (rep.courses_synced > 0) onCanvasSync?.();
      if (rep.courses_failed) {
        setCanvasNotice({
          message: rep.courses_synced > 0
            ? `Canvas 部分同步完成，共同步 ${rep.courses_synced} 门课，${rep.courses_failed} 门失败。`
            : 'Canvas 同步未完成，没有课程更新。',
          error: true,
        });
      } else {
        setCanvasNotice({ message: `Canvas 同步成功（${rep.mode}），同步 ${rep.courses_synced} 门课、${rep.assignments_synced} 项作业/DDL。` });
      }
      const status = await fetchCanvasStatus(endpoint).catch(() => null);
      if (status) setCanvasStatus(status);
    } catch (err) {
      setCanvasNotice({ message: err instanceof Error ? err.message : 'Canvas 同步失败', error: true });
    } finally {
      setBusy(false);
    }
  }

  const displayedCanvasReport = syncReport ?? canvasStatus?.last_sync_summary;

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

  async function handleDeleteSkill(id: string) {
    setBusy(true);
    setNotice(null);
    try {
      await deleteCustomSkill(endpoint, id);
      await loadAll();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '删除自定义 Skill 失败');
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
            同步课程、作业和截止日期。未配置学校 Canvas 时可使用内置 Demo 沙盒。
          </p>
          {canvasNotice ? (
            <p role={canvasNotice.error ? 'alert' : 'status'} className={`banner ${canvasNotice.error ? 'error' : 'info'}`}>{canvasNotice.message}</p>
          ) : null}
          <div className="btn-row">
            <label className="inline-field">
              <input type="radio" name="canvasMode" checked={canvasMode === 'demo'} onChange={() => setCanvasMode('demo')} disabled={busy} />
              内置 Demo Canvas 沙盒（推荐演示）
            </label>
            <label className="inline-field">
              <input type="radio" name="canvasMode" checked={canvasMode === 'real'} onChange={() => setCanvasMode('real')} disabled={busy} />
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
                disabled={busy}
              />
              <span className="hint">Token 状态：{canvasStatus?.has_token ? '✅ 已在设置页配置 PAT' : '⚠️ 未配置 PAT，请先到「设置与系统自检」保存'}</span>
            </label>
          ) : null}
          <div className="btn-row">
            <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleCanvasSync()}>
              {canvasMode === 'demo' ? '一键同步 Demo Canvas 沙盒' : '只读同步学校 Canvas'}
            </button>
          </div>
          {displayedCanvasReport ? (
            <div className="stack-sm">
              <p className="hint">
                上次同步：{canvasStatus?.last_sync_at || '刚刚'} · 模式：<code>{displayedCanvasReport.mode === 'demo' ? '演示沙盒' : '真实高校 Canvas'}</code>
              </p>
              <p>
                课程 {displayedCanvasReport.courses_synced} 门 · 讲义页{' '}
                {displayedCanvasReport.slides_imported} 页 · 作业/DDL{' '}
                {displayedCanvasReport.assignments_synced} 项 · 知识图谱边{' '}
                {displayedCanvasReport.graph_edges_added} 条
              </p>
              {displayedCanvasReport.courses_failed ? (
                <ul>
                  {displayedCanvasReport.notes.map((note, index) => <li key={index}>{note}</li>)}
                </ul>
              ) : null}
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
                  <strong>{sk.name}</strong> <code>{sk.id}</code> <span className="hint">v{sk.version}</span>{' '}
                  <span className="badge">{sk.builtin ? '内置' : '自定义'}</span>{' '}
                  {sk.verifier_required ? <span className="badge">CodeAct 验算</span> : null}
                  <p className="hint">{sk.description}</p>
                  <p className="hint">允许工具：{sk.allowed_tools.join(', ')}</p>
                </div>
                {!sk.builtin ? (
                  <button
                    type="button"
                    className="btn secondary small"
                    disabled={busy}
                    onClick={() => void handleDeleteSkill(sk.id)}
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
            <p className="hint">学科指令用于 AI 导师的答疑与辅导。考试批改使用题目评分标准。</p>
            <textarea rows={4} value={newSkillInstr} onChange={e => setNewSkillInstr(e.target.value)} placeholder="填写推理规范、讲解方式与常见误区…" aria-label="自定义 Skill 指令" />
            <label className="inline-field">
              <input type="checkbox" checked={newSkillVerify} onChange={e => setNewSkillVerify(e.target.checked)} />
              允许调用 CodeAct Python 验算沙盒
            </label>
            <button type="submit" className="btn primary small" disabled={busy || !newSkillId.trim() || !newSkillName.trim() || !newSkillInstr.trim()}>保存为 SKILL.md</button>
          </form>
        </div>
      </section>
    </div>
  );
}
