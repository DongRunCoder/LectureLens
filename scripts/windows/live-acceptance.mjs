import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { readFile, realpath } from 'node:fs/promises';
import { join } from 'node:path';

const topic = 'Quadratic curvature';
const sourceQuestionID = 'package-live-curvature';
const coursePath = id => '/api/v1/courses/' + encodeURIComponent(id);
const paperPath = id => '/api/v1/mock-exams/' + encodeURIComponent(id);
const judgeCases = ['business-grading', 'business-rag', 'business-repair', 'business-tutor'];
const siliconFlowFlashModel = /^deepseek-ai\/DeepSeek-V4\.1-Flash(?:-20\d{2}(?:-?\d{2}){2})?$/i;

export async function readSiliconFlowKey(root) {
  const key = (process.env.SILICONFLOW_API_KEY ||
    await readFile(join(root, '.tools', 'siliconflow-api-key.local'), 'utf8').catch(error => {
      if (error.code !== 'ENOENT') throw error;
      throw new Error('Set SILICONFLOW_API_KEY or use the ignored .tools/siliconflow-api-key.local file for live acceptance.');
    })).trim();
  assert.ok(key.length > 0 && !/\s/.test(key), 'Expected one nonempty SiliconFlow key.');
  return key;
}

function errorCode(body) {
  const code = body?.error?.code;
  return typeof code === 'string' && /^[a-z_]+$/.test(code) ? ' (' + code + ')' : '';
}

export async function rendererRequest(window, path, body, timeout = 8000) {
  const result = await window.evaluate('(async () => {' +
    ' const ep = await window.lectureLens.getCoreEndpoint();' +
    ' const body = ' + JSON.stringify(body ?? null) + ';' +
    ' const response = await fetch(ep.baseUrl + ' + JSON.stringify(path) + ', {' +
    ' method: body === null ? "GET" : "POST", redirect: "error",' +
    ' headers: { Authorization: "Bearer " + ep.token, "Content-Type": "application/json" },' +
    ' body: body === null ? undefined : JSON.stringify(body) });' +
    ' return { status: response.status, body: await response.json() };' +
    '})()', timeout);
  assert.equal(result.status, 200, path + ' returned HTTP ' + result.status + errorCode(result.body));
  return result.body;
}

export async function seedLivePaper({ fixture, profile, install, cwd, env, courseID }) {
  const root = await realpath(fixture);
  const database = await realpath(join(profile, 'data', 'lecture-lens.db'));
  assert.equal(database.toLowerCase(), join(root, 'profile', 'data', 'lecture-lens.db').toLowerCase(),
    'Only seed the disposable installed-app profile.');
  const examID = randomUUID();
  const question = {
    id: sourceQuestionID, question_no: 'Q1', question_type: 'calculation', topic_tags: [topic],
    difficulty: 'easy', source_refs: [],
    prompt_en: 'For f(x) = x^2/4, calculate the constant second derivative. Give only the final dimensionless number.',
    prompt_zh: '求 f(x) = x²/4 的常数二阶导数，只填写最终数值。',
  };
  const rubric = {
    question_id: sourceQuestionID, answer_summary: '0.5',
    steps_bilingual: ['Differentiate twice / 求两次导数。'],
  };
  // Exercise real submit routes against a known scalar rubric. The public mock
  // generator has no authored-fixture API and its outputs are model-dependent.
  const seed = [
    'import json, sqlite3, sys',
    'payload = json.load(sys.stdin.buffer)',
    'db = sqlite3.connect(sys.argv[1])',
    'with db:',
    '    db.execute("PRAGMA foreign_keys=ON")',
    '    db.execute("INSERT INTO mock_exams (id, course_id, title, questions_json, rubric_json, created_at) VALUES (?, ?, ?, ?, ?, ?)", payload)',
    'db.close()',
  ].join('\n');
  const input = JSON.stringify([examID, courseID, 'Installed SiliconFlow grading fixture',
    JSON.stringify([question]), JSON.stringify([rubric]), new Date().toISOString()]);
  execFileSync(join(install, 'resources', 'python', 'python.exe'), ['-I', '-B', '-c', seed, database], {
    cwd, env, input, windowsHide: true, timeout: 15_000,
  });
  return { courseID, examID };
}

