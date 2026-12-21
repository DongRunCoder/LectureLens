import { Activity, Archive, CheckCircle2, KeyRound, RefreshCw, ShieldAlert, Sparkles } from 'lucide-react';
import { useState } from 'react';
import { testProviderConnection, type ProviderTestResult, type SystemStatus } from '../../shared/api';
import type { CoreEndpoint, DesktopBridge, SecretPayload } from '../../shared/desktop';
import { Badge, Button, SurfaceCard } from '../../ui/primitives';
import { AdvancedRoutingFields, INITIAL_ADVANCED_ROUTING, type AdvancedRoutingState } from './AdvancedRoutingFields';
import { LocalModelsCard } from './LocalModelsCard';

const credentialLabels = {
  deepseek: 'DeepSeek 官方',
  siliconflow: '硅基流动',
  vision: '阿里云百炼',
  custom_llm_api_key: '自定义网关',
  cloud_asr: 'Deepgram 分片转写',
  bailian_asr: '百炼实时 ASR',
  embedding: '独立 Embedding',
  canvas_token: 'Canvas',
  all: '所有云端服务',
} as const;

type RevocationTarget = keyof typeof credentialLabels;
const BAILIAN_WORKSPACE_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i;

export function SettingsView({
  endpoint,
  bridge,
  status,
  loading,
  recordingActive,
  backupBusy,
  backupNotice,
  onRefresh,
  onDataBackup,
  onOpenOnboarding,
}: {
  endpoint: CoreEndpoint | null;
  bridge?: DesktopBridge;
  status: SystemStatus | null;
  loading: boolean;
  recordingActive: boolean;
  backupBusy: boolean;
  backupNotice: { error: boolean; text: string } | null;
  onRefresh: () => Promise<void>;
  onDataBackup: (op: 'backup' | 'restore' | 'restore-previous') => Promise<void>;
  onOpenOnboarding: () => void;
}) {
  const [deepseekInput, setDeepseekInput] = useState('');
  const [siliconflowInput, setSiliconflowInput] = useState('');
  const [visionInput, setVisionInput] = useState('');
  const [asrInput, setAsrInput] = useState('');
  const [bailianAsrInput, setBailianAsrInput] = useState('');
  const [bailianAsrWorkspace, setBailianAsrWorkspace] = useState('');
  const [bailianAsrRegion, setBailianAsrRegion] = useState('');
  const [embeddingInput, setEmbeddingInput] = useState('');
  const [embeddingBaseUrl, setEmbeddingBaseUrl] = useState('');
  const [embeddingModel, setEmbeddingModel] = useState('');
  const [canvasTokenInput, setCanvasTokenInput] = useState('');
  const [canvasBaseUrl, setCanvasBaseUrl] = useState('');
  const [advanced, setAdvanced] = useState<AdvancedRoutingState>(INITIAL_ADVANCED_ROUTING);
  const [touchedAdvanced, setTouchedAdvanced] = useState<Set<keyof AdvancedRoutingState>>(new Set());

  const [secretNotice, setSecretNotice] = useState<string | null>(null);
  const [credentialBusy, setCredentialBusy] = useState(false);
  const [revocationTarget, setRevocationTarget] = useState<RevocationTarget>('deepseek');
  const [confirmRevocation, setConfirmRevocation] = useState<RevocationTarget | null>(null);
  const [testingProvider, setTestingProvider] = useState('');
  const [providerTestResult, setProviderTestResult] = useState<ProviderTestResult | null>(null);

  const patchAdvanced = (patch: Partial<AdvancedRoutingState>) => {
    setAdvanced(prev => ({ ...prev, ...patch }));
    setTouchedAdvanced(prev => {
      const next = new Set(prev);
      for (const k of Object.keys(patch) as Array<keyof AdvancedRoutingState>) next.add(k);
      return next;
    });
  };

  async function handleSaveKeys(event: React.FormEvent) {
    event.preventDefault();
    if (!bridge || credentialBusy || confirmRevocation) return;
    setSecretNotice(null);
    const looksLikeKey = (val: string) => /^(?:sk|ds)-[A-Za-z0-9_-]{8,}$/i.test(val.trim()) || val.trim().toLowerCase().startsWith('bearer ');
    if (looksLikeKey(embeddingBaseUrl) || looksLikeKey(embeddingModel) || looksLikeKey(canvasBaseUrl)) {
      setSecretNotice('⚠️ 检测到 Base URL 或 Embedding Model 框中误填了 API Key（sk-...），已阻止保存！请把密钥填在上方密码框，模型栏请点一键预设或填如 BAAI/bge-m3。');
      return;
    }
    const workspace = bailianAsrWorkspace.trim();
    if (workspace && (looksLikeKey(workspace) || !BAILIAN_WORKSPACE_RE.test(workspace))) {
      setSecretNotice('请在百炼实时 ASR 业务空间栏填写业务空间 ID。API Key 请填入对应密码框。');
      return;
    }
    if (bailianAsrInput.trim() && !workspace && !status?.providers.bailian_asr_workspace) {
      setSecretNotice('请填写百炼实时 ASR 业务空间 ID，并选择 API Key 所属地域。');
      return;
    }
    const payload: SecretPayload = {};
    if (deepseekInput.trim()) payload.deepseek = deepseekInput.trim();
    if (siliconflowInput.trim()) payload.siliconflow = siliconflowInput.trim();
    if (visionInput.trim()) payload.vision = visionInput.trim();
    if (asrInput.trim()) payload.cloud_asr = asrInput.trim();
    if (bailianAsrInput.trim()) payload.bailian_asr = bailianAsrInput.trim();
    if (workspace) payload.bailian_asr_workspace = workspace;
    if (bailianAsrRegion) payload.bailian_asr_region = bailianAsrRegion;
    if (embeddingInput.trim()) payload.embedding = embeddingInput.trim();
    if (embeddingBaseUrl.trim()) payload.embedding_base_url = embeddingBaseUrl.trim();
    if (embeddingModel.trim()) payload.embedding_model = embeddingModel.trim();
    if (canvasTokenInput.trim()) payload.canvas_token = canvasTokenInput.trim();
    if (canvasBaseUrl.trim()) payload.canvas_base_url = canvasBaseUrl.trim();

    if (touchedAdvanced.has('deepseekChatModel') && advanced.deepseekChatModel.trim()) payload.deepseek_chat_model = advanced.deepseekChatModel.trim();
    if (touchedAdvanced.has('deepseekReasonerModel') && advanced.deepseekReasonerModel.trim()) payload.deepseek_reasoner_model = advanced.deepseekReasonerModel.trim();
    if (touchedAdvanced.has('siliconflowChatModel') && advanced.siliconflowChatModel.trim()) payload.siliconflow_chat_model = advanced.siliconflowChatModel.trim();
    if (touchedAdvanced.has('siliconflowOcrModel') && advanced.siliconflowOcrModel.trim()) payload.siliconflow_ocr_model = advanced.siliconflowOcrModel.trim();
    if (touchedAdvanced.has('dashscopeChatModel') && advanced.dashscopeChatModel.trim()) payload.dashscope_chat_model = advanced.dashscopeChatModel.trim();
    if (touchedAdvanced.has('dashscopeOcrModel') && advanced.dashscopeOcrModel.trim()) payload.dashscope_ocr_model = advanced.dashscopeOcrModel.trim();
    if (touchedAdvanced.has('customBaseUrl') && advanced.customBaseUrl.trim()) payload.custom_llm_base_url = advanced.customBaseUrl.trim();
    if (touchedAdvanced.has('customApiKey') && advanced.customApiKey.trim()) payload.custom_llm_api_key = advanced.customApiKey.trim();
    if (touchedAdvanced.has('customModel') && advanced.customModel.trim()) payload.custom_llm_model = advanced.customModel.trim();
    if (touchedAdvanced.has('localEnabled')) payload.local_llm_enabled = advanced.localEnabled;
    if (touchedAdvanced.has('localBaseUrl') && advanced.localBaseUrl.trim()) payload.local_llm_base_url = advanced.localBaseUrl.trim();
    if (touchedAdvanced.has('localModel') && advanced.localModel.trim()) payload.local_llm_model = advanced.localModel.trim();
    if (touchedAdvanced.has('localNumCtx') && Number(advanced.localNumCtx) > 0) payload.local_llm_num_ctx = Number(advanced.localNumCtx);
    if (touchedAdvanced.has('rerankEnabled')) payload.rerank_enabled = advanced.rerankEnabled;
    if (touchedAdvanced.has('proxyMode') && advanced.proxyMode) payload.proxy_mode = advanced.proxyMode;
    if (touchedAdvanced.has('proxyUrl') && advanced.proxyUrl.trim()) payload.proxy_url = advanced.proxyUrl.trim();

    if (Object.keys(payload).length === 0) {
      setSecretNotice('请输入至少一个 API Key 或端点配置后再保存。');
      return;
    }
    setCredentialBusy(true);
    try {
      const res = await bridge.saveSecrets(payload);
      setDeepseekInput('');
      setSiliconflowInput('');
      setVisionInput('');
      setAsrInput('');
      setBailianAsrInput('');
      if (res.synced !== false) {
        setBailianAsrWorkspace('');
        setBailianAsrRegion('');
      }
      setEmbeddingInput('');
      setCanvasTokenInput('');
      setAdvanced(prev => ({ ...prev, customApiKey: '' }));
      setTouchedAdvanced(new Set());
      setSecretNotice(
        res.synced === false
          ? '设置已保存，但 Go Core 暂未确认同步。请在本地服务重新连接后刷新自检。'
          : res.encryptedWithOS
            ? '密钥与容灾端点已通过系统钥匙串加密保存并同步至 Go Core 内存。'
            : '密钥与端点配置已同步至当前会话内存（当前系统不支持 OS 钥匙串持久化）。',
      );
      await onRefresh();
    } catch (err) {
      setSecretNotice(err instanceof Error ? err.message : '保存密钥失败，请检查桌面端状态后重试。');
    } finally {
      setCredentialBusy(false);
    }
  }

  async function handleRevokeCredentials() {
    if (!bridge || !confirmRevocation || credentialBusy) return;
    const target = confirmRevocation;
    const clearAll = target === 'all';
    const payload: SecretPayload = clearAll
      ? {
          deepseek: '', siliconflow: '', vision: '', custom_llm_api_key: '', custom_llm_base_url: '', custom_llm_model: '',
          cloud_asr: '', bailian_asr: '', bailian_asr_workspace: '', bailian_asr_region: '',
          embedding: '', canvas_token: '', embedding_base_url: '', embedding_model: '', canvas_base_url: '',
        }
      : { [target]: '' };
    if (target === 'bailian_asr') Object.assign(payload, { bailian_asr_workspace: '', bailian_asr_region: '' });
    if (target === 'embedding') Object.assign(payload, { embedding_base_url: '', embedding_model: '' });
    if (target === 'canvas_token') payload.canvas_base_url = '';
    if (target === 'custom_llm_api_key') Object.assign(payload, { custom_llm_base_url: '', custom_llm_model: '' });
    setCredentialBusy(true);
    setSecretNotice(null);
    setProviderTestResult(null);
    try {
      const { synced } = await bridge.saveSecrets(payload);
      if (clearAll || target === 'deepseek') setDeepseekInput('');
      if (clearAll || target === 'siliconflow') setSiliconflowInput('');
      if (clearAll || target === 'vision') setVisionInput('');
      if (clearAll || target === 'cloud_asr') setAsrInput('');
      if (clearAll || target === 'bailian_asr') {
        setBailianAsrInput('');
        setBailianAsrWorkspace('');
        setBailianAsrRegion('');
      }
      if (clearAll || target === 'embedding' || target === 'siliconflow' || target === 'vision') setEmbeddingInput('');
      if (clearAll || target === 'embedding') {
        setEmbeddingBaseUrl('');
        setEmbeddingModel('');
      }
      if (clearAll || target === 'canvas_token') {
        setCanvasTokenInput('');
        setCanvasBaseUrl('');
      }
      setConfirmRevocation(null);
      setSecretNotice(
        synced === false
          ? `已从本机清除 ${credentialLabels[target]} 的密钥，Go Core 暂未确认同步。`
          : `已撤销 ${credentialLabels[target]} 的本机密钥，Go Core 已同步。`,
      );
      await onRefresh();
    } catch {
      setSecretNotice('撤销密钥失败，请检查桌面端状态后重试。');
    } finally {
      setCredentialBusy(false);
    }
  }

  async function handleTestProvider(provider: 'deepseek' | 'siliconflow' | 'qwen' | 'embedding') {
    if (!endpoint || credentialBusy || confirmRevocation) return;
    setTestingProvider(provider);
    setProviderTestResult(null);
    try {
      setProviderTestResult(await testProviderConnection(endpoint, provider));
    } catch (err) {
      setProviderTestResult({ ok: false, provider, error_message: err instanceof Error ? err.message : '连通性探测失败' });
    } finally {
      setTestingProvider('');
    }
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="m-0 text-[18px] font-semibold text-[var(--ll-text)]">设置与系统自检</h2>
          <p className="mt-0.5 mb-0 text-[12.5px] text-[var(--ll-muted)]">四级多厂商容灾路由、实时熔断健康灯、本地模型中心与数据备份</p>
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="secondary" onClick={onOpenOnboarding}>
            <Sparkles className="w-3.5 h-3.5" /> 打开首启向导
          </Button>
          <Button size="sm" variant="secondary" disabled={loading} onClick={() => void onRefresh()}>
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新系统自检
          </Button>
        </div>
      </div>

      <section className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-4 gap-3" aria-label="三进程系统自检">
        <SurfaceCard>
          <h3 className="m-0 text-[13px] font-semibold text-[var(--ll-muted)]">Go Core 本地服务</h3>
          <p className="mt-1.5 mb-1 text-[16px] font-bold text-[var(--ll-accent)]">{status ? `已连接 · v${status.version}` : loading ? '连接中…' : '未连接'}</p>
          <p className="m-0 text-[12px] text-[var(--ll-muted)]">127.0.0.1 随机端口 + 随机 Bearer Token</p>
        </SurfaceCard>
        <SurfaceCard>
          <h3 className="m-0 text-[13px] font-semibold text-[var(--ll-muted)]">SQLite 本地知识库</h3>
          <p className="mt-1.5 mb-1 text-[16px] font-bold text-[var(--ll-accent)]">{status?.db.ok ? `就绪 · ${status.db.journal_mode.toUpperCase()} + FTS5` : '待检'}</p>
          <p className="m-0 text-[12px] text-[var(--ll-muted)]">Schema v{status?.db.schema_version ?? '-'} · 支持断点续跑与自动备份迁移</p>
        </SurfaceCard>
        <SurfaceCard>
          <h3 className="m-0 text-[13px] font-semibold text-[var(--ll-muted)]">Python 解析与离线 Worker</h3>
          <p className="mt-1.5 mb-1 text-[16px] font-bold text-[var(--ll-accent)]">{status ? status.worker.state : '待检'}</p>
          <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
            {status?.worker.capabilities
              ? Object.entries(status.worker.capabilities).map(([k, v]) => `${k}:${v ? '✓' : '○'}`).join(' · ')
              : '支持 PPTX/PDF、RapidOCR、Whisper 与 SymPy 沙盒'}
          </p>
        </SurfaceCard>
        <SurfaceCard>
          <h3 className="m-0 text-[13px] font-semibold text-[var(--ll-muted)]">四级自动容灾模型链路</h3>
          <p className="mt-1.5 mb-1 text-[13.5px] font-semibold text-[var(--ll-text)]">
            DeepSeek: {status?.providers.deepseek ? '✓' : '未配'} · 硅基: {status?.providers.siliconflow ? '✓' : '未配'} · 百炼: {status?.providers.vision ? '✓' : '未配'} · 本地: {status?.local_llm?.detected ? '✓' : '○'}
          </p>
          <p className="m-0 text-[11.5px] text-[var(--ll-muted)] truncate" title={status?.providers.chat_chain?.join(' → ')}>
            推理：{status?.providers.chat_chain?.length ? status.providers.chat_chain.join(' → ') : '仅离线'}
          </p>
        </SurfaceCard>
      </section>

      {status?.routes_health && status.routes_health.length > 0 ? (
        <SurfaceCard aria-label="路由熔断健康状态">
          <h2 className="m-0 mb-2.5 text-[14.5px] font-semibold flex items-center gap-2">
            <Activity className="w-4 h-4 text-[var(--ll-accent)]" />
            实时路由与熔断器健康状态
          </h2>
          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-2">
            {status.routes_health.map((item, idx) => (
              <div key={`${item.capability}-${item.provider}-${item.model}-${idx}`} className="p-2.5 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] text-[12px]">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-semibold truncate">{item.capability} · {item.provider}</span>
                  <Badge tone={item.circuit_state === 'healthy' ? 'success' : item.circuit_state === 'open' ? 'danger' : 'warn'}>
                    {item.circuit_state === 'healthy' ? <CheckCircle2 className="w-3 h-3" /> : <ShieldAlert className="w-3 h-3" />}
                    {item.circuit_state}
                  </Badge>
                </div>
                <p className="mt-1 mb-0 ll-mono text-[11px] text-[var(--ll-muted)] truncate">{item.model || 'default'}</p>
                {item.last_error ? <p className="mt-1 mb-0 text-[11px] text-[var(--ll-danger)] truncate">{item.last_error}</p> : null}
              </div>
            ))}
          </div>
        </SurfaceCard>
      ) : null}

      <LocalModelsCard
        endpoint={endpoint}
        enabled={Boolean(status?.features?.model_manager)}
        localLLM={status?.local_llm}
      />

      <SurfaceCard aria-label="快速配置密钥">
        <h2 className="m-0 text-[15px] font-semibold flex items-center gap-2">
          <KeyRound className="w-4 h-4 text-[var(--ll-accent)]" />
          多级容灾密钥与模型配置（OS 钥匙串加密托管）
        </h2>
        <p className="mt-1 mb-3 text-[12.5px] text-[var(--ll-muted)]">
          所有 API Key 均由操作系统钥匙串加密保存，绝不落盘明文。推理与 OCR 按「DeepSeek → 硅基流动 → 百炼 → 自定义/本机 Ollama → 离线」自动无缝容灾。
        </p>

        <div className="flex flex-wrap gap-2 mb-3">
          <Button size="sm" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('deepseek')}>
            {testingProvider === 'deepseek' ? '探测中…' : '测试 DeepSeek 官方'}
          </Button>
          <Button size="sm" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('siliconflow')}>
            {testingProvider === 'siliconflow' ? '探测中…' : '测试硅基流动'}
          </Button>
          <Button size="sm" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('embedding')}>
            {testingProvider === 'embedding' ? '实测向量中…' : '测试编码模型 (Embedding)'}
          </Button>
          <Button size="sm" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('qwen')}>
            {testingProvider === 'qwen' ? '探测中…' : '测试阿里云百炼兜底'}
          </Button>
        </div>

        {providerTestResult ? (
          <p role={providerTestResult.ok ? 'status' : 'alert'} className={`banner mb-3 ${providerTestResult.ok ? (providerTestResult.fallback_used ? 'warn' : 'info') : 'error'}`}>
            {providerTestResult.ok ? `✅ ${providerTestResult.detail ?? '连通性测试通过'}` : `❌ 测试未通过：${providerTestResult.error_message ?? '未知错误'}`}
            {providerTestResult.attempts?.length ? ` ｜ 容灾记录：${providerTestResult.attempts.join(' → ')}` : ''}
          </p>
        ) : null}

        <form className="space-y-3" onSubmit={e => void handleSaveKeys(e)}>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-[12.5px]">
            <label className="flex flex-col gap-1">
              <span>Tier 1 · DeepSeek 官方 API Key</span>
              <input type="password" value={deepseekInput} onChange={e => setDeepseekInput(e.target.value)} placeholder="sk-...（api.deepseek.com）" autoComplete="off" className="px-2.5 py-1.5 rounded-lg border" />
            </label>
            <label className="flex flex-col gap-1">
              <span>Tier 2 · 硅基流动 SiliconFlow API Key</span>
              <input type="password" value={siliconflowInput} onChange={e => setSiliconflowInput(e.target.value)} placeholder="sk-...（api.siliconflow.cn）" autoComplete="off" className="px-2.5 py-1.5 rounded-lg border" />
            </label>
            <label className="flex flex-col gap-1">
              <span>Tier 3 · 阿里云百炼 DashScope API Key</span>
              <input type="password" value={visionInput} onChange={e => setVisionInput(e.target.value)} placeholder="sk-...（可选兜底）" autoComplete="off" className="px-2.5 py-1.5 rounded-lg border" />
            </label>
            <label className="flex flex-col gap-1">
              <span>Deepgram 实时/分片转写 API Key（可选）</span>
              <input type="password" value={asrInput} onChange={e => setAsrInput(e.target.value)} placeholder="Deepgram Nova-3 API Key" autoComplete="off" className="px-2.5 py-1.5 rounded-lg border" />
            </label>
            <label className="flex flex-col gap-1">
              <span>百炼实时 ASR（Fun-ASR-Realtime）API Key</span>
              <input type="password" value={bailianAsrInput} onChange={e => setBailianAsrInput(e.target.value)} placeholder={status?.providers.bailian_asr_configured ? '已配置，留空保留现有密钥' : '百炼控制台签发的 API Key'} autoComplete="off" className="px-2.5 py-1.5 rounded-lg border" />
            </label>
            <div className="grid grid-cols-2 gap-2">
              <label className="flex flex-col gap-1">
                <span>百炼实时 ASR 业务空间 ID</span>
                <input value={bailianAsrWorkspace} onChange={e => setBailianAsrWorkspace(e.target.value)} placeholder={status?.providers.bailian_asr_workspace || '业务空间 ID 或 default'} spellCheck={false} autoComplete="off" className="px-2.5 py-1.5 rounded-lg border" />
              </label>
              <label className="flex flex-col gap-1">
                <span>百炼实时 ASR 地域</span>
                <select value={bailianAsrRegion || status?.providers.bailian_asr_region || 'cn-beijing'} onChange={e => setBailianAsrRegion(e.target.value)} className="px-2.5 py-1.5 rounded-lg border">
                  <option value="cn-beijing">华北 2（北京）</option>
                  <option value="ap-southeast-1">新加坡</option>
                </select>
              </label>
            </div>
            <label className="flex flex-col gap-1">
              <span>独立云端 Embedding Key（可选）</span>
              <input type="password" value={embeddingInput} onChange={e => setEmbeddingInput(e.target.value)} placeholder="留空自动复用硅基流动/百炼 Key" autoComplete="off" className="px-2.5 py-1.5 rounded-lg border" />
            </label>
            <div className="grid grid-cols-2 gap-2">
              <label className="flex flex-col gap-1">
                <span>Embedding Base URL</span>
                <input value={embeddingBaseUrl} onChange={e => setEmbeddingBaseUrl(e.target.value)} placeholder={status?.providers.embedding_base_url || 'https://api.siliconflow.cn/v1'} className="px-2.5 py-1.5 rounded-lg border" />
              </label>
              <label className="flex flex-col gap-1">
                <span>Embedding Model</span>
                <input value={embeddingModel} onChange={e => setEmbeddingModel(e.target.value)} placeholder={status?.providers.embedding_model || 'BAAI/bge-m3'} className="px-2.5 py-1.5 rounded-lg border" />
              </label>
            </div>
            <label className="flex flex-col gap-1">
              <span>高校 Canvas 域名（HTTPS 只读）</span>
              <input value={canvasBaseUrl} onChange={e => setCanvasBaseUrl(e.target.value)} placeholder={status?.providers.canvas_base_url || 'https://canvas.university.edu'} className="px-2.5 py-1.5 rounded-lg border" />
            </label>
            <label className="flex flex-col gap-1">
              <span>Canvas Personal Access Token</span>
              <input type="password" value={canvasTokenInput} onChange={e => setCanvasTokenInput(e.target.value)} placeholder="Canvas PAT" autoComplete="off" className="px-2.5 py-1.5 rounded-lg border" />
            </label>
          </div>

          <div className="flex flex-wrap items-center gap-2 text-[12px]">
            <span className="text-[var(--ll-muted)]">编码模型一键预设：</span>
            <Button size="xs" variant="secondary" onClick={() => { setEmbeddingBaseUrl('https://api.siliconflow.cn/v1'); setEmbeddingModel('BAAI/bge-m3'); setSecretNotice('已填入硅基流动 BAAI/bge-m3 预设，点击保存生效。'); }}>硅基流动 BAAI/bge-m3</Button>
            <Button size="xs" variant="secondary" onClick={() => { setEmbeddingBaseUrl('https://dashscope.aliyuncs.com/compatible-mode/v1'); setEmbeddingModel('text-embedding-v3'); setSecretNotice('已填入阿里云百炼 text-embedding-v3 预设，点击保存生效。'); }}>百炼 text-embedding-v3</Button>
          </div>

          <AdvancedRoutingFields value={advanced} onChange={patchAdvanced} />

          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
            <Button type="submit" variant="primary" disabled={!bridge || credentialBusy || !!confirmRevocation}>
              加密保存并同步
            </Button>
            <div className="flex flex-wrap items-center gap-2 text-[12.5px]">
              <label className="inline-flex items-center gap-2">
                <span>撤销本机密钥</span>
                <select value={revocationTarget} onChange={e => setRevocationTarget(e.target.value as RevocationTarget)} disabled={credentialBusy || !!confirmRevocation} className="px-2 py-1 rounded-lg border">
                  {Object.entries(credentialLabels).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
                </select>
              </label>
              <Button size="sm" variant="danger" disabled={!bridge || credentialBusy || !!testingProvider || !!confirmRevocation} onClick={() => setConfirmRevocation(revocationTarget)}>
                撤销密钥
              </Button>
            </div>
          </div>
        </form>

        {confirmRevocation ? (
          <div role="group" aria-label="确认撤销密钥" className="mt-3 p-3 rounded-xl bg-[var(--ll-danger-soft)] flex flex-wrap items-center justify-between gap-2">
            <p className="m-0 text-[12.5px] text-[var(--ll-danger)]">清除 {credentialLabels[confirmRevocation]} 的本机密钥及复用的副本。</p>
            <div className="flex items-center gap-2">
              <Button size="xs" variant="secondary" disabled={credentialBusy} onClick={() => setConfirmRevocation(null)}>取消</Button>
              <Button size="xs" variant="primary" disabled={credentialBusy} onClick={() => void handleRevokeCredentials()}>确认撤销</Button>
            </div>
          </div>
        ) : null}
        {secretNotice ? <p role="status" className="banner info mt-3">{secretNotice}</p> : null}
      </SurfaceCard>

      {bridge?.createDataBackup && bridge.restoreDataBackup ? (
        <SurfaceCard aria-label="本地备份与恢复">
          <h2 className="m-0 text-[15px] font-semibold flex items-center gap-2">
            <Archive className="w-4 h-4 text-[var(--ll-accent)]" />
            本地备份与恢复
          </h2>
          <p className="mt-1 mb-3 text-[12.5px] text-[var(--ll-muted)]">
            备份包含学习记录、录音、课件与自定义 Skill（已自动排除大体积本地语音模型与页面缓存）。API 密钥留在本机钥匙串。
          </p>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="secondary" disabled={backupBusy || recordingActive} onClick={() => void onDataBackup('backup')}>创建本地备份</Button>
            <Button size="sm" variant="secondary" disabled={backupBusy || recordingActive} onClick={() => void onDataBackup('restore')}>从备份恢复</Button>
            {bridge.restorePreviousWorkspace ? (
              <Button size="sm" variant="secondary" disabled={backupBusy || recordingActive} onClick={() => void onDataBackup('restore-previous')}>恢复上次保留的工作区</Button>
            ) : null}
          </div>
          {recordingActive ? <p className="mt-2 mb-0 text-[12px] text-[var(--ll-muted)]">请先结束录音。</p> : null}
          {backupBusy ? <p role="status" className="mt-2 mb-0 text-[12px] text-[var(--ll-muted)]">正在处理本地备份，请保持应用打开。</p> : null}
          {backupNotice ? <p role={backupNotice.error ? 'alert' : 'status'} className={`banner mt-2 ${backupNotice.error ? 'error' : 'info'}`}>{backupNotice.text}</p> : null}
        </SurfaceCard>
      ) : null}
    </div>
  );
}
