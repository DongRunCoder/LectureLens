import { spawn, type ChildProcess } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { createInterface } from 'node:readline';
import { setTimeout as delay } from 'node:timers/promises';

export interface SidecarConfig {
  binaryPath: string;
  dataDir: string;
  workerDir?: string;
  workerPython?: string;
  disableWorker?: boolean;
  startupTimeoutMs?: number;
  env?: NodeJS.ProcessEnv;
  autoRestart?: boolean;
  onReady?: (endpoint: CoreEndpoint, signal: AbortSignal) => Promise<void>;
  onConnectionChange?: (endpoint: CoreEndpoint | null) => void;
}

export interface CoreEndpoint {
  baseUrl: string;
  token: string;
  pid: number;
}

export interface SecretPayload {
  custom_llm_api_key?: string;
  deepseek_chat_model?: string;
  deepseek_reasoner_model?: string;
  deepseek_ocr_model?: string;
  siliconflow_chat_model?: string;
  siliconflow_ocr_model?: string;
  dashscope_chat_model?: string;
  dashscope_ocr_model?: string;
  custom_llm_base_url?: string;
  custom_llm_model?: string;
  local_llm_base_url?: string;
  local_llm_model?: string;
  proxy_mode?: string;
  proxy_url?: string;
  local_llm_enabled?: boolean;
  local_llm_num_ctx?: number;
  rerank_enabled?: boolean;
  system_proxies?: Record<string, string>;
  deepseek?: string;
  siliconflow?: string;
  vision?: string;
  cloud_asr?: string;
  bailian_asr?: string;
  bailian_asr_reuse_disabled?: boolean;
  siliconflow_reuse_disabled?: boolean;
  bailian_asr_workspace?: string;
  bailian_asr_region?: string;
  embedding?: string;
  embedding_base_url?: string;
  embedding_model?: string;
  canvas_token?: string;
  canvas_base_url?: string;
}

interface ReadyBanner {
  event: string;
  host: string;
  port: number;
  pid: number;
}

function waitForReady(child: ChildProcess, signal: AbortSignal): Promise<ReadyBanner> {
  return new Promise((resolve, reject) => {
    const lines = createInterface({ input: child.stdout! });
    const finish = () => {
      child.removeListener('error', onError);
      signal.removeEventListener('abort', onAbort);
      lines.close();
      child.stdout?.resume();
    };
    const onError = (error: unknown) => {
      finish();
      reject(error);
    };
    const onAbort = () => onError(signal.reason);
    const onLine = (line: string) => {
      try {
        const banner = JSON.parse(line) as ReadyBanner;
        if (banner.event !== 'ready' || banner.host !== '127.0.0.1' || banner.pid !== child.pid ||
            !Number.isInteger(banner.port) || banner.port <= 0 || banner.port > 65535) return;
        finish();
        resolve(banner);
      } catch {
        // Startup diagnostics may contain lines other than the readiness banner.
      }
    };
    child.once('error', onError);
    signal.addEventListener('abort', onAbort, { once: true });
    lines.on('line', onLine);
    if (signal.aborted) onAbort();
  });
}

interface RunningCore {
  child: ChildProcess;
  lifetime: AbortController;
  readyAt?: number;
  termination?: Promise<void>;
}

function runUntilAborted(work: Promise<void>, signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    const abort = () => reject(signal.reason);
    if (signal.aborted) abort();
    else signal.addEventListener('abort', abort, { once: true });
    void work.then(resolve, reject).finally(() => signal.removeEventListener('abort', abort));
  });
}

export class SidecarManager {
  private instance?: RunningCore;
  private endpoint: CoreEndpoint | undefined;
  private wanted = false;
  private stopRevision = 0;
  private starting?: Promise<CoreEndpoint>;
  private stopping?: Promise<void>;
  private retry?: ReturnType<typeof setTimeout>;
  private failures = 0;
  private readonly waiting = new Set<(endpoint?: CoreEndpoint) => void>();

  constructor(private readonly cfg: SidecarConfig) {}

  getEndpoint(): CoreEndpoint {
    if (!this.endpoint) {
      throw new Error('Go Core sidecar is not started');
    }
    return this.endpoint;
  }

  async start(): Promise<CoreEndpoint> {
    const revision = this.stopRevision;
    if (!this.wanted) this.failures = 0;
    this.wanted = true;
    clearTimeout(this.retry);
    if (this.stopping) await this.stopping;
    if (!this.wanted || revision !== this.stopRevision) throw new Error('Go Core stopped before startup');
    return this.ensureStarted();
  }

