import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { mkdir, mkdtemp, readFile, readdir, realpath, rm, writeFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { basename, dirname, join } from 'node:path';
import { createInterface } from 'node:readline';
import { setTimeout as delay } from 'node:timers/promises';
import { buildEnv, GO_CORE_DIR, goBin, ROOT, stopChildTree } from './lib.mjs';
import { rendererRequest } from './windows/live-acceptance.mjs';

assert.equal(process.platform, 'win32');
const [, , input, ...options] = process.argv;
const liveCloud = options.includes('--live');
const regionalDefault = options.includes('--regional-default');
const recover = options.includes('--recovery');
const acousticMic = options.includes('--acoustic-mic');
assert.ok(['mic', 'system'].includes(input) &&
  options.every(arg => ['--live', '--regional-default', '--recovery', '--acoustic-mic'].includes(arg)) &&
  (!regionalDefault || liveCloud) && (!acousticMic || input === 'mic'),
  'Usage: node scripts/test-windows-live-asr.mjs mic|system [--live [--regional-default]] [--recovery] [--acoustic-mic]');
const cloudConfig = liveCloud
  ? JSON.parse((await readFile(join(ROOT, '.tools', 'bailian-asr.local.json'), 'utf8')).replace(/^\uFEFF/, ''))
  : { apiKey: 'sk-bailian-windows-fixture', workspace: 'llm-windows-audio-fixture', region: 'cn-beijing' };
assert.ok(cloudConfig.apiKey?.trim() && cloudConfig.workspace?.trim() &&
  ['cn-beijing', 'ap-southeast-1'].includes(cloudConfig.region), 'Bailian fixture configuration is incomplete');
const temp = await realpath(tmpdir());
const fixture = await mkdtemp(join(temp, 'll-live-asr-'));
const profile = join(fixture, 'profile');
const unrelated = join(fixture, 'unrelated');
const system = join(process.env.SystemRoot, 'System32');
const shell = join(system, 'WindowsPowerShell', 'v1.0', 'powershell.exe');
const electron = createRequire(import.meta.url)('electron');
const env = buildEnv({ UV_OFFLINE: '1' });
for (const key of Object.keys(env)) {
  if (/^(DEEPSEEK|SILICONFLOW|DASHSCOPE|BAILIAN_ASR|CLOUD_ASR|LECTURE_LENS|OPENAI)/i.test(key)) delete env[key];
}
for (const key of ['APPDATA', 'LOCALAPPDATA', 'USERPROFILE', 'TEMP', 'TMP']) env[key] = join(fixture, key.toLowerCase());
let desktop;
let provider;
let player;
let fixtureCourseID;

async function cleanCloudVocabulary() {
  if (!liveCloud || !fixtureCourseID || !regionalDefault) return;
  const hostname = cloudConfig.region === 'cn-beijing' ? 'dashscope.aliyuncs.com' : 'dashscope-intl.aliyuncs.com';
  const prefix = 'l' + createHash('sha256').update('fun-asr-realtime\0' + fixtureCourseID).digest('hex').slice(0, 9);
  const call = async input => {
    const response = await fetch('https://' + hostname + '/api/v1/services/audio/asr/customization', {
      method: 'POST', headers: { Authorization: `Bearer ${cloudConfig.apiKey}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'speech-biasing', input }), redirect: 'error', signal: AbortSignal.timeout(8000),
    });
    if (!response.ok) throw new Error(`Bailian test vocabulary cleanup HTTP ${response.status}`);
    return (await response.json()).output;
  };
  const list = await call({ action: 'list_vocabulary', prefix, page_index: 0, page_size: 50 });
  for (const item of list.vocabulary_list ?? []) {
    if (!item.vocabulary_id?.startsWith('vocab-' + prefix + '-')) continue;
    await call({ action: 'delete_vocabulary', vocabulary_id: item.vocabulary_id });
  }
}

async function until(check, name, timeoutMs = 25_000) {
  const deadline = Date.now() + timeoutMs;
  let lastError;
  while (Date.now() < deadline) {
    if (desktop?.exitCode != null) throw new Error(`Electron exited with ${desktop.exitCode} waiting for ${name}`);
    try {
      const value = await check();
      if (value) return value;
    } catch (error) { lastError = error; }
    await delay(70);
  }
  throw new Error(`Timed out waiting for ${name}`, { cause: lastError });
}

async function browser(port, method, params) {
  const list = await (await fetch(`http://127.0.0.1:${port}/json/list`, { signal: AbortSignal.timeout(1500) })).json();
  const target = list.find(row => row.type === 'page' && row.url.startsWith('file:') && row.url.endsWith('/web/dist/index.html'));
  if (!target) throw new Error('Desktop renderer not ready');
  const address = new URL(target.webSocketDebuggerUrl);
  assert.equal(address.hostname, '127.0.0.1');
  const socket = new WebSocket(address);
  const signal = AbortSignal.timeout(8000);
  try {
    await once(socket, 'open', { signal });
    const reply = once(socket, 'message', { signal });
    socket.send(JSON.stringify({ id: 1, method, params }));
    const [message] = await reply;
    const data = JSON.parse(message.data);
    if (data.error || data.result?.exceptionDetails) throw new Error(data.error?.message ?? data.result.exceptionDetails.text);
    return data.result;
  } finally { socket.close(); }
}

async function click(ui, label) {
  const element = `[...document.querySelectorAll('button')].find(item => !item.disabled && item.textContent.includes(${JSON.stringify(label)}))`;
  const { x, y } = await until(() => ui.evaluate(`(() => {
    const el = ${element};
    if (!el) return;
    el.scrollIntoView({ block: 'center' });
    const rect = el.getBoundingClientRect();
    return { x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 };
  })()`), label);
  await browser(ui.port, 'Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', buttons: 1, clickCount: 1 });
  await browser(ui.port, 'Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', buttons: 0, clickCount: 1 });
}

function powershell(source, extra, options = {}) {
  const encoded = Buffer.from(source, 'utf16le').toString('base64');
  return { args: ['-NoProfile', '-NonInteractive', '-EncodedCommand', encoded],
    options: { cwd: unrelated, env: { ...process.env, ...extra }, windowsHide: true, ...options } };
}

function pcmFromWav(wav) {
  assert.equal(wav.toString('ascii', 0, 4), 'RIFF');
  let format;
  let samples;
  for (let offset = 12; offset + 8 <= wav.length;) {
    const tag = wav.toString('ascii', offset, offset + 4);
    const size = wav.readUInt32LE(offset + 4);
    const content = wav.subarray(offset + 8, offset + 8 + size);
    if (tag === 'fmt ') format = content;
    if (tag === 'data') samples = content;
    offset += 8 + size + (size % 2);
  }
  assert.ok(format && samples?.length > 0);
  assert.equal(format.readUInt16LE(0), 1);
  assert.equal(format.readUInt16LE(14), 16);
  const rate = format.readUInt32LE(4);
  const channels = format.readUInt16LE(2);
  const out = Buffer.alloc(Math.floor(samples.length / (2 * channels) * 16_000 / rate) * 2);
  for (let i = 0; i < out.length / 2; i++) {
    out.writeInt16LE(samples.readInt16LE(Math.floor(i * rate / 16_000) * channels * 2), i * 2);
  }
  return out;
}

async function speechFixture() {
  const en = join(fixture, 'english.wav');
  const zh = join(fixture, 'mandarin.wav');
  const wavPath = join(fixture, 'bilingual-lecture.wav');
  const speech = powershell(String.raw`
    $ErrorActionPreference = 'Stop'
    Add-Type -AssemblyName System.Speech
    $speaker = New-Object System.Speech.Synthesis.SpeechSynthesizer
    try {
      $voice = $speaker.GetInstalledVoices() | Where-Object { $_.Enabled -and $_.VoiceInfo.Culture.Name -like 'en-*' } | Select-Object -First 1
      if (-not $voice) { throw 'English voice unavailable' }
      $speaker.SelectVoice($voice.VoiceInfo.Name)
      $speaker.SetOutputToWaveFile($env:LL_TEST_SPEECH_EN)
      $speaker.Speak('The Hessian matrix records curvature.')
    } finally { $speaker.Dispose() }
    Add-Type -AssemblyName System.Runtime.WindowsRuntime
    $kind = [Windows.Media.SpeechSynthesis.SpeechSynthesizer,Windows.Foundation,ContentType=WindowsRuntime]
    $streamType = [Windows.Media.SpeechSynthesis.SpeechSynthesisStream,Windows.Foundation,ContentType=WindowsRuntime]
    $cn = $kind::AllVoices | Where-Object Language -Like 'zh-*' | Select-Object -First 1
    if (-not $cn) { throw 'Mandarin voice unavailable' }
    $zh = [Activator]::CreateInstance($kind)
    $zh.Voice = $cn
    $op = $zh.SynthesizeTextToStreamAsync('这个矩阵描述曲率。')
    $asTask = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
      $_.Name -eq 'AsTask' -and $_.IsGenericMethod -and $_.GetGenericArguments().Count -eq 1 -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name.StartsWith('IAsyncOperation')
    } | Select-Object -First 1
    $task = $asTask.MakeGenericMethod($streamType).Invoke($null, @($op))
    $task.Wait(8000) | Out-Null
    $src = [System.IO.WindowsRuntimeStreamExtensions]::AsStreamForRead($task.Result)
    $dest = [System.IO.File]::Create($env:LL_TEST_SPEECH_ZH)
    try { $src.CopyTo($dest) } finally { $dest.Dispose(); $src.Dispose() }
  `, { LL_TEST_SPEECH_EN: en, LL_TEST_SPEECH_ZH: zh }, { timeout: 20_000 });
  execFileSync(shell, speech.args, speech.options);
  const englishPCM = pcmFromWav(await readFile(en));
  const chinesePCM = pcmFromWav(await readFile(zh));
  assert.ok(englishPCM.length > 16000 && chinesePCM.length > 16000, 'Both synthesis voices must provide speech PCM');
  const data = Buffer.concat([Buffer.alloc(3200), englishPCM, Buffer.alloc(27_200), chinesePCM, Buffer.alloc(80_000)]);
  const header = Buffer.alloc(44);
  header.write('RIFF'); header.writeUInt32LE(data.length + 36, 4); header.write('WAVEfmt ', 8);
  header.writeUInt32LE(16, 16); header.writeUInt16LE(1, 20); header.writeUInt16LE(1, 22);
  header.writeUInt32LE(16_000, 24); header.writeUInt32LE(32_000, 28); header.writeUInt16LE(2, 32); header.writeUInt16LE(16, 34);
  header.write('data', 36); header.writeUInt32LE(data.length, 40);
  await writeFile(wavPath, Buffer.concat([header, data]));
  return wavPath;
}

function play(path) {
  const command = powershell('$ErrorActionPreference = "Stop"; $player = [System.Media.SoundPlayer]::new($env:LL_TEST_WAV); try { $player.PlaySync() } finally { $player.Dispose() }', { LL_TEST_WAV: path }, { stdio: ['ignore', 'ignore', 'inherit'] });
  return spawn(shell, command.args, command.options);
}

async function startRecording(ui, mockURL, hotwords, correction) {
  await ui.evaluate(`(() => {
    const select = document.querySelector('select[aria-label="音频输入模式"]');
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value').set.call(select, ${JSON.stringify(input)});
    select.dispatchEvent(new Event('change', { bubbles: true }));
    const toggle = (name, value) => {
      const node = [...document.querySelectorAll('label')].find(el => el.textContent.includes(name))?.querySelector('input');
      if (node && node.checked !== value) node.click();
    };
    toggle('百炼实时字幕', true);
    toggle('实时中文意译', false);
    window.liveASRTrack = undefined;
    window.liveASRFrames = [];
    window.liveASRSockets = [];
    if (!window.liveASRNativeSocket) {
      window.liveASRNativeSocket = WebSocket;
      window.WebSocket = class extends window.liveASRNativeSocket {
        constructor(url, protocols) {
          super(url, protocols);
          if (!new URL(url).pathname.endsWith('/live/asr')) return;
          this.addEventListener('open', () => window.liveASRSockets.push('open'));
          this.addEventListener('close', event => window.liveASRSockets.push('close:' + event.code));
        }
        send(data) {
          if (new URL(this.url).pathname.endsWith('/live/asr')) {
            if (typeof data === 'string') {
              const start = JSON.parse(data).start_ms;
              if (Number.isFinite(start)) this.fixtureOffset = start;
            } else if (data instanceof ArrayBuffer) {
              const samples = new Int16Array(data);
              let energy = 0;
              for (const sample of samples) energy += sample * sample;
              const ms = samples.length / 16;
              this.fixtureOffset += ms;
              window.liveASRFrames.push({ rms: Math.sqrt(energy / samples.length), at: Date.now(), ms, through: this.fixtureOffset });
            }
          }
          return super.send(data);
        }
      };
    }
    if (!window.liveASRMedia) {
      const devices = navigator.mediaDevices;
      const method = ${JSON.stringify(input === 'mic' ? 'getUserMedia' : 'getDisplayMedia')};
      window.liveASRMedia = devices[method].bind(devices);
      devices[method] = async (...values) => {
        if (${acousticMic}) {
          // Play the fixture over the device speakers and record acoustically.
          // AEC can remove the known speaker output in this test configuration.
          values[0] = { ...values[0], audio: { echoCancellation: false, noiseSuppression: false, autoGainControl: false } };
        }
        const stream = await window.liveASRMedia(...values);
        const track = stream.getAudioTracks()[0];
        window.liveASRTrack = { label: track.label, state: track.readyState };
        return stream;
      };
    }
  })()`);
  await until(() => ui.evaluate(`document.querySelector('select[aria-label="音频输入模式"]').value === ${JSON.stringify(input)}`), 'selected recording input');
  await ui.evaluate(`(() => {
    const find = name => [...document.querySelectorAll('label')].find(el => el.textContent.includes(name)).querySelector('input');
    const hotwords = find('启用课程热词');
    if (hotwords.checked !== ${hotwords}) hotwords.click();
    const correction = find('句尾术语纠偏');
    if (correction.checked !== ${correction}) correction.click();
    window.liveASRObserver?.disconnect();
    window.liveASRCaptions = [];
    window.liveASRObserved = new Set();
    window.liveASRSeen = new Set([...document.querySelectorAll('[data-asr-sentence-id]')].map(el => el.dataset.asrSentenceId));
    window.liveASRObserver = new MutationObserver(() => {
      document.querySelectorAll('[data-asr-state]').forEach(el => {
        const state = el.dataset.asrState;
        if (window.liveASRSeen.has(el.dataset.asrSentenceId)) return;
        const text = el.querySelector('.seg-en').textContent;
        const revision = state + ':' + el.dataset.asrSentenceId + ':' + text;
        if (window.liveASRObserved.has(revision)) return;
        window.liveASRObserved.add(revision);
        window.liveASRCaptions.push({ id: el.dataset.asrSentenceId, state,
          text, at: Date.now(),
          begin: Number(el.dataset.startMs), end: Number(el.dataset.endMs) });
      });
    });
    window.liveASRObserver.observe(document.body, { childList: true, subtree: true, characterData: true, attributes: true });
  })()`);
  if (mockURL) {
    const arm = await fetch(mockURL + '/arm', { method: 'POST' });
    assert.equal(arm.status, 204);
  }
  const idle = await ui.evaluate('window.lectureLens.getShortcutStatus()');
  assert.equal(idle.active, false);
  assert.deepEqual(idle.registered, []);
  await click(ui, '开始上课录制');
  const track = await until(() => ui.evaluate('window.liveASRTrack'), `real Windows ${input} track`);
  assert.equal(track.state, 'live');
  if (input === 'mic') assert.ok(track.label && !/fake/i.test(track.label), 'A named physical microphone is required');
  await until(async () => {
    const state = await ui.evaluate(`(() => {
      const node = document.querySelector('[data-asr-status]');
      return node && { state: node.dataset.asrStatus, hotwords: node.dataset.asrHotwords, text: node.textContent };
    })()`);
    if (state?.state === 'ready' && state.hotwords === (hotwords ? 'on' : 'off')) return state;
    const live = await rendererRequest(ui, '/api/v1/live/session');
    const tasks = mockURL ? (await (await fetch(mockURL + '/status')).json())?.length ?? 0 : undefined;
    const sockets = await ui.evaluate('window.liveASRSockets');
    throw new Error(JSON.stringify({ state, active: live.active, configured: live.bailian_asr_configured, tasks, sockets }));
  }, 'ready ASR and expected provider hotword configuration');
  await until(async () => {
    const shortcuts = await ui.evaluate('window.lectureLens.getShortcutStatus()');
    return shortcuts.active && shortcuts.conflicts.length + shortcuts.registered.length === 7;
  }, 'shortcuts or reported conflicts during confirmed capture');
  return track;
}

async function runSession(ui, mockURL, lecture, path, hotwords, correction, ordinal) {
  const track = await startRecording(ui, mockURL, hotwords, correction);

  const beginPlayback = Date.now();
  player = play(path);
  const [playExit] = await once(player, 'exit');
  player = undefined;
  assert.equal(playExit, 0, 'Windows played the mixed Mandarin and English fixture');
  await click(ui, '结束录制');
  await until(async () => !(await rendererRequest(ui, '/api/v1/live/session')).active, 'normal recording shutdown');
  await until(async () => {
    const shortcuts = await ui.evaluate('window.lectureLens.getShortcutStatus()');
    return !shortcuts.active && shortcuts.registered.length === 0;
  }, 'release shortcuts after capture');
  const frames = await ui.evaluate('window.liveASRFrames');
  const speechFrames = frames.filter(frame => frame.at >= beginPlayback && frame.rms >= 90);
  assert.ok(speechFrames.length >= 4, 'Speech playback did not reach this audio input at a measurable level');
  const firstSpeechFrame = speechFrames[0];
  const seen = await ui.evaluate('window.liveASRCaptions');
  const candidates = seen.filter(caption => caption.at >= firstSpeechFrame.at - firstSpeechFrame.ms &&
    caption.begin >= firstSpeechFrame.through - firstSpeechFrame.ms - 300);
  const includesCue = text => /matrix|hessian|hesian|curvature|矩阵|曲率/i.test(text);
  const final = candidates.find(item => item.state === 'final' && includesCue(item.text));
  const partial = final && seen.find(item => item.state === 'partial' && item.id === final.id &&
    item.at >= firstSpeechFrame.at - firstSpeechFrame.ms && /the|hessian|hesian|matrix|这个|矩阵/i.test(item.text));
  assert.ok(partial && final, 'Expected partial and final subtitle for the spoken fixture. Observed ' + JSON.stringify({
    track: track.label, peakRms: Math.round(Math.max(...speechFrames.map(frame => frame.rms))), seen,
  }));
  const captions = { partial, final };
  if (mockURL) {
    const stats = (await (await fetch(mockURL + '/status')).json())[ordinal];
    assert.equal(stats.hotwords, hotwords);
    assert.ok(stats.audio_bytes > 64_000 && stats.peak_rms > 65 && stats.finished);
    assert.match(captions.partial.text, hotwords ? /Hessian matrix/ : /Hesian matrix/);
    assert.match(captions.final.text, hotwords || correction ? /Hessian matrix/ : /Hesian matrix/);
    assert.match(captions.final.text, /这个矩阵描述曲率/);
  }
  // Match the provider's sentence offsets to the application's capture clock.
  // Each sampled frame is stamped when the recorder hands it to the socket.
  const atCapture = position => {
    const frame = frames.find(row => row.through >= position);
    assert.ok(frame, 'Subtitle timestamp must be within the captured timeline');
    return frame.at - (frame.through - position);
  };
  const signalOnset = speechFrames[0].at - speechFrames[0].ms;
  const sentenceOnset = atCapture(captions.partial.begin);
  const first = Math.round(captions.partial.at - (Math.abs(sentenceOnset - signalOnset) < 150 ?
    Math.min(signalOnset, sentenceOnset) : signalOnset));
  const last = Math.round(captions.final.at - atCapture(captions.final.end));
  assert.ok(first >= 0 && last >= 0, JSON.stringify({ first, last, captions, signalOnset, sentenceOnset,
    firstFrame: frames[0], lastFrame: frames.at(-1) }));
  const finalIDs = new Set(candidates.filter(item => item.state === 'final').map(item => item.id));
  const data = await until(async () => {
    const data = await rendererRequest(ui, `/api/v1/lectures/${lecture.id}/transcripts`);
    const persisted = new Set(data.segments.map(segment => segment.id));
    return [...finalIDs].every(id => persisted.has(id)) && data.chunks?.length && data;
  }, 'durable transcript and original WAV after stop');
  console.log(JSON.stringify({ input, provider: liveCloud ? 'Bailian' : 'fixture', track: track.label, acousticMic, hotwords, correction,
    onsetToPartialMs: first, sentenceEndToFinalMs: last, partial: captions.partial.text,
    final: candidates.filter(item => item.state === 'final').map(item => item.text),
    peakRms: Math.round(Math.max(...speechFrames.map(frame => frame.rms))) }));
  return data;
}

async function launchDesktop() {
  await rm(join(profile, 'DevToolsActivePort'), { force: true });
  desktop = spawn(electron, [join(ROOT, 'apps', 'desktop'), `--user-data-dir=${profile}`, '--remote-debugging-port=0'],
    { cwd: unrelated, env, stdio: 'inherit', windowsHide: true });
  const port = await until(async () => Number((await readFile(join(profile, 'DevToolsActivePort'), 'utf8')).split(/\r?\n/)[0]), 'isolated Electron debugger');
  const ui = { port, evaluate: async expression => (await browser(port, 'Runtime.evaluate', {
    expression, awaitPromise: true, returnByValue: true,
  })).result.value };
  const endpoint = await until(() => ui.evaluate('window.lectureLens?.getCoreEndpoint()'), 'Core connection');
  assert.equal(new URL(endpoint.baseUrl).hostname, '127.0.0.1');
  // Synchronize directly with the disposable Core to keep keys out of CDP.
  const synced = await fetch(endpoint.baseUrl + '/api/v1/secrets/sync', {
    method: 'POST', headers: { Authorization: `Bearer ${endpoint.token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ bailian_asr: cloudConfig.apiKey, bailian_asr_workspace: regionalDefault ? 'default' : cloudConfig.workspace,
      bailian_asr_region: cloudConfig.region }), redirect: 'error', signal: AbortSignal.timeout(8000),
  });
  assert.equal(synced.status, 200, 'ASR sync to isolated Core failed');
  await synced.body?.cancel();
  return { ui, endpoint };
}

async function recoverRecording(ui, mockURL, lecture, path) {
  await startRecording(ui, mockURL, false, true);
  player = play(path);
  const spool = join(profile, 'data', 'recording-pending');
  const draft = await until(async () => {
    for (const file of await readdir(spool)) {
      if (!file.startsWith(lecture.id + '~') || !file.endsWith('.draft')) continue;
      const saved = JSON.parse(await readFile(join(spool, file), 'utf8'));
      const wav = Buffer.from(saved.wav, 'base64');
      if (saved.endMs - saved.startMs <= 4200 && pcmFromWav(wav).some(byte => byte > 20)) return saved;
    }
  }, 'durable audible checkpoint during active ASR');
  await stopChildTree(desktop);
  desktop = undefined;
  await stopChildTree(player);
  player = undefined;
  const restarted = (await launchDesktop()).ui;
  const previous = await until(async () => {
    const current = await rendererRequest(restarted, `/api/v1/lectures/${lecture.id}/transcripts`);
    const chunk = current.chunks.find(entry => entry.seq_index === draft.seqIndex);
    return chunk && { current, chunk };
  }, 'recovered WAV after terminating Electron while streaming');
  assert.equal(previous.chunk.start_ms, draft.startMs);
  assert.ok(previous.chunk.end_ms >= draft.endMs);
  const checkpoint = Buffer.from(draft.wav, 'base64');
  assert.equal(createHash('sha256').update(checkpoint).digest('hex'), draft.sha256);
  const restored = await readFile(previous.chunk.file_path);
  assert.deepEqual(restored.subarray(44, checkpoint.length), checkpoint.subarray(44), 'Recovered PCM prefix changed');
  await until(() => restarted.evaluate('Boolean(document.querySelector(\'select[aria-label="音频输入模式"]\'))'), 'course reopened');
  const before = mockURL ? (await (await fetch(mockURL + '/status')).json()).length : previous.current.segments.length;
  const result = await runSession(restarted, mockURL, lecture, path, false, true, before);
  const next = result.chunks.find(chunk => chunk.seq_index === draft.seqIndex + 1);
  assert.ok(next, 'Resumed recording did not append a new audio chunk');
  assert.equal(next.start_ms, previous.chunk.end_ms);
  console.log(JSON.stringify({ input, recoveredSeq: draft.seqIndex, recoveredMs: previous.chunk.end_ms - previous.chunk.start_ms,
    resumedAtMs: next.start_ms, checkpointPCMUnchanged: true }));
  return { ui: restarted, result };
}

try {
  await Promise.all([profile, unrelated, ...['APPDATA', 'LOCALAPPDATA', 'USERPROFILE', 'TEMP', 'TMP'].map(key => env[key])]
    .map(path => mkdir(path, { recursive: true })));
  const speech = await speechFixture();
  let mockURL;
  if (!liveCloud) {
    const mock = join(fixture, 'bailian-fixture.exe');
    execFileSync(goBin(), ['build', '-o', mock, './cmd/bailian-fixture'], { cwd: GO_CORE_DIR, env, windowsHide: true, stdio: 'inherit' });
    provider = spawn(mock, [], { cwd: unrelated, env, windowsHide: true, stdio: ['ignore', 'pipe', 'inherit'] });
    const lines = createInterface({ input: provider.stdout });
    const [address] = await once(lines, 'line', { signal: AbortSignal.timeout(10_000) });
    assert.match(address, /^127\.0\.0\.1:\d+$/);
    mockURL = `http://${address}`;
    env.BAILIAN_ASR_WS_URL = `ws://${address}/api-ws/v1/inference`;
    env.BAILIAN_ASR_API_BASE_URL = mockURL + '/api/v1';
  }

  const launched = await launchDesktop();
  let ui = launched.ui;
  const endpoint = launched.endpoint;
  const seed = async (path, payload) => {
    const response = await fetch(endpoint.baseUrl + '/api/v1' + path, {
      method: 'POST', headers: { Authorization: `Bearer ${endpoint.token}`, 'Content-Type': 'application/json' },
      body: JSON.stringify(payload), redirect: 'error', signal: AbortSignal.timeout(8000),
    });
    assert.equal(response.status, 201, path);
    return response.json();
  };
  const course = await seed('/courses', { code: 'ASR-101', title: 'Mixed speech acceptance' });
  fixtureCourseID = course.id;
  await seed(`/courses/${course.id}/glossary`, { term_en: 'Hessian matrix', term_zh: '海森矩阵', phonetic_hint: 'Hesian matrix' });
  const lecture = await seed(`/courses/${course.id}/lectures`, { title: 'Bilingual microphone fixture' });
  await ui.evaluate('location.reload()').catch(() => {});
  await until(() => ui.evaluate('Boolean(document.querySelector(\'select[aria-label="音频输入模式"]\'))'), 'selected course and lecture');
  const first = await runSession(ui, mockURL, lecture, speech, false, false, 0);
  const second = await runSession(ui, mockURL, lecture, speech, true, false, 1);
  const third = await runSession(ui, mockURL, lecture, speech, false, true, 2);
  if (liveCloud) {
    for (const [index, result, previous] of [[0, first, 0], [1, second, first.segments.length], [2, third, second.segments.length]]) {
      const segments = result.segments.slice(previous);
      const raw = segments.map(seg => seg.raw_text).join(' ');
      console.log(JSON.stringify({ input, run: index, raw, hessianMatch: /\bHessian matrix\b/i.test(raw),
        corrected: segments.map(seg => seg.repaired_text).filter(Boolean) }));
      assert.match(raw, /矩阵|曲率/, 'Expected the spoken Mandarin phrase in the mixed live transcript');
      assert.match(raw, /[a-z]{3,}/i, 'Expected English in the mixed live transcript');
    }
  } else {
    assert.match(first.segments[0].raw_text, /Hesian matrix/);
    assert.match(second.segments.at(-1).raw_text, /Hessian matrix/);
    assert.match(third.segments.at(-1).raw_text, /Hesian matrix/);
    assert.match(third.segments.at(-1).repaired_text, /Hessian matrix/);
    assert.equal(third.segments.length, 3);
  }
  let final = third;
  if (recover) ({ ui, result: final } = await recoverRecording(ui, mockURL, lecture, speech));
  const closed = once(desktop, 'exit', { signal: AbortSignal.timeout(20_000) });
  void ui.evaluate('window.close()').catch(() => {});
  assert.deepEqual(await closed, [0, null]);
  for (const [index, chunk] of final.chunks.entries()) {
    assert.equal(chunk.seq_index, index);
    assert.equal(chunk.start_ms, index ? final.chunks[index - 1].end_ms : 0);
    const wav = await readFile(chunk.file_path);
    assert.equal(wav.toString('ascii', 0, 4), 'RIFF');
    assert.equal(createHash('sha256').update(wav).digest('hex'), chunk.sha256);
  }
  console.log('Verified native Windows capture, ASR partial/final delivery, contiguous WAV checksums, and durable transcripts.');
} finally {
  await Promise.all([desktop, provider, player].map(stopChildTree));
  try { await cleanCloudVocabulary(); } catch (error) { console.error(error.message); }
  const verified = await realpath(fixture);
  assert.equal(dirname(verified).toLowerCase(), temp.toLowerCase());
  assert.ok(basename(verified).startsWith('ll-live-asr-'));
  await rm(verified, { recursive: true, force: true, maxRetries: 4 });
}
