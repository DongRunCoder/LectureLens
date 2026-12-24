import {
  Activity,
  Archive,
  CheckCircle2,
  Cpu,
  Download,
  FileKey2,
  FolderSync,
  Globe,
  KeyRound,
  Keyboard,
  Mic,
  RefreshCw,
  RotateCcw,
  ShieldAlert,
  Sparkles,
  Upload,
  Wifi,
} from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import {
  testProviderConnection,
  type ProbeProvider,
  type ProviderTestResult,
  type SystemStatus,
} from '../../shared/api';
import type { CoreEndpoint, DesktopBridge, SecretPayload, ShortcutStatus } from '../../shared/desktop';
import { CIRCUIT_STATE_LABELS, labelOf, PROVIDER_LABELS } from '../../shared/labels';
import { getLocalASR, setLocalASR, type ASRPreference, type LocalASRStatus } from '../../shared/liveApi';
import { Badge, Button, Modal, SurfaceCard } from '../../ui/primitives';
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
type SettingsSubTab = 'cloud' | 'asr' | 'local' | 'diagnostics';
const BAILIAN_WORKSPACE_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i;

const SHORTCUT_ACTION_LABELS: Record<string, string> = {
  'bookmark:confused': '没听懂一键打点',
  'bookmark:important': '划重点一键打点',
  'bookmark:ddl': '作业/DDL 一键打点',
  'live:catchup': '刚才没听懂实时救场',
  'snapshot:capture': '黑板/屏幕截屏 OCR',
};

const EFFECTIVE_SOURCE_LABELS: Record<string, string> = {
  override: '用户覆盖',
  environment: '环境变量',
  default: '默认',
  detected: '自动探测',
  resolved: '自动解析',
};

interface RoutingFormState {
  deepseek_chat_model: string;
  deepseek_reasoner_model: string;
  deepseek_ocr_model: string;
  siliconflow_chat_model: string;
  siliconflow_ocr_model: string;
  dashscope_chat_model: string;
  dashscope_ocr_model: string;
  custom_llm_base_url: string;
  custom_llm_model: string;
  local_llm_base_url: string;
  local_llm_model: string;
  local_llm_enabled: boolean;
  local_llm_num_ctx: string;
  proxy_mode: 'follow_system' | 'direct' | 'custom' | '';
  proxy_url: string;
  rerank_enabled: boolean;
  embedding_base_url: string;
  embedding_model: string;
  canvas_base_url: string;
  bailian_asr_workspace: string;
  bailian_asr_region: string;
}

const INITIAL_ROUTING: RoutingFormState = {
  deepseek_chat_model: '',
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
  local_llm_enabled: true,
  local_llm_num_ctx: '8192',
  proxy_mode: 'follow_system',
  proxy_url: '',
  rerank_enabled: true,
  embedding_base_url: '',
  embedding_model: '',
  canvas_base_url: '',
  bailian_asr_workspace: '',
  bailian_asr_region: 'cn-beijing',
};

