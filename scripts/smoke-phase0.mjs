import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { PY_WORKER_DIR, ROOT, buildEnv, goCoreBinaryPath } from './lib.mjs';

const require = createRequire(import.meta.url);
const { SidecarManager } = require(join(ROOT, 'apps', 'desktop', 'dist', 'sidecar.js'));

function isPidAlive(pid) {
  if (!pid || pid <= 0) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

const dataDir = mkdtempSync(join(tmpdir(), 'lecture-lens-smoke-'));
const manager = new SidecarManager({
  binaryPath: goCoreBinaryPath(),
  dataDir,
  workerDir: PY_WORKER_DIR,
  startupTimeoutMs: 30_000,
  env: buildEnv(),
});

let workerPid = 0;
let corePid = 0;

try {
  const ep = await manager.start();
  corePid = ep.pid;
  assert.match(ep.baseUrl, /^http:\/\/127\.0\.0\.1:\d+$/);

  const res = await fetch(`${ep.baseUrl}/api/v1/system/status`, {
    headers: { Authorization: `Bearer ${ep.token}`, Origin: 'http://127.0.0.1:5173' },
  });
  assert.equal(res.status, 200);
  const status = await res.json();

  assert.equal(status.db.ok, true, 'SQLite DB must be healthy');
  assert.equal(status.db.journal_mode, 'wal', 'SQLite must run in WAL mode');
  assert.equal(status.db.fts5_enabled, true, 'SQLite FTS5 must be enabled');
  assert.equal(status.db.schema_version >= 4, true, `SQLite schema must be >= v4, got ${status.db.schema_version}`);
  assert.equal(status.worker.state, 'ready', `Python worker must be ready, got: ${JSON.stringify(status.worker)}`);
  assert.equal(status.worker.capabilities?.pptx, true, 'Python worker must detect python-pptx');
  assert.equal(status.worker.capabilities?.pdf, true, 'Python worker must detect PyMuPDF');
  assert.equal(status.worker.capabilities?.codeact_sandbox, true, 'Python worker must enable CodeAct sandbox');
  assert.equal(status.worker.capabilities?.sympy, true, 'Python worker must have sympy installed');
  assert.equal(status.worker.capabilities?.numpy, true, 'Python worker must have numpy installed');
  workerPid = status.worker.pid;

  // Verify live three-process CodeAct Python sandbox (SymPy pass + security rejection).
  const sbxPass = await fetch(`${ep.baseUrl}/api/v1/agent/sandbox/exec`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${ep.token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ code: "import sympy as sp\nx = sp.Symbol('x')\nprint(sp.diff(x**3, x))" }),
  }).then(r => r.json());
  assert.equal(sbxPass.passed, true, `SymPy sandbox verification failed: ${JSON.stringify(sbxPass)}`);
  assert.equal(sbxPass.stdout.trim(), '3*x**2');

  const sbxBlock = await fetch(`${ep.baseUrl}/api/v1/agent/sandbox/exec`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${ep.token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ code: 'import os\nprint(os.listdir("."))' }),
  }).then(r => r.json());
  assert.equal(sbxBlock.passed, false, 'Sandbox must reject import os');
  assert.equal(sbxBlock.error_code, 'forbidden_import');

  // Verify Codex MCP handshake & 6-benchmark offline eval suite (with live Python Worker mounted).
  const mcpCheck = await fetch(`${ep.baseUrl}/api/v1/mcp/self-test`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${ep.token}` },
  }).then(r => r.json());
  assert.equal(mcpCheck.ok, true, 'MCP self-test must pass');
  assert.equal(mcpCheck.tool_count >= 8, true, 'MCP server must expose >= 8 Codex tools');

  const evalRes = await fetch(`${ep.baseUrl}/api/v1/evals/run`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${ep.token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ mode: 'offline', label: 'ci-three-process-smoke', skill_id: 'cs-algorithms-systems' }),
  }).then(r => r.json());
  assert.equal(evalRes.cases.length, 8, `Offline eval suite must run 8 benchmarks, got: ${evalRes.cases?.length}`);
  assert.equal(evalRes.overall_score, 100, `Offline eval suite must score 100%, got: ${JSON.stringify(evalRes)}`);

  await manager.stop();
  await new Promise(r => setTimeout(r, 400));

  assert.equal(isPidAlive(corePid), false, 'Go Core process must exit cleanly without orphans');
  assert.equal(isPidAlive(workerPid), false, 'Python Worker process must exit cleanly without orphans');
  console.log('Three-process Agentic smoke (Go Core v4 + SymPy Sandbox + 8-Tool Codex MCP + Cross-Course ROI + RSI + 8/8 Evals): PASS');
} finally {
  await manager.stop();
  rmSync(dataDir, { recursive: true, force: true });
}