  async waitForEndpoint(timeoutMs = 40_000): Promise<CoreEndpoint> {
    if (this.endpoint) return this.endpoint;
    if (!this.wanted || !this.cfg.autoRestart) return this.starting ?? this.getEndpoint();
    return new Promise((resolve, reject) => {
      const finish = (endpoint?: CoreEndpoint) => {
        clearTimeout(timer);
        this.waiting.delete(finish);
        if (endpoint) resolve(endpoint);
        else reject(new Error('Go Core stopped before reconnecting'));
      };
      const timer = setTimeout(() => {
        this.waiting.delete(finish);
        reject(new Error('Go Core did not reconnect in time'));
      }, timeoutMs);
      this.waiting.add(finish);
    });
  }

  private ensureStarted(): Promise<CoreEndpoint> {
    if (this.endpoint) return Promise.resolve(this.endpoint);
    if (this.starting) return this.starting;
    if (this.instance) return this.waitForEndpoint();
    const revision = this.stopRevision;
    this.starting = this.launch(revision).catch(error => {
      if (revision === this.stopRevision) this.scheduleRestart();
      throw error;
    }).finally(() => { this.starting = undefined; });
    return this.starting;
  }

  private scheduleRestart(): void {
    if (!this.wanted || !this.cfg.autoRestart) return;
    clearTimeout(this.retry);
    const delay = Math.min(15_000, 500 * 2 ** Math.min(this.failures++, 5));
    this.retry = setTimeout(() => {
      if (!this.wanted) return;
      void this.ensureStarted().catch(error => console.error('LectureLens Core restart failed:', error));
    }, delay);
  }

  private setEndpoint(endpoint: CoreEndpoint | undefined): void {
    if (this.endpoint === endpoint) return;
    this.endpoint = endpoint;
    if (endpoint) {
      for (const ready of this.waiting) ready(endpoint);
    }
    try { this.cfg.onConnectionChange?.(endpoint ?? null); } catch (error) {
      console.error('Could not report Go Core connection change:', error);
    }
  }

  private async launch(revision: number): Promise<CoreEndpoint> {
    const token = randomBytes(32).toString('hex');
    const args = ['--port', '0', '--watch-stdin', '--data-dir', this.cfg.dataDir];
    if (this.cfg.disableWorker || !this.cfg.workerDir) {
      args.push('--no-worker');
    } else {
      args.push('--worker-dir', this.cfg.workerDir);
      if (this.cfg.workerPython) args.push('--worker-python', this.cfg.workerPython);
    }

    const child = spawn(this.cfg.binaryPath, args, {
      env: { ...process.env, ...this.cfg.env, LECTURE_LENS_TOKEN: token },
      stdio: ['pipe', 'pipe', 'pipe'],
      windowsHide: true,
    });
    const lifetime = new AbortController();
    const instance: RunningCore = { child, lifetime };
    this.instance = instance;
    child.stdin?.on('error', () => { /* The child can close stdin as it exits. */ });
    child.on('error', error => { console.error('Go Core process error:', error.message); });
    child.stderr?.on('data', chunk => {
      process.stderr.write(`[go-core] ${chunk.toString('utf8')}`);
    });
    child.once('exit', (code, signal) => {
      lifetime.abort(new Error(`Go Core exited (${code ?? signal})`));
      if (this.instance !== instance) return;
      this.instance = undefined;
      if (instance.readyAt === undefined) return;
      this.setEndpoint(undefined);
      if (Date.now() - instance.readyAt > 30_000) this.failures = 0;
      if (revision === this.stopRevision) this.scheduleRestart();
    });

    const timeoutMs = this.cfg.startupTimeoutMs ?? 25_000;
    const startup = AbortSignal.any([lifetime.signal, AbortSignal.timeout(timeoutMs)]);
    try {
      const banner = await waitForReady(child, startup);
      const endpoint = { baseUrl: `http://127.0.0.1:${banner.port}`, token, pid: banner.pid };
      startup.throwIfAborted();
      if (this.cfg.onReady) await runUntilAborted(this.cfg.onReady(endpoint, startup), startup);
      startup.throwIfAborted();
      instance.readyAt = Date.now();
      this.setEndpoint(endpoint);
      if (this.cfg.autoRestart) void this.monitor(instance, endpoint);
      return endpoint;
    } catch (err) {
      lifetime.abort(err);
      if (this.instance === instance) {
        await this.stopChild(instance);
        if (this.instance === instance) this.instance = undefined;
      }
      throw err;
    }
  }