export function SettingsView({
  endpoint,
  bridge,
  status,
  loading,
  recordingActive,
  backupBusy,
  backupNotice,
  shortcutStatus,
  onShortcutStatusChange,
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
  shortcutStatus?: ShortcutStatus | null;
  onShortcutStatusChange?: (status: ShortcutStatus) => void;
  onRefresh: () => Promise<void>;
  onDataBackup: (op: 'backup' | 'restore' | 'restore-previous') => Promise<void>;
  onOpenOnboarding: () => void;
}) {
  const [subTab, setSubTab] = useState<SettingsSubTab>('cloud');

  // Secret inputs (never hydrated from server for security)
  const [deepseekInput, setDeepseekInput] = useState('');
  const [siliconflowInput, setSiliconflowInput] = useState('');
  const [visionInput, setVisionInput] = useState('');
  const [customKeyInput, setCustomKeyInput] = useState('');
  const [asrInput, setAsrInput] = useState('');
  const [bailianAsrInput, setBailianAsrInput] = useState('');
  const [embeddingInput, setEmbeddingInput] = useState('');
  const [canvasTokenInput, setCanvasTokenInput] = useState('');
  const [bailianReuseDisabled, setBailianReuseDisabled] = useState<boolean | undefined>(undefined);
  const [siliconflowReuseDisabled, setSiliconflowReuseDisabled] = useState<boolean | undefined>(undefined);

  // Non-secret routing fields (hydrated from status.routing_settings & status.providers)
  const [routing, setRouting] = useState<RoutingFormState>(INITIAL_ROUTING);
  const [dirtyFields, setDirtyFields] = useState<Set<keyof RoutingFormState>>(() => new Set());

  // SecretStore vault health, .env.local, and profiles (A1, A4, A5)
  const [vaultStatus, setVaultStatus] = useState<{
    state: 'empty' | 'memory' | 'ready' | 'locked' | 'corrupt' | 'unavailable';
    encryptedWithOS: boolean;
    env?: 'disabled' | 'idle' | 'seeded' | 'session' | 'failed';
  } | null>(null);
  const [confirmRecover, setConfirmRecover] = useState(false);
  const [profiles, setProfiles] = useState<string[]>([]);
  const [selectedProfile, setSelectedProfile] = useState('');
  const [newProfileName, setNewProfileName] = useState('');
  const [profileModalMode, setProfileModalMode] = useState<'export' | 'import' | null>(null);
  const [profileError, setProfileError] = useState<string | null>(null);
  const [profilePassword, setProfilePassword] = useState('');

  // Local ASR preference (F4)
  const [localASR, setLocalASRState] = useState<LocalASRStatus | null>(null);
  const [asrSaving, setAsrSaving] = useState(false);

  // Shortcut bindings (F2 / AUD-58)
  const [localShortcutStatus, setLocalShortcutStatus] = useState<ShortcutStatus | null>(shortcutStatus ?? null);
  const [shortcutDraft, setShortcutDraft] = useState<Record<string, string>>({});
  const [shortcutBusy, setShortcutBusy] = useState(false);

  // Proxy probe
  const [proxyProbeMsg, setProxyProbeMsg] = useState<string | null>(null);

  // General operation status
  const [secretNotice, setSecretNotice] = useState<string | null>(null);
  const [credentialBusy, setCredentialBusy] = useState(false);
  const [revocationTarget, setRevocationTarget] = useState<RevocationTarget>('deepseek');
  const [confirmRevocation, setConfirmRevocation] = useState<RevocationTarget | null>(null);
  const [testingProvider, setTestingProvider] = useState<ProbeProvider | ''>('');
  const [providerTestResult, setProviderTestResult] = useState<ProviderTestResult | null>(null);

  // Hydrate non-secret routing fields from status without clobbering unsaved edits
  useEffect(() => {
    if (!status) return;
    const rs = status.routing_settings;
    const prov = status.providers;
    setRouting(prev => {
      const next = { ...prev };
      const apply = <K extends keyof RoutingFormState>(key: K, val: RoutingFormState[K] | undefined) => {
        if (!dirtyFields.has(key) && val !== undefined) {
          next[key] = val;
        }
      };
      if (rs) {
        apply('deepseek_chat_model', rs.deepseek_chat_model);
        apply('deepseek_reasoner_model', rs.deepseek_reasoner_model);
        apply('deepseek_ocr_model', rs.deepseek_ocr_model);
        apply('siliconflow_chat_model', rs.siliconflow_chat_model);
        apply('siliconflow_ocr_model', rs.siliconflow_ocr_model);
        apply('dashscope_chat_model', rs.dashscope_chat_model);
        apply('dashscope_ocr_model', rs.dashscope_ocr_model);
        apply('custom_llm_base_url', rs.custom_llm_base_url);
        apply('custom_llm_model', rs.custom_llm_model);
        apply('local_llm_base_url', rs.local_llm_base_url);
        apply('local_llm_model', rs.local_llm_model);
        apply('local_llm_enabled', rs.local_llm_enabled);
        apply('local_llm_num_ctx', rs.local_llm_num_ctx ? String(rs.local_llm_num_ctx) : '8192');
        apply('proxy_mode', (rs.proxy_mode as RoutingFormState['proxy_mode']) || 'follow_system');
        apply('proxy_url', rs.proxy_url);
        apply('rerank_enabled', rs.rerank_enabled);
      }
      apply('embedding_base_url', prov?.embedding_base_url ?? '');
      apply('embedding_model', prov?.embedding_model ?? '');
      apply('canvas_base_url', prov?.canvas_base_url ?? '');
      apply('bailian_asr_workspace', prov?.bailian_asr_workspace ?? '');
      apply('bailian_asr_region', prov?.bailian_asr_region || 'cn-beijing');
      return next;
    });
  }, [status, dirtyFields]);

  const loadDesktopMeta = useCallback(async () => {
    if (!bridge) return;
    const [vs, profs, sc] = await Promise.allSettled([
      bridge.getSecretStoreStatus?.(),
      bridge.listProfiles?.(),
      bridge.getShortcutStatus?.(),
    ]);
    if (vs.status === 'fulfilled' && vs.value) setVaultStatus(vs.value);
    if (profs.status === 'fulfilled' && Array.isArray(profs.value)) {
      setProfiles(profs.value);
      setSelectedProfile(prev => (prev && profs.value!.includes(prev) ? prev : profs.value![0] ?? ''));
    }
    if (sc.status === 'fulfilled' && sc.value) {
      setLocalShortcutStatus(sc.value);
      if (sc.value.bindings) setShortcutDraft(sc.value.bindings);
    }
  }, [bridge]);

  useEffect(() => {
    void loadDesktopMeta();
  }, [loadDesktopMeta]);

  useEffect(() => {
    if (shortcutStatus) {
      setLocalShortcutStatus(shortcutStatus);
      if (shortcutStatus.bindings) setShortcutDraft(shortcutStatus.bindings);
    }
  }, [shortcutStatus]);

  useEffect(() => {
    if (!endpoint) return;
    let active = true;
    void getLocalASR(endpoint).then(res => {
      if (active) setLocalASRState(res);
    }).catch(() => undefined);
    return () => { active = false; };
  }, [endpoint]);

  function patchRouting<K extends keyof RoutingFormState>(key: K, value: RoutingFormState[K]) {
    setRouting(prev => ({ ...prev, [key]: value }));
    setDirtyFields(prev => {
      const next = new Set(prev);
      next.add(key);
      return next;
    });
  }

  function effectiveModelFor(provider: string, capability: string): { model: string; source: string } | undefined {
    const found = status?.effective_models?.find(m => m.provider === provider && m.capability === capability);
    if (!found) return undefined;
    return { model: found.model, source: EFFECTIVE_SOURCE_LABELS[found.source] ?? found.source };
  }

  function resetCredentialDrafts() {
    setDeepseekInput('');
    setSiliconflowInput('');
    setVisionInput('');
    setCustomKeyInput('');
    setAsrInput('');
    setBailianAsrInput('');
    setEmbeddingInput('');
    setCanvasTokenInput('');
    setBailianReuseDisabled(undefined);
    setSiliconflowReuseDisabled(undefined);
    setProviderTestResult(null);
  }

  async function handleSaveKeys(event?: React.FormEvent) {
    event?.preventDefault();
    if (!bridge || credentialBusy || confirmRevocation) return;
    setSecretNotice(null);
    const looksLikeKey = (val: string) =>
      /^(?:sk|ds)-[A-Za-z0-9_-]{8,}$/i.test(val.trim()) || val.trim().toLowerCase().startsWith('bearer ');
    if (looksLikeKey(routing.embedding_base_url) || looksLikeKey(routing.embedding_model) || looksLikeKey(routing.canvas_base_url)) {
      setSecretNotice('⚠️ 检测到 Base URL 或 Embedding Model 框中误填了 API Key（sk-...），已阻止保存！请把密钥填在密码框。');
      return;
    }
    const workspace = dirtyFields.has('bailian_asr_workspace') ? routing.bailian_asr_workspace.trim() : '';
    if (workspace && (looksLikeKey(workspace) || !BAILIAN_WORKSPACE_RE.test(workspace))) {
      setSecretNotice('请在百炼实时 ASR 业务空间栏填写业务空间 ID。API Key 请填入对应密码框。');
      return;
    }
    if (bailianAsrInput.trim() && !workspace && !status?.providers.bailian_asr_workspace && !routing.bailian_asr_workspace.trim()) {
      setSecretNotice('请填写百炼实时 ASR 业务空间 ID，并选择 API Key 所属地域。');
      return;
    }

    const payload: SecretPayload = {};
    if (deepseekInput.trim()) payload.deepseek = deepseekInput.trim();
    if (siliconflowInput.trim()) payload.siliconflow = siliconflowInput.trim();
    if (visionInput.trim()) payload.vision = visionInput.trim();
    if (customKeyInput.trim()) payload.custom_llm_api_key = customKeyInput.trim();
    if (asrInput.trim()) payload.cloud_asr = asrInput.trim();
    if (bailianAsrInput.trim()) payload.bailian_asr = bailianAsrInput.trim();
    if (embeddingInput.trim()) payload.embedding = embeddingInput.trim();
    if (canvasTokenInput.trim()) payload.canvas_token = canvasTokenInput.trim();
    if (bailianReuseDisabled !== undefined) payload.bailian_asr_reuse_disabled = bailianReuseDisabled;
    if (siliconflowReuseDisabled !== undefined) payload.siliconflow_reuse_disabled = siliconflowReuseDisabled;

    // Include ALL dirty non-secret fields, including explicit empty strings so clearing overrides works (AUD-02)
    for (const key of dirtyFields) {
      if (key === 'local_llm_num_ctx') {
        const num = Number(routing.local_llm_num_ctx);
        if (num > 0) payload.local_llm_num_ctx = num;
      } else if (key === 'local_llm_enabled') {
        payload.local_llm_enabled = routing.local_llm_enabled;
      } else if (key === 'rerank_enabled') {
        payload.rerank_enabled = routing.rerank_enabled;
      } else if (key === 'proxy_mode') {
        payload.proxy_mode = routing.proxy_mode;
      } else {
        (payload as Record<string, unknown>)[key] = String(routing[key]).trim();
      }
    }

    if (Object.keys(payload).length === 0) {
      setSecretNotice('未检测到变更，请先输入 API Key 或修改模型/路由配置后再保存。');
      return;
    }

    setCredentialBusy(true);
    try {
      const res = await bridge.saveSecrets(payload);
      resetCredentialDrafts();
      if (res.synced !== false) {
        setDirtyFields(new Set());
      }
      setSecretNotice(
        res.synced === false
          ? '设置已保存，但 Go Core 暂未确认同步。请在本地服务重新连接后刷新自检。'
          : res.encryptedWithOS
            ? '密钥与路由配置已通过系统钥匙串加密保存并同步至 Go Core。'
            : '密钥与路由配置已同步至当前会话内存（当前系统不支持 OS 钥匙串持久化）。',
      );
      await Promise.all([onRefresh(), loadDesktopMeta()]);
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
      resetCredentialDrafts();
      setDirtyFields(new Set());
      setConfirmRevocation(null);
      setSecretNotice(
        synced === false
          ? `已从本机清除 ${credentialLabels[target]} 的密钥，Go Core 暂未确认同步。`
          : `已撤销 ${credentialLabels[target]} 的本机密钥，Go Core 已同步。`,
      );
      await Promise.all([onRefresh(), loadDesktopMeta()]);
    } catch {
      setSecretNotice('撤销密钥失败，请检查桌面端状态后重试。');
    } finally {
      setCredentialBusy(false);
    }
  }

  async function handleTestProvider(provider: ProbeProvider) {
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

  async function handleRecoverVault() {
    if (!bridge?.recoverSecretStore || credentialBusy) return;
    setCredentialBusy(true);
    setSecretNotice(null);
    try {
      const res = await bridge.recoverSecretStore(true);
      setConfirmRecover(false);
      setSecretNotice(
        `已重建本机钥匙串仓${res.backup ? `（原文件已备份至 ${res.backup}）` : ''}，${res.synced ? 'Go Core 已同步' : '请稍后刷新自检'}。`,
      );
      await Promise.all([onRefresh(), loadDesktopMeta()]);
    } catch (err) {
      setSecretNotice(err instanceof Error ? err.message : '恢复钥匙串失败');
    } finally {
      setCredentialBusy(false);
    }
  }

  async function handleLoadLocalEnv() {
    if (!bridge?.loadLocalEnv || credentialBusy) return;
    setCredentialBusy(true);
    setSecretNotice(null);
    try {
      const res = await bridge.loadLocalEnv();
      resetCredentialDrafts();
      setDirtyFields(new Set());
      setSecretNotice(
        res.saved
          ? `已从工作区 .env.local 同步配置${res.synced ? '并通知 Go Core 生效' : '（等待 Go Core 同步）'}。`
          : '未在工作区根目录找到可加载的 .env.local 文件。',
      );
      await Promise.all([onRefresh(), loadDesktopMeta()]);
    } catch (err) {
      setSecretNotice(err instanceof Error ? err.message : '加载 .env.local 失败');
    } finally {
      setCredentialBusy(false);
    }
  }

  async function handleSaveProfile() {
    if (!bridge?.saveProfile || !newProfileName.trim() || credentialBusy) return;
    setCredentialBusy(true);
    setSecretNotice(null);
    try {
      const name = newProfileName.trim();
      await bridge.saveProfile(name);
      setNewProfileName('');
      setSecretNotice(`已将当前全部密钥与路由保存为命名方案「${name}」。`);
      await loadDesktopMeta();
      setSelectedProfile(name);
    } catch (err) {
      setSecretNotice(err instanceof Error ? err.message : '保存方案失败');
    } finally {
      setCredentialBusy(false);
    }
  }

  async function handleActivateProfile() {
    if (!bridge?.activateProfile || !selectedProfile || credentialBusy) return;
    setCredentialBusy(true);
    setSecretNotice(null);
    try {
      const res = await bridge.activateProfile(selectedProfile);
      resetCredentialDrafts();
      setDirtyFields(new Set());
      setSecretNotice(
        `已切换至方案「${selectedProfile}」${res.synced ? '并同步至 Go Core' : '（Go Core 待同步）'}。`,
      );
      await Promise.all([onRefresh(), loadDesktopMeta()]);
    } catch (err) {
      setSecretNotice(err instanceof Error ? err.message : '切换方案失败');
    } finally {
      setCredentialBusy(false);
    }
  }

  async function handleProfileFileSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!bridge || !profileModalMode || !profilePassword.trim() || credentialBusy) return;
    setCredentialBusy(true);
    setSecretNotice(null);
    try {
      setProfileError(null);
      if (profileModalMode === 'export' && bridge.exportProfile) {
        const exported = await bridge.exportProfile(profilePassword);
        setProfileModalMode(null);
        setProfilePassword('');
        setSecretNotice(exported ? '已成功导出加密配置文件（.llconfig）。' : '已取消导出。');
      } else if (profileModalMode === 'import' && bridge.importProfile) {
        const res = await bridge.importProfile(profilePassword);
        setProfileModalMode(null);
        setProfilePassword('');
        if (res) {
          resetCredentialDrafts();
          setDirtyFields(new Set());
          setSecretNotice(`已导入加密配置（.llconfig）${res.synced ? '并同步至 Go Core' : ''}。`);
          await Promise.all([onRefresh(), loadDesktopMeta()]);
        } else {
          setSecretNotice('已取消导入。');
        }
      }
    } catch (err) {
      setProfileError(err instanceof Error ? err.message : '配置文件导入/导出失败，请检查口令是否正确');
    } finally {
      setCredentialBusy(false);
    }
  }

  async function handleUpdateLocalASR(patch: Partial<ASRPreference>) {
    if (!endpoint || !localASR || asrSaving) return;
    setAsrSaving(true);
    setSecretNotice(null);
    try {
      const next: ASRPreference = {
        language: patch.language ?? localASR.language,
        model_id: patch.model_id ?? localASR.model_id,
      };
      const updated = await setLocalASR(endpoint, next);
      setLocalASRState(updated);
      setSecretNotice(`本地 Whisper 语音偏好已更新（语言：${updated.language}，生效模型：${updated.effective_model || '自动'}）。`);
    } catch (err) {
      setSecretNotice(err instanceof Error ? err.message : '更新本地语音模型设置失败');
    } finally {
      setAsrSaving(false);
    }
  }

  async function handleSaveShortcuts() {
    if (!bridge?.setShortcutBindings || shortcutBusy) return;
    setShortcutBusy(true);
    setSecretNotice(null);
    try {
      const updated = await bridge.setShortcutBindings(shortcutDraft);
      setLocalShortcutStatus(updated);
      onShortcutStatusChange?.(updated);
      setSecretNotice(
        updated.conflicts.length > 0
          ? `快捷键已保存，但检测到冲突：${updated.conflicts.join('、')}。`
          : '录制快捷键已更新，将在下次开始录音时生效。',
      );
    } catch (err) {
      setSecretNotice(err instanceof Error ? err.message : '更新快捷键失败');
    } finally {
      setShortcutBusy(false);
    }
  }

  async function handleProbeSystemProxy() {
    if (!bridge?.resolveSystemProxy) return;
    setProxyProbeMsg('正在探测系统代理…');
    try {
      const res = await bridge.resolveSystemProxy('https://api.deepseek.com');
      setProxyProbeMsg(res.proxyUrl ? `当前系统代理：${res.proxyUrl}` : '当前系统为直连模式（未配置系统代理）');
    } catch {
      setProxyProbeMsg('无法读取系统代理配置');
    }
  }

  const probeBannerText = (res: ProviderTestResult) => {
    if (res.error_code === 'network_login_required') {
      return '⚠️ 当前网络疑似需要校园网 / Wi-Fi 门户认证登录，请先在浏览器完成上网认证后再测通。';
    }
    const label = labelOf(PROVIDER_LABELS, res.provider);
    if (res.ok) {
      const authNote = res.authenticated === false ? '（网络可达，但鉴权未通过）' : '';
      return `✅ ${label}：${res.detail ?? '连通性正常'}${authNote}${res.latency_ms ? ` · ${res.latency_ms}ms` : ''}`;
    }
    if (res.reachable && res.authenticated === false) {
      return `❌ ${label} 网络可达但认证失败：${res.error_message ?? '请检查 API Key 是否正确或有余量'}`;
    }
    if (res.supported === false) {
      return `ℹ️ ${label}：${res.error_message ?? '当前服务不支持该只读探测'}`;
    }
    return `❌ ${label} 测试未通过：${res.error_message ?? '未知错误'}`;
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="m-0 text-[18px] font-semibold text-[var(--ll-text)]">设置与系统自检</h2>
          <p className="mt-0.5 mb-0 text-[12.5px] text-[var(--ll-muted)]">
            集中管理云端 API 凭证、加密方案导入导出、语音 ASR、本机模型代理与系统自检
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="secondary" onClick={onOpenOnboarding}>
            <Sparkles className="w-3.5 h-3.5" /> 打开首启向导
          </Button>
          <Button size="sm" variant="secondary" disabled={loading} onClick={() => void onRefresh()}>
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新系统自检
          </Button>
        </div>
      </div>

      {/* Vault locked / corrupt recovery banner (A1 / AUD-05) */}
      {vaultStatus && (vaultStatus.state === 'locked' || vaultStatus.state === 'corrupt') ? (
        <SurfaceCard className="border-[var(--ll-danger)] bg-[var(--ll-danger-soft)]/50" aria-label="钥匙串异常恢复">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="space-y-1">
              <strong className="text-[13.5px] text-[var(--ll-danger)]">
                ⚠️ 本机钥匙串存储处于「{vaultStatus.state === 'locked' ? '已锁定' : '已损坏'}」状态
              </strong>
              <p className="m-0 text-[12.5px] text-[var(--ll-text-secondary)]">
                系统无法解密现有 `secrets.enc`（例如系统账户变更或文件损坏）。重建前会自动保留原文件备份，你可以安全恢复并重新配置或导入 `.llconfig`。
              </p>
            </div>
            {!confirmRecover ? (
              <Button size="sm" variant="danger" disabled={credentialBusy} onClick={() => setConfirmRecover(true)}>
                <RotateCcw className="w-3.5 h-3.5" /> 备份并重建钥匙串
              </Button>
            ) : (
              <div className="flex items-center gap-2">
                <Button size="xs" variant="secondary" onClick={() => setConfirmRecover(false)}>取消</Button>
                <Button size="xs" variant="primary" disabled={credentialBusy} onClick={() => void handleRecoverVault()}>
                  确认重建
                </Button>
              </div>
            )}
          </div>
        </SurfaceCard>
      ) : null}

      {/* Named Profiles, Encrypted .llconfig & Dev .env.local Bar (A4, A5 / AUD-01) */}
      {bridge && (bridge.listProfiles || bridge.exportProfile || bridge.loadLocalEnv) ? (
        <SurfaceCard className="p-3.5" aria-label="配置方案与快速导入导出">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2">
              <span className="inline-flex items-center gap-1.5 text-[12.5px] font-semibold text-[var(--ll-text)]">
                <FileKey2 className="w-4 h-4 text-[var(--ll-accent)]" />
                配置方案与备份
              </span>
              {vaultStatus?.encryptedWithOS !== undefined ? (
                <Badge tone={vaultStatus.encryptedWithOS ? 'success' : 'warn'}>
                  {vaultStatus.encryptedWithOS ? 'OS 钥匙串加密' : '会话内存模式'}
                </Badge>
              ) : null}
              {vaultStatus?.env && vaultStatus.env !== 'disabled' ? (
                <Badge tone={vaultStatus.env === 'failed' ? 'danger' : 'accent'}>
                  开发 .env.local：{vaultStatus.env === 'seeded' ? '已首次导入' : vaultStatus.env === 'session' ? '会话覆盖' : vaultStatus.env === 'failed' ? '解析异常' : '就绪'}
                </Badge>
              ) : null}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              {bridge.loadLocalEnv && vaultStatus?.env !== 'disabled' ? (
                <Button size="xs" variant="secondary" disabled={credentialBusy} onClick={() => void handleLoadLocalEnv()}>
                  <FolderSync className="w-3.5 h-3.5" /> 从 .env.local 同步
                </Button>
              ) : null}
              {bridge.exportProfile ? (
                <Button size="xs" variant="secondary" disabled={credentialBusy} onClick={() => { setProfileError(null); setProfileModalMode('export'); }}>
                  <Download className="w-3.5 h-3.5" /> 导出加密 .llconfig
                </Button>
              ) : null}
              {bridge.importProfile ? (
                <Button size="xs" variant="secondary" disabled={credentialBusy} onClick={() => { setProfileError(null); setProfileModalMode('import'); }}>
                  <Upload className="w-3.5 h-3.5" /> 导入 .llconfig
                </Button>
              ) : null}
            </div>
          </div>

          {bridge.listProfiles && bridge.saveProfile && bridge.activateProfile ? (
            <div className="mt-2.5 pt-2.5 border-t border-[var(--ll-border)] flex flex-wrap items-center gap-2 text-[12.5px]">
              <select
                aria-label="已保存的配置方案"
                value={selectedProfile}
                onChange={e => setSelectedProfile(e.target.value)}
                disabled={profiles.length === 0 || credentialBusy}
                className="px-2.5 py-1 rounded-lg border min-w-[160px]"
              >
                {profiles.length === 0 ? <option value="">暂无已存方案</option> : null}
                {profiles.map(p => <option key={p} value={p}>{p}</option>)}
              </select>
              <Button size="xs" variant="secondary" disabled={!selectedProfile || credentialBusy} onClick={() => void handleActivateProfile()}>
                切换方案
              </Button>
              <span className="text-[var(--ll-border-strong)]">|</span>
              <input
                value={newProfileName}
                onChange={e => setNewProfileName(e.target.value)}
                placeholder="输入新方案名（如 个人主力 / 学校测试）"
                aria-label="新配置方案名称"
                className="px-2.5 py-1 rounded-lg border w-[220px]"
              />
              <Button size="xs" variant="primary" disabled={!newProfileName.trim() || credentialBusy} onClick={() => void handleSaveProfile()}>
                将当前配置存为方案
              </Button>
            </div>
          ) : null}
        </SurfaceCard>
      ) : null}

      {/* Sub-Tabs Navigation */}
      <div className="nav-tabs sticky top-0 z-10 shadow-[var(--ll-shadow-sm)]" role="tablist" aria-label="设置分类">
        {[
          { id: 'cloud' as const, label: '云端模型与密钥', icon: <KeyRound className="w-3.5 h-3.5" /> },
          { id: 'asr' as const, label: '语音与转写 ASR', icon: <Mic className="w-3.5 h-3.5" /> },
          { id: 'local' as const, label: '本地引擎与代理', icon: <Cpu className="w-3.5 h-3.5" /> },
          { id: 'diagnostics' as const, label: '系统自检与备份', icon: <Activity className="w-3.5 h-3.5" /> },
        ].map(t => (
          <button
            key={t.id}
            type="button"
            role="tab"
            aria-selected={subTab === t.id}
            onClick={() => setSubTab(t.id)}
            className={`tab inline-flex items-center gap-1.5 ${subTab === t.id ? 'active' : ''}`}
          >
            {t.icon}
            <span>{t.label}</span>
          </button>
        ))}
      </div>

      {providerTestResult ? (
        <p role={providerTestResult.ok ? 'status' : 'alert'} className={`banner ${providerTestResult.ok ? (providerTestResult.fallback_used ? 'warn' : 'info') : 'error'}`}>
          {probeBannerText(providerTestResult)}
          {providerTestResult.attempts?.length ? ` ｜ 容灾记录：${providerTestResult.attempts.join(' → ')}` : ''}
        </p>
      ) : null}

      {secretNotice ? <p role="status" className="banner info">{secretNotice}</p> : null}

      {/* TAB 1: Cloud Providers & Keys */}
      {subTab === 'cloud' ? (
        <form className="space-y-4" onSubmit={e => void handleSaveKeys(e)}>
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-3.5">
            {/* DeepSeek */}
            <SurfaceCard className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <strong className="text-[14px]">DeepSeek 官方</strong>
                  <Badge tone={status?.providers.deepseek ? 'success' : 'neutral'}>
                    {status?.providers.deepseek ? '已配置' : '未配置'}
                  </Badge>
                  <Badge tone="accent">Tier 1 推理</Badge>
                </div>
                <Button size="xs" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('deepseek')}>
                  <Wifi className="w-3 h-3" /> {testingProvider === 'deepseek' ? '探测中…' : '测通'}
                </Button>
              </div>
              {status?.deepseek_ocr_disabled ? (
                <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
                  官方 DeepSeek 接口不承载视觉 OCR，课件图片识别已自动跳过此路由避免无效报错。
                </p>
              ) : null}
              <label className="flex flex-col gap-1 text-[12.5px]">
                <span>Tier 1 · DeepSeek 官方 API Key</span>
                <input
                  type="password"
                  value={deepseekInput}
                  onChange={e => setDeepseekInput(e.target.value)}
                  placeholder={status?.providers.deepseek ? '已配置，留空保留现有密钥' : 'sk-...（api.deepseek.com）'}
                  autoComplete="off"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </label>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-[12px]">
                <label className="flex flex-col gap-1">
                  <span className="flex items-center justify-between">
                    <span>Chat 模型覆盖</span>
                    {effectiveModelFor('deepseek', 'chat') ? (
                      <span className="ll-mono text-[10.5px] text-[var(--ll-muted)]">
                        生效：{effectiveModelFor('deepseek', 'chat')!.model}
                      </span>
                    ) : null}
                  </span>
                  <input
                    value={routing.deepseek_chat_model}
                    onChange={e => patchRouting('deepseek_chat_model', e.target.value)}
                    placeholder="留空默认 deepseek-chat"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
                <label className="flex flex-col gap-1">
                  <span className="flex items-center justify-between">
                    <span>Reasoner 模型覆盖</span>
                    {effectiveModelFor('deepseek', 'reasoner') ? (
                      <span className="ll-mono text-[10.5px] text-[var(--ll-muted)]">
                        生效：{effectiveModelFor('deepseek', 'reasoner')!.model}
                      </span>
                    ) : null}
                  </span>
                  <input
                    value={routing.deepseek_reasoner_model}
                    onChange={e => patchRouting('deepseek_reasoner_model', e.target.value)}
                    placeholder="留空默认 deepseek-reasoner"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
              </div>
            </SurfaceCard>

            {/* SiliconFlow */}
            <SurfaceCard className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <strong className="text-[14px]">硅基流动 SiliconFlow</strong>
                  <Badge tone={status?.providers.siliconflow ? 'success' : 'neutral'}>
                    {status?.providers.siliconflow ? '已配置' : '未配置'}
                  </Badge>
                  <Badge tone="accent">一 Key 全能容灾</Badge>
                </div>
                <Button size="xs" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('siliconflow')}>
                  <Wifi className="w-3 h-3" /> {testingProvider === 'siliconflow' ? '探测中…' : '测通'}
                </Button>
              </div>
              <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
                单 Key 自动覆盖对话兜底、视觉 OCR、向量 Embedding 与 BGE-Reranker 精排。
              </p>
              <label className="flex flex-col gap-1 text-[12.5px]">
                <span>Tier 2 · 硅基流动 SiliconFlow API Key</span>
                <input
                  type="password"
                  value={siliconflowInput}
                  onChange={e => setSiliconflowInput(e.target.value)}
                  placeholder={status?.providers.siliconflow ? '已配置，留空保留现有密钥' : 'sk-...（api.siliconflow.cn）'}
                  autoComplete="off"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </label>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-[12px]">
                <label className="flex flex-col gap-1">
                  <span>Chat 模型覆盖</span>
                  <input
                    value={routing.siliconflow_chat_model}
                    onChange={e => patchRouting('siliconflow_chat_model', e.target.value)}
                    placeholder="留空使用默认"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
                <label className="flex flex-col gap-1">
                  <span>视觉 OCR 模型覆盖</span>
                  <input
                    value={routing.siliconflow_ocr_model}
                    onChange={e => patchRouting('siliconflow_ocr_model', e.target.value)}
                    placeholder="Qwen3-VL / DeepSeek-OCR"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
              </div>
              <label className="inline-check text-[12px]">
                <input
                  type="checkbox"
                  checked={siliconflowReuseDisabled ?? status?.providers.siliconflow_reuse_disabled ?? false}
                  onChange={e => setSiliconflowReuseDisabled(e.target.checked)}
                />
                <span>禁止从独立 Embedding 栏继承硅基流动密钥</span>
              </label>
            </SurfaceCard>

            {/* DashScope / Bailian */}
            <SurfaceCard className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <strong className="text-[14px]">阿里云百炼 DashScope</strong>
                  <Badge tone={status?.providers.vision ? 'success' : 'neutral'}>
                    {status?.providers.vision ? '已配置' : '未配置'}
                  </Badge>
                  <Badge tone="accent">视觉·向量·Fun-ASR 复用</Badge>
                </div>
                <Button size="xs" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('qwen')}>
                  <Wifi className="w-3 h-3" /> {testingProvider === 'qwen' ? '探测中…' : '测通'}
                </Button>
              </div>
              <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
                填入 1 个百炼 Key 即可自动复用对话、视觉 OCR（Qwen-VL）、向量索引与百炼实时 Fun-ASR 字幕。
              </p>
              <label className="flex flex-col gap-1 text-[12.5px]">
                <span>Tier 3 · 阿里云百炼 DashScope API Key</span>
                <input
                  type="password"
                  value={visionInput}
                  onChange={e => setVisionInput(e.target.value)}
                  placeholder={status?.providers.vision ? '已配置，留空保留现有密钥' : 'sk-...（dashscope.aliyuncs.com）'}
                  autoComplete="off"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </label>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-[12px]">
                <label className="flex flex-col gap-1">
                  <span>Chat 模型覆盖</span>
                  <input
                    value={routing.dashscope_chat_model}
                    onChange={e => patchRouting('dashscope_chat_model', e.target.value)}
                    placeholder="留空使用默认"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
                <label className="flex flex-col gap-1">
                  <span>视觉 OCR 模型覆盖</span>
                  <input
                    value={routing.dashscope_ocr_model}
                    onChange={e => patchRouting('dashscope_ocr_model', e.target.value)}
                    placeholder="qwen-vl-plus"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
              </div>
            </SurfaceCard>

            {/* Custom OpenAI Gateway */}
            <SurfaceCard className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <strong className="text-[14px]">自定义 OpenAI 兼容网关</strong>
                  <Badge tone={status?.providers.custom_llm ? 'success' : 'neutral'}>
                    {status?.providers.custom_llm ? '已配置' : '未配置'}
                  </Badge>
                </div>
                <Button size="xs" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('custom')}>
                  <Wifi className="w-3 h-3" /> {testingProvider === 'custom' ? '探测中…' : '测通'}
                </Button>
              </div>
              <label className="flex flex-col gap-1 text-[12.5px]">
                <span>Base URL（强制 HTTPS，支持 OpenRouter / OneAPI）</span>
                <input
                  value={routing.custom_llm_base_url}
                  onChange={e => patchRouting('custom_llm_base_url', e.target.value)}
                  placeholder="https://openrouter.ai/api/v1"
                  className="px-2.5 py-1.5 rounded-lg border ll-mono"
                />
              </label>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-[12px]">
                <label className="flex flex-col gap-1">
                  <span>自定义网关 API Key</span>
                  <input
                    type="password"
                    value={customKeyInput}
                    onChange={e => setCustomKeyInput(e.target.value)}
                    placeholder={status?.providers.custom_llm ? '已配置，留空保留' : 'sk-...'}
                    autoComplete="off"
                    className="px-2.5 py-1.5 rounded-lg border"
                  />
                </label>
                <label className="flex flex-col gap-1">
                  <span>自定义网关模型 ID</span>
                  <input
                    value={routing.custom_llm_model}
                    onChange={e => patchRouting('custom_llm_model', e.target.value)}
                    placeholder="deepseek/deepseek-chat"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
              </div>
            </SurfaceCard>

            {/* Embedding & Reranker */}
            <SurfaceCard className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <strong className="text-[14px]">向量编码与精排（Embedding / Rerank）</strong>
                  <Badge tone={status?.providers.embedding ? 'success' : 'neutral'}>
                    {status?.providers.embedding
                      ? status.providers.embedding_via_siliconflow
                        ? '复用硅基流动'
                        : status.providers.embedding_via_qwen
                          ? '复用百炼'
                          : '独立配置'
                      : '未配置'}
                  </Badge>
                </div>
                <Button size="xs" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('embedding')}>
                  <Wifi className="w-3 h-3" /> {testingProvider === 'embedding' ? '实测中…' : '测通'}
                </Button>
              </div>
              <label className="flex flex-col gap-1 text-[12.5px]">
                <span>独立云端 Embedding Key（可选，留空自动复用硅基/百炼）</span>
                <input
                  type="password"
                  value={embeddingInput}
                  onChange={e => setEmbeddingInput(e.target.value)}
                  placeholder="留空自动复用硅基流动或百炼 Key"
                  autoComplete="off"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </label>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-[12px]">
                <label className="flex flex-col gap-1">
                  <span>Embedding Base URL</span>
                  <input
                    value={routing.embedding_base_url}
                    onChange={e => patchRouting('embedding_base_url', e.target.value)}
                    placeholder="https://api.siliconflow.cn/v1"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
                <label className="flex flex-col gap-1">
                  <span>Embedding Model</span>
                  <input
                    value={routing.embedding_model}
                    onChange={e => patchRouting('embedding_model', e.target.value)}
                    placeholder="BAAI/bge-m3"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="text-[var(--ll-muted)]">一键预设：</span>
                  <Button size="xs" variant="secondary" onClick={() => {
                    patchRouting('embedding_base_url', 'https://api.siliconflow.cn/v1');
                    patchRouting('embedding_model', 'BAAI/bge-m3');
                    setSecretNotice('已填入硅基流动 BAAI/bge-m3 预设，点击下方保存生效。');
                  }}>硅基 BAAI/bge-m3</Button>
                  <Button size="xs" variant="secondary" onClick={() => {
                    patchRouting('embedding_base_url', 'https://dashscope.aliyuncs.com/compatible-mode/v1');
                    patchRouting('embedding_model', 'text-embedding-v3');
                    setSecretNotice('已填入百炼 text-embedding-v3 预设，点击下方保存生效。');
                  }}>百炼 text-embedding-v3</Button>
                </div>
                <label className="inline-check">
                  <input
                    type="checkbox"
                    checked={routing.rerank_enabled}
                    onChange={e => patchRouting('rerank_enabled', e.target.checked)}
                  />
                  <span>启用 BGE-Reranker 精排</span>
                </label>
              </div>
            </SurfaceCard>

            {/* Canvas LMS */}
            <SurfaceCard className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <strong className="text-[14px]">高校 Canvas LMS（只读）</strong>
                  <Badge tone={status?.providers.canvas_token ? 'success' : 'neutral'}>
                    {status?.providers.canvas_token ? '已配置' : '未配置'}
                  </Badge>
                </div>
                <Button size="xs" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('canvas')}>
                  <Wifi className="w-3 h-3" /> {testingProvider === 'canvas' ? '探测中…' : '测通'}
                </Button>
              </div>
              <label className="flex flex-col gap-1 text-[12.5px]">
                <span>高校 Canvas 域名（HTTPS 只读）</span>
                <input
                  value={routing.canvas_base_url}
                  onChange={e => patchRouting('canvas_base_url', e.target.value)}
                  placeholder="https://canvas.university.edu"
                  className="px-2.5 py-1.5 rounded-lg border ll-mono"
                />
              </label>
              <label className="flex flex-col gap-1 text-[12.5px]">
                <span>Canvas Personal Access Token</span>
                <input
                  type="password"
                  value={canvasTokenInput}
                  onChange={e => setCanvasTokenInput(e.target.value)}
                  placeholder={status?.providers.canvas_token ? '已配置，留空保留' : 'Canvas PAT'}
                  autoComplete="off"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </label>
            </SurfaceCard>
          </div>

          {/* Save & Revoke Footer */}
          <SurfaceCard className="p-3.5">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex items-center gap-2">
                <Button type="submit" variant="primary" disabled={!bridge || credentialBusy || !!confirmRevocation}>
                  加密保存并同步
                </Button>
                {dirtyFields.size > 0 ? (
                  <span className="text-[12px] text-[var(--ll-warn)]">有 {dirtyFields.size} 项未保存修改</span>
                ) : null}
              </div>
              <div className="flex flex-wrap items-center gap-2 text-[12.5px]">
                <label className="inline-flex items-center gap-2">
                  <span>撤销本机密钥</span>
                  <select
                    value={revocationTarget}
                    onChange={e => setRevocationTarget(e.target.value as RevocationTarget)}
                    disabled={credentialBusy || !!confirmRevocation}
                    className="px-2 py-1 rounded-lg border"
                  >
                    {Object.entries(credentialLabels).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
                  </select>
                </label>
                <Button
                  size="sm"
                  variant="danger"
                  disabled={!bridge || credentialBusy || !!testingProvider || !!confirmRevocation}
                  onClick={() => setConfirmRevocation(revocationTarget)}
                >
                  撤销密钥
                </Button>
              </div>
            </div>
            {confirmRevocation ? (
              <div role="group" aria-label="确认撤销密钥" className="mt-3 p-3 rounded-xl bg-[var(--ll-danger-soft)] flex flex-wrap items-center justify-between gap-2">
                <p className="m-0 text-[12.5px] text-[var(--ll-danger)]">
                  确认清除 {credentialLabels[confirmRevocation]} 的本机密钥及关联配置？
                </p>
                <div className="flex items-center gap-2">
                  <Button size="xs" variant="secondary" disabled={credentialBusy} onClick={() => setConfirmRevocation(null)}>取消</Button>
                  <Button size="xs" variant="primary" disabled={credentialBusy} onClick={() => void handleRevokeCredentials()}>确认撤销</Button>
                </div>
              </div>
            ) : null}
          </SurfaceCard>
        </form>
      ) : null}

      {/* TAB 2: Speech & ASR */}
      {subTab === 'asr' ? (
        <div className="space-y-4">
          <form className="grid grid-cols-1 lg:grid-cols-2 gap-3.5" onSubmit={e => void handleSaveKeys(e)}>
            <SurfaceCard className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <strong className="text-[14px]">阿里云百炼实时 ASR（Fun-ASR）</strong>
                  <Badge tone={status?.providers.bailian_asr_configured ? 'success' : 'neutral'}>
                    {status?.providers.bailian_asr_reusing_vision
                      ? '自动复用百炼 Key'
                      : status?.providers.bailian_asr_configured
                        ? '已配置独立 Key'
                        : '未配置'}
                  </Badge>
                </div>
                <Button size="xs" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('bailian_asr')}>
                  <Wifi className="w-3 h-3" /> {testingProvider === 'bailian_asr' ? '探测中…' : '测通'}
                </Button>
              </div>
              <label className="flex flex-col gap-1 text-[12.5px]">
                <span>百炼实时 ASR（Fun-ASR-Realtime）API Key</span>
                <input
                  type="password"
                  value={bailianAsrInput}
                  onChange={e => setBailianAsrInput(e.target.value)}
                  placeholder={status?.providers.bailian_asr_configured ? '已配置，留空保留现有密钥' : '留空将自动复用「阿里云百炼」密钥'}
                  autoComplete="off"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </label>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-[12.5px]">
                <label className="flex flex-col gap-1">
                  <span>百炼实时 ASR 业务空间 ID</span>
                  <input
                    value={routing.bailian_asr_workspace}
                    onChange={e => patchRouting('bailian_asr_workspace', e.target.value)}
                    placeholder="default"
                    spellCheck={false}
                    autoComplete="off"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
                <label className="flex flex-col gap-1">
                  <span>百炼实时 ASR 地域</span>
                  <select
                    value={routing.bailian_asr_region || 'cn-beijing'}
                    onChange={e => patchRouting('bailian_asr_region', e.target.value)}
                    className="px-2.5 py-1.5 rounded-lg border"
                  >
                    <option value="cn-beijing">华北 2（北京）</option>
                    <option value="ap-southeast-1">新加坡</option>
                  </select>
                </label>
              </div>
              <label className="inline-check text-[12px]">
                <input
                  type="checkbox"
                  checked={bailianReuseDisabled ?? status?.providers.bailian_asr_reuse_disabled ?? false}
                  onChange={e => setBailianReuseDisabled(e.target.checked)}
                />
                <span>禁止自动复用百炼通用密钥（仅使用独立 ASR Key）</span>
              </label>
            </SurfaceCard>

            <SurfaceCard className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <strong className="text-[14px]">Deepgram Nova-3 实时 / 分片转写</strong>
                  <Badge tone={status?.providers.cloud_asr ? 'success' : 'neutral'}>
                    {status?.providers.cloud_asr ? '已配置' : '未配置'}
                  </Badge>
                </div>
                <Button size="xs" variant="secondary" disabled={!endpoint || !!testingProvider} onClick={() => void handleTestProvider('cloud_asr')}>
                  <Wifi className="w-3 h-3" /> {testingProvider === 'cloud_asr' ? '探测中…' : '测通'}
                </Button>
              </div>
              <p className="m-0 text-[12px] text-[var(--ll-muted)]">
                海外英语学术口音识别与低延迟流式字幕主力/双云兜底引擎，支持英语与多语自动识别。
              </p>
              <label className="flex flex-col gap-1 text-[12.5px]">
                <span>Deepgram 实时/分片转写 API Key（可选）</span>
                <input
                  type="password"
                  value={asrInput}
                  onChange={e => setAsrInput(e.target.value)}
                  placeholder={status?.providers.cloud_asr ? '已配置，留空保留现有密钥' : 'Deepgram Nova-3 API Key'}
                  autoComplete="off"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </label>
            </SurfaceCard>

            <div className="lg:col-span-2 flex flex-wrap items-center justify-between gap-3">
              <Button type="submit" variant="primary" disabled={!bridge || credentialBusy}>
                加密保存并同步
              </Button>
              <div className="flex items-center gap-2 text-[12.5px]">
                <Button
                  size="xs"
                  variant="danger"
                  disabled={!bridge || credentialBusy}
                  onClick={() => { setRevocationTarget('bailian_asr'); setConfirmRevocation('bailian_asr'); }}
                >
                  撤销百炼 ASR 配置
                </Button>
                <Button
                  size="xs"
                  variant="danger"
                  disabled={!bridge || credentialBusy}
                  onClick={() => { setRevocationTarget('cloud_asr'); setConfirmRevocation('cloud_asr'); }}
                >
                  撤销 Deepgram Key
                </Button>
              </div>
            </div>
          </form>

          {confirmRevocation ? (
            <div role="group" aria-label="确认撤销密钥" className="p-3 rounded-xl bg-[var(--ll-danger-soft)] flex flex-wrap items-center justify-between gap-2">
              <p className="m-0 text-[12.5px] text-[var(--ll-danger)]">确认清除 {credentialLabels[confirmRevocation]} 的本机密钥？</p>
              <div className="flex items-center gap-2">
                <Button size="xs" variant="secondary" disabled={credentialBusy} onClick={() => setConfirmRevocation(null)}>取消</Button>
                <Button size="xs" variant="primary" disabled={credentialBusy} onClick={() => void handleRevokeCredentials()}>确认撤销</Button>
              </div>
            </div>
          ) : null}

          {/* Local Whisper & VAD Preference (F4 / AUD-48 / D7) */}
          <SurfaceCard aria-label="本地 Whisper 离线语音配置" className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h3 className="m-0 text-[14.5px] font-semibold">本地 Whisper + VAD 语音偏好（离线音频保护）</h3>
                <p className="mt-0.5 mb-0 text-[12px] text-[var(--ll-muted)]">
                  选择本地模式时，课堂音频仅在本机转写不上云；若开启实时翻译或云端检索，转写文字仍可用于云端处理。
                </p>
              </div>
              {localASR ? (
                <div className="flex flex-wrap gap-1.5">
                  <Badge tone={localASR.package_ready ? 'success' : 'neutral'}>运行库：{localASR.package_ready ? '就绪' : '未装'}</Badge>
                  <Badge tone={localASR.model_ready ? 'success' : 'warn'}>权重：{localASR.model_ready ? '就绪' : '待下载'}</Badge>
                  <Badge tone={localASR.live_ready ? 'success' : 'neutral'}>流式 VAD：{localASR.live_ready ? '可用' : '不可用'}</Badge>
                  {localASR.effective_model ? <Badge className="ll-mono">{localASR.effective_model}</Badge> : null}
                </div>
              ) : null}
            </div>

            {localASR ? (
              <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-[12.5px]">
                <label className="flex flex-col gap-1">
                  <span>课堂转写语言模式</span>
                  <select
                    aria-label="本地语音语言模式"
                    disabled={asrSaving}
                    value={localASR.language}
                    onChange={e => void handleUpdateLocalASR({ language: e.target.value as ASRPreference['language'] })}
                    className="px-2.5 py-1.5 rounded-lg border"
                  >
                    <option value="en">纯英语课程（en，最高英音准确度）</option>
                    <option value="auto">中英夹杂 / 多语自动识别（auto）</option>
                    <option value="zh">中文课程（zh）</option>
                  </select>
                </label>
                <label className="flex flex-col gap-1">
                  <span>本地 Whisper 优先模型</span>
                  <select
                    aria-label="本地语音模型选择"
                    disabled={asrSaving}
                    value={localASR.model_id}
                    onChange={e => void handleUpdateLocalASR({ model_id: e.target.value as ASRPreference['model_id'] })}
                    className="px-2.5 py-1.5 rounded-lg border"
                  >
                    <option value="">自动选择已装最优模型（推荐）</option>
                    <option value="whisper-large-v3-turbo-int8">whisper-large-v3-turbo-int8（多语/高精度）</option>
                    <option value="whisper-small.en-int8">whisper-small.en-int8（轻量纯英语）</option>
                  </select>
                </label>
              </div>
            ) : (
              <p className="hint">连接 Go Core 后可管理本地 Whisper 语言与模型偏好；模型文件可在「本地引擎与代理」标签页一键下载。</p>
            )}
          </SurfaceCard>
        </div>
      ) : null}

      {/* TAB 3: Local Engine, Proxy & Shortcuts */}
      {subTab === 'local' ? (
        <div className="space-y-4">
          <LocalModelsCard
            endpoint={endpoint}
            enabled={Boolean(status?.features?.model_manager)}
            localLLM={status?.local_llm}
          />

          <form className="space-y-4" onSubmit={e => void handleSaveKeys(e)}>
            <SurfaceCard className="space-y-3" aria-label="本机 Ollama 与网络代理配置">
              <h3 className="m-0 text-[14.5px] font-semibold flex items-center gap-2">
                <Globe className="w-4 h-4 text-[var(--ll-accent)]" />
                本机推理兜底参数与校园网 / 代理设置
              </h3>
              <div className="grid grid-cols-1 md:grid-cols-3 gap-3 text-[12.5px]">
                <label className="flex flex-col gap-1">
                  <span>本机 Ollama / LM Studio 地址（仅回环）</span>
                  <input
                    value={routing.local_llm_base_url}
                    onChange={e => patchRouting('local_llm_base_url', e.target.value)}
                    placeholder="http://127.0.0.1:11434/v1"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
                <label className="flex flex-col gap-1">
                  <span>本机兜底模型名</span>
                  <input
                    value={routing.local_llm_model}
                    onChange={e => patchRouting('local_llm_model', e.target.value)}
                    placeholder="qwen3:8b"
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
                <label className="flex flex-col gap-1">
                  <span>上下文窗口 num_ctx</span>
                  <input
                    type="number"
                    min={2048}
                    max={131072}
                    value={routing.local_llm_num_ctx}
                    onChange={e => patchRouting('local_llm_num_ctx', e.target.value)}
                    className="px-2.5 py-1.5 rounded-lg border ll-mono"
                  />
                </label>
              </div>
              <label className="inline-check text-[12.5px]">
                <input
                  type="checkbox"
                  checked={routing.local_llm_enabled}
                  onChange={e => patchRouting('local_llm_enabled', e.target.checked)}
                />
                <span>启用本机 Ollama / LM Studio 第四级自动兜底</span>
              </label>

              <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-[12.5px] pt-2 border-t border-[var(--ll-border)]">
                <label className="flex flex-col gap-1">
                  <span>网络代理模式（支持切换 Wi-Fi / 唤醒自动刷新 PAC）</span>
                  <select
                    value={routing.proxy_mode || 'follow_system'}
                    onChange={e => patchRouting('proxy_mode', e.target.value as RoutingFormState['proxy_mode'])}
                    className="px-2.5 py-1.5 rounded-lg border"
                  >
                    <option value="follow_system">跟随 Windows / macOS 系统代理（推荐）</option>
                    <option value="direct">直连（不使用代理）</option>
                    <option value="custom">自定义代理地址</option>
                  </select>
                </label>
                {routing.proxy_mode === 'custom' ? (
                  <label className="flex flex-col gap-1">
                    <span>自定义代理 URL（HTTP / HTTPS / SOCKS5）</span>
                    <input
                      value={routing.proxy_url}
                      onChange={e => patchRouting('proxy_url', e.target.value)}
                      placeholder="http://127.0.0.1:7890"
                      className="px-2.5 py-1.5 rounded-lg border ll-mono"
                    />
                  </label>
                ) : (
                  <div className="flex items-end gap-2">
                    {bridge?.resolveSystemProxy ? (
                      <Button size="sm" variant="secondary" onClick={() => void handleProbeSystemProxy()}>
                        检测当前系统代理
                      </Button>
                    ) : null}
                    {proxyProbeMsg ? <span className="text-[12px] text-[var(--ll-muted)]">{proxyProbeMsg}</span> : null}
                  </div>
                )}
              </div>

              <div className="pt-1">
                <Button type="submit" variant="primary" size="sm" disabled={!bridge || credentialBusy}>
                  保存本机与代理配置
                </Button>
              </div>
            </SurfaceCard>
          </form>

          {/* Shortcut Customization (F2 / AUD-58) */}
          {bridge?.setShortcutBindings ? (
            <SurfaceCard className="space-y-3" aria-label="录制全局快捷键自定义">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h3 className="m-0 text-[14.5px] font-semibold flex items-center gap-2">
                    <Keyboard className="w-4 h-4 text-[var(--ll-accent)]" />
                    课堂录制快捷键（仅录音期间激活，不劫持其他应用）
                  </h3>
                  <p className="mt-0.5 mb-0 text-[12px] text-[var(--ll-muted)]">
                    确认采集后注册系统热键，暂停或停止后自动注销。待机时可在标题栏控制悬浮条。
                  </p>
                </div>
                {localShortcutStatus ? (
                  <Badge tone={localShortcutStatus.conflicts.length > 0 ? 'warn' : localShortcutStatus.active ? 'success' : 'neutral'}>
                    {localShortcutStatus.conflicts.length > 0
                      ? `冲突 ${localShortcutStatus.conflicts.length} 项`
                      : localShortcutStatus.active
                        ? `已激活 ${localShortcutStatus.registered.length} 项`
                        : '待机未占用'}
                  </Badge>
                ) : null}
              </div>

              <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-2.5 text-[12.5px]">
                {Object.entries(SHORTCUT_ACTION_LABELS).map(([action, label]) => (
                  <label key={action} className="flex flex-col gap-1">
                    <span>{label}</span>
                    <input
                      value={shortcutDraft[action] ?? ''}
                      onChange={e => setShortcutDraft(prev => ({ ...prev, [action]: e.target.value }))}
                      placeholder="如 Alt+1"
                      className="px-2.5 py-1.5 rounded-lg border ll-mono"
                    />
                  </label>
                ))}
              </div>
              <Button size="sm" variant="secondary" disabled={shortcutBusy} onClick={() => void handleSaveShortcuts()}>
                保存快捷键绑定
              </Button>
            </SurfaceCard>
          ) : null}
        </div>
      ) : null}

      {/* TAB 4: Diagnostics & Backup */}
      {subTab === 'diagnostics' ? (
        <div className="space-y-4">
          <section className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-4 gap-3" aria-label="三进程系统自检">
            <SurfaceCard>
              <h3 className="m-0 text-[13px] font-semibold text-[var(--ll-muted)]">Go Core 本地服务</h3>
              <p className="mt-1.5 mb-1 text-[16px] font-bold text-[var(--ll-accent)]">{status ? `已连接 · v${status.version}` : loading ? '连接中…' : '未连接'}</p>
              <p className="m-0 text-[12px] text-[var(--ll-muted)]">127.0.0.1 随机端口 + 随机 Bearer Token</p>
            </SurfaceCard>
            <SurfaceCard>
              <h3 className="m-0 text-[13px] font-semibold text-[var(--ll-muted)]">SQLite 本地知识库</h3>
              <p className="mt-1.5 mb-1 text-[16px] font-bold text-[var(--ll-accent)]">{status?.db.ok ? `就绪 · ${status.db.journal_mode.toUpperCase()} + FTS5` : '待检'}</p>
              <p className="m-0 text-[12px] text-[var(--ll-muted)]">Schema v{status?.db.schema_version ?? '-'} · 支持租约任务与安全恢复</p>
            </SurfaceCard>
            <SurfaceCard>
              <h3 className="m-0 text-[13px] font-semibold text-[var(--ll-muted)]">Python 解析与离线 Worker</h3>
              <p className="mt-1.5 mb-1 text-[16px] font-bold text-[var(--ll-accent)]">{status ? (status.worker.state === 'ready' ? '已就绪' : status.worker.state) : '待检'}</p>
              <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
                {status?.worker.capabilities
                  ? Object.entries(status.worker.capabilities).map(([k, v]) => `${k}:${v ? '✓' : '○'}`).join(' · ')
                  : '支持 PPTX/PDF、RapidOCR、Whisper 与 SymPy 沙盒'}
              </p>
            </SurfaceCard>
            <SurfaceCard>
              <h3 className="m-0 text-[13px] font-semibold text-[var(--ll-muted)]">四级自动容灾链路</h3>
              <p className="mt-1.5 mb-1 text-[13px] font-semibold text-[var(--ll-text)]">
                DeepSeek:{status?.providers.deepseek ? '✓' : '○'} · 硅基:{status?.providers.siliconflow ? '✓' : '○'} · 百炼:{status?.providers.vision ? '✓' : '○'} · 本地:{status?.local_llm?.detected ? '✓' : '○'}
              </p>
              <p className="m-0 text-[11.5px] text-[var(--ll-muted)] truncate" title={status?.providers.chat_chain?.join(' → ')}>
                推理：{status?.providers.chat_chain?.length ? status.providers.chat_chain.join(' → ') : '仅离线'}
              </p>
            </SurfaceCard>
          </section>

          {status?.effective_models && status.effective_models.length > 0 ? (
            <SurfaceCard aria-label="当前生效模型一览">
              <h3 className="m-0 mb-2.5 text-[14.5px] font-semibold">当前各能力实际生效模型</h3>
              <div className="table-wrap">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th>厂商</th>
                      <th>能力</th>
                      <th>生效模型 ID</th>
                      <th>配置来源</th>
                    </tr>
                  </thead>
                  <tbody>
                    {status.effective_models.map((m, idx) => (
                      <tr key={`${m.provider}-${m.capability}-${idx}`}>
                        <td>{labelOf(PROVIDER_LABELS, m.provider)}</td>
                        <td className="ll-mono">{m.capability}</td>
                        <td className="ll-mono">{m.model}</td>
                        <td><Badge>{EFFECTIVE_SOURCE_LABELS[m.source] ?? m.source}</Badge></td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </SurfaceCard>
          ) : null}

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
                      <span className="font-semibold truncate">{item.capability} · {labelOf(PROVIDER_LABELS, item.provider)}</span>
                      <Badge tone={item.circuit_state === 'healthy' ? 'success' : item.circuit_state === 'open' ? 'danger' : 'warn'}>
                        {item.circuit_state === 'healthy' ? <CheckCircle2 className="w-3 h-3" /> : <ShieldAlert className="w-3 h-3" />}
                        {labelOf(CIRCUIT_STATE_LABELS, item.circuit_state)}
                      </Badge>
                    </div>
                    <p className="mt-1 mb-0 ll-mono text-[11px] text-[var(--ll-muted)] truncate">{item.model || '默认'}</p>
                    {item.last_error ? <p className="mt-1 mb-0 text-[11px] text-[var(--ll-danger)] truncate">{item.last_error}</p> : null}
                  </div>
                ))}
              </div>
            </SurfaceCard>
          ) : null}

          {bridge?.createDataBackup && bridge.restoreDataBackup ? (
            <SurfaceCard aria-label="本地备份与恢复">
              <h2 className="m-0 text-[15px] font-semibold flex items-center gap-2">
                <Archive className="w-4 h-4 text-[var(--ll-accent)]" />
                本地备份与恢复
              </h2>
              <p className="mt-1 mb-3 text-[12.5px] text-[var(--ll-muted)]">
                备份包含学习记录、录音、课件与自定义 Skill（已自动排除大体积本地语音模型与页面缓存；恢复时保留本机已有离线模型与旧工作区以便回滚；API 密钥请用上方 `.llconfig` 单独导出）。
              </p>
              <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="secondary" disabled={backupBusy || recordingActive} onClick={() => void onDataBackup('backup')}>创建本地备份</Button>
                <Button size="sm" variant="secondary" disabled={backupBusy || recordingActive} onClick={() => void onDataBackup('restore')}>从备份恢复</Button>
                {bridge.restorePreviousWorkspace ? (
                  <Button size="sm" variant="secondary" disabled={backupBusy || recordingActive} onClick={() => void onDataBackup('restore-previous')}>恢复上次保留的工作区</Button>
                ) : null}
              </div>
              {recordingActive ? <p className="mt-2 mb-0 text-[12px] text-[var(--ll-muted)]">请先结束录音。</p> : null}
              {backupBusy ? <p role="status" className="mt-2 mb-0 text-[12px] text-[var(--ll-muted)]">正在执行空间预检与本地备份处理，请保持应用打开。</p> : null}
              {backupNotice ? <p role={backupNotice.error ? 'alert' : 'status'} className={`banner mt-2 ${backupNotice.error ? 'error' : 'info'}`}>{backupNotice.text}</p> : null}
            </SurfaceCard>
          ) : null}
        </div>
      ) : null}

      {/* Password Modal for .llconfig Export/Import */}
      <Modal
        open={Boolean(profileModalMode)}
        onOpenChange={open => { if (!open) { setProfileModalMode(null); setProfilePassword(''); } }}
        title={profileModalMode === 'export' ? '导出加密配置文件（.llconfig）' : '导入加密配置文件（.llconfig）'}
        description="使用 AES-256-GCM 强口令加密，方便在开发版、打包版或多台电脑间一键复用全部 API 配置。"
      >
        <form className="space-y-3" onSubmit={e => void handleProfileFileSubmit(e)}>
          {profileError && <p role="alert" className="banner error">{profileError}</p>}
          <label className="flex flex-col gap-1 text-[13px]">
            <span>{profileModalMode === 'export' ? '设置导出加密口令' : '输入文件解密口令'}</span>
            <input
              type="password"
              autoFocus
              value={profilePassword}
              onChange={e => setProfilePassword(e.target.value)}
              placeholder={profileModalMode === 'export' ? '请输入至少 6 位口令' : '请输入文件口令'}
              className="px-3 py-2 rounded-lg border"
            />
          </label>
          <div className="flex justify-end gap-2 pt-1">
            <Button size="sm" variant="secondary" onClick={() => { setProfileModalMode(null); setProfilePassword(''); }}>取消</Button>
            <Button type="submit" size="sm" variant="primary" disabled={credentialBusy || profilePassword.trim().length < (profileModalMode === 'export' ? 6 : 1)}>
              {profileModalMode === 'export' ? '选择保存位置并导出' : '选择文件并导入'}
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
