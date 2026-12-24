import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { PY_WORKER_DIR, ROOT, buildEnv, goCoreBinaryPath, run } from './lib.mjs';
import { catchupProvider, checkStreams } from './smoke-streams.mjs';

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

const profile = mkdtempSync(join(tmpdir(), 'lecture-lens-smoke-'));
const dataDir = join(profile, 'data');
const provider = await catchupProvider();
const manager = new SidecarManager({
  binaryPath: goCoreBinaryPath(),
  dataDir,
  workerDir: PY_WORKER_DIR,
  startupTimeoutMs: 30_000,
  autoRestart: true,
  env: buildEnv({ DEEPSEEK_BASE_URL: provider.baseUrl }),
});

let workerPid = 0;
let corePid = 0;

async function waitUntil(read, description) {
  const deadline = Date.now() + 25_000;
  let lastError;
  while (Date.now() < deadline) {
    try {
      const result = await read();
      if (result) return result;
    } catch (err) {
      lastError = err;
    }
    await delay(100);
  }
  throw new Error(`Timed out waiting for ${description}`, { cause: lastError });
}

const readStatus = async ep => {
  const res = await fetch(`${ep.baseUrl}/api/v1/system/status`, {
    signal: AbortSignal.timeout(2500),
    headers: { Authorization: `Bearer ${ep.token}`, Origin: 'http://127.0.0.1:5173' },
  });
  assert.equal(res.status, 200);
  return res.json();
};

