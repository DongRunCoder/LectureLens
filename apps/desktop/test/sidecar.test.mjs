import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';
import { setTimeout as delay } from 'node:timers/promises';

const require = createRequire(import.meta.url);
const { SidecarManager } = require('../dist/sidecar.js');

const ROOT = resolve(fileURLToPath(new URL('../../..', import.meta.url)));
const CORE_BIN = join(ROOT, '.tools', 'bin', process.platform === 'win32' ? 'lecture-lens-core.exe' : 'lecture-lens-core');

test('SidecarManager boots Go Core, enforces auth, syncs secrets, and exits cleanly', async () => {
  const profile = mkdtempSync(join(tmpdir(), 'lecture-lens-sidecar-'));
  const dataDir = join(profile, 'data');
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
    assert.equal(body.version, require('../../../package.json').version);
    assert.equal(body.features.streaming_llm, true);
    assert.equal(body.features.circuit_breaker, true);
    assert.ok(body.routes_health.some(route => route.provider === 'deepseek'));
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
    rmSync(profile, { recursive: true, force: true });
  }
});

test('Core crash waiters receive the replacement after preparation and lose the old credentials', { timeout: 35_000 }, async () => {
  const profile = mkdtempSync(join(tmpdir(), 'lecture-lens-core-reconnect-'));
  let releaseReplacement;
  const prepareReplacement = new Promise(resolve => { releaseReplacement = resolve; });
  let enteredReplacement;
  const replacing = new Promise(resolve => { enteredReplacement = resolve; });
  let lostConnection;
  const disconnected = new Promise(resolve => { lostConnection = resolve; });
  let setups = 0;
  const manager = new SidecarManager({
    binaryPath: CORE_BIN,
    dataDir: join(profile, 'data'),
    disableWorker: true,
    autoRestart: true,
    startupTimeoutMs: 15_000,
    onReady: async () => {
      if (++setups === 2) {
        enteredReplacement();
        await prepareReplacement;
      }
    },
    onConnectionChange: endpoint => {
      if (!endpoint) lostConnection();
    },
  });
  try {
    const first = await manager.start();
    process.kill(first.pid, 'SIGKILL');
    await disconnected;
    let published = false;
    const waiting = manager.waitForEndpoint().then(endpoint => {
      published = true;
      return endpoint;
    });
    // Report a premature rejection at the final await without an unhandled rejection.
    void waiting.catch(() => {});
    await replacing;
    assert.equal(published, false);
    releaseReplacement();
    const second = await waiting;
    assert.notEqual(second.token, first.token);
    const unauthorized = await fetch(second.baseUrl + '/api/v1/system/status', {
      headers: { Authorization: 'Bearer ' + first.token },
    });
    assert.equal(unauthorized.status, 401);
  } finally {
    releaseReplacement();
    await manager.stop();
    rmSync(profile, { recursive: true, force: true });
  }
});

test('intentional stop aborts readiness preparation and never publishes its endpoint', { timeout: 25_000 }, async () => {
  const profile = mkdtempSync(join(tmpdir(), 'lecture-lens-core-stop-'));
  let enter;
  const entered = new Promise(resolve => { enter = resolve; });
  let release;
  const cleanupGate = new Promise(resolve => { release = resolve; });
  const updates = [];
  const manager = new SidecarManager({
    binaryPath: CORE_BIN,
    dataDir: join(profile, 'data'),
    disableWorker: true,
    autoRestart: true,
    onReady: async (_endpoint, signal) => {
      enter(signal);
      await cleanupGate;
    },
    onConnectionChange: endpoint => updates.push(endpoint),
  });
  try {
    const starting = manager.start();
    void starting.catch(() => {});
    const signal = await entered;
    const stopped = manager.stop();
    assert.ok(signal instanceof AbortSignal && signal.aborted, 'stopping cancels old setup immediately');
    await stopped;
    await assert.rejects(starting);
    await delay(650);
    assert.deepEqual(updates, []);
    assert.throws(() => manager.getEndpoint());
  } finally {
    release();
    await manager.stop();
    rmSync(profile, { recursive: true, force: true });
  }
});

test('three failed Core health checks retire the endpoint and reconnect a new process', { timeout: 35_000 }, async t => {
  const profile = mkdtempSync(join(tmpdir(), 'lecture-lens-core-liveness-'));
  let disconnect;
  const disconnected = new Promise(resolve => { disconnect = resolve; });
  let endpoint;
  let failedChecks = 0;
  const realFetch = globalThis.fetch;
  t.mock.method(globalThis, 'fetch', async (input, options) => {
    if (endpoint && input === endpoint.baseUrl + '/healthz') {
      failedChecks++;
      return new Response(null, { status: 503 });
    }
    return realFetch(input, options);
  });
  const manager = new SidecarManager({
    binaryPath: CORE_BIN,
    dataDir: join(profile, 'data'),
    disableWorker: true,
    autoRestart: true,
    onConnectionChange: value => {
      if (!value) disconnect();
    },
  });
  try {
    const first = await manager.start();
    endpoint = first;
    await disconnected;
    assert.equal(failedChecks, 3);
    endpoint = undefined;
    assert.throws(() => manager.getEndpoint());
    const second = await manager.waitForEndpoint();
    assert.notEqual(second.token, first.token);
    assert.ok((await fetch(second.baseUrl + '/healthz')).ok);
  } finally {
    await manager.stop();
    rmSync(profile, { recursive: true, force: true });
  }
});
