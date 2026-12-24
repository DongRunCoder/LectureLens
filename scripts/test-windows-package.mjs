import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { mkdir, mkdtemp, readFile, realpath, rename, rm, stat } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { basename, dirname, join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { ROOT, stopChildTree } from './lib.mjs';
import {
  readSiliconFlowKey, rendererRequest, runLiveAcceptance, seedLivePaper, verifyLivePersistence,
} from './windows/live-acceptance.mjs';

assert.equal(process.platform, 'win32', 'Run the Windows package test on Windows.');
const target = 'lecture-lens-windows-x64';
const args = process.argv.slice(2).filter(arg => arg !== '--live-siliconflow');
assert.ok(args.length <= 1 && args.every(arg => !arg.startsWith('--')),
  'Usage: node scripts/test-windows-package.mjs [archive.zip] [--live-siliconflow]');
const liveKey = process.argv.includes('--live-siliconflow') ? await readSiliconFlowKey(ROOT) : undefined;
const archive = resolve(args[0] ?? join(ROOT, 'release-out', `${target}.zip`));
const tempRoot = await realpath(tmpdir());
const fixture = await mkdtemp(join(tempRoot, 'll-install-'));
const install = join(fixture, '安装 LectureLens');
const profile = join(fixture, 'profile');
const unrelated = join(fixture, 'unrelated working directory');
const appPath = join(install, 'LectureLens.exe');
const systemPath = join(process.env.SystemRoot, 'System32');
const cleanEnv = {
  SystemRoot: process.env.SystemRoot,
  WINDIR: process.env.SystemRoot,
  SystemDrive: process.env.SystemDrive,
  ComSpec: join(systemPath, 'cmd.exe'),
  PATH: systemPath,
  APPDATA: join(fixture, 'roaming'),
  LOCALAPPDATA: join(fixture, 'local'),
  USERPROFILE: join(fixture, 'home'),
  TEMP: join(fixture, 'temp'),
  TMP: join(fixture, 'temp'),
  ELECTRON_ENABLE_LOGGING: '1',
};
let desktop;
let desktopError;

async function until(check, label) {
  const deadline = Date.now() + 35_000;
  let lastError;
  while (Date.now() < deadline) {
    if (desktopError) throw desktopError;
    if (desktop && desktop.exitCode !== null) {
      throw new Error(`Installed Electron exited with 0x${(desktop.exitCode >>> 0).toString(16)} while waiting for ${label}`);
    }
    try {
      const result = await check();
      if (result) return result;
    } catch (error) {
      lastError = error;
    }
    await delay(150);
  }
  throw new Error(`Timed out waiting for ${label}`, { cause: lastError });
}

async function debuggerCall(url, method, params = {}, timeoutMs = 8000) {
  const endpoint = new URL(url);
  assert.equal(endpoint.hostname, '127.0.0.1');
  const socket = new WebSocket(endpoint);
  return new Promise((resolveResult, reject) => {
    const timer = setTimeout(() => finish(reject, new Error(`${method} timed out`)), timeoutMs);
    function finish(handler, value) {
      clearTimeout(timer);
      socket.close();
      handler(value);
    }
    socket.addEventListener('open', () => socket.send(JSON.stringify({ id: 1, method, params })), { once: true });
    socket.addEventListener('error', () => finish(reject, new Error(`${method} connection failed`)), { once: true });
    socket.addEventListener('message', event => {
      const message = JSON.parse(event.data);
      if (message.id !== 1) return;
      if (message.error) finish(reject, new Error(message.error.message));
      else finish(resolveResult, message.result);
    });
  });
}

async function browserJSON(port, path) {
  const res = await fetch(`http://127.0.0.1:${port}${path}`, { signal: AbortSignal.timeout(1500) });
  return res.json();
}

async function launch() {
  await rm(join(profile, 'DevToolsActivePort'), { force: true });
  desktopError = undefined;
  desktop = spawn(appPath, [`--user-data-dir=${profile}`, '--remote-debugging-port=0'], {
    cwd: unrelated, env: cleanEnv, stdio: 'inherit',
  });
  desktop.once('error', error => { desktopError = error; });
  const port = await until(async () => {
    const file = await readFile(join(profile, 'DevToolsActivePort'), 'utf8');
    const candidate = Number(file.split(/\r?\n/)[0]);
    return Number.isInteger(candidate) && candidate > 0 ? candidate : undefined;
  }, 'the isolated Electron debugger');
  const window = await until(async () => {
    const targets = await browserJSON(port, '/json/list');
    return targets.find(item => item.type === 'page' && item.url.startsWith('file:') && item.url.endsWith('/web/index.html'));
  }, 'the packaged renderer');
  return {
    port,
    async evaluate(expression, timeoutMs) {
      const result = await debuggerCall(window.webSocketDebuggerUrl, 'Runtime.evaluate', {
        expression, awaitPromise: true, returnByValue: true,
      }, timeoutMs);
      if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description ?? result.exceptionDetails.text);
      return result.result.value;
    },
  };
}

