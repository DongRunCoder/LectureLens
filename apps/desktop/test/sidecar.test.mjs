import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { SidecarManager } = require('../dist/sidecar.js');

const ROOT = resolve(fileURLToPath(new URL('../../..', import.meta.url)));
const CORE_BIN = join(ROOT, '.tools', 'bin', process.platform === 'win32' ? 'lecture-lens-core.exe' : 'lecture-lens-core');

test('SidecarManager boots Go Core, enforces auth, syncs secrets, and exits cleanly', async () => {
  const dataDir = mkdtempSync(join(tmpdir(), 'lecture-lens-sidecar-'));
  const manager = new SidecarManager({
    binaryPath: CORE_BIN,
    dataDir,
    disableWorker: true,
    startupTimeoutMs: 15_000,
  });

  try {
    const ep = await manager.start();
    assert.match(ep.baseUrl, /^http:\/\/127\.0\.0\.1:\d+$/);
    assert.ok(ep.token.length >= 64);

    // Unauthenticated request must fail with 401.
    const unauth = await fetch(`${ep.baseUrl}/api/v1/system/status`);
    assert.equal(unauth.status, 401);

    // Untrusted origin must fail with 403.
    const badOrigin = await fetch(`${ep.baseUrl}/api/v1/system/status`, {
      headers: { Authorization: `Bearer ${ep.token}`, Origin: 'https://evil.example' },
    });
    assert.equal(badOrigin.status, 403);

    // Sync secret and verify it never leaks in status response.
    const fakeKey = 'sk-test-never-leak-12345';
    await manager.syncSecrets({ deepseek: fakeKey });

    const okRes = await fetch(`${ep.baseUrl}/api/v1/system/status`, {
      headers: { Authorization: `Bearer ${ep.token}` },
    });
    assert.equal(okRes.status, 200);
    const rawText = await okRes.text();
    assert.equal(rawText.includes(fakeKey), false);
    const body = JSON.parse(rawText);
    assert.equal(body.db.ok, true);
    assert.equal(body.db.journal_mode, 'wal');
    assert.equal(body.db.fts5_enabled, true);
    assert.equal(body.providers.deepseek, true);
    assert.equal(body.providers.vision, false);

    await manager.stop();
    // Verify server is unreachable after shutdown.
    await assert.rejects(() => fetch(`${ep.baseUrl}/healthz`, { signal: AbortSignal.timeout(1000) }));
  } finally {
    await manager.stop();
    rmSync(dataDir, { recursive: true, force: true });
  }
});
