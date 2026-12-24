import { CheckCircle2, Cpu, Download, KeyRound, Mic, Sparkles } from 'lucide-react';
import { useEffect, useState } from 'react';
import { fetchModelCatalog, startModelDownload, type LocalModelProgress } from '../services/streamingApi';
import { testProviderConnection, type SystemStatus } from '../shared/api';
import type { CoreEndpoint, DesktopBridge } from '../shared/desktop';
import { Badge, Button, Modal } from '../ui/primitives';

export function OnboardingWizard({
  open,
  onOpenChange,
  endpoint,
  bridge,
  status,
  onCompleted,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  endpoint: CoreEndpoint | null;
  bridge?: DesktopBridge;
  status: SystemStatus | null;
  onCompleted: () => void;
}) {
  const [step, setStep] = useState<1 | 2 | 3>(1);
  const [micStatus, setMicStatus] = useState<'idle' | 'ok' | 'denied'>('idle');
  const [audioSourceCount, setAudioSourceCount] = useState<number | null>(null);
  const [providerChoice, setProviderChoice] = useState<'deepseek' | 'siliconflow' | 'offline'>('deepseek');
  const [apiKey, setApiKey] = useState('');
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [models, setModels] = useState<LocalModelProgress[]>([]);

  useEffect(() => {
    if (!open) {
      setStep(1);
      setProviderChoice('deepseek');
      setApiKey('');
      setNotice(null);
      setMicStatus('idle');
      setAudioSourceCount(null);
      return;
    }
    if (step !== 3 || !endpoint || !status?.features?.model_manager) return;
    let current = true;
    void fetchModelCatalog(endpoint).then(res => {
      if (current) setModels(res.models ?? []);
    }).catch(err => {
      if (current) setNotice(err instanceof Error ? err.message : '本地模型列表加载失败');
    });
    return () => { current = false; };
  }, [open, step, endpoint, status?.features?.model_manager]);

  async function testAudioDevices() {
    setNotice(null);
    try {
      if (navigator.mediaDevices?.getUserMedia) {
        const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
        for (const t of stream.getTracks()) t.stop();
        setMicStatus('ok');
      } else {
        setMicStatus('denied');
        setNotice('当前环境无法检测麦克风。');
      }
      const sources = await bridge?.listAudioSources?.();
      if (sources) setAudioSourceCount(sources.length);
    } catch {
      setMicStatus('denied');
      setNotice('麦克风权限未授予，仍可使用系统内录或课后导入录音文件。');
    }
  }

  function selectProvider(next: typeof providerChoice) {
    if (next === providerChoice) return;
    setApiKey('');
    setNotice(null);
    setProviderChoice(next);
  }

  async function handleSaveStep2() {
    setNotice(null);
    if (providerChoice === 'offline') {
      setStep(3);
      return;
    }
    if (!apiKey.trim()) {
      setNotice('请输入 API Key，或选择「暂不填 Key（纯离线 / 本机 Ollama）」。');
      return;
    }
    if (!bridge || !endpoint) return;
    setBusy(true);
    try {
      await bridge.saveSecrets(providerChoice === 'deepseek' ? { deepseek: apiKey.trim() } : { siliconflow: apiKey.trim() });
      const probe = await testProviderConnection(endpoint, providerChoice);
      setApiKey('');
      setNotice(probe.ok ? `✅ 连通性通过：${probe.detail ?? '已就绪'}` : `已保存密钥，但探测提示：${probe.error_message ?? '稍后可在设置中重试'}`);
      onCompleted();
      setStep(3);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '保存密钥失败');
    } finally {
      setBusy(false);
    }
  }

  async function triggerDownload(id: string) {
    if (!endpoint) return;
    setNotice(null);
    try {
      await startModelDownload(endpoint, id);
      setNotice(`已开始后台下载 ${id}，可在「设置 → 本地模型中心」查看实时进度。`);
      const res = await fetchModelCatalog(endpoint);
      setModels(res.models ?? []);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '触发下载失败');
    }
  }

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title="欢迎使用 LectureLens · 3 步快速就绪"
      description="仅需约 30 秒完成音频检测与模型配置，所有数据均优先保存在本地。"
    >
      <div className="space-y-4">
        <div className="flex items-center gap-2 text-[12px]">
          {[
            { n: 1 as const, label: '1. 音频权限' },
            { n: 2 as const, label: '2. 模型与密钥' },
            { n: 3 as const, label: '3. 离线引擎' },
          ].map(s => (
            <button
              key={s.n}
              type="button"
              onClick={() => setStep(s.n)}
              className={`px-2.5 py-1 rounded-full border-0 text-[12px] font-medium cursor-pointer ${
                step === s.n
                  ? 'bg-[var(--ll-accent)] text-white'
                  : 'bg-[var(--ll-surface-subtle)] text-[var(--ll-muted)]'
              }`}
            >
              {s.label}
            </button>
          ))}
        </div>

        {step === 1 ? (
          <div className="space-y-3 rounded-xl border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] p-4">
            <div className="flex items-center gap-2 font-semibold text-[var(--ll-text)]">
              <Mic className="w-4 h-4 text-[var(--ll-accent)]" />
              <span>检测麦克风与系统内录权限</span>
            </div>
            <p className="m-0 text-[12.5px] text-[var(--ll-muted)]">
              支持线下教室收音（麦克风）与线上 Zoom/Teams 网课内录（系统回环音频）。
            </p>
            <div className="flex flex-wrap items-center gap-2">
              <Button variant="primary" size="sm" onClick={() => void testAudioDevices()}>
                一键检测音频设备
              </Button>
              {micStatus === 'ok' ? <Badge tone="success"><CheckCircle2 className="w-3 h-3" /> 麦克风可用</Badge> : null}
              {micStatus === 'denied' ? <Badge tone="warn">未授权麦克风</Badge> : null}
              {audioSourceCount !== null ? <Badge tone="accent">检测到 {audioSourceCount} 个内录源</Badge> : null}
            </div>
            <div className="flex justify-end gap-2 pt-2">
              <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)}>稍后再说</Button>
              <Button variant="primary" size="sm" onClick={() => setStep(2)}>下一步</Button>
            </div>
          </div>
        ) : null}

        {step === 2 ? (
          <div className="space-y-3 rounded-xl border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] p-4">
            <div className="flex items-center gap-2 font-semibold text-[var(--ll-text)]">
              <KeyRound className="w-4 h-4 text-[var(--ll-accent)]" />
              <span>选择推理服务（OS 钥匙串加密保存）</span>
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant={providerChoice === 'deepseek' ? 'primary' : 'secondary'} disabled={busy} onClick={() => selectProvider('deepseek')}>
                DeepSeek 官方（推荐）
              </Button>
              <Button size="sm" variant={providerChoice === 'siliconflow' ? 'primary' : 'secondary'} disabled={busy} onClick={() => selectProvider('siliconflow')}>
                硅基流动（含 OCR/向量）
              </Button>
              <Button size="sm" variant={providerChoice === 'offline' ? 'primary' : 'secondary'} disabled={busy} onClick={() => selectProvider('offline')}>
                暂不填 Key（纯离线 / Ollama）
              </Button>
            </div>
            {providerChoice !== 'offline' ? (
              <label className="block space-y-1 text-[12.5px]">
                <span className="text-[var(--ll-text-secondary)]">
                  {providerChoice === 'deepseek' ? 'DeepSeek API Key' : '硅基流动 SiliconFlow API Key'}
                </span>
                <input
                  type="password"
                  value={apiKey}
                  onChange={e => setApiKey(e.target.value)}
                  placeholder="sk-..."
                  autoComplete="off"
                  className="w-full px-3 py-2 rounded-lg border text-[13px]"
                />
              </label>
            ) : (
              <div className="flex items-center gap-2 text-[12.5px] text-[var(--ll-text-secondary)]">
                <Cpu className="w-4 h-4 text-[var(--ll-accent)]" />
                <span>
                  {status?.local_llm?.detected
                    ? `已自动探测到本机 ${status.local_llm.runtime}（${status.local_llm.models.slice(0, 3).join(', ') || '可用'}）作为离线兜底。`
                    : '未探测到本机 Ollama/LM Studio，仍可完整使用本地 PDF/PPTX、FTS5 检索、SymPy 沙盒与离线录音。'}
                </span>
              </div>
            )}
            <div className="flex justify-between pt-2">
              <Button variant="ghost" size="sm" onClick={() => setStep(1)}>上一步</Button>
              <Button variant="primary" size="sm" disabled={busy} onClick={() => void handleSaveStep2()}>
                {busy ? '测试连通中…' : providerChoice === 'offline' ? '跳过并继续' : '加密保存并测通'}
              </Button>
            </div>
          </div>
        ) : null}

        {step === 3 ? (
          <div className="space-y-3 rounded-xl border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] p-4">
            <div className="flex items-center gap-2 font-semibold text-[var(--ll-text)]">
              <Sparkles className="w-4 h-4 text-[var(--ll-accent)]" />
              <span>本地离线引擎与语音模型（可选）</span>
            </div>
            <div className="flex flex-wrap gap-2">
              <Badge tone={status?.worker?.capabilities?.rapidocr ? 'success' : 'neutral'}>
                RapidOCR: {status?.worker?.capabilities?.rapidocr ? '已就绪' : '未安装'}
              </Badge>
              <Badge tone={status?.worker?.capabilities?.faster_whisper ? 'success' : 'neutral'}>
                Faster-Whisper: {status?.worker?.capabilities?.faster_whisper ? '已就绪' : '未安装'}
              </Badge>
              <Badge tone={status?.worker?.capabilities?.sympy ? 'success' : 'neutral'}>
                SymPy CodeAct: {status?.worker?.capabilities?.sympy ? '已就绪' : '待检'}
              </Badge>
            </div>
            {models.length > 0 ? (
              <div className="space-y-2">
                {models.map(m => (
                  <div key={m.id} className="flex items-center justify-between gap-2 px-3 py-2 rounded-lg bg-[var(--ll-surface)] border border-[var(--ll-border)]">
                    <div className="min-w-0">
                      <p className="m-0 text-[12.5px] font-medium truncate">{m.id}</p>
                      <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
                        {m.installed ? '已安装在本地' : m.state === 'downloading' ? '下载中…' : '可从国内镜像一键下载'}
                      </p>
                    </div>
                    {!m.installed ? (
                      <Button size="xs" variant="secondary" disabled={m.state === 'downloading'} onClick={() => void triggerDownload(m.id)}>
                        <Download className="w-3 h-3" /> 下载
                      </Button>
                    ) : (
                      <Badge tone="success">已就绪</Badge>
                    )}
                  </div>
                ))}
              </div>
            ) : null}
            <div className="flex justify-between pt-2">
              <Button variant="ghost" size="sm" onClick={() => setStep(2)}>上一步</Button>
              <Button variant="primary" size="sm" onClick={() => { onCompleted(); onOpenChange(false); }}>
                进入 LectureLens
              </Button>
            </div>
          </div>
        ) : null}

        {notice ? <p role="status" className="banner info">{notice}</p> : null}
      </div>
    </Modal>
  );
}
