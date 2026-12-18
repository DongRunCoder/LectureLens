import { spawn, type ChildProcess } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { createInterface } from 'node:readline';

export interface SidecarConfig {
  binaryPath: string;
  dataDir: string;
  workerDir?: string;
  disableWorker?: boolean;
  startupTimeoutMs?: number;
  env?: NodeJS.ProcessEnv;
}

export interface CoreEndpoint {
  baseUrl: string;
  token: string;
  pid: number;
}

export interface SecretPayload {
  deepseek?: string;
  siliconflow?: string;
  vision?: string;
  cloud_asr?: string;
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

export class SidecarManager {
  private child: ChildProcess | undefined;
  private endpoint: CoreEndpoint | undefined;
  private stopping = false;

  constructor(private readonly cfg: SidecarConfig) {}

  getEndpoint(): CoreEndpoint {
    if (!this.endpoint) {
      throw new Error('Go Core sidecar is not started');
    }
    return this.endpoint;
  }

  async start(): Promise<CoreEndpoint> {
    const token = randomBytes(32).toString('hex');
    const args = ['--port', '0', '--watch-stdin', '--data-dir', this.cfg.dataDir];
    if (this.cfg.disableWorker || !this.cfg.workerDir) {
      args.push('--no-worker');
    } else {
      args.push('--worker-dir', this.cfg.workerDir);
    }

    const child = spawn(this.cfg.binaryPath, args, {
      env: { ...process.env, ...this.cfg.env, LECTURE_LENS_TOKEN: token },
      stdio: ['pipe', 'pipe', 'pipe'],
      windowsHide: true,
    });
    this.child = child;
    this.stopping = false;

    const timeoutMs = this.cfg.startupTimeoutMs ?? 25_000;
    const banner = await new Promise<ReadyBanner>((resolveBanner, rejectBanner) => {
      let settled = false;
      const finish = (fn: () => void) => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        fn();
      };

      const timer = setTimeout(() => {
        finish(() => rejectBanner(new Error('Go Core startup timed out')));
      }, timeoutMs);

      child.once('error', err => finish(() => rejectBanner(err)));
      child.once('exit', code => {
        finish(() => rejectBanner(new Error(`Go Core exited prematurely with code ${code ?? 'null'}`)));
      });

      const rl = createInterface({ input: child.stdout! });
      rl.on('line', line => {
        try {
          const parsed = JSON.parse(line) as ReadyBanner;
          if (parsed.event === 'ready' && parsed.host === '127.0.0.1' && parsed.port > 0 && parsed.port <= 65535) {
            rl.close();
            finish(() => resolveBanner(parsed));
          }
        } catch {
          // Ignore non-JSON lines if any.
        }
      });

      child.stderr?.on('data', chunk => {
        process.stderr.write(`[go-core] ${chunk.toString('utf8')}`);
      });
    }).catch(async err => {
      await this.stop();
      throw err;
    });

    this.endpoint = {
      baseUrl: `http://127.0.0.1:${banner.port}`,
      token,
      pid: banner.pid,
    };
    return this.endpoint;
  }

  async syncSecrets(payload: SecretPayload): Promise<void> {
    const ep = this.getEndpoint();
    const res = await fetch(`${ep.baseUrl}/api/v1/secrets/sync`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${ep.token}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify(payload),
    });
    if (!res.ok) {
      throw new Error(`Secret sync rejected with HTTP ${res.status}`);
    }
  }

  async stop(): Promise<void> {
    if (this.stopping) return;
    this.stopping = true;
    const child = this.child;
    const ep = this.endpoint;
    this.child = undefined;
    this.endpoint = undefined;

    if (!child || child.exitCode !== null || child.signalCode !== null) return;

    const exited = new Promise<void>(resolveExit => child.once('exit', () => resolveExit()));
    if (ep) {
      try {
        await fetch(`${ep.baseUrl}/api/v1/system/shutdown`, {
          method: 'POST',
          headers: { Authorization: `Bearer ${ep.token}` },
          signal: AbortSignal.timeout(1500),
        });
      } catch {
        // Proceed to stdin close & forced tree teardown.
      }
    }
    try { child.stdin?.end(); } catch { /* ignore */ }

    let timer: ReturnType<typeof setTimeout> | undefined;
    await Promise.race([exited, new Promise<void>(r => { timer = setTimeout(r, 2500); })]);
    clearTimeout(timer);

    if (child.exitCode === null && child.signalCode === null && child.pid) {
      if (process.platform === 'win32') {
        await new Promise<void>(resolveKill => {
          const killer = spawn('taskkill', ['/PID', String(child.pid), '/T', '/F'], {
            stdio: 'ignore',
            windowsHide: true,
          });
          killer.once('error', () => { child.kill('SIGKILL'); resolveKill(); });
          killer.once('exit', () => resolveKill());
        });
      } else {
        child.kill('SIGKILL');
      }
    }
  }
}
