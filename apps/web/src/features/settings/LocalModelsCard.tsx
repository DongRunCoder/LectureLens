import { CheckCircle2, Cpu, Download, HardDrive, RefreshCw, Trash2, Wifi, XCircle } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import {
  cancelModelDownload,
  deleteLocalModel,
  fetchModelCatalog,
  startModelDownload,
  subscribeModelProgress,
  type LocalModelProgress,
} from '../../services/streamingApi';
import { testProviderConnection, type LocalLLMInfo, type ProviderTestResult } from '../../shared/api';
import type { CoreEndpoint } from '../../shared/desktop';
import { Badge, Button, SurfaceCard } from '../../ui/primitives';

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 MB';
  const mb = bytes / (1024 * 1024);
  return mb >= 1024 ? `${(mb / 1024).toFixed(2)} GB` : `${mb.toFixed(1)} MB`;
}

const MODEL_STATE_LABELS: Record<string, string> = {
  available: '可下载',
  downloading: '下载中',
  paused: '已暂停',
  failed: '下载失败',
  installed: '已安装',
};

export function LocalModelsCard({
  endpoint,
  enabled,
  localLLM,
}: {
  endpoint: CoreEndpoint | null;
  enabled: boolean;
  localLLM?: LocalLLMInfo;
}) {
  const [models, setModels] = useState<LocalModelProgress[]>([]);
  const [mirrors, setMirrors] = useState<Record<string, string>>({});
  const [busyId, setBusyId] = useState<string | null>(null);
  const [testingLocal, setTestingLocal] = useState(false);
  const [localProbe, setLocalProbe] = useState<ProviderTestResult | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const load = useCallback(async () => {
    if (!endpoint || !enabled) return;
    try {
      const res = await fetchModelCatalog(endpoint);
      setModels(res.models ?? []);
      setMirrors(res.mirrors ?? {});
    } catch {
      // Feature may be unavailable in older mock tests.
    }
  }, [endpoint, enabled]);

  useEffect(() => {
    void load();
    if (!endpoint || !enabled) return;
    return subscribeModelProgress(endpoint, updated => {
      setModels(prev => {
        const exists = prev.some(m => m.id === updated.id);
        return exists ? prev.map(m => (m.id === updated.id ? updated : m)) : [...prev, updated];
      });
    });
  }, [endpoint, enabled, load]);

  async function runAction(id: string, action: 'download' | 'cancel' | 'delete') {
    if (!endpoint) return;
    setBusyId(id);
    setNotice(null);
    try {
      if (action === 'download') await startModelDownload(endpoint, id);
      else if (action === 'cancel') await cancelModelDownload(endpoint, id);
      else await deleteLocalModel(endpoint, id);
      await load();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '本地模型操作失败');
    } finally {
      setBusyId(null);
    }
  }

  async function probeLocalLLM() {
    if (!endpoint || testingLocal) return;
    setTestingLocal(true);
    setLocalProbe(null);
    try {
      setLocalProbe(await testProviderConnection(endpoint, 'local_llm'));
    } catch (err) {
      setLocalProbe({ ok: false, provider: 'local_llm', error_message: err instanceof Error ? err.message : '本机推理探测失败' });
    } finally {
      setTestingLocal(false);
    }
  }

  return (
    <SurfaceCard aria-label="本地模型中心">
      <div className="flex flex-wrap items-center justify-between gap-2 mb-3">
        <div>
          <h2 className="m-0 text-[15px] font-semibold flex items-center gap-2">
            <HardDrive className="w-4 h-4 text-[var(--ll-accent)]" />
            本地离线模型中心与 Ollama 兜底
          </h2>
          <p className="mt-1 mb-0 text-[12.5px] text-[var(--ll-muted)]">
            语音模型权重自动支持断点续传与 SHA-256 校验，存储于本地 models/（备份恢复时自动保留，不占用压缩包体积）。
          </p>
        </div>
        <div className="flex items-center gap-2">
          {endpoint ? (
            <Button size="xs" variant="secondary" disabled={testingLocal} onClick={() => void probeLocalLLM()}>
              <Wifi className="w-3.5 h-3.5" /> {testingLocal ? '探测中…' : '测试本机 Ollama'}
            </Button>
          ) : null}
          {enabled ? (
            <Button size="xs" variant="secondary" onClick={() => void load()}>
              <RefreshCw className="w-3.5 h-3.5" /> 刷新清单
            </Button>
          ) : null}
        </div>
      </div>

      {localProbe ? (
        <p role={localProbe.ok ? 'status' : 'alert'} className={`banner mb-3 ${localProbe.ok ? 'info' : 'warn'}`}>
          {localProbe.ok
            ? `✅ 本机推理服务连通（${localProbe.model || localProbe.base_url || 'Ollama'}，${localProbe.latency_ms ?? 0}ms）`
            : `⚠️ ${localProbe.error_message || '未检测到运行中的本机 Ollama / LM Studio 服务'}`}
        </p>
      ) : null}

      {localLLM ? (
        <div className="mb-3 p-3 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-[12.5px]">
            <Cpu className="w-4 h-4 text-[var(--ll-accent)] shrink-0" />
            <span className="font-medium">
              本机 Tier 4 推理引擎（{localLLM.runtime || 'Ollama / LM Studio'}）
            </span>
            <Badge tone={localLLM.detected ? 'success' : 'neutral'}>
              {localLLM.detected ? `已探测 · ${localLLM.models?.length ?? 0} 模型` : '未运行'}
            </Badge>
          </div>
          {localLLM.detected && localLLM.models?.length ? (
            <span className="ll-mono text-[11.5px] text-[var(--ll-muted)] truncate max-w-[360px]">
              {localLLM.models.slice(0, 4).join(' · ')}
            </span>
          ) : null}
          {localLLM.notice ? <p className="w-full m-0 text-[11.5px] text-[var(--ll-muted)]">{localLLM.notice}</p> : null}
        </div>
      ) : null}

      {Object.keys(mirrors).length > 0 ? (
        <div className="flex flex-wrap gap-1.5 mb-3">
          {Object.entries(mirrors).map(([name, url]) => (
            <Badge key={name} tone="neutral">镜像 {name}: {url}</Badge>
          ))}
        </div>
      ) : null}

      {notice ? <p role="alert" className="banner error mb-3">{notice}</p> : null}

      {models.length === 0 ? (
        <p className="m-0 text-[12.5px] text-[var(--ll-muted)]">
          {enabled ? '当前无可选离线语音模型清单。' : '当前 Go Core 未开启本地模型中心。'}
        </p>
      ) : (
        <div className="space-y-2">
          {models.map(m => {
            const pct = m.total_bytes > 0 ? Math.min(100, Math.round((m.downloaded_bytes / m.total_bytes) * 100)) : 0;
            return (
              <div
                key={m.id}
                className="p-3 rounded-xl border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] flex flex-col gap-2"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 min-w-0">
                    <span className="font-semibold text-[13px] truncate">{m.id}</span>
                    <Badge tone={m.installed ? 'success' : m.state === 'downloading' ? 'accent' : m.state === 'failed' ? 'danger' : 'neutral'}>
                      {m.installed ? '已安装' : m.state === 'downloading' ? `下载中 ${pct}%` : (MODEL_STATE_LABELS[m.state] ?? m.state)}
                    </Badge>
                    {m.mirror ? <span className="text-[11px] text-[var(--ll-muted)]">源：{m.mirror}</span> : null}
                  </div>
                  <div className="flex items-center gap-1.5">
                    {m.state === 'downloading' ? (
                      <Button size="xs" variant="secondary" disabled={busyId === m.id} onClick={() => void runAction(m.id, 'cancel')}>
                        <XCircle className="w-3.5 h-3.5" /> 暂停
                      </Button>
                    ) : !m.installed ? (
                      <Button size="xs" variant="primary" disabled={busyId === m.id} onClick={() => void runAction(m.id, 'download')}>
                        <Download className="w-3.5 h-3.5" /> {m.state === 'paused' ? '继续下载' : '一键下载'}
                      </Button>
                    ) : (
                      <>
                        <Badge tone="success"><CheckCircle2 className="w-3 h-3" /> 本地就绪</Badge>
                        <Button size="xs" variant="danger" disabled={busyId === m.id} onClick={() => void runAction(m.id, 'delete')}>
                          <Trash2 className="w-3.5 h-3.5" /> 删除
                        </Button>
                      </>
                    )}
                  </div>
                </div>
                {m.total_bytes > 0 ? (
                  <div className="space-y-1">
                    <div className="h-1.5 w-full rounded-full bg-[var(--ll-border)] overflow-hidden">
                      <div
                        className="h-full rounded-full bg-[var(--ll-accent)] transition-all duration-300"
                        style={{ width: `${m.installed ? 100 : pct}%` }}
                      />
                    </div>
                    <div className="flex justify-between text-[11px] ll-mono text-[var(--ll-muted)]">
                      <span>{formatBytes(m.downloaded_bytes)} / {formatBytes(m.total_bytes)}</span>
                      <span>{m.installed ? '100%' : `${pct}%`}</span>
                    </div>
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      )}
    </SurfaceCard>
  );
}