async function closeDesktop(window) {
  const child = desktop;
  const exited = new Promise(resolveExit => child.once('exit', resolveExit));
  // Closing the installed window uses the normal Electron quit and sidecar shutdown handlers.
  void window.evaluate('window.close()').catch(() => {});
  const completed = await Promise.race([exited.then(() => true), delay(12_000, false, { ref: false })]);
  assert.ok(completed, 'LectureLens did not shut down after closing its window');
  assert.equal(child.exitCode, 0);
  desktop = undefined;
}

async function setFormValue(window, inputLabel, value) {
  await window.evaluate(`(() => {
    const input = document.querySelector(${JSON.stringify('input[aria-label="' + inputLabel + '"]')});
    if (!input) throw new Error("Missing form control");
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, ${JSON.stringify(value)});
    input.dispatchEvent(new Event('input', { bubbles: true }));
  })()`);
}

async function verifyDocumentPreviews(window, courseID) {
  for (const name of ['scan.pdf', 'matrix.pptx']) {
    const encoded = (await readFile(join(fixture, name))).toString('base64');
    const id = await window.evaluate(`(async () => {
      const ep = await window.lectureLens.getCoreEndpoint();
      const form = new FormData();
      const bytes = Uint8Array.from(atob('${encoded}'), c => c.charCodeAt(0));
      form.set('file', new Blob([bytes]), '${name}');
      const res = await fetch(ep.baseUrl + '/api/v1/courses/${courseID}/documents', {
        method: 'POST', body: form, redirect: 'error', headers: {Authorization: 'Bearer ' + ep.token},
      });
      if (!res.ok) throw new Error('upload failed ' + res.status);
      return (await res.json()).document.id;
    })()`, 45_000);
    const route = '/api/v1/documents/' + id + '/pages';
    await until(async () => {
      const [page] = (await rendererRequest(window, route)).pages;
      return name.endsWith('.pdf')
        ? page?.vision_status === 'rapidocr' && /ALGEBRA/i.test(page.enhanced_markdown)
        : page?.raw_text.includes('$$A v = x v$$');
    }, 'automatic local parsing of ' + name);
    const preview = await rendererRequest(window, route + '/1/preview');
    let imageURL;
    if (name.endsWith('.pdf')) {
      assert.equal(preview.render_kind, 'pdf_image');
      imageURL = preview.image_url;
    } else {
      assert.equal(preview.render_kind, 'pptx_structured');
      assert.equal(preview.title, 'Matrix algebra');
      assert.deepEqual(preview.bullets, [{level: 1, text: '$$A v = x v$$'}]);
      assert.equal(preview.notes, 'Check the eigenvector.');
      assert.deepEqual(preview.tables, [[['Vector', 'Value']]]);
      imageURL = preview.images[0];
    }
    assert.ok(imageURL.startsWith(route + '/1/'));
    const width = await window.evaluate(`(async () => {
      const ep = await window.lectureLens.getCoreEndpoint();
      const res = await fetch(ep.baseUrl + ${JSON.stringify(imageURL)}, {
        headers: {Authorization: 'Bearer ' + ep.token}, redirect: 'error',
      });
      if (!res.ok || res.headers.get('content-type') !== 'image/png') throw new Error('preview failed ' + res.status);
      const url = URL.createObjectURL(await res.blob());
      try {
        const image = new Image();
        image.src = url;
        await image.decode();
        return image.naturalWidth;
      } finally { URL.revokeObjectURL(url); }
    })()`, 20_000);
    assert.ok(width > 0, 'renderer did not decode ' + name);
  }
  console.log('Verified installed offline scan OCR, PPTX structure, and authenticated PNG Blob decoding under renderer CSP.');
}

