// Exercise real process loss with a loopback provider and a throwaway workspace.
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { once } from 'node:events';
import { mkdtemp, rm } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { setTimeout as delay } from 'node:timers/promises';
import { goCoreBinaryPath, PY_WORKER_DIR } from './lib.mjs';
import { readEvents } from './smoke-streams.mjs';
import { exerciseLoad, streamFixture } from './stress-backend.mjs';

const calls = [];
let candidate = false;
let child, base;
const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-recovery-'));
const token = randomUUID();
const provider = createServer(async (req, res) => {
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  const { messages, stream } = JSON.parse(Buffer.concat(chunks).toString());
  if (stream) {
    calls.push('Catchup');
    return streamFixture(messages, res);
  }
  const name = messages[0].content.includes("Replay the student's task") ? 'Replay' : messages[0].content.split('.')[0];
  calls.push(name);
  if (name === 'Author' && calls.length === 3) return; // interrupted during an outstanding charge
  const replies = {
    Planner: { focus_topics: ['algebra'] },
    Retriever: { queries: ['vectors'] },
    Author: { question: { prompt_en: 'Calculate 2+2', glossary_hints: ['sum = 和'] },
      rubric: { answer_summary: '4', steps_bilingual: ['Add the terms 两项相加'] } },
    Verifier: { passed: true },
    Coach: { days: ['Review vectors'], cheat_sheet: 'Vector = magnitude and direction' },
  };
  const content = name === 'Replay' ? (candidate ? '5' : '4') : JSON.stringify(replies[name]);
  res.end(JSON.stringify({ choices: [{ message: { content } }], usage: { prompt_tokens: 100, prompt_cache_hit_tokens: 33, completion_tokens: 15 } }));
});
async function start(withWorker = false) {
  const python = join(PY_WORKER_DIR, '.venv', process.platform === 'win32' ? 'Scripts/python.exe' : 'bin/python');
  const args = withWorker ? ['-worker-dir', PY_WORKER_DIR, '-worker-python', python] : ['-no-worker'];
  child = spawn(goCoreBinaryPath(), [...args, '-data-dir', dir], {
    windowsHide: true, stdio: ['ignore', 'pipe', 'inherit'],
    env: { ...process.env, LECTURE_LENS_TOKEN: token, DEEPSEEK_BASE_URL: 'http://127.0.0.1:' + provider.address().port },
  });
  const lines = createInterface({ input: child.stdout });
  const [ready] = await once(lines, 'line', { signal: AbortSignal.timeout(15000) });
  base = 'http://127.0.0.1:' + JSON.parse(ready).port + '/api/v1/';
}
async function kill() {
  if (!child || child.exitCode !== null || child.signalCode !== null) return;
  const done = once(child, 'exit');
  child.kill('SIGKILL');
  await done;
}
function request(path, input, headers = {}) {
  return fetch(base + path, { method: input ? 'POST' : 'GET', redirect: 'error',
    headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json', ...headers },
    signal: AbortSignal.timeout(20_000), body: JSON.stringify(input) });
}
async function api(path, input) {
  const response = await request(path, input);
  assert(response.ok, path + ' HTTP ' + response.status);
  return response.json();
}
async function watch(id, status, after = 0) {
  const events = await readEvents(await request('workflows/' + id + '/stream', undefined,
    after ? { 'Last-Event-ID': String(after) } : {}));
  assert.equal(events[0].name, 'meta');
  assert.equal(events[0].data.run_id, id);
  const last = events.at(-1);
  assert.equal(last.name, status);
  assert.equal(last.data.status, status);
  assert.equal(last.data.run_id, id);
  assert.deepEqual(events.slice(1, -1), last.data.steps.filter(step => step.id > after)
    .map(step => ({ name: 'step', id: String(step.id), data: step })));
  return last.data;
}
async function until(test) {
  for (let tries = 0; tries < 200; tries++) {
    if (await test()) return;
    await delay(50);
  }
  assert.fail('timeout waiting for ' + test + ', calls ' + calls);
}
try {
  provider.listen(0, '127.0.0.1');
  await once(provider, 'listening');
  await start();
  const configure = () => api('secrets/sync', { deepseek: 'sk-loopback-fixture' });
  await configure();
  const course = await api('courses', { code: 'MA101', title: 'Math' });
  const run = await api('workflows/exam-sprint', { course_id: course.id, question_count: 1, days: 1 });
  const path = 'workflows/' + run.run_id;
  const waiting = await watch(run.run_id, 'waiting_approval');
  assert.deepEqual(waiting.steps.map(step => step.step), ['planner']);
  await api(path + '/approve', { focus_topics: ['vectors'], question_types: { calculation: 1 } });
  await until(() => calls.includes('Author'));
  await kill();
  await start(true);
  await until(async () => (await api("system/status")).worker.state === "ready");
  await configure();
  await delay(300);
  const paused = await watch(run.run_id, 'paused_recovered', waiting.steps[0].id);
  assert.deepEqual(paused.steps.map(s => s.step), ['planner', 'retriever']);
  assert.deepEqual(calls, ['Planner', 'Retriever', 'Author']);
  await api(path + '/resume', {});
  const result = await watch(run.run_id, 'completed', paused.steps.at(-1).id);
  assert.deepEqual(result, await api(path));
  assert.equal(result.llm_calls, 6);
  assert.deepEqual(calls, ['Planner', 'Retriever', 'Author', 'Author', 'Verifier', 'Coach']);
  assert.deepEqual(result.approval.focus_topics, ['vectors']);
  assert(result.exam_id);
  assert.equal(result.steps.find(s => s.step === 'verifier').output.codeact, 'passed');
  const blocked = await api('workflows/exam-sprint', { course_id: course.id, max_llm_calls: 0 });
  const exhausted = await watch(blocked.run_id, 'budget_exhausted');
  assert.equal(exhausted.llm_calls, 0);
  assert.equal(exhausted.cost_usd, 0);
  assert.deepEqual(exhausted.steps, []);
  assert.equal(calls.length, 6);
  const dashboard = await api('courses/' + course.id + '/exam/dashboard');
  assert.deepEqual(dashboard.mock_exams.map(item => item.id), [result.exam_id]);
  assert.equal(dashboard.mock_exams[0].questions[0].prompt_en, 'Calculate 2+2');
  console.log('PASS: HITL, Last-Event-ID replay, budget stop and exactly one published exam');
  await api('evals/golden', { course_id: course.id, input_context: 'Calculate 2+2', expected_scalar_or_rubric: 4 });
  const runEval = () => api('evals/run', { mode: 'golden', skill_id: course.skill_id });
  const a = await runEval();
  candidate = true;
  const b = await runEval();
  const diff = await api('evals/compare?run_a=' + a.id + '&run_b=' + b.id);
  assert.equal(diff.changes[0].change, 'pass -> fail');
  assert.equal(diff.run_a.trajectory_scores.cache_hit_ratio, 0.33);
  const trace = await api('agent/traces/' + a.provenance.trace_run_id);
  assert.equal(trace.calls[0].cache_hit_ratio, 0.33);
  const otel = await api('evals/runs/' + b.id + '/otel');
  assert.match(otel.resourceSpans[0].scopeSpans[0].spans[0].traceId, /^[0-9a-f]{32}$/);
  console.log('PASS: Python CodeAct, scalar regression, cache telemetry and OTLP export');
  if (process.argv.includes('--stress')) {
    await exerciseLoad({ api, request, watch, calls });
  }
  await api('system/shutdown', {});
  await once(child, 'exit', { signal: AbortSignal.timeout(15000) });
  console.log('PASS: SIGKILL, paused_recovered, explicit resume, preserved approval and charges');
} finally {
  await kill();
  provider.closeAllConnections();
  provider.close();
  await rm(dir, { recursive: true, force: true, maxRetries: 3 });
}
