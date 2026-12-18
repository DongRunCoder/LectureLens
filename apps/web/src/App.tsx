import { useCallback, useEffect, useState } from 'react';
import { AgentOpsView } from './features/agentops/AgentOpsView';
import { CoursesView } from './features/courses/CoursesView';
import { EcosystemView } from './features/ecosystem/EcosystemView';
import { ExamView } from './features/exam/ExamView';
import { ReviewView } from './features/review/ReviewView';
import { StudyHubView } from './features/study/StudyHubView';
import { TutorGraphView } from './features/tutor/TutorGraphView';
import { UsageView } from './features/usage/UsageView';
import {
  fetchSystemStatus,
  listIncompleteJobs,
  testProviderConnection,
  type JobRecord,
  type ProviderTestResult,
  type SystemStatus,
} from './shared/api';
import { getDesktopBridge, type CoreEndpoint, type DesktopBridge, type SecretPayload } from './shared/desktop';
import { ErrorBoundary } from './shared/ErrorBoundary';

type Tab = 'courses' | 'review' | 'exam' | 'tutor' | 'ecosystem' | 'agentops' | 'study' | 'usage' | 'settings';

export function App({ bridge = getDesktopBridge() }: { bridge?: DesktopBridge }) {
  const [tab, setTab] = useState<Tab>('courses');
  const [onboardingDismissed, setOnboardingDismissed] = useState(false);
  const [endpoint, setEndpoint] = useState<CoreEndpoint | null>(null);
  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [incompleteJobs, setIncompleteJobs] = useState<JobRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [overlayVisible, setOverlayVisible] = useState(false);
  const [shortcutEvent, setShortcutEvent] = useState<{ action: string; seq: number } | null>(null);

  const [deepseekInput, setDeepseekInput] = useState('');
  const [siliconflowInput, setSiliconflowInput] = useState('');
  const [visionInput, setVisionInput] = useState('');
  const [asrInput, setAsrInput] = useState('');
  const [embeddingInput, setEmbeddingInput] = useState('');
  const [embeddingBaseUrl, setEmbeddingBaseUrl] = useState('');
  const [embeddingModel, setEmbeddingModel] = useState('');
  const [canvasTokenInput, setCanvasTokenInput] = useState('');
  const [canvasBaseUrl, setCanvasBaseUrl] = useState('');
  const [secretNotice, setSecretNotice] = useState<string | null>(null);
  const [testingProvider, setTestingProvider] = useState<string>('');
  const [providerTestResult, setProviderTestResult] = useState<ProviderTestResult | null>(null);

  const loadBootstrap = useCallback(async () => {
    if (!bridge) {
      setLoading(false);
      setError('当前在纯浏览器预览模式，请通过 Electron 桌面端启动以连接 Go Core 与本地钥匙串。');
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const ep = await bridge.getCoreEndpoint();
      setEndpoint(ep);
      const [sys, jobs] = await Promise.all([fetchSystemStatus(ep), listIncompleteJobs(ep).catch(() => [])]);
      setStatus(sys);
      setIncompleteJobs(jobs);
    } catch (err) {
      setError(err instanceof Error ? err.message : '无法连接到 Go Core 本地服务');
    } finally {
      setLoading(false);
    }
  }, [bridge]);

  useEffect(() => {
    void loadBootstrap();
    if (!bridge) return;
    let seq = 0;
    return bridge.onShortcutAction(action => {
      seq += 1;
      setShortcutEvent({ action, seq });
    });
  }, [bridge, loadBootstrap]);

  async function handleToggleOverlay() {
    if (!bridge) return;
    const result = await bridge.toggleOverlay();
    setOverlayVisible(result.visible);
  }

  async function handleSaveKeys(event: React.FormEvent) {
    event.preventDefault();
    if (!bridge) return;
    setSecretNotice(null);
    const looksLikeKey = (val: string) => /^(?:sk|ds)-[A-Za-z0-9_-]{8,}$/i.test(val.trim()) || val.trim().toLowerCase().startsWith('bearer ');
    if (looksLikeKey(embeddingBaseUrl) || looksLikeKey(embeddingModel) || looksLikeKey(canvasBaseUrl)) {
      setSecretNotice('⚠️ 检测到 Base URL 或 Embedding Model 框中误填了 API Key（sk-...），已阻止保存！请把密钥填在上方密码框，模型栏请点一键预设或填如 BAAI/bge-m3。');
      return;
    }
    const payload: SecretPayload = {};
    if (deepseekInput.trim()) payload.deepseek = deepseekInput.trim();
    if (siliconflowInput.trim()) payload.siliconflow = siliconflowInput.trim();
    if (visionInput.trim()) payload.vision = visionInput.trim();
    if (asrInput.trim()) payload.cloud_asr = asrInput.trim();
    if (embeddingInput.trim()) payload.embedding = embeddingInput.trim();
    if (embeddingBaseUrl.trim()) payload.embedding_base_url = embeddingBaseUrl.trim();
    if (embeddingModel.trim()) payload.embedding_model = embeddingModel.trim();
    if (canvasTokenInput.trim()) payload.canvas_token = canvasTokenInput.trim();
    if (canvasBaseUrl.trim()) payload.canvas_base_url = canvasBaseUrl.trim();
    if (Object.keys(payload).length === 0) {
      setSecretNotice('请输入至少一个 API Key 或端点配置后再保存。');
      return;
    }
    try {
      const res = await bridge.saveSecrets(payload);
      setDeepseekInput('');
      setSiliconflowInput('');
      setVisionInput('');
      setAsrInput('');
      setEmbeddingInput('');
      setCanvasTokenInput('');
      setSecretNotice(
        res.encryptedWithOS
          ? '密钥与三层容灾端点已通过系统钥匙串加密保存并同步至 Go Core 内存。'
          : '密钥与端点配置已同步至当前会话内存（当前系统不支持 OS 钥匙串持久化）。',
      );
      await loadBootstrap();
    } catch {
      setSecretNotice('保存密钥失败，请检查桌面端状态后重试。');
    }
  }

  function applyEmbeddingPreset(baseUrl: string, model: string, label: string) {
    setEmbeddingBaseUrl(baseUrl);
    setEmbeddingModel(model);
    setSecretNotice(`已填入预设「${label}」（${model}），请点击下方「加密保存并同步」生效。`);
  }

  async function handleTestProvider(provider: 'deepseek' | 'siliconflow' | 'qwen' | 'embedding') {
    if (!endpoint) return;
    setTestingProvider(provider);
    setProviderTestResult(null);
    try {
      const res = await testProviderConnection(endpoint, provider);
      setProviderTestResult(res);
    } catch (err) {
      setProviderTestResult({
        ok: false,
        provider,
        error_message: err instanceof Error ? err.message : '连通性探测失败',
      });
    } finally {
      setTestingProvider('');
    }
  }

  return (
    <div className="shell">
      <header className="topbar">
        <div>
          <h1>LectureLens</h1>
          <p className="subtitle">留学生 AI 课堂转写 · PPT 二次精修 · 真题考点预测</p>
        </div>
        <nav className="nav-tabs" aria-label="主导航">
          <button type="button" className={tab === 'courses' ? 'tab active' : 'tab'} onClick={() => setTab('courses')}>课程工作区</button>
          <button type="button" className={tab === 'review' ? 'tab active' : 'tab'} onClick={() => setTab('review')}>课后精修</button>
          <button type="button" className={tab === 'exam' ? 'tab active' : 'tab'} onClick={() => setTab('exam')}>考点预测与刷题</button>
          <button type="button" className={tab === 'tutor' ? 'tab active' : 'tab'} onClick={() => setTab('tutor')}>AI 导师与图谱</button>
          <button type="button" className={tab === 'ecosystem' ? 'tab active' : 'tab'} onClick={() => setTab('ecosystem')}>MCP 与生态</button>
          <button type="button" className={tab === 'agentops' ? 'tab active' : 'tab'} onClick={() => setTab('agentops')}>AgentOps 评测</button>
          <button type="button" className={tab === 'study' ? 'tab active' : 'tab'} onClick={() => setTab('study')}>学习工具箱</button>
          <button type="button" className={tab === 'usage' ? 'tab active' : 'tab'} onClick={() => setTab('usage')}>API 用量与余额</button>
          <button type="button" className={tab === 'settings' ? 'tab active' : 'tab'} onClick={() => setTab('settings')}>设置与系统自检</button>
        </nav>
        <div className="topbar-actions">
          <button type="button" className="btn primary" onClick={() => void handleToggleOverlay()} disabled={!bridge}>
            {overlayVisible ? '隐藏悬浮字幕条' : '开启悬浮字幕条'}
          </button>
        </div>
      </header>

      {error ? <p role="alert" className="banner error">{error}</p> : null}
      {incompleteJobs.length > 0 ? (
        <p role="status" className="banner warn">
          检测到 {incompleteJobs.length} 个未完成的后台断点任务（可继续恢复，不会丢失已完成进度）。
        </p>
      ) : null}

      {status?.recovered_lectures ? (
        <p role="status" className="banner info">
          已自动从上次异常退出中安全恢复 {status.recovered_lectures} 节录制中断的课时，本地 5 秒音频保险箱分片完好无损。
        </p>
      ) : null}

      {!onboardingDismissed && status && !status.providers.deepseek && !status.providers.siliconflow && !status.providers.vision && tab !== 'settings' ? (
        <section className="card onboarding-card" aria-label="首启快速配置引导">
          <div>
            <strong>👋 欢迎使用 LectureLens · 30 秒完成首启配置</strong>
            <p className="hint">仅需填入 1 个 DeepSeek API Key（系统钥匙串加密托管），即可开启实时双语意译、PPT 二次修复与考点预测；不填也可离线录音与导入字幕。</p>
          </div>
          <div className="onboarding-actions">
            <button type="button" className="btn primary" onClick={() => setTab('settings')}>去配置 DeepSeek Key →</button>
            <button type="button" className="btn secondary" onClick={() => setOnboardingDismissed(true)}>稍后再说</button>
          </div>
        </section>
      ) : null}

      {tab === 'courses' && endpoint ? (
        <ErrorBoundary label="课程工作区">
          <CoursesView endpoint={endpoint} bridge={bridge} shortcutEvent={shortcutEvent} />
        </ErrorBoundary>
      ) : null}

      {tab === 'review' && endpoint ? (
        <ErrorBoundary label="课后三栏精修">
          <ReviewView endpoint={endpoint} />
        </ErrorBoundary>
      ) : null}

      {tab === 'exam' && endpoint ? (
        <ErrorBoundary label="考点预测与自进化刷题">
          <ExamView endpoint={endpoint} />
        </ErrorBoundary>
      ) : null}

      {tab === 'tutor' && endpoint ? (
        <ErrorBoundary label="AI 导师与知识图谱">
          <TutorGraphView endpoint={endpoint} />
        </ErrorBoundary>
      ) : null}

      {tab === 'ecosystem' && endpoint ? (
        <ErrorBoundary label="MCP 与学科生态">
          <EcosystemView endpoint={endpoint} />
        </ErrorBoundary>
      ) : null}

      {tab === 'agentops' && endpoint ? (
        <ErrorBoundary label="AgentOps 轨迹与评测">
          <AgentOpsView endpoint={endpoint} />
        </ErrorBoundary>
      ) : null}

      {tab === 'study' && endpoint ? (
        <ErrorBoundary label="学习工具箱">
          <StudyHubView endpoint={endpoint} />
        </ErrorBoundary>
      ) : null}

      {tab === 'usage' && endpoint ? (
        <ErrorBoundary label="API 用量与余额看板">
          <UsageView endpoint={endpoint} bridge={bridge} />
        </ErrorBoundary>
      ) : null}

      {tab === 'settings' || !endpoint ? (
        <ErrorBoundary label="设置与系统自检">
          <div className="workspace-stack">
            <section className="grid" aria-label="三进程系统自检">
              <article className="card">
                <h2>Go Core 本地服务</h2>
                <p className="metric">{status ? `已连接 · v${status.version}` : loading ? '连接中…' : '未连接'}</p>
                <p className="hint">仅监听 127.0.0.1 随机端口，会话 Token 鉴权保护。</p>
              </article>
              <article className="card">
                <h2>SQLite 本地知识库</h2>
                <p className="metric">{status?.db.ok ? `就绪 · ${status.db.journal_mode.toUpperCase()} + FTS5` : '待检'}</p>
                <p className="hint">Schema v{status?.db.schema_version ?? '-'} · 支持离线分片与断点续跑。</p>
              </article>
              <article className="card">
                <h2>Python 文档与离线 Worker</h2>
                <p className="metric">{status ? status.worker.state : '待检'}</p>
                <p className="hint">
                  {status?.worker.capabilities
                    ? Object.entries(status.worker.capabilities).map(([k, v]) => `${k}:${v ? '✓' : '○'}`).join(' · ')
                    : '支持 PPTX/PDF 提取、可选 Vision/RapidOCR 与 Whisper 兜底。'}
                </p>
              </article>
              <article className="card">
                <h2>三层自动容灾模型链路</h2>
                <p className="metric">
                  DeepSeek: {status?.providers.deepseek ? '✓' : '未配'} · 硅基流动: {status?.providers.siliconflow ? '✓' : '未配'} · 百炼: {status?.providers.vision ? '✓' : '未配'} · 编码:{' '}
                  {status?.providers.embedding
                    ? status.providers.embedding_via_siliconflow
                      ? '✓(复用硅基)'
                      : status.providers.embedding_via_qwen
                        ? '✓(复用百炼)'
                        : '✓'
                    : '降级FTS'}
                </p>
                <p className="hint">
                  推理：{(status?.providers.chat_chain?.length ? status.providers.chat_chain.join(' → ') : '仅离线')} ·
                  OCR：{(status?.providers.ocr_chain?.length ? status.providers.ocr_chain.join(' → ') : '本地OCR')} ·
                  编码：{(status?.providers.embedding_chain?.length ? status.providers.embedding_chain.join(' → ') : '本地FTS5')}
                </p>
                <button type="button" className="btn secondary small" onClick={() => void loadBootstrap()} disabled={loading}>刷新系统自检</button>
              </article>
            </section>

            <section className="card key-panel" aria-label="快速配置密钥">
              <div className="section-row">
                <div>
                  <h2>三级容灾密钥配置（DeepSeek 官方 → 硅基流动 → 阿里云百炼）</h2>
                  <p className="hint">所有 API Key 均由 OS 钥匙串加密托管，绝不落明文。推理与 OCR 按「官方 → 硅基流动 → 百炼 → 离线」自动无缝容灾，编码模型按「当前主端点 → 硅基流动 → 百炼 → FTS5」自动容灾。</p>
                </div>
              </div>

              <div className="live-controls" style={{ marginBottom: 12, flexWrap: 'wrap' }}>
                <button type="button" className="btn secondary small" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('deepseek')}>
                  {testingProvider === 'deepseek' ? '探测中…' : '🔌 测试 DeepSeek 官方'}
                </button>
                <button type="button" className="btn secondary small" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('siliconflow')}>
                  {testingProvider === 'siliconflow' ? '探测中…' : '🔌 测试硅基流动'}
                </button>
                <button type="button" className="btn secondary small" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('embedding')}>
                  {testingProvider === 'embedding' ? '实测向量中…' : '🧭 测试编码模型 (Embedding)'}
                </button>
                <button type="button" className="btn secondary small" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('qwen')}>
                  {testingProvider === 'qwen' ? '探测中…' : '🔌 测试阿里云百炼兜底'}
                </button>
              </div>

              {providerTestResult ? (
                <p role={providerTestResult.ok ? 'status' : 'alert'} className={`banner ${providerTestResult.ok ? (providerTestResult.fallback_used ? 'warn' : 'info') : 'error'}`}>
                  {providerTestResult.ok
                    ? `✅ ${providerTestResult.detail ?? '连通性测试通过'}`
                    : `❌ 测试未通过：${providerTestResult.error_message ?? '未知错误'}`}
                  {providerTestResult.attempts && providerTestResult.attempts.length > 0
                    ? ` ｜ 容灾记录：${providerTestResult.attempts.join(' → ')}`
                    : ''}
                </p>
              ) : null}

              <form className="key-form" onSubmit={event => void handleSaveKeys(event)}>
                <label>
                  Tier 1 · DeepSeek 官方 API Key（推理主力 deepseek-chat/reasoner + 官方视觉 deepseek-flash）
                  <input type="password" value={deepseekInput} onChange={e => setDeepseekInput(e.target.value)} placeholder="sk-...（官网 api.deepseek.com）" autoComplete="off" />
                </label>
                <label>
                  Tier 2 · 硅基流动 SiliconFlow API Key（推荐：推理 V3/R1 & DeepSeek-OCR 二级容灾 + 编码模型主力）
                  <input type="password" value={siliconflowInput} onChange={e => setSiliconflowInput(e.target.value)} placeholder="sk-...（硅基流动 api.siliconflow.cn；此前填在下方 Embedding 栏也会自动复用）" autoComplete="off" />
                </label>
                <label>
                  Tier 3 · 阿里云百炼 DashScope API Key（最终兜底：推理 deepseek-v3/r1 + 视觉 qwen-vl-plus + 编码 text-embedding-v3）
                  <input type="password" value={visionInput} onChange={e => setVisionInput(e.target.value)} placeholder="sk-...（阿里云百炼 dashscope，可选兜底）" autoComplete="off" />
                </label>
                <label>
                  云端流式 ASR Key（可选，不填启用本地 Whisper 离线兜底）
                  <input type="password" value={asrInput} onChange={e => setAsrInput(e.target.value)} placeholder="Deepgram / AssemblyAI Key（可选）" autoComplete="off" />
                </label>

                <div className="live-controls" style={{ flexWrap: 'wrap' }}>
                  <span className="hint">⚡ 编码模型一键预设：</span>
                  <button
                    type="button"
                    className="btn secondary small"
                    onClick={() => applyEmbeddingPreset('https://api.siliconflow.cn/v1', 'BAAI/bge-m3', '硅基流动 BAAI/bge-m3')}
                  >
                    硅基流动 BAAI/bge-m3（推荐中英双语）
                  </button>
                  <button
                    type="button"
                    className="btn secondary small"
                    onClick={() => applyEmbeddingPreset('https://api.siliconflow.cn/v1', 'Qwen/Qwen3-Embedding-8B', '硅基流动 Qwen3-Embedding-8B')}
                  >
                    硅基流动 Qwen3-Embedding-8B
                  </button>
                  <button
                    type="button"
                    className="btn secondary small"
                    onClick={() => applyEmbeddingPreset('https://dashscope.aliyuncs.com/compatible-mode/v1', 'text-embedding-v3', '阿里云百炼 text-embedding-v3')}
                  >
                    阿里云百炼 text-embedding-v3
                  </button>
                </div>

                <label>
                  独立云端 Embedding Key（可选；使用硅基流动或百炼时留空即可自动复用上方对应 Key）
                  <input type="password" value={embeddingInput} onChange={e => setEmbeddingInput(e.target.value)} placeholder="留空自动复用硅基流动/百炼 Key，或填其他 OpenAI 兼容 Key" autoComplete="off" />
                </label>
                <div className="inline-form">
                  <label>
                    Embedding Base URL
                    <input value={embeddingBaseUrl} onChange={e => setEmbeddingBaseUrl(e.target.value)} placeholder={status?.providers.embedding_base_url || 'https://api.siliconflow.cn/v1'} />
                  </label>
                  <label>
                    Embedding Model
                    <input value={embeddingModel} onChange={e => setEmbeddingModel(e.target.value)} placeholder={status?.providers.embedding_model || 'BAAI/bge-m3'} />
                  </label>
                </div>
                <div className="inline-form">
                  <label>
                    高校 Canvas 域名（HTTPS 只读，可选）
                    <input value={canvasBaseUrl} onChange={e => setCanvasBaseUrl(e.target.value)} placeholder={status?.providers.canvas_base_url || 'https://canvas.university.edu'} />
                  </label>
                  <label>
                    Canvas Personal Access Token（可选，未配可用 Demo 沙盒）
                    <input type="password" value={canvasTokenInput} onChange={e => setCanvasTokenInput(e.target.value)} placeholder="Canvas PAT（仅存系统钥匙串）" autoComplete="off" />
                  </label>
                </div>
                <button type="submit" className="btn primary" disabled={!bridge}>加密保存并同步</button>
              </form>
              {secretNotice ? <p role="status" className="hint">{secretNotice}</p> : null}
            </section>
          </div>
        </ErrorBoundary>
      ) : null}
    </div>
  );
}