async function configureSiliconFlow(window, key) {
  const endpoint = await window.evaluate('window.lectureLens.getCoreEndpoint()');
  const address = new URL(endpoint.baseUrl);
  assert.equal(address.protocol, 'http:');
  assert.equal(address.hostname, '127.0.0.1');
  assert.ok(address.port && address.pathname === '/' && !address.username && !address.password &&
    !address.search && !address.hash, 'Unexpected Core endpoint.');
  assert.ok(/^[0-9a-f]{64}$/i.test(endpoint.token), 'Missing installed Core session token.');
  // Keep the provider credential in Node and Core memory, outside debugger input
  // and persistent settings. The isolated profile is disposable after restart.
  const response = await fetch(new URL('/api/v1/secrets/sync', address), {
    method: 'POST', redirect: 'error', signal: AbortSignal.timeout(5000),
    headers: { Authorization: 'Bearer ' + endpoint.token, 'Content-Type': 'application/json' },
    body: JSON.stringify({ siliconflow: key }),
  });
  assert.equal(response.status, 200, 'Could not configure the isolated Core vault.');
  const { providers } = await response.json();
  assert.deepEqual(providers.chat_chain, ['siliconflow']);
}

function requireMastery(heatmap, attempts, wrongCount) {
  const mastery = heatmap.topics.find(item => item.topic === topic);
  assert.ok(mastery, 'Missing mastery row for the fixture topic.');
  assert.equal(mastery.attempts, attempts);
  assert.equal(mastery.wrong_count, wrongCount);
  assert.ok(Number.isFinite(Date.parse(mastery.next_review_at)), 'Missing FSRS review date.');
}

async function grade(window, fixture, questionID, answer, status, ordinal, wrongCount) {
  const result = await rendererRequest(window, paperPath(fixture.examID) + '/submit', {
    course_id: fixture.courseID, question_id: questionID, user_answer: answer, grading_mode: 'ai',
  }, 150_000);
  const attempt = result.attempt;
  assert.equal(attempt.question_id, questionID);
  assert.equal(attempt.mock_exam_id, fixture.examID);
  assert.equal(attempt.course_id, fixture.courseID);
  assert.equal(attempt.grading_mode, 'ai');
  assert.equal(attempt.codeact_status, status, 'Expected the installed Worker CodeAct verdict.');
  const matched = status === 'matched';
  assert.equal(attempt.outcome, matched ? 'mastered' : 'wrong');
  assert.ok(matched ? attempt.score >= 85 : attempt.score < 50, 'Cloud grade contradicted the expected score range.');
  assert.ok(attempt.ai_feedback.trim(), 'Missing live model feedback.');
  requireMastery(result.heatmap, ordinal, wrongCount);
  return attempt;
}

function variantAnswers(variant) {
  const correct = variant.rubric.answer_summary.trim();
  const scalar = '[+-]?(?:[0-9]+(?:\\.[0-9]*)?|\\.[0-9]+)(?:[eE][+-]?[0-9]{1,2})?';
  const parts = new RegExp('^(' + scalar + ')(?:\\s*/\\s*(' + scalar + '))?$').exec(correct);
  assert.ok(parts, 'The generated variant did not provide a single scalar or fraction rubric.');
  const value = Number(parts[1]) / (parts[2] === undefined ? 1 : Number(parts[2]));
  assert.ok(Number.isFinite(value) && Math.abs(value) <= 1e6, 'The generated scalar is outside the fixture range.');
  return [correct, String(value + 1)];
}

async function checkUsage(window, fixture) {
  const usage = await rendererRequest(window, '/api/v1/usage/summary?course_id=' + encodeURIComponent(fixture.courseID));
  const successes = usage.recent.filter(entry => entry.status === 'ok');
  const grades = successes.filter(entry => entry.feature_tag === 'exam_grade');
  const variants = successes.filter(entry => ['exam_variant', 'exam_variant_chat'].includes(entry.feature_tag));
  assert.ok(grades.length >= 4 && variants.length > 0, 'Expected provider usage for four grades and a generated variant.');
  for (const entry of [...grades, ...variants]) {
    assert.equal(entry.provider, 'siliconflow');
    assert.ok(siliconFlowFlashModel.test(entry.model), 'Expected the configured SiliconFlow DeepSeek V4.1 Flash model.');
    assert.ok(entry.prompt_tokens > 0 && entry.completion_tokens > 0 && entry.estimated_cost > 0 &&
      entry.currency === 'USD', 'Provider records must report positive token usage and estimated USD cost.');
  }
  return {
    requests: usage.all_time.requests, prompt: usage.all_time.prompt_tokens, completion: usage.all_time.completion_tokens,
    estimatedCost: usage.all_time.estimated_cost, models: [...new Set([...grades, ...variants].map(entry => entry.model))].sort(),
  };
}

