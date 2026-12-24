import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { mkdir, mkdtemp, readFile, readdir, realpath, rename, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { basename, dirname, join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { ROOT, buildEnv, stopChildTree } from './lib.mjs';

assert.equal(process.platform, 'win32', 'Run this graphical acceptance test on Windows.');
const args = process.argv.slice(2);
const packageIndex = args.indexOf('--package');
const inputIndex = args.indexOf('--input');
const input = inputIndex >= 0 ? args[inputIndex + 1] : 'mic';
const packaged = args.length > 0;
assert.ok(!packaged || (args.length === 4 && packageIndex >= 0 && inputIndex >= 0 &&
  args[packageIndex + 1] && !args[packageIndex + 1].startsWith('--') && ['mic', 'system'].includes(input)),
  'Usage: node scripts/test-windows-recording-recovery.mjs [--package archive.zip --input mic|system]');
const archive = packaged ? resolve(args[packageIndex + 1]) : undefined;
const electron = packaged ? undefined : createRequire(import.meta.url)('electron');
const temp = await realpath(tmpdir());
const fixture = await mkdtemp(join(temp, 'll-recording-recovery-'));
const profile = join(fixture, 'profile');
const install = join(fixture, 'installed LectureLens');
const unrelated = join(fixture, 'unrelated working directory');
const pending = join(profile, 'data', 'recording-pending');
const system = join(process.env.SystemRoot, 'System32');
const isolatedDirs = {
  APPDATA: join(fixture, 'roaming'), LOCALAPPDATA: join(fixture, 'local'),
  USERPROFILE: join(fixture, 'home'), TEMP: join(fixture, 'temp'), TMP: join(fixture, 'temp'),
};
const cleanEnv = {
  SystemRoot: process.env.SystemRoot, WINDIR: process.env.SystemRoot, SystemDrive: process.env.SystemDrive,
  ComSpec: join(system, 'cmd.exe'), PATH: system, ...isolatedDirs,
};
const env = packaged ? cleanEnv : buildEnv({ ...isolatedDirs, UV_OFFLINE: '1' });
for (const key of Object.keys(env)) {
  if (/^(DEEPSEEK|SILICONFLOW|DASHSCOPE|CLOUD_ASR|LECTURE_LENS|OPENAI)/i.test(key)) delete env[key];
}
let desktop;
let tonePlayer;
let repairModel;
let repairRequests = 0;
const digest = bytes => createHash('sha256').update(bytes).digest('hex');
const markerHz = 731;
const fixtureKey = 'sk-isolated-recording-repair';

async function startRepairModel() {
  repairModel = createServer(async (req, res) => {
    try {
      assert.equal(req.method, 'POST');
      assert.match(req.url, /\/chat\/completions$/);
      assert.equal(req.headers.authorization, `Bearer ${fixtureKey}`);
      const body = [];
      for await (const part of req) body.push(part);
      const request = JSON.parse(Buffer.concat(body).toString());
      const payload = JSON.parse(request.messages.find(message => message.role === 'user').content);
      assert.ok(Array.isArray(payload.segments) && payload.segments.length > 0);
      const repairs = payload.segments.map(segment => {
        assert.match(segment.raw_text, /^The Hesian matrix (determines|describes) local curvature\.$/);
        return { id: segment.id, repaired_text: segment.raw_text.replace('Hesian', 'Hessian'), confidence: 0.95,
          zh: '海森矩阵与局部曲率有关。', diffs: [{ from: 'Hesian', to: 'Hessian', reason: 'Verified against fixture slide' }] };
      });
      repairRequests++;
      res.setHeader('Content-Type', 'application/json');
      res.end(JSON.stringify({ model: 'deepseek-chat',
        choices: [{ message: { content: JSON.stringify({ repairs }) }, finish_reason: 'stop' }] }));
    } catch (error) {
      console.error('Local repair fixture rejected an unexpected request:', error.message);
      res.statusCode = 400;
      res.end('{}');
    }
  });
  repairModel.listen(0, '127.0.0.1');
  await once(repairModel, 'listening');
  env.DEEPSEEK_BASE_URL = `http://127.0.0.1:${repairModel.address().port}`;
}

async function startTonePlayer() {
  const rate = 48_000;
  const bytes = Buffer.alloc(44 + rate * 4);
  bytes.write('RIFF', 0); bytes.writeUInt32LE(bytes.length - 8, 4); bytes.write('WAVEfmt ', 8);
  bytes.writeUInt32LE(16, 16); bytes.writeUInt16LE(1, 20); bytes.writeUInt16LE(1, 22);
  bytes.writeUInt32LE(rate, 24); bytes.writeUInt32LE(rate * 2, 28); bytes.writeUInt16LE(2, 32); bytes.writeUInt16LE(16, 34);
  bytes.write('data', 36); bytes.writeUInt32LE(bytes.length - 44, 40);
  for (let sample = 0; sample < rate * 2; sample++) {
    const amplitude = 1600 + 400 * Math.sin(2 * Math.PI * 2 * sample / rate);
    bytes.writeInt16LE(Math.round(amplitude * Math.sin(2 * Math.PI * markerHz * sample / rate)), 44 + sample * 2);
  }
  const toneFile = join(fixture, 'local-system-marker.wav');
  await writeFile(toneFile, bytes);
  tonePlayer = spawn(join(system, 'WindowsPowerShell', 'v1.0', 'powershell.exe'), [
    '-NoProfile', '-NonInteractive', '-Command',
    "$ErrorActionPreference = 'Stop'; $player = [System.Media.SoundPlayer]::new($env:LL_RECORDING_MARKER); " +
    "$player.Load(); $player.PlayLooping(); [Console]::WriteLine('marker-started'); " +
    'try { [void][Console]::ReadLine() } finally { $player.Stop(); $player.Dispose() }',
  ], { cwd: unrelated, env: { ...cleanEnv, LL_RECORDING_MARKER: toneFile }, windowsHide: true, stdio: ['pipe', 'pipe', 'inherit'] });
  let stdout = '';
  tonePlayer.stdout.on('data', data => { stdout += data.toString(); });
  tonePlayer.stdin.on('error', () => {});
  await until(() => {
    if (tonePlayer.exitCode != null) throw new Error(`Windows marker playback exited with ${tonePlayer.exitCode}`);
    return stdout.includes('marker-started');
  }, 'Windows playback of the quiet system-capture marker', 10_000);
}

function signalStats(audio, chunk) {
  assert.equal(audio.toString('ascii', 8, 12), 'WAVE');
  assert.equal(audio.toString('ascii', 36, 40), 'data');
  assert.equal(audio.readUInt32LE(24), 16_000);
  assert.equal(audio.readUInt16LE(22), 1);
  assert.equal(audio.readUInt16LE(34), 16);
  const sampleCount = audio.readUInt32LE(40) / 2;
  assert.equal(sampleCount * 2 + 44, audio.length);
  assert.ok(Math.abs(sampleCount / 16 - (chunk.end_ms - chunk.start_ms)) <= 1.1,
    `PCM duration disagrees with timeline for sequence ${chunk.seq_index}`);
  let audible = false;
  let markerWindows = 0;
  const windowSamples = 1600;
  for (let start = 0; start + windowSamples <= sampleCount; start += windowSamples) {
    let low = Infinity, high = -Infinity, power = 0, inPhase = 0, quadrature = 0;
    for (let i = 0; i < windowSamples; i++) {
      const sample = audio.readInt16LE(44 + (start + i) * 2);
      low = Math.min(low, sample); high = Math.max(high, sample);
      power += sample * sample;
      const phase = 2 * Math.PI * markerHz * i / 16_000;
      inPhase += sample * Math.cos(phase);
      quadrature += sample * Math.sin(phase);
    }
    if (high - low >= 12 && Math.sqrt(power / windowSamples) >= 2) audible = true;
    if (power && 2 * (inPhase ** 2 + quadrature ** 2) / (power * windowSamples) >= 0.45) markerWindows++;
  }
  return { sampleCount, audible, markerWindows };
}

async function until(check, label, timeoutMs = 35_000) {
  const end = Date.now() + timeoutMs;
  let lastError;
  while (Date.now() < end) {
    if (desktop && desktop.exitCode !== null) throw new Error(`Electron exited while waiting for ${label} (${desktop.exitCode})`);
    try {
      const result = await check();
      if (result) return result;
    } catch (err) { lastError = err; }
    await delay(65);
  }
  throw new Error(`Timed out waiting for ${label}`, { cause: lastError });
}

async function browser(port, method, params) {
  const entries = await (await fetch(`http://127.0.0.1:${port}/json/list`, { signal: AbortSignal.timeout(1500) })).json();
  const page = packaged ? '/web/index.html' : '/web/dist/index.html';
  const tab = entries.find(row => row.type === 'page' && row.url.startsWith('file:') && row.url.endsWith(page));
  if (!tab) throw new Error('No workspace renderer yet');
  const address = new URL(tab.webSocketDebuggerUrl);
  assert.equal(address.hostname, '127.0.0.1');
  const socket = new WebSocket(address);
  const signal = AbortSignal.timeout(8000);
  try {
    await once(socket, 'open', { signal });
    const reply = once(socket, 'message', { signal });
    socket.send(JSON.stringify({ id: 1, method, params }));
    const [message] = await reply;
    const result = JSON.parse(message.data);
    if (result.error || result.result?.exceptionDetails) {
      throw new Error(result.error?.message ?? result.result.exceptionDetails.text);
    }
    return result.result;
  } finally { socket.close(); }
}

async function launch() {
  const portFile = join(profile, 'DevToolsActivePort');
  await rm(portFile, { force: true });
  const executable = packaged ? join(install, 'LectureLens.exe') : electron;
  const switches = [`--user-data-dir=${profile}`, '--remote-debugging-port=0'];
  const launchArgs = packaged ? switches : [join(ROOT, 'apps', 'desktop'), ...switches,
    '--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'];
  desktop = spawn(executable, launchArgs, {
    cwd: unrelated, env, stdio: 'inherit', windowsHide: true,
  });
  const port = await until(async () => Number((await readFile(portFile, 'utf8')).split(/\r?\n/)[0]), 'DevTools port');
  const evaluate = async expression => (await browser(port, 'Runtime.evaluate', {
    expression, awaitPromise: true, returnByValue: true, userGesture: true,
  })).result.value;
  const endpoint = () => evaluate('window.lectureLens?.getCoreEndpoint()');
  await until(endpoint, 'desktop connection');
  return { port, evaluate, endpoint };
}

async function request(ep, path, body, moreHeaders = {}, method = body ? 'POST' : 'GET') {
  assert.equal(new URL(ep.baseUrl).hostname, '127.0.0.1');
  const headers = { Authorization: `Bearer ${ep.token}`, ...moreHeaders };
  if (body && !(body instanceof FormData)) headers['Content-Type'] = 'application/json';
  const res = await fetch(ep.baseUrl + '/api/v1' + path, {
    method, headers, body: body instanceof FormData ? body : body && JSON.stringify(body),
    redirect: 'error', signal: AbortSignal.timeout(12_000),
  });
  if (!res.ok) throw new Error(`${path} failed with ${res.status}: ${await res.text()}`);
  return res;
}
const json = async (...args) => (await request(...args)).json();
const buttonContaining = label => `[...document.querySelectorAll('button')].find(button => !button.disabled && button.textContent.includes(${JSON.stringify(label)}))`;
async function clickElement(ui, expression, label) {
  await until(() => ui.evaluate(`Boolean(${expression})`), label);
  if (!packaged) {
    await ui.evaluate(`${expression}.click()`);
    return;
  }
  const { x, y } = await ui.evaluate(`(() => {
    const element = ${expression};
    element.scrollIntoView({ block: 'center', inline: 'center' });
    const rect = element.getBoundingClientRect();
    return { x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 };
  })()`);
  await browser(ui.port, 'Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', buttons: 1, clickCount: 1 });
  await browser(ui.port, 'Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', buttons: 0, clickCount: 1 });
}
const click = (ui, label) => clickElement(ui, buttonContaining(label), label);

