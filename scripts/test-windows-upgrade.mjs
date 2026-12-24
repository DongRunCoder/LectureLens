import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { copyFile, mkdir, mkdtemp, readFile, readdir, realpath, rm, stat, writeFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { basename, dirname, join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { stopChildTree } from './lib.mjs';

assert.equal(process.platform, 'win32');
const args = process.argv.slice(2);
const schemaUpgrade = /^--managed-schema-upgrade=(\d+):(\d+)$/.exec(args[0]);
if (schemaUpgrade) args.shift();
const archives = args.map(path => resolve(path));
assert.ok(archives.length === 2 || archives.length === 3,
  'Usage: node scripts/test-windows-upgrade.mjs [--managed-schema-upgrade=<from>:<to>] <old.zip> [<previous-managed.zip>] <latest.zip>');
if (schemaUpgrade) {
  assert.equal(archives.length, 2, 'A managed schema upgrade requires the old and new archives');
  assert.ok(Number(schemaUpgrade[1]) < Number(schemaUpgrade[2]));
}
const temp = await realpath(tmpdir());
const fixture = await mkdtemp(join(temp, 'll-upgrade-'));
const install = join(fixture, '已安装 LectureLens');
const profile = join(fixture, 'isolated profile');
const data = join(profile, 'data');
const dbPath = join(data, 'lecture-lens.db');
const spoolDir = join(data, 'recording-pending');
const unrelated = join(fixture, 'unrelated');
const system = join(process.env.SystemRoot, 'System32');
const env = {
  SystemRoot: process.env.SystemRoot, WINDIR: process.env.SystemRoot, SystemDrive: process.env.SystemDrive,
  ComSpec: join(system, 'cmd.exe'), PATH: system, APPDATA: join(fixture, 'roaming'),
  LOCALAPPDATA: join(fixture, 'local'), USERPROFILE: join(fixture, 'home'),
  TEMP: join(fixture, 'temp'), TMP: join(fixture, 'temp'),
};
const opts = { cwd: unrelated, env, windowsHide: true, timeout: 120_000 };
const executable = join(install, 'LectureLens.exe');
const core = join(install, 'resources', 'lecture-lens-core.exe');
const python = join(install, 'resources', 'python', 'python.exe');
const manifest = join(install, '.lecturelens-release');
const legacyArgs = ['--silent', '--destination', install];
const setupArgs = [...legacyArgs, '--data-dir', data];
const requestTimeout = 40_000;
let live;

async function until(check, title, timeout = requestTimeout) {
  const deadline = Date.now() + timeout;
  let error;
  while (Date.now() < deadline) {
    if (live?.exitCode !== null && live?.exitCode !== undefined) throw new Error(`${title}: process exited (${live.exitCode})`);
    try {
      const result = await check();
      if (result) return result;
    } catch (err) { error = err; }
    await delay(35);
  }
  throw new Error(`Timed out waiting for ${title}`, { cause: error });
}

function fromBuffer(bytes) { return Uint8Array.from(bytes).buffer; }
function audio(value) {
  const bytes = Buffer.alloc(44 + 8000);
  bytes.write('RIFF'); bytes.writeUInt32LE(bytes.length - 8, 4);
  bytes.write('WAVEfmt ', 8); bytes.writeUInt32LE(16, 16); bytes.writeUInt16LE(1, 20); bytes.writeUInt16LE(1, 22);
  bytes.writeUInt32LE(16000, 24); bytes.writeUInt32LE(32000, 28); bytes.writeUInt16LE(2, 32); bytes.writeUInt16LE(16, 34);
  bytes.write('data', 36); bytes.writeUInt32LE(bytes.length - 44, 40);
  for (let offset = 44; offset < bytes.length; offset += 2) bytes.writeInt16LE(value * (offset % 4 === 0 ? 1 : -1), offset);
  return bytes;
}

async function http(endpoint, path, body, moreHeaders = {}) {
  const url = new URL(endpoint.baseUrl);
  assert.equal(url.hostname, '127.0.0.1');
  const headers = { Authorization: `Bearer ${endpoint.token}`, ...moreHeaders };
  if (body && !(body instanceof FormData)) headers['Content-Type'] = 'application/json';
  const res = await fetch(endpoint.baseUrl + '/api/v1' + path, {
    method: body ? 'POST' : 'GET', body: body instanceof FormData ? body : body && JSON.stringify(body), headers,
    redirect: 'error', signal: AbortSignal.timeout(12_000),
  });
  if (!res.ok) throw new Error(`${res.status} for ${path}: ${await res.text()}`);
  return res;
}
const json = async (...args) => (await http(...args)).json();

async function startCore() {
  const token = 'isolated-windows-upgrade-fixture';
  live = spawn(core, ['--data-dir', data, '--watch-stdin', '--worker-dir', join(install, 'resources', 'worker'), '--worker-python', python], {
    ...opts, env: { ...env, LECTURE_LENS_TOKEN: token }, stdio: ['pipe', 'pipe', 'inherit'],
  });
  let stdout = '';
  live.stdout.on('data', chunk => { stdout += chunk; });
  const ready = await until(() => stdout.split(/\r?\n/).filter(Boolean).map(line => {
    try { return JSON.parse(line); } catch { return undefined; }
  }).find(event => event?.event === 'ready'), 'packaged Core');
  assert.equal(ready.host, '127.0.0.1');
  assert.equal(ready.pid, live.pid);
  return { baseUrl: `http://127.0.0.1:${ready.port}`, token };
}

async function cdp(url, expression) {
  assert.equal(new URL(url).hostname, '127.0.0.1');
  const socket = new WebSocket(url);
  const timeout = AbortSignal.timeout(8000);
  try {
    await once(socket, 'open', { signal: timeout });
    const result = once(socket, 'message', { signal: timeout });
    socket.send(JSON.stringify({ id: 1, method: 'Runtime.evaluate', params: { expression, awaitPromise: true, returnByValue: true } }));
    const [message] = await result;
    const data = JSON.parse(message.data);
    if (data.error || data.result?.exceptionDetails) throw new Error('Could not evaluate installed renderer');
    return data.result.result.value;
  } finally { socket.close(); }
}

async function startDesktop() {
  await rm(join(profile, 'DevToolsActivePort'), { force: true });
  live = spawn(executable, [`--user-data-dir=${profile}`, '--remote-debugging-port=0'], {
    cwd: unrelated, env: { ...env, ELECTRON_ENABLE_LOGGING: '1' }, windowsHide: true, stdio: 'inherit',
  });
  const port = await until(async () => {
    const value = Number((await readFile(join(profile, 'DevToolsActivePort'), 'utf8')).split(/\r?\n/)[0]);
    return Number.isInteger(value) && value > 0 ? value : undefined;
  }, 'the debugger in the isolated profile');
  const target = await until(async () => {
    const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`, { signal: AbortSignal.timeout(1500) })).json();
    const renderer = targets.find(item => item.type === 'page' && item.url.startsWith('file:') && item.url.endsWith('/web/index.html'));
    if (!renderer) throw new Error(`Renderer not ready (${targets.length} targets)`);
    return renderer;
  }, 'installed Electron renderer');
  return {
    endpoint: await until(() => cdp(target.webSocketDebuggerUrl, 'window.lectureLens?.getCoreEndpoint()'), 'desktop bridge and Core'),
    close: async () => { void cdp(target.webSocketDebuggerUrl, 'window.close()').catch(() => {}); },
  };
}

async function stop(close) {
  const exited = once(live, 'exit');
  if (close) await close(); else live.stdin.end();
  const [code] = await Promise.race([exited, delay(15_000, [-1], { ref: false })]);
  assert.equal(code, 0, 'live process did not shut down gracefully');
  live = undefined;
}

function command(file, args, expected = 0) {
  if (expected === 0) return execFileSync(file, args, { ...opts, encoding: 'utf8' });
  assert.throws(() => execFileSync(file, args, { ...opts, stdio: 'pipe' }), err => err.status === expected);
}

async function queue(lectureId, position, bytes, checkpoint = false) {
  const require = createRequire(import.meta.url);
  const module = require.resolve(join(install, 'resources', 'app', 'recordingSpool.js'));
  // Setup replaces this directory in place, so the path can refer to a different build.
  delete require.cache[module];
  const { RecordingSpool } = require(module);
  const spool = new RecordingSpool(spoolDir, () => { throw new Error('disconnected fixture'); });
  await spool.start();
  await spool[checkpoint ? 'checkpoint' : 'save']({ lectureId, seqIndex: position, startMs: position * 250, endMs: (position + 1) * 250,
    translate: false, audio: fromBuffer(bytes) });
  await spool.stop();
  const file = (await readdir(spoolDir)).find(name => name.startsWith(`${lectureId}~${position}.`));
  assert.ok(file, 'the unsubmitted audio remains in the desktop queue');
  return join(spoolDir, file);
}

const digest = async path => createHash('sha256').update(await readFile(path)).digest('hex');

async function ensureAudio(endpoint, lectureId, expected) {
  const route = '/lectures/' + lectureId;
  const transcript = await until(async () => {
    const value = await json(endpoint, route + '/transcripts');
    return value.chunks?.length === expected.length && value;
  }, 'exact number of persisted audio chunks');
  for (const [index, chunk] of transcript.chunks.entries()) {
    assert.equal(chunk.seq_index, index);
    assert.equal(chunk.start_ms, index * 250);
    assert.equal(chunk.end_ms, (index + 1) * 250);
    const downloaded = await http(endpoint, route + '/audio/' + chunk.id);
    assert.deepEqual(Buffer.from(await downloaded.arrayBuffer()), expected[index]);
  }
}

try {
  await Promise.all([profile, unrelated, env.APPDATA, env.LOCALAPPDATA, env.USERPROFILE, env.TEMP]
    .map(path => mkdir(path, { recursive: true })));
  const setups = [];
  for (const [index, archive] of archives.entries()) {
    const extracted = join(fixture, `release-${index}`);
    await mkdir(extracted);
    command(join(system, 'tar.exe'), ['-xf', archive, '-C', extracted]);
    setups.push(join(extracted, 'lecture-lens-windows-x64', 'Install LectureLens.exe'));
  }
  const legacy = setups[0];
  const latest = setups.at(-1);
  const previous = setups.length === 3 ? setups[1] : undefined;
  const firstManaged = previous ?? latest;
  command(legacy, schemaUpgrade ? setupArgs : legacyArgs);
  const originalRelease = schemaUpgrade ? await readFile(manifest, 'utf8') : undefined;
  let endpoint = await startCore();
  const legacyVersion = (await json(endpoint, '/system/status')).db.schema_version;
  if (schemaUpgrade) assert.equal(legacyVersion, Number(schemaUpgrade[1]));
  else assert.ok(legacyVersion >= 12 && legacyVersion <= 16);
  await until(async () => (await json(endpoint, '/system/status')).worker.state === 'ready', 'legacy bundled Python');
  const course = await json(endpoint, '/courses', { code: 'OLD-101', title: 'Before upgrade' });
  const lecture = await json(endpoint, `/courses/${course.id}/lectures`, { title: 'Bilingual lecture' });
  const pdf = join(fixture, 'fixture.pdf');
  command(python, ['-I', '-B', '-c', 'import pymupdf,sys; doc=pymupdf.open(); page=doc.new_page(); page.insert_text((36,72),"Boundary conditions and linear systems"); doc.save(sys.argv[1])', pdf]);
  const slide = new FormData();
  slide.set('file', new Blob([await readFile(pdf)]), 'fixture.pdf');
  const { document } = await json(endpoint, `/courses/${course.id}/documents`, slide);
  assert.ok(document.id);
  const pagesRoute = `/documents/${document.id}/pages`;
  // The upload can return while the background worker owns the base parse.
  const savedPages = schemaUpgrade ? await until(async () => {
    const { pages } = await json(endpoint, pagesRoute);
    return pages.length ? pages : undefined;
  }, 'legacy PDF page to be persisted') : undefined;
  if (savedPages) assert.equal(savedPages.length, 1);
  // Older schemas lack the three non-optional slide metadata fields.
  // Require the exact migration defaults AND every original page property.
  const expectedPages = savedPages?.map(page => Number(schemaUpgrade[2]) >= 30
    ? { clean_text: '', slide_title: '', is_overlay_frame: false, ...page }
    : page);
  const original = audio(126), pending = audio(450), after = audio(930);
  const form = new FormData();
  for (const [key, value] of Object.entries({ seq_index: '0', start_ms: '0', end_ms: '250', translate: 'false' })) form.set(key, value);
  form.set('audio', new Blob([original], { type: 'audio/wav' }), 'recording.wav');
  await json(endpoint, `/lectures/${lecture.id}/audio-chunks`, form);
  await stop();
  const queued = await queue(lecture.id, 1, pending);
  if (Number(schemaUpgrade?.[2]) >= 20) {
    for (const folder of ['models', 'cache']) {
      await mkdir(join(data, folder), {recursive: true});
      await writeFile(join(data, folder, 'excluded.fixture'), 'regenerable data');
    }
  }
  const originalHash = await digest(dbPath), pendingHash = await digest(queued);
  const currentBefore = (await stat(executable)).size;

  live = spawn(firstManaged, setupArgs, { ...opts, stdio: 'inherit' });
  await until(async () => (await readdir(fixture)).some(name => /^\.ll-.+\.stage$/.test(name)), 'real installer staging directory');
  await stopChildTree(live);
  live = undefined;
  assert.equal((await stat(executable)).size, currentBefore);
  assert.equal(await digest(dbPath), originalHash);
  assert.equal(await digest(queued), pendingHash);
  assert.ok((await readdir(fixture)).some(name => /^\.ll-.+\.journal$/.test(name)));
  command(firstManaged, setupArgs);
  assert.equal(await digest(dbPath), originalHash, 'setup leaves schema migration to startup');
  assert.equal(await digest(queued), pendingHash);
  console.log('Published installer recovered after forced termination while staging. Legacy SQLite and spool stayed byte-identical.');

  const firstManagedRelease = await readFile(manifest, 'utf8');
  let retainedCore;
  if (schemaUpgrade) {
    assert.notEqual(firstManagedRelease, originalRelease);
    const retained = (await readdir(fixture)).find(name => /^\.ll-.+\.previous$/.test(name));
    assert.ok(retained, 'Setup retained the previous managed release');
    assert.equal(await readFile(join(fixture, retained, '.lecturelens-release'), 'utf8'), originalRelease);
    retainedCore = join(fixture, retained, 'resources', 'lecture-lens-core.exe');
    const compatibility = JSON.parse(command(retainedCore, ['--data-dir', data, '--check-workspace']));
    assert.equal(compatibility.schemaVersion, legacyVersion);
    assert.equal(compatibility.maxSchemaVersion, legacyVersion);
  }
  let desktop = await startDesktop();
  endpoint = desktop.endpoint;
  const schema = (await json(endpoint, '/system/status')).db.schema_version;
  if (schemaUpgrade) assert.equal(schema, Number(schemaUpgrade[2]));
  else assert.ok(schema >= 16 && schema >= legacyVersion);
  const originalDoc = (await json(endpoint, `/courses/${course.id}/documents`)).documents.find(item => item.id === document.id);
  assert.ok(originalDoc);
  assert.deepEqual(await readFile(originalDoc.file_path), await readFile(pdf));
  if (savedPages) assert.deepEqual((await json(endpoint, pagesRoute)).pages, expectedPages);
  await ensureAudio(endpoint, lecture.id, [original, pending]);
  await until(async () => (await readdir(spoolDir, { recursive: true, withFileTypes: true }))
    .every(entry => entry.isDirectory() && entry.name === 'core'), 'persisted recording acknowledgement');
  await stop(desktop.close);
  if (retainedCore) {
    assert.throws(() => execFileSync(retainedCore, ['--data-dir', data, '--check-workspace'], { ...opts, stdio: 'pipe' }),
      err => err.status === 1 && err.stderr.toString('utf8')
        .includes(`found version ${schema}, this build supports versions 0 through ${legacyVersion}`));
  }
  command(firstManaged, [...setupArgs, '--rollback'], 1);
  assert.equal(await readFile(manifest, 'utf8'), firstManagedRelease);
  console.log(`Real desktop upgraded SQLite v${legacyVersion} to v${schema}, preserved the PDF and original audio, and submitted the queued chunk once.`);

  const backups = (await readdir(profile)).filter(name => name.startsWith('data.before-upgrade-') && name.endsWith('.zip'));
  let snapshot;
  if (legacyVersion < schema) {
    assert.equal(backups.length, 1);
    snapshot = join(profile, backups[0]);
    const list = command(join(system, 'tar.exe'), ['-tf', snapshot]);
    assert.ok(list.includes('recording-pending/' + basename(queued)));
    assert.ok(list.includes('lecture-lens.db') && list.includes('docs/'));
    if (schema >= 20) assert.doesNotMatch(list, /^(models|cache)\//im);
    const checkpoint = execFileSync(join(system, 'tar.exe'), ['-xOf', snapshot, 'recording-pending/' + basename(queued)], opts);
    assert.equal(createHash('sha256').update(checkpoint).digest('hex'), pendingHash);
  } else {
    assert.deepEqual(backups, []);
    snapshot = join(fixture, 'before-next-build.zip');
    command(core, ['--data-dir', data, '--backup-to', snapshot]);
  }
  if (previous) command(latest, setupArgs);
  const newestRelease = await readFile(manifest, 'utf8');
  if (previous) {
    assert.notEqual(newestRelease, firstManagedRelease);
    command(previous, setupArgs, 1);
  }

  desktop = await startDesktop();
  const added = await json(desktop.endpoint, '/courses', { code: 'NEW-201', title: 'Written after upgrade' });
  const addedLecture = await json(desktop.endpoint, `/courses/${added.id}/lectures`, { title: 'Newly recorded' });
  await stop(desktop.close);
  const additions = [];
  if (previous) {
    const draftAudio = audio(678);
    const stagedAudio = audio(789);
    const draft = await queue(addedLecture.id, 0, draftAudio, true);
    const stagedDir = join(spoolDir, 'core');
    await mkdir(stagedDir, { recursive: true });
    const stageHash = createHash('sha256').update(stagedAudio).digest('hex');
    const staged = join(stagedDir, `${addedLecture.id}~1.250.500.false.${stageHash}.wav`);
    await writeFile(staged, stagedAudio, { flag: 'wx' });
    const sources = await Promise.all([dbPath, draft, staged].map(digest));
    command(latest, [...setupArgs, '--rollback'], 1);
    command(previous, [...setupArgs, '--rollback'], 1);
    assert.equal(await readFile(manifest, 'utf8'), newestRelease);
    assert.deepEqual(await Promise.all([dbPath, draft, staged].map(digest)), sources);

    desktop = await startDesktop();
    additions.push(draftAudio, stagedAudio);
    await ensureAudio(desktop.endpoint, addedLecture.id, additions);
    await until(async () => (await readdir(spoolDir, { recursive: true, withFileTypes: true }))
      .every(entry => entry.isDirectory() && entry.name === 'core'), 'latest recording format fully recovered');
    await stop(desktop.close);
    console.log('Both setups refused unsafe rollback with uncommitted new-format recordings. The newest desktop recovered both inputs with exact audio and timestamps.');
  }
  const afterQueued = await queue(addedLecture.id, additions.length, after);
  additions.push(after);
  const afterDbHash = await digest(dbPath);
  const afterQueueHash = await digest(afterQueued);
  command(legacy, legacyArgs, 1);
  assert.equal(await readFile(manifest, 'utf8'), newestRelease);
  if (previous) {
    command(latest, [...setupArgs, '--rollback']);
    assert.equal(await readFile(manifest, 'utf8'), firstManagedRelease);
  } else {
    command(latest, [...setupArgs, '--rollback'], 1);
    assert.equal(await readFile(manifest, 'utf8'), newestRelease);
  }
  assert.equal(await digest(dbPath), afterDbHash);
  assert.equal(await digest(afterQueued), afterQueueHash);
  desktop = await startDesktop();
  assert.ok((await json(desktop.endpoint, '/courses')).courses.some(item => item.id === added.id));
  await ensureAudio(desktop.endpoint, addedLecture.id, additions);
  await stop(desktop.close);
  console.log(previous
    ? 'Compatible binary rollback preserved post-upgrade SQLite bytes and pending recordings. Both legacy Setup and an older managed Setup refused overwrite.'
    : schemaUpgrade
      ? `Older Setup refused overwrite and the retained v${legacyVersion} Core refused v${schema} data. Failed rollback left post-upgrade SQLite and pending recordings byte-identical.`
      : 'Direct upgrade refused legacy overwrite and rollback. Post-upgrade SQLite bytes and pending recordings stayed byte-identical.');

  const recovery = JSON.parse(command(core, ['--data-dir', data, '--restore-from', snapshot]));
  assert.ok(recovery.previousPath);
  if (schemaUpgrade) {
    assert.equal(recovery.schemaVersion, legacyVersion, 'Restore validated the schema of the source backup');
    const compatibility = JSON.parse(command(core, ['--data-dir', data, '--check-workspace']));
    assert.equal(compatibility.schemaVersion, schema, 'Restore migrates the staged copy before publishing it');
    assert.equal(await digest(queued), pendingHash);
  }
  endpoint = await startCore();
  assert.ok(!(await json(endpoint, '/courses')).courses.some(item => item.id === added.id));
  await stop();
  command(core, ['--data-dir', data, '--restore-from', recovery.previousPath]);
  endpoint = await startCore();
  assert.ok((await json(endpoint, '/courses')).courses.some(item => item.id === added.id));
  if (savedPages) assert.deepEqual((await json(endpoint, pagesRoute)).pages, expectedPages);
  await ensureAudio(endpoint, addedLecture.id, additions);
  await ensureAudio(endpoint, lecture.id, [original, pending]);
  await stop();
  console.log('Explicit data restore and reversal recovered both the pre-upgrade profile and the later course and raw audio.');

  const futureDir = join(fixture, 'future workspace');
  const futureDB = join(futureDir, 'lecture-lens.db');
  const futureInstall = join(fixture, 'future install destination');
  await mkdir(futureDir);
  await copyFile(dbPath, futureDB);
  command(python, ['-I', '-B', '-c', 'import sqlite3,sys; c=sqlite3.connect(sys.argv[1]); c.execute("INSERT INTO schema_migrations VALUES(999,\'fixture\')"); c.commit(); c.close()', futureDB]);
  const futureHash = await digest(futureDB);
  command(latest, ['--silent', '--destination', futureInstall, '--data-dir', futureDir], 1);
  await assert.rejects(stat(futureInstall), { code: 'ENOENT' });
  assert.equal(await digest(futureDB), futureHash);
  console.log('Real setup refused a future schema and left the workspace and installation destination unchanged.');
} finally {
  if (live) await stopChildTree(live);
  const verified = await realpath(fixture);
  if (dirname(verified).toLowerCase() === temp.toLowerCase() && basename(verified).startsWith('ll-upgrade-')) {
    await rm(verified, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
  }
}