export async function runLiveAcceptance(window, key, fixture) {
  await configureSiliconFlow(window, key);
  const dashboard = await rendererRequest(window, coursePath(fixture.courseID) + '/exam/dashboard');
  assert.ok(dashboard.mock_exams.some(paper => paper.id === fixture.examID && paper.attempts.length === 0),
    'Expected the authored scalar exam in the installed application.');
  const attempts = [];
  attempts.push(await grade(window, fixture, sourceQuestionID, '1/2', 'matched', 1, 0));
  attempts.push(await grade(window, fixture, sourceQuestionID, '3/4', 'mismatched', 2, 1));

  const variant = await rendererRequest(window, paperPath(fixture.examID) + '/variant', {
    course_id: fixture.courseID, question_id: sourceQuestionID,
    error_pattern: 'Keep the quadratic second-derivative exercise and change the coefficient. Ask for a single dimensionless scalar.',
  }, 180_000);
  assert.equal(variant.generated_ai, true, 'Expected an AI-generated variant.');
  assert.equal(variant.source_question_id, sourceQuestionID);
  assert.notEqual(variant.question.id, sourceQuestionID);
  assert.equal(variant.question.question_type, 'calculation');
  assert.equal(variant.rubric.question_id, variant.question.id);
  const [correct, wrong] = variantAnswers(variant);
  attempts.push(await grade(window, fixture, variant.question.id, correct, 'matched', 3, 1));
  attempts.push(await grade(window, fixture, variant.question.id, wrong, 'mismatched', 4, 2));
  const usage = await checkUsage(window, fixture);
  const gradeLabels = ['ordinary correct', 'ordinary wrong', 'variant correct', 'variant wrong'];
  for (const [index, attempt] of attempts.entries()) {
    console.log('Installed live grade, ' + gradeLabels[index] + ': ' + attempt.score + '/100, local CodeAct ' +
      attempt.codeact_status + '.');
  }
  console.log('Course provider usage: ' + usage.requests + ' requests, ' + usage.prompt + ' input tokens, ' +
    usage.completion + ' output tokens, model ' + usage.models.join(', ') +
    ', USD ' + usage.estimatedCost.toFixed(8) + ' estimated.');

  const label = 'Installed Windows live Judge ' + randomUUID();
  const judge = await rendererRequest(window, '/api/v1/evals/run', { mode: 'live_judge', label }, 390_000);
  assert.equal(judge.mode, 'live_judge');
  assert.equal(judge.suite_name, 'live_business_judge_v3');
  assert.deepEqual(judge.cases.map(item => item.id).sort(), judgeCases);
  const summary = judge.cases.map(item => ({
    id: item.id, passed: item.passed, score: item.score,
    detail: String(item.detail ?? '').replaceAll(key, '[redacted]').replace(/\bBearer\s+\S+|\bsk-[\w-]{8,}/gi, '[redacted]').slice(0, 270),
  }));
  assert.ok(judge.cases.every(item => item.passed && item.score >= 0.75),
    'Live Judge did not pass all four cases: ' + JSON.stringify(summary));
  assert.ok(judge.total_cost > 0, 'Expected positive live Judge usage.');
  const traces = await rendererRequest(window, '/api/v1/agent/traces?agent_type=eval_judge');
  const trace = traces.runs.find(item => item.input_summary.includes(label));
  assert.ok(trace?.status === 'ok' && trace.total_tokens > 0 && trace.estimated_cost > 0,
    'Expected the live Judge trace to record usage.');
  console.log('Installed live Judge passed 4/4, overall ' + judge.overall_score + '%, ' + trace.total_tokens +
    ' tokens, USD ' + judge.total_cost.toFixed(8) + ' estimated.');
  for (const item of judge.cases) {
    console.log('Judge ' + item.id + ': ' + (item.score * 100).toFixed(1) + '/100.');
  }
  return { attempts, usage, variantID: variant.question.id, judgeID: judge.id, judgeScore: judge.overall_score };
}

export async function verifyLivePersistence(window, fixture, previous) {
  const dashboard = await rendererRequest(window, coursePath(fixture.courseID) + '/exam/dashboard');
  const paper = dashboard.mock_exams.find(item => item.id === fixture.examID);
  assert.ok(paper?.variants.some(item => item.question.id === previous.variantID && item.rubric.question_id === previous.variantID));
  assert.equal(paper.attempts.length, previous.attempts.length);
  for (const attempt of previous.attempts) {
    const stored = paper.attempts.find(item => item.id === attempt.id);
    assert.ok(stored, 'Missing attempt after reopening the installed application.');
    assert.equal(stored.question_id, attempt.question_id);
    assert.equal(stored.codeact_status, attempt.codeact_status);
    assert.equal(stored.score, attempt.score);
  }
  requireMastery(dashboard.heatmap, 4, 2);
  assert.deepEqual(await checkUsage(window, fixture), previous.usage);
  const history = await rendererRequest(window, '/api/v1/evals/runs');
  const savedJudge = history.runs.find(item => item.id === previous.judgeID);
  assert.ok(savedJudge?.cases.every(item => item.passed), 'Missing live Judge case results after restart.');
  assert.equal(savedJudge.cases.length, 4);
  assert.equal(savedJudge.overall_score, previous.judgeScore);
}
