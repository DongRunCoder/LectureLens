import assert from 'node:assert/strict';
import { access, mkdtemp, realpath, rm } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { basename, dirname, join } from 'node:path';
import test from 'node:test';
import { goCoreBinaryPath } from '../../../scripts/lib.mjs';

const require = createRequire(import.meta.url);
const { SidecarManager } = require('../dist/sidecar.js');
const { runDataBackup } = require('../dist/dataBackup.js');

function waveFixture() {
  const audio = Buffer.alloc(32044);
  audio.write('RIFF', 0);
  audio.writeUInt32LE(audio.length - 8, 4);
  audio.write('WAVEfmt ', 8);
  audio.writeUInt32LE(16, 16);
  audio.writeUInt16LE(1, 20);
  audio.writeUInt16LE(1, 22);
  audio.writeUInt32LE(16000, 24);
  audio.writeUInt32LE(32000, 28);
  audio.writeUInt16LE(2, 32);
  audio.writeUInt16LE(16, 34);
  audio.write('data', 36);
  audio.writeUInt32LE(audio.length - 44, 40);
  audio.writeInt16LE(1024, 44);
  return audio;
}

function requester({ token, baseUrl }) {
  return async (method, path, input) => {
    const headers = { Authorization: `Bearer ${token}` };
    let body = input;
    if (input && !(input instanceof FormData)) {
      headers['Content-Type'] = 'application/json';
      body = JSON.stringify(input);
    }
    const response = await fetch(`${baseUrl}/api/v1${path}`, { method, headers, body, signal: AbortSignal.timeout(5000) });
    if (!response.ok) assert.fail(`${method} ${path}: ${response.status} ${await response.text()}`);
    return response;
  };
}

test('desktop backup restores the original recording and course to an isolated profile', async () => {
  const parent = await realpath(tmpdir());
  const root = await realpath(await mkdtemp(join(parent, 'lecture-lens-backup-test-')));
  assert.equal(dirname(root), parent);
  assert.match(basename(root), /^lecture-lens-backup-test-[A-Za-z0-9]+$/);
  const binaryPath = goCoreBinaryPath();
  const sourceDir = join(root, 'source');
  const targetDir = join(root, 'target');
  const source = new SidecarManager({ binaryPath, dataDir: sourceDir, disableWorker: true });
  const target = new SidecarManager({ binaryPath, dataDir: targetDir, disableWorker: true });
  const archive = join(root, 'backup.zip');
  try {
    const send = requester(await source.start());
    const course = await (await send('POST', '/courses', { code: 'BACKUP-1', title: 'Backup lesson' })).json();
    const lecture = await (await send('POST', `/courses/${course.id}/lectures`, { title: 'Saved recording' })).json();
    const lease = `/lectures/${lecture.id}`;
    await send('POST', `${lease}/live/start`);
    const wave = waveFixture();
    const form = new FormData();
    form.append('seq_index', '0');
    form.append('start_ms', '0');
    form.append('end_ms', '1000');
    form.append('translate', 'false');
    form.append('audio', new Blob([new Uint8Array(wave)], { type: 'audio/wav' }), 'fixture.wav');
    await send('POST', `${lease}/audio-chunks`, form);
    await send('POST', `${lease}/live/stop`, { duration_ms: 1000 });
    await assert.rejects(runDataBackup(binaryPath, sourceDir, 'backup', archive), /数据目录正在使用/);
    await source.stop();
    const created = await runDataBackup(binaryPath, sourceDir, 'backup', archive);
    assert.equal(await realpath(created.path), await realpath(archive));

    const previous = requester(await target.start());
    await previous('POST', '/courses', { code: 'KEEP-OLD', title: 'Workspace before restore' });
    await target.stop();
    const restored = await runDataBackup(binaryPath, targetDir, 'restore', archive);
    assert.ok(restored.previousPath);
    await access(join(restored.previousPath, 'lecture-lens.db'));
    assert.equal(restored.missingFiles, undefined);

    const verify = requester(await target.start());
    const courses = await (await verify('GET', '/courses')).json();
    assert.deepEqual(courses.courses.map(row => row.code), ['BACKUP-1']);
    const { chunks } = await (await verify('GET', `${lease}/transcripts`)).json();
    assert.equal(chunks.length, 1);
    const playable = await verify('GET', `${lease}/audio/${chunks[0].id}`);
    assert.deepEqual(Buffer.from(await playable.arrayBuffer()), wave);
  } finally {
    await Promise.all([source.stop(), target.stop()]);
    if (dirname(root) === parent && /^lecture-lens-backup-test-[A-Za-z0-9]+$/.test(basename(root))) {
      await rm(root, { recursive: true, force: true });
    }
  }
});