async function beginRecording(ui) {
  if (packaged) {
    await until(() => ui.evaluate('Boolean(document.querySelector(\'select[aria-label="音频输入模式"]:enabled\'))'), 'recording input selector');
    await ui.evaluate(`(() => {
      const select = document.querySelector('select[aria-label="音频输入模式"]');
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value').set.call(select, ${JSON.stringify(input)});
      select.dispatchEvent(new Event('change', { bubbles: true }));
      const translate = [...document.querySelectorAll('label')].find(el => el.textContent.includes('实时意译'))?.querySelector('input');
      if (translate?.checked) translate.click();
      window.recordingAcceptanceTrack = undefined;
      const devices = navigator.mediaDevices;
      const method = ${JSON.stringify(input === 'mic' ? 'getUserMedia' : 'getDisplayMedia')};
      if (!window.recordingAcceptanceReadMedia) {
        window.recordingAcceptanceReadMedia = devices[method].bind(devices);
        devices[method] = async (...args) => {
          const stream = await window.recordingAcceptanceReadMedia(...args);
          const [track] = stream.getAudioTracks();
          if (track) window.recordingAcceptanceTrack = { label: track.label, state: track.readyState, kind: track.kind };
          return stream;
        };
      }
    })()`);
    await until(() => ui.evaluate(`document.querySelector('select[aria-label="音频输入模式"]').value === ${JSON.stringify(input)}`), `${input} selected`);
  }
  await click(ui, '开始上课录制');
  if (!packaged) return;
  const track = await until(() => ui.evaluate('window.recordingAcceptanceTrack'), `actual ${input} MediaStreamTrack`);
  assert.equal(track.state, 'live');
  assert.equal(track.kind, 'audio');
  if (input === 'mic') assert.ok(track.label && !/fake/i.test(track.label), 'a named real microphone is required');
  console.log(`${input}: live audio track ${JSON.stringify(track.label)}`);
}

