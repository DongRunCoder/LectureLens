import { spawn } from 'node:child_process';
import { existsSync, mkdirSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

export const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..');
export const GO_CORE_DIR = resolve(ROOT, 'services/go-core');
export const PY_WORKER_DIR = resolve(ROOT, 'services/py-worker');
export const BIN_DIR = resolve(ROOT, '.tools/bin');

export function buildEnv(extra = {}) {
  mkdirSync(resolve(ROOT, '.tools'), { recursive: true });
  const sep = process.platform === 'win32' ? ';' : ':';
  const localGoBin = resolve(ROOT, '.tools/go/bin');
  return {
    ...process.env,
    PATH: `${localGoBin}${sep}${process.env.PATH ?? ''}`,
    GOCACHE: resolve(ROOT, '.tools/go-cache'),
    GOPATH: resolve(ROOT, '.tools/gopath'),
    GOTOOLCHAIN: 'local',
    CGO_ENABLED: '0',
    UV_CACHE_DIR: resolve(ROOT, '.tools/uv-cache'),
    PYTHONUTF8: '1',
    ...extra,
  };
}

export function goBin() {
  const local = resolve(ROOT, '.tools/go/bin', process.platform === 'win32' ? 'go.exe' : 'go');
  return existsSync(local) ? local : 'go';
}

export function goCoreBinaryPath() {
  return resolve(BIN_DIR, process.platform === 'win32' ? 'lecture-lens-core.exe' : 'lecture-lens-core');
}

export function run(command, args, options = {}) {
  return new Promise((resolvePromise, reject) => {
    const child = spawn(command, args, {
      cwd: ROOT,
      env: buildEnv(),
      stdio: 'inherit',
      ...options,
    });
    child.on('error', reject);
    child.on('exit', (code, signal) => {
      if (code === 0) resolvePromise();
      else reject(new Error(`${command} exited with ${code ?? signal}`));
    });
  });
}

export async function stopChildTree(child) {
  if (!child?.pid || child.exitCode !== null || child.signalCode !== null) return;
  const exited = new Promise(resolveExit => child.once('exit', resolveExit));
  if (process.platform === 'win32') {
    await new Promise(resolveKill => {
      const killer = spawn('taskkill', ['/PID', String(child.pid), '/T', '/F'], {
        stdio: 'ignore',
        windowsHide: true,
      });
      killer.once('error', () => { child.kill(); resolveKill(); });
      killer.once('exit', resolveKill);
    });
  } else {
    try { process.kill(-child.pid, 'SIGTERM'); } catch { child.kill('SIGTERM'); }
  }
  if (child.exitCode === null && child.signalCode === null) {
    let timer;
    await Promise.race([exited, new Promise(r => { timer = setTimeout(r, 3000); })]);
    clearTimeout(timer);
    if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
  }
}