async function waitForBundledWorker(window) {
  const manifest = JSON.parse(await readFile(join(install, 'resources', 'app', 'package.json'), 'utf8'));
  const status = await until(async () => {
    const snapshot = await rendererRequest(window, '/api/v1/system/status');
    const { db, worker } = snapshot;
    if (!db.ok || worker.state !== 'ready') {
      throw new Error('SQLite ready: ' + db.ok + ', Python Worker state: ' + worker.state);
    }
    return snapshot;
  }, 'the bundled Go Core and Python Worker');
  assert.equal(status.db.schema_version, 30);
  assert.equal(status.version, manifest.version);
  assert.equal(status.worker.version, manifest.version);
  for (const feature of ['streaming_llm', 'durable_workflow', 'context_engineering', 'golden_eval', 'model_manager']) {
    assert.equal(status.features[feature], true, feature);
  }
  for (const feature of ['pptx', 'pdf', 'codeact_sandbox', 'numpy', 'sympy', 'rapidocr', 'faster_whisper', 'local_vad']) {
    assert.equal(status.worker.capabilities[feature], true, feature);
  }
  return status;
}

async function checkInstalledWorkflow(window, courseID) {
  // Fetch through the installed renderer to exercise its real CSP, bridge and Bearer token.
  const result = await window.evaluate(`(async () => {
    const ep = await window.lectureLens.getCoreEndpoint();
    const request = async (path, body, status = 200) => {
      const res = await fetch(ep.baseUrl + '/api/v1/' + path, {
        method: body ? 'POST' : 'GET', body: JSON.stringify(body), redirect: 'error',
        signal: AbortSignal.timeout(10000),
        headers: { Authorization: 'Bearer ' + ep.token, 'Content-Type': 'application/json' },
      });
      if (res.status !== status) throw new Error(path + ' HTTP ' + res.status);
      if (!path.endsWith('/stream')) return res.json();
      if (!res.headers.get('Content-Type')?.startsWith('text/event-stream')) throw new Error('Missing SSE');
      const frames = (await res.text()).trim().split('\\n\\n');
      return {
        events: frames.map(frame => frame.match(/^event: (.+)$/m)[1]),
        last: JSON.parse(frames.at(-1).match(/^data: (.+)$/m)[1]),
      };
    };
    const course_id = ${JSON.stringify(courseID)};
    const answer = await request('courses/' + course_id + '/qa/stream', { question: 'algebra' });
    const { run_id } = await request('workflows/exam-sprint', {
      course_id, focus_topics: ['algebra'], question_count: 1,
    }, 202);
    const plan = await request('workflows/' + run_id + '/stream');
    return { answer, plan, run_id };
  })()`, 25_000);
  assert.deepEqual(result.answer.events, ['meta', 'content_delta', 'citations', 'verification', 'done']);
  assert(result.answer.last.citations.length > 0);
  assert.match(result.answer.last.answer_zh, /algebra/i);
  assert.deepEqual(result.plan.events, ['meta', 'step', 'waiting_approval']);
  assert.equal(result.plan.last.run_id, result.run_id);
  assert.equal(result.plan.last.llm_calls, 0);
  return result.run_id;
}