async function makeFixtureThroughWeb(ui) {
  const fill = (label, value) => `(() => {
    const input = document.querySelector(${JSON.stringify(`input[aria-label="${label}"]`)});
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, ${JSON.stringify(value)});
    input.dispatchEvent(new Event('input', { bubbles: true }));
  })()`;
  await clickElement(ui, `[...document.querySelectorAll('[role="dialog"] button')].find(b => b.textContent.trim() === '稍后再说')`, 'first launch wizard');
  await until(() => ui.evaluate(`!document.querySelector('[role="dialog"]')`), 'wizard closed');
  await clickElement(ui, `document.querySelector('[aria-label="打开新建课程弹窗"]:enabled')`, 'open course modal');
  await until(() => ui.evaluate('Boolean(document.querySelector(\'input[aria-label="课程号"]\'))'), 'course form');
  await ui.evaluate(fill('课程号', 'AUDIO-101'));
  await ui.evaluate(fill('课程名', 'Recording recovery'));
  await ui.evaluate('document.querySelector(\'input[aria-label="课程号"]\').form.requestSubmit()');
  await until(() => ui.evaluate(`!document.querySelector('[role="dialog"]')`), 'course modal closed');
  await clickElement(ui, `document.querySelector('[aria-label="打开新建课时弹窗"]:enabled')`, 'open lecture modal');
  await until(() => ui.evaluate('Boolean(document.querySelector(\'input[aria-label="课时标题"]:enabled\'))'), 'lecture form');
  await ui.evaluate(fill('课时标题', 'Resume after abrupt exits'));
  await ui.evaluate('document.querySelector(\'input[aria-label="课时标题"]\').form.requestSubmit()');
  const ep = await ui.endpoint();
  const course = (await json(ep, '/courses')).courses.find(row => row.code === 'AUDIO-101');
  const lecture = await until(async () => (await json(ep, `/courses/${course.id}/lectures`)).lectures[0], 'saved lecture');
  return { course, lecture };
}