try {
  const ep = await manager.start();
  corePid = ep.pid;
  assert.match(ep.baseUrl, /^http:\/\/127\.0\.0\.1:\d+$/);

  const waitWorker = async (endpoint, previousPid) => waitUntil(async () => {
    const status = await readStatus(endpoint);
    return status.worker.state === 'ready' && status.worker.pid !== previousPid ? status : null;
  }, 'Python Worker readiness');
  const status = await waitWorker(ep, 0);

  assert.equal(status.db.ok, true, 'SQLite DB must be healthy');
  assert.equal(status.db.journal_mode, 'wal', 'SQLite must run in WAL mode');
  assert.equal(status.db.fts5_enabled, true, 'SQLite FTS5 must be enabled');
  assert.equal(status.db.schema_version, 30);
  assert.equal(status.version, require(join(ROOT, 'package.json')).version);
  assert.equal(status.worker.version, status.version, 'Worker banner must match the Core build');
  for (const feature of ['streaming_llm', 'deepgram_live', 'circuit_breaker', 'local_ollama',
    'auto_rag', 'reranker', 'durable_workflow', 'model_manager', 'context_engineering', 'golden_eval', 'otel_export']) {
    assert.equal(status.features[feature], true, feature);
  }
  assert(Array.isArray(status.routes_health) && Array.isArray(status.local_llm.models));
  assert.equal(status.onboarding_needed, true);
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

  // Verify the Codex MCP handshake and eight offline benchmarks with the Python Worker running.
  const mcpCheck = await fetch(`${ep.baseUrl}/api/v1/mcp/self-test`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${ep.token}` },
  }).then(r => r.json());
  assert.equal(mcpCheck.ok, true, 'MCP self-test must pass');
  assert.equal(mcpCheck.initialize.serverInfo.version, status.version, 'MCP stdio release mismatch');
  assert.equal(mcpCheck.tool_count >= 8, true, 'MCP server must expose >= 8 Codex tools');

  const evalRes = await fetch(`${ep.baseUrl}/api/v1/evals/run`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${ep.token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ mode: 'offline', label: 'ci-three-process-smoke', skill_id: 'cs-algorithms-systems' }),
  }).then(r => r.json());
  assert.equal(evalRes.cases.length, 8, `Offline eval suite must run 8 benchmarks, got: ${evalRes.cases?.length}`);
  assert.equal(evalRes.overall_score, 100, `Offline eval suite must score 100%, got: ${JSON.stringify(evalRes)}`);

  const workflowEval = await fetch(`${ep.baseUrl}/api/v1/evals/run`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${ep.token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ mode: 'workflow', label: 'ci-business-workflow', skill_id: 'cs-algorithms-systems' }),
    signal: AbortSignal.timeout(60000),
  }).then(r => r.json());
  assert.equal(workflowEval.overall_score, 100, `Business workflows must pass, got: ${JSON.stringify(workflowEval)}`);
  assert.deepEqual(workflowEval.cases.map(result => result.id),
    ['business-repair', 'business-rag', 'business-tutor', 'business-grading']);
  assert.match(workflowEval.cases[3].detail, /CodeAct 确认/);

  const profileCourses = await fetch(`${ep.baseUrl}/api/v1/courses`, {
    headers: { Authorization: `Bearer ${ep.token}` },
  }).then(r => r.json());
  assert.deepEqual(profileCourses.courses, [], 'Business fixture records must remain outside the desktop profile');

  const post = async (path, body, expectedStatus = 200) => {
    const response = await fetch(`${ep.baseUrl}${path}`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${ep.token}`, 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(12_000),
    });
    const result = await response.json();
    assert.equal(response.status, expectedStatus, JSON.stringify(result));
    return result;
  };
  const handshake = await post('/mcp', { jsonrpc: '2.0', id: 1, method: 'initialize', params: {} });
  assert.deepEqual(handshake.result.serverInfo, mcpCheck.initialize.serverInfo);
  const mathCourse = await post('/api/v1/courses', {
    code: 'MATH-SMOKE', title: 'Isolated CodeAct fixture', skill_id: 'math-proof-calculus',
  }, 201);
  const mathPath = `/api/v1/courses/${mathCourse.id}/agent`;
  const checkedAnswer = await post(`${mathPath}/ask`, { question: '求 x² 在 x=3 时的导数' });
  assert.equal(checkedAnswer.generated_ai, false);
  assert.match(checkedAnswer.answer_zh, /^CodeAct 验算结果：6。/);
  const tutorMath = await post(`/api/v1/courses/${mathCourse.id}/tutor/sessions`, { topic: '单变量多项式求导' }, 201);
  const tutorReveal = await post(`/api/v1/tutor/sessions/${tutorMath.id}/messages`, {
    message: '求 x² 在 x=3 时的导数', request_reveal: true,
  });
  assert.equal(tutorReveal.generated_ai, false);
  assert.equal(tutorReveal.reply_message.content, 'CodeAct 验算结果：6。');
  const tutorUnsupported = await post(`/api/v1/tutor/sessions/${tutorMath.id}/messages`, {
    message: '计算 sin(x) 的积分', request_reveal: true,
  });
  assert.match(tutorUnsupported.reply_message.content, /^这道题暂未能独立验算/);
  const undefinedAnswer = await post(`${mathPath}/ask`, { question: 'Calculate 1/0' });
  assert.match(undefinedAnswer.answer_zh, /^当前未能完成/);
  const rejected = await post(`${mathPath}/verify-question`, {
    prompt: 'Calculate 2+2', reference_answer: '5', verify_python: "print('Hello')",
  });
  assert.equal(rejected.sandbox.passed, true);
  assert.equal(rejected.verified, false, 'Unrelated script success cannot verify a wrong reference');
  const accepted = await post(`${mathPath}/verify-question`, {
    prompt: 'Calculate 2+2', reference_answer: '4',
  });
  assert.equal(accepted.verified, true, 'Independent arithmetic must confirm a correct reference');
  const restrictedDomain = await post(`${mathPath}/verify-answer`, {
    student_expr: 'x/x', expected_expr: '1',
  });
  assert.equal(restrictedDomain.equivalent, false, 'Symbolic comparison must preserve domain restrictions');
  assert.equal(restrictedDomain.method, 'unavailable');
  console.log('Math Skill checks with the live Python Worker: PASS');
  await checkStreams(ep, post, mathCourse.id, provider);

  const originalWorkerPid = workerPid;
  process.kill(originalWorkerPid, 'SIGKILL');
  workerPid = (await waitWorker(ep, originalWorkerPid)).worker.pid;
  const workerCheck = await fetch(`${ep.baseUrl}/api/v1/agent/sandbox/exec`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${ep.token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ code: 'print(23 * 7)' }),
  }).then(r => r.json());
  assert.equal(workerCheck.stdout.trim(), '161', 'Python tasks must work after restart');
  const workerBeforeCoreExit = workerPid;
  process.kill(corePid, 'SIGKILL');
  const recovered = await waitUntil(() => {
    const next = manager.getEndpoint();
    return next.token !== ep.token ? next : null;
  }, 'Go Core readiness with a new endpoint');
  corePid = recovered.pid;
  workerPid = (await waitWorker(recovered, workerBeforeCoreExit)).worker.pid;
  await waitUntil(() => !isPidAlive(workerBeforeCoreExit), 'the old Python Worker to exit');

  await manager.stop();
  await delay(700);

  assert.equal(isPidAlive(corePid), false, 'Go Core process must exit cleanly without orphans');
  assert.equal(isPidAlive(workerPid), false, 'Python Worker process must exit cleanly without orphans');
  assert.throws(() => manager.getEndpoint(), 'Intentional stop must not restart Go Core');
  const { runDataBackup } = require(join(ROOT, 'apps', 'desktop', 'dist', 'dataBackup.js'));
  const archive = join(profile, '课程备份.zip');
  const backup = await runDataBackup(goCoreBinaryPath(), dataDir, 'backup', archive);
  assert.ok(backup.estimatedBytes > 0);
  mkdirSync(join(dataDir, 'models'), { recursive: true });
  const model = join(dataDir, 'models', 'fixture.bin');
  writeFileSync(model, 'local model');
  const restore = await runDataBackup(goCoreBinaryPath(), dataDir, 'restore', archive);
  assert.ok(restore.modelsPreserved && restore.modelFiles >= 1);
  assert.equal(readFileSync(model, 'utf8'), 'local model');
  await runDataBackup(goCoreBinaryPath(), dataDir, 'restore', restore.previousPath);
  assert.equal(readFileSync(model, 'utf8'), 'local model');
  console.log('Backup, restore and reversal with local model preservation: PASS');
  console.log('Three-process smoke (SQLite, Python Sandbox, MCP, offline/business evals, Go Core and Python Worker restart): PASS');
} finally {
  provider.close();
  await manager.stop();
  rmSync(profile, { recursive: true, force: true, maxRetries: 3 });
}

// A second isolated profile lets the workflow test control the exact crash
// point and inspect persisted state before any explicit resume.
await run(process.execPath, ['scripts/test-sprint-recovery.mjs']);