try {
  await Promise.all([profile, unrelated, cleanEnv.APPDATA, cleanEnv.LOCALAPPDATA, cleanEnv.USERPROFILE, cleanEnv.TEMP]
    .map(path => mkdir(path, { recursive: true })));
  execFileSync(join(systemPath, 'tar.exe'), ['-xf', archive, '-C', fixture], {
    cwd: unrelated, env: cleanEnv, windowsHide: true, stdio: 'inherit',
  });
  const bundle = join(fixture, target);
  execFileSync(join(bundle, 'Install LectureLens.exe'), ['--silent', '--destination', install], {
    cwd: unrelated, env: cleanEnv, windowsHide: true, stdio: 'inherit', timeout: 120_000,
  });
  await rename(bundle, join(fixture, 'disabled installation source'));
  assert.ok((await stat(appPath)).isFile());

  execFileSync(join(install, 'resources', 'python', 'python.exe'), [
    '-I', '-B', join(ROOT, 'scripts', 'windows', 'check-offline-runtime.py'), join(install, 'resources', 'worker'), fixture,
  ], { cwd: unrelated, env: cleanEnv, windowsHide: true, stdio: 'inherit', timeout: 120_000 });
  const window = await launch();
  const initial = await waitForBundledWorker(window);
  assert.equal(initial.onboarding_needed, true);
  const catalog = await rendererRequest(window, '/api/v1/models/catalog');
  assert.deepEqual(catalog.models.map(m => m.id).sort(), ['whisper-large-v3-turbo-int8', 'whisper-small.en-int8']);
  assert(catalog.models.every(m => !m.installed));
  await until(() => window.evaluate(`(() => {
    const dismiss = [...document.querySelectorAll('[role="dialog"] button')].find(b => b.textContent === '稍后再说');
    if (!dismiss) return false;
    dismiss.click();
    return true;
  })()`), 'the first-launch wizard');
  await until(() => window.evaluate('!document.querySelector(\'[role="dialog"]\')'), 'dismissal of onboarding');
  assert.equal(await window.evaluate('document.querySelectorAll(\'[role="alert"]\').length'), 0);

  await window.evaluate(`document.querySelector('[aria-label="打开新建课程弹窗"]').click()`);
  await until(() => window.evaluate('Boolean(document.querySelector(\'input[aria-label="课程号"]\'))'), 'the course creation form');
  await setFormValue(window, '课程号', 'PKG-101');
  await setFormValue(window, '课程名', 'Isolated Windows install');
  await window.evaluate('document.querySelector(\'input[aria-label="课程号"]\').form.requestSubmit()');
  await until(() => window.evaluate('document.body.textContent.includes("PKG-101")'), 'the saved course');
  await until(() => window.evaluate(`Boolean(document.querySelector('[aria-label="打开新建课时弹窗"]:enabled'))`), 'lecture action');
  await window.evaluate(`document.querySelector('[aria-label="打开新建课时弹窗"]').click()`);
  await until(() => window.evaluate(`Boolean(document.querySelector('input[aria-label="课时标题"]'))`), 'lecture form');
  await setFormValue(window, '课时标题', 'Packaged fixture lecture');
  await window.evaluate('document.querySelector(\'input[aria-label="课时标题"]\').form.requestSubmit()');
  await until(() => window.evaluate('document.body.textContent.includes("Packaged fixture lecture")'), 'the saved lecture');
  const sandbox = await window.evaluate(`(async () => {
    const ep = await window.lectureLens.getCoreEndpoint();
    const response = await fetch(ep.baseUrl + '/api/v1/agent/sandbox/exec', {
      method: 'POST', headers: { Authorization: 'Bearer ' + ep.token, 'Content-Type': 'application/json' },
      body: JSON.stringify({ code: "import sympy as sp\\nx = sp.Symbol('x')\\nprint(sp.diff(x**3, x))" }),
    });
    return response.json();
  })()`);
  assert.equal(sandbox.passed, true, `Installed SymPy failed (${sandbox.error_code}, ${sandbox.latency_ms} ms)`);
  console.log(`Installed SymPy derivative passed in ${sandbox.latency_ms} ms.`);
  assert.equal(sandbox.stdout.trim(), '3*x**2');
  const bounded = await rendererRequest(window, '/api/v1/agent/sandbox/exec', {
    code: 'print(len([0] * 134217728))',
  });
  assert.equal(bounded.passed, false);
  assert.equal(bounded.error_code, 'memory_limit');
  const workflow = await window.evaluate(`(async () => {
    const ep = await window.lectureLens.getCoreEndpoint();
    const response = await fetch(ep.baseUrl + '/api/v1/evals/run', {
      method: 'POST', headers: { Authorization: 'Bearer ' + ep.token, 'Content-Type': 'application/json' },
      body: JSON.stringify({ mode: 'workflow', label: 'Installed Windows workflow' }),
    });
    return response.json();
  })()`, 45_000);
  assert.equal(workflow.overall_score, 100, JSON.stringify(workflow));
  assert.equal(workflow.cases.length, 4);
  assert.match(workflow.cases.find(item => item.id === 'business-grading').detail, /CodeAct 确认/);
  const { courses } = await rendererRequest(window, '/api/v1/courses');
  const courseID = courses.find(course => course.code === 'PKG-101')?.id;
  assert.ok(courseID, 'Missing the synthetic installed-app course.');
  if (!liveKey) await verifyDocumentPreviews(window, courseID);
  const pendingRun = !liveKey && await checkInstalledWorkflow(window, courseID);
  await closeDesktop(window);
  assert.ok((await stat(join(profile, 'data', 'lecture-lens.db'))).isFile());

  const liveFixture = liveKey ? await seedLivePaper({
    fixture, profile, install, cwd: unrelated, env: cleanEnv, courseID,
  }) : undefined;
  const restarted = await launch();
  if (pendingRun) {
    const status = await waitForBundledWorker(restarted);
    assert.equal(status.onboarding_needed, false);
    const pending = await rendererRequest(restarted, '/api/v1/workflows/' + pendingRun);
    assert.equal(pending.status, 'waiting_approval');
    assert.equal(pending.llm_calls, 0);
    assert.deepEqual(pending.steps.map(step => step.step), ['planner']);
    console.log('Verified installed v30, matching runtime versions, model catalog, offline QA SSE and durable approval after restart.');
  }
  await until(() => restarted.evaluate('document.body.textContent.includes("PKG-101") && document.body.textContent.includes("Packaged fixture lecture")'), 'the course and lecture after restart');
  if (liveKey) {
    const restartStatus = await rendererRequest(restarted, '/api/v1/system/status');
    console.log('Bundled Python Worker at renderer restart: ' + restartStatus.worker.state + '.');
    await waitForBundledWorker(restarted);
    const exact = await rendererRequest(restarted, '/api/v1/agent/sandbox/exec', {
      code: 'from fractions import Fraction\nprint(Fraction("1/2") == Fraction("0.5"))',
    });
    assert.equal(exact.passed, true, 'Installed exact arithmetic preflight failed.');
    assert.equal(exact.stdout.trim(), 'True');
  }
  const liveResults = liveKey ? await runLiveAcceptance(restarted, liveKey, liveFixture) : undefined;
  await closeDesktop(restarted);
  console.log('Windows package passed clean-profile install, renderer, bundled Go/Python, course and lecture creation, CodeAct, workflow evaluation, and restart.');
  if (liveResults) {
    const reopened = await launch();
    await until(() => reopened.evaluate('document.body.textContent.includes("PKG-101")'), 'the live-acceptance course after restart');
    await verifyLivePersistence(reopened, liveFixture, liveResults);
    await closeDesktop(reopened);
    console.log('Live grades, CodeAct verdicts, FSRS, provider usage and Judge results persisted after restart.');
  }
} finally {
  if (desktop) await stopChildTree(desktop);
  const verifiedFixture = await realpath(fixture);
  if (dirname(verifiedFixture).toLowerCase() === tempRoot.toLowerCase() && basename(verifiedFixture).startsWith('ll-install-')) {
    await rm(verifiedFixture, { recursive: true, force: true, maxRetries: 3 });
  }
}