async function checkpoint(lectureId, predicate) {
  return until(async () => {
    for (const name of await readdir(pending)) {
      if (!name.startsWith(`${lectureId}~`) || !name.endsWith('.draft')) continue;
      const record = JSON.parse(await readFile(join(pending, name), 'utf8'));
      if (predicate(record)) return record;
    }
  }, 'durable recording checkpoint');
}

async function closeDesktop(ui) {
  const closed = once(desktop, 'exit');
  void ui.evaluate('window.close()').catch(() => {});
  const [exit] = await Promise.race([closed, delay(20_000, [-1], { ref: false })]);
  assert.equal(exit, 0);
  desktop = undefined;
}

async function linkPlaybackFixtures(lectureId, fixtures) {
  // VTT import deliberately leaves chunk IDs empty. Link just the generated
  // fixtures in the closed, isolated DB to test real per-sentence UI playback.
  const file = await realpath(join(profile, 'data', 'lecture-lens.db'));
  assert.equal(file.toLowerCase(), join(fixture, 'profile', 'data', 'lecture-lens.db').toLowerCase());
  const program = [
    'import json, sqlite3, sys',
    'payload = json.load(sys.stdin.buffer)',
    'with sqlite3.connect(sys.argv[1]) as db:',
    '    db.execute("PRAGMA foreign_keys=ON")',
    '    for item in payload["fixtures"]:',
    '        assert db.execute("SELECT 1 FROM audio_chunks WHERE id = ? AND lecture_id = ?", (item["chunkId"], payload["lectureId"])).fetchone()',
    '        result = db.execute("UPDATE transcript_segments SET chunk_id = ? WHERE id = ? AND lecture_id = ? AND raw_text = ? AND chunk_id IS NULL",',
    '                            (item["chunkId"], item["segmentId"], payload["lectureId"], item["raw"]))',
    '        assert result.rowcount == 1',
  ].join('\n');
  execFileSync(join(install, 'resources', 'python', 'python.exe'), ['-I', '-B', '-c', program, file], {
    cwd: unrelated, env, windowsHide: true, timeout: 20_000, input: JSON.stringify({ lectureId, fixtures }),
  });
}

