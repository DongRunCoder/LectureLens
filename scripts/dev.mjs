import { createRequire } from 'node:module';
import { spawn } from 'node:child_process';
import { resolve } from 'node:path';
import { ROOT, buildEnv, run, stopChildTree } from './lib.mjs';

async function waitForVite(url, timeoutMs = 20_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url, { signal: AbortSignal.timeout(800) });
      if (res.ok) return;
    } catch {
      // Wait for Vite startup.
    }
    await new Promise(r => setTimeout(r, 200));
  }
  throw new Error(`Vite dev server did not become ready at ${url}`);
}

const npmCmd = process.platform === 'win32' ? 'npm.cmd' : 'npm';
const electronBin = createRequire(import.meta.url)('electron');
const args = process.argv.slice(2);
const explicit = args[0] === '--env-file' ? args[1] : args[0]?.match(/^--env-file=(.+)$/)?.[1];
if (args.length && !explicit) throw new Error('Usage: npm run dev -- --env-file <path>');
const switches = explicit ? ['--env-file=' + resolve(explicit)] : [];

await run(process.execPath, [resolve(ROOT, 'scripts/build-go.mjs')]);
await run(npmCmd, ['--workspace', 'apps/desktop', 'run', 'build'], { shell: process.platform === 'win32' });

const vite = spawn(npmCmd, ['--workspace', 'apps/web', 'run', 'dev'], {
  cwd: ROOT,
  env: buildEnv(),
  stdio: 'inherit',
  shell: process.platform === 'win32',
});

let electron;
let stopping = false;
const shutdown = async () => {
  if (stopping) return;
  stopping = true;
  await Promise.allSettled([stopChildTree(electron), stopChildTree(vite)]);
};

process.once('SIGINT', () => void shutdown().finally(() => process.exit(0)));
process.once('SIGTERM', () => void shutdown().finally(() => process.exit(0)));

try {
  const devUrl = 'http://127.0.0.1:5173';
  await waitForVite(devUrl);
  const electronEnv = buildEnv({ LECTURE_LENS_DEV_URL: devUrl });
  delete electronEnv.ELECTRON_RUN_AS_NODE;
  electron = spawn(electronBin, [resolve(ROOT, 'apps/desktop'), ...switches], {
    cwd: ROOT,
    env: electronEnv,
    stdio: 'inherit',
    shell: false,
  });
  await new Promise((resolveExit, rejectExit) => {
    electron.once('error', rejectExit);
    electron.once('exit', (code, signal) => {
      if (code === 0 || stopping) {
        resolveExit();
        return;
      }
      const status = code === null ? signal : process.platform === 'win32' ? `0x${(code >>> 0).toString(16)}` : code;
      rejectExit(new Error(`Electron exited with ${status ?? 'unknown status'}`));
    });
  });
} finally {
  await shutdown();
}