  private async monitor(instance: RunningCore, endpoint: CoreEndpoint): Promise<void> {
    const signal = instance.lifetime.signal;
    let misses = 0;
    while (!signal.aborted) {
      try { await delay(3000, undefined, { signal }); } catch { return; }
      try {
        const response = await fetch(`${endpoint.baseUrl}/healthz`, {
          signal: AbortSignal.any([signal, AbortSignal.timeout(1500)]), redirect: 'error',
        });
        const status = response.ok ? await response.json() : null;
        if (!response.ok) await response.body?.cancel();
        misses = status?.status === 'ok' ? 0 : misses + 1;
      } catch {
        misses++;
      }
      if (signal.aborted || this.instance !== instance) return;
      if (misses < 3) continue;
      this.setEndpoint(undefined);
      try { await this.stopChild(instance); } catch (error) {
        console.error('Unresponsive Go Core could not be stopped:', error);
      }
      return;
    }
  }

  async syncSecrets(payload: SecretPayload, endpoint?: CoreEndpoint, signal?: AbortSignal): Promise<void> {
    const ep = endpoint ?? await this.waitForEndpoint();
    const timeout = AbortSignal.timeout(5000);
    const res = await fetch(`${ep.baseUrl}/api/v1/secrets/sync`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${ep.token}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify(payload),
      signal: signal ? AbortSignal.any([timeout, signal]) : timeout,
      redirect: 'error',
    });
    if (!res.ok) {
      await res.body?.cancel();
      throw new Error(`Secret sync rejected with HTTP ${res.status}`);
    }
    await res.body?.cancel();
  }

  async stop(): Promise<void> {
    this.stopRevision++;
    this.wanted = false;
    clearTimeout(this.retry);
    for (const finish of this.waiting) finish();
    if (this.stopping) return this.stopping;
    const instance = this.instance;
    const ep = this.endpoint;
    this.setEndpoint(undefined);
    this.stopping = (async () => {
      if (instance) {
        instance.lifetime.abort(new Error('Go Core was stopped'));
        await this.stopChild(instance, ep);
      }
      await this.starting?.catch(() => undefined);
    })().finally(() => { this.stopping = undefined; });
    return this.stopping;
  }

  private stopChild(instance: RunningCore, ep?: CoreEndpoint): Promise<void> {
    if (!instance.termination) {
      instance.termination = this.terminate(instance.child, ep).finally(() => { instance.termination = undefined; });
    }
    return instance.termination;
  }

  private async terminate(child: ChildProcess, ep: CoreEndpoint | undefined): Promise<void> {
    if (!child.pid || child.exitCode !== null || child.signalCode !== null) return;

    const exited = new Promise<void>(resolveExit => child.once('exit', () => resolveExit()));
    if (ep) {
      try {
        const response = await fetch(`${ep.baseUrl}/api/v1/system/shutdown`, {
          method: 'POST',
          headers: { Authorization: `Bearer ${ep.token}` },
          signal: AbortSignal.timeout(1500),
          redirect: 'error',
        });
        await response.body?.cancel();
      } catch {
        // Proceed to stdin close & forced tree teardown.
      }
    }
    try { child.stdin?.end(); } catch { /* ignore */ }

    const waitForExit = async (timeoutMs: number) => {
      let timer: ReturnType<typeof setTimeout> | undefined;
      await Promise.race([exited, new Promise<void>(r => { timer = setTimeout(r, timeoutMs); })]);
      clearTimeout(timer);
    };
    await waitForExit(8000);

    if (child.exitCode === null && child.signalCode === null && child.pid) {
      if (process.platform === 'win32') {
        await new Promise<void>(resolveKill => {
          const killer = spawn('taskkill', ['/PID', String(child.pid), '/T', '/F'], {
            stdio: 'ignore',
            windowsHide: true,
            signal: AbortSignal.timeout(3000),
          });
          killer.once('error', () => { child.kill('SIGKILL'); resolveKill(); });
          killer.once('exit', code => {
            if (code !== 0 && child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
            resolveKill();
          });
        });
      } else {
        child.kill('SIGKILL');
      }
      await waitForExit(2500);
    }
    if (child.exitCode === null && child.signalCode === null) {
      throw new Error('本地服务未能停止，无法继续操作数据目录。');
    }
  }
}