async function verifyPlayer(ui, fixtures) {
  await ui.evaluate('location.reload()').catch(() => {});
  for (const record of fixtures) {
    const sentence = record.raw.replace('Hesian', 'Hessian');
    await until(() => ui.evaluate(`document.body.textContent.includes(${JSON.stringify(sentence)})`), 'refined sentence in the renderer');
    const track = await ui.evaluate('document.querySelector(\'[aria-label="原声回听播放器"] audio\')?.currentSrc || ""');
    await ui.evaluate(`(() => {
      if (window.recordingAcceptancePlaying) return;
      window.recordingAcceptancePlaying = [];
      document.addEventListener('playing', event => {
        if (event.target instanceof HTMLAudioElement && event.target.closest('[aria-label="原声回听播放器"]')) {
          window.recordingAcceptancePlaying.push({
            source: event.target.currentSrc, position: event.target.currentTime, duration: event.target.duration,
          });
        }
      }, true);
    })()`);
    const row = `[...document.querySelectorAll('.transcript-row')].find(el => el.textContent.includes(${JSON.stringify(sentence)}))`;
    await clickElement(ui, `${row}?.querySelector('button')`, 'per-sentence original audio replay');
    const playback = await until(() => ui.evaluate(`window.recordingAcceptancePlaying.find(event => event.source !== ${JSON.stringify(track)})`),
      'new original audio started playing');
    assert.match(playback.source, /^blob:/);
    assert.ok(Math.abs(playback.duration - record.durationMs / 1000) <= 0.02, 'player chose the expected recorded chunk');
    assert.ok(Math.abs(playback.position - record.offsetMs / 1000) <= 0.12,
      `player sought to ${playback.position}, expected ${record.offsetMs / 1000}`);
    await ui.evaluate(`document.querySelector('[aria-label="原声回听播放器"] audio')?.pause()`);
    console.log(`Sentence player played original chunk at ${playback.position.toFixed(3)}s of ${playback.duration.toFixed(3)}s.`);
  }
}

try {
  await Promise.all([profile, unrelated, ...new Set(Object.values(isolatedDirs))].map(path => mkdir(path, { recursive: true })));
  if (packaged) {
    const installOptions = { cwd: unrelated, env: cleanEnv, windowsHide: true, timeout: 120_000, stdio: 'inherit' };
    execFileSync(join(system, 'tar.exe'), ['-xf', archive, '-C', fixture], installOptions);
    const extracted = join(fixture, 'lecture-lens-windows-x64');
    execFileSync(join(extracted, 'Install LectureLens.exe'),
      ['--silent', '--destination', install, '--data-dir', join(profile, 'data')], installOptions);
    await rename(extracted, join(fixture, 'disabled installation source'));
    await startRepairModel();
    if (input === 'system') await startTonePlayer();
  }
  let ui = await launch();
  const { course, lecture } = await makeFixtureThroughWeb(ui);
  const lecturePath = `/lectures/${lecture.id}`;
  const status = ep => json(ep, '/system/status');
  const chunks = async ep => (await json(ep, `${lecturePath}/transcripts`)).chunks;
  let ep = await ui.endpoint();
  let worker = await until(async () => {
    const value = (await status(ep)).worker;
    return value.state === 'ready' && value;
  }, 'bundled worker environment');
  await beginRecording(ui);
  await checkpoint(lecture.id, record => record.seqIndex === 0);
  process.kill(worker.pid, 'SIGKILL');
  const workerBeforeCrash = worker;
  worker = await until(async () => {
    const value = (await status(ep)).worker;
    return value.state === 'ready' && value.pid !== workerBeforeCrash.pid && value;
  }, 'replacement Python Worker');
  assert.equal((await json(ep, '/agent/sandbox/exec', { code: 'print(7 * 9)' })).stdout.trim(), '63');
  const listener = new URL(ep.baseUrl).host;
  const network = execFileSync(join(process.env.SystemRoot, 'System32', 'netstat.exe'), ['-ano', '-p', 'TCP'], { encoding: 'utf8', windowsHide: true });
  const matching = network.split(/\r?\n/).map(line => line.trim().split(/\s+/))
    .filter(row => row[0] === 'TCP' && row[1] === listener && row[2] === '0.0.0.0:0');
  assert.equal(matching.length, 1, 'the isolated Core owns exactly one listening PID');
  const pid = Number(matching[0].at(-1));
  assert.ok(Number.isInteger(pid) && pid > 0);
  process.kill(pid, 'SIGKILL');
  const previousEndpoint = ep;
  ep = await until(async () => {
    const next = await ui.endpoint();
    return next.token !== previousEndpoint.token && next;
  }, 'Electron reconnection to new Go credentials');
  assert.equal((await json(ep, '/live/session')).lecture_id, lecture.id);
  assert.equal((await json(ep, '/live/session')).active, true);
  console.log('Python and Go were forcibly stopped during active microphone capture and both reconnected.');

  const first = await until(async () => (await chunks(ep))?.[0], 'first complete durable audio chunk');
  const rendererDraft = await checkpoint(lecture.id, record => record.seqIndex > first.seq_index && record.endMs - record.startMs < 2600);
  await ui.evaluate('window.recordingAcceptanceBeforeCrash = true');
  void browser(ui.port, 'Page.crash', {}).catch(() => {});
  await until(() => ui.evaluate('Boolean(window.lectureLens && !window.recordingAcceptanceBeforeCrash)'), 'automatic renderer reload');
  assert.equal((await ui.endpoint()).token, ep.token, 'renderer recovery keeps the running Core generation');
  await until(async () => !(await json(ep, '/live/session')).active, 'abandoned renderer session retired');
  await until(async () => (await chunks(ep))?.some(chunk => chunk.seq_index === rendererDraft.seqIndex && chunk.end_ms >= rendererDraft.endMs),
    'durable draft recovered after renderer crash');
  const recoveredDraft = (await chunks(ep)).find(chunk => chunk.seq_index === rendererDraft.seqIndex);
  assert.ok(rendererDraft.captureId);
  assert.equal(recoveredDraft.capture_id, rendererDraft.captureId, 'recovered tail retains its capture generation');
  assert.equal(recoveredDraft.audio_local_only, rendererDraft.audioLocalOnly);
  assert.equal((await ui.evaluate('window.lectureLens.getShortcutStatus()')).active, false);
  assert.equal(await ui.evaluate('typeof window.lectureLens.onPowerState'), 'function');
  console.log('Electron reloaded its crashed renderer, recovered the draft and released the old recording session.');
  await beginRecording(ui);
  const partial = await checkpoint(lecture.id, record => record.seqIndex > rendererDraft.seqIndex && record.endMs - record.startMs < 2600);
  await stopChildTree(desktop);
  desktop = undefined;
  ui = await launch();
  ep = await ui.endpoint();
  const recovered = await until(async () => (await chunks(ep))?.find(chunk => chunk.seq_index === partial.seqIndex), 'promoted audio checkpoint');
  assert.equal(recovered.start_ms, partial.startMs);
  assert.ok(recovered.end_ms >= partial.endMs);
  if (recovered.end_ms === partial.endMs) assert.equal(recovered.sha256, partial.sha256);
  assert.ok(recovered.end_ms - recovered.start_ms < 5000, 'a partial chunk should recover before the next five-second full upload');
  await beginRecording(ui);
  await checkpoint(lecture.id, record => record.seqIndex === recovered.seq_index + 1);
  await click(ui, '结束录制');
  await until(async () => !(await json(ep, '/live/session')).active, 'graceful stop after resume');
  const afterResume = await until(async () => {
    const saved = await chunks(ep);
    return saved.some(record => record.seq_index === recovered.seq_index + 1) && saved;
  }, 'resumed WAV durably delivered');
  const originals = new Map();
  for (const [index, chunk] of afterResume.entries()) {
    assert.equal(chunk.seq_index, index);
    assert.equal(chunk.start_ms, index ? afterResume[index - 1].end_ms : 0);
    assert.ok(chunk.end_ms > chunk.start_ms);
    const route = `${lecturePath}/audio/${chunk.id}`;
    const audio = Buffer.from(await (await request(ep, route)).arrayBuffer());
    assert.equal(digest(audio), chunk.sha256);
    assert.equal(audio.toString('ascii', 0, 4), 'RIFF');
    if (packaged) {
      const { sampleCount, audible, markerWindows } = signalStats(audio, chunk);
      assert.ok(audible, `${input} supplied silent or constant samples on sequence ${chunk.seq_index}; check the actual input and test signal`);
      if (input === 'system') assert.ok(markerWindows >= 2, `Windows loopback missed the ${markerHz} Hz fixture on sequence ${chunk.seq_index}`);
      console.log(`${input}: sequence ${chunk.seq_index}, ${sampleCount} verified PCM samples, interval ${chunk.start_ms}–${chunk.end_ms} ms${input === 'system' ? `, ${markerWindows} marker windows` : ''}`);
    }
    originals.set(chunk.id, audio);
  }
  if (packaged) {
    for (const draft of [rendererDraft, partial]) {
      const chunk = afterResume.find(item => item.seq_index === draft.seqIndex);
      assert.ok(chunk, `recovered audio missing on sequence ${draft.seqIndex}`);
      const checkpointWav = Buffer.from(draft.wav, 'base64');
      assert.equal(digest(checkpointWav), draft.sha256);
      const finalWav = originals.get(chunk.id);
      assert.ok(finalWav.length >= checkpointWav.length);
      assert.deepEqual(finalWav.subarray(44, checkpointWav.length), checkpointWav.subarray(44), 'recovered PCM checkpoint prefix is unchanged');
    }
  }
  if (tonePlayer) {
    tonePlayer.stdin.end();
    await stopChildTree(tonePlayer);
    tonePlayer = undefined;
  }
  const cleared = await until(async () => (await readdir(pending)).every(name => name === 'core'), 'queue acknowledgement cleanup');
  assert.ok(cleared);
  console.log(`Desktop was forcibly closed during a partial slice. Reopening and resuming produced ${afterResume.length} contiguous chunks with no duplicate sequence numbers and matching SHA-256.`);

  const here = new FormData();
  // A simple PDF with a text content stream is enough to drive real offline repair.
  const stream = packaged
    ? 'BT /F1 14 Tf 30 100 Td (Hessian matrix and curvature condition) Tj ET'
    : 'BT /F1 14 Tf 30 100 Td (Eigenvector and matrix rank) Tj ET';
  const objects = ['<< /Type /Catalog /Pages 2 0 R >>', '<< /Type /Pages /Count 1 /Kids [3 0 R] >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 160] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>',
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>', `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`];
  let pdf = '%PDF-1.4\n';
  const offsets = objects.map((object, index) => {
    const start = pdf.length;
    pdf += `${index + 1} 0 obj\n${object}\nendobj\n`;
    return start;
  });
  const xref = pdf.length;
  pdf += `xref\n0 6\n0000000000 65535 f \n${offsets.map(i => `${String(i).padStart(10, '0')} 00000 n \n`).join('')}trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF`;
  here.set('file', new Blob([pdf], { type: 'application/pdf' }), 'fixture.pdf');
  await until(async () => (await status(ep)).worker.state === 'ready', 'Worker ready after desktop restart');
  const { document } = await json(ep, `/courses/${course.id}/documents`, here);
  const playbackFixtures = [];
  if (packaged) {
    const chosen = [afterResume[0], afterResume.at(-1)];
    assert.notEqual(chosen[0].id, chosen[1].id, 'player exercise must span two recorded chunks');
    const isoTime = value => new Date(value).toISOString().slice(11, 23);
    const raw = ['The Hesian matrix determines local curvature.', 'The Hesian matrix describes local curvature.'];
    const offsets = [250, 425];
    const fixtureVtt = chosen.map((chunk, index) => {
      assert.ok(chunk.end_ms - chunk.start_ms >= offsets[index] + 200);
      const start = chunk.start_ms + offsets[index];
      return `${isoTime(start)} --> ${isoTime(start + 200)}\n${raw[index]}`;
    });
    const imported = await json(ep, `${lecturePath}/import-transcript`, {
      translate: false, content: `WEBVTT\n\n${fixtureVtt.join('\n\n')}\n`,
    });
    assert.equal(imported.imported_count, 2);
    for (const [index, chunk] of chosen.entries()) {
      assert.equal(imported.segments[index].raw_text, raw[index]);
      playbackFixtures.push({ chunkId: chunk.id, segmentId: imported.segments[index].id, raw: raw[index],
        offsetMs: offsets[index], durationMs: chunk.end_ms - chunk.start_ms });
    }
    await closeDesktop(ui);
    await linkPlaybackFixtures(lecture.id, playbackFixtures);
    ui = await launch();
    ep = await ui.endpoint();
    await json(ep, '/secrets/sync', { deepseek: fixtureKey });
  } else {
    await json(ep, `${lecturePath}/import-transcript`, {
      translate: false, content: 'WEBVTT\n\n00:00:00.250 --> 00:00:01.200\neigen vector and matrix rank\n',
    });
  }
  const beforeRepair = await json(ep, `${lecturePath}/transcripts`);
  const result = await json(ep, `${lecturePath}/repair`, { document_id: document.id });
  assert.equal(result.audio_cleaned, 0);
  if (packaged) {
    assert.ok(repairRequests > 0, 'the real repair pipeline did not call the isolated model fixture');
    assert.equal(result.job.state, 'done');
    assert.equal(result.repaired_count, playbackFixtures.length);
  }
  const afterRepair = await json(ep, `${lecturePath}/transcripts`);
  const times = rows => rows.map(({ id, start_ms, end_ms, chunk_id }) => [id, start_ms, end_ms, chunk_id]);
  assert.deepEqual(times(afterRepair.segments), times(beforeRepair.segments));
  assert.deepEqual(times(afterRepair.chunks), times(beforeRepair.chunks));
  for (const record of playbackFixtures) {
    const segment = afterRepair.segments.find(item => item.id === record.segmentId);
    assert.equal(segment.chunk_id, record.chunkId);
    assert.equal(segment.raw_text, record.raw);
    assert.equal(segment.repaired_text, record.raw.replace('Hesian', 'Hessian'));
  }
  for (const [id, audio] of originals) {
    const path = `${lecturePath}/audio/${id}`;
    assert.deepEqual(Buffer.from(await (await request(ep, path)).arrayBuffer()), audio);
    const replay = await request(ep, path, undefined, { Range: 'bytes=44-93' });
    assert.equal(replay.status, 206);
    assert.deepEqual(Buffer.from(await replay.arrayBuffer()), audio.subarray(44, 94));
  }
  if (packaged) await verifyPlayer(ui, playbackFixtures);
  await closeDesktop(ui);
  console.log(`${packaged ? 'Completed repair via a deterministic local model' : 'Offline refinement'} preserved original WAV hashes, range playback and both transcript and audio timing.`);
} finally {
  if (desktop) await stopChildTree(desktop);
  if (tonePlayer) {
    tonePlayer.stdin.end();
    await stopChildTree(tonePlayer);
  }
  if (repairModel?.listening) {
    repairModel.closeAllConnections();
    await new Promise(resolveClose => repairModel.close(resolveClose));
  }
  const verified = await realpath(fixture);
  if (dirname(verified).toLowerCase() === temp.toLowerCase() && basename(verified).startsWith('ll-recording-recovery-')) {
    await rm(verified, { recursive: true, force: true, maxRetries: 4 });
  }
}
