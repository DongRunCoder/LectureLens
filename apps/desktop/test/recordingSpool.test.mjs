import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { mkdtemp, readFile, readdir, rename, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import test from 'node:test';

const { RecordingSpool } = createRequire(import.meta.url)('../dist/recordingSpool.js');

function fixtureAudio() {
  const bytes = Buffer.alloc(46);
  bytes.write('RIFF', 0);
  bytes.writeUInt32LE(bytes.length - 8, 4);
  bytes.write('WAVE', 8);
  bytes.writeInt16LE(427, 44);
  return bytes;
}

function recording(seqIndex = 0, endMs = 1000) {
  return { lectureId: 'lecture-a', seqIndex, startMs: 0, endMs, translate: false, audio: Uint8Array.from(fixtureAudio()).buffer };
}

async function acknowledge(req, res, body, corrupt = false) {
  const lecture_id = req.url.split('/').at(-2);
  const form = await new Response(body, { headers: { 'Content-Type': req.headers['content-type'] } }).formData();
  const sha256 = createHash('sha256').update(Buffer.from(await form.get('audio').arrayBuffer())).digest('hex');
  res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ chunk: {
    id: 'chunk-id', lecture_id, capture_id: form.get('capture_id'), audio_local_only: form.get('audio_local_only') === 'true', sha256: corrupt ? 'wrong' : sha256,
    seq_index: Number(form.get('seq_index')), start_ms: Number(form.get('start_ms')), end_ms: Number(form.get('end_ms')),
  } }));
}

test('repeated identical local saves create one durable file', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-repeat-'));
  const spool = new RecordingSpool(dir, () => { throw new Error('Core offline'); });
  try {
    await spool.start();
    await Promise.all([spool.save(recording()), spool.save(recording())]);
    assert.equal((await readdir(dir)).length, 1);
    assert.deepEqual(spool.getPendingPosition('lecture-a'), { nextSeqIndex: 1, endMs: 1000, count: 1 });
  } finally {
    await spool.stop();
    await rm(dir, { recursive: true, force: true });
  }
});

test('a mismatched Core acknowledgement leaves the original pending', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-ack-'));
  let valid = false;
  let requests = 0;
  const server = createServer(async (req, res) => {
    const buffers = [];
    for await (const bytes of req) buffers.push(bytes);
    requests++;
    await acknowledge(req, res, Buffer.concat(buffers), !valid);
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const spool = new RecordingSpool(dir, () => ({ baseUrl: `http://127.0.0.1:${server.address().port}`, token: 'fixture' }));
  try {
    await spool.start();
    await spool.save(recording());
    await waitUntil(() => requests > 0);
    await waitUntil(() => spool.getRecordingIssues('lecture-a').lectureChunks === 1);
    assert.equal((await readdir(dir)).length, 1);
    valid = true;
    spool.retryPending();
    await waitUntil(() => spool.getPendingPosition('lecture-a').count === 0);
    assert.deepEqual(await readdir(dir), []);
  } finally {
    await spool.stop();
    server.closeAllConnections();
    await new Promise(resolve => server.close(resolve));
    await rm(dir, { recursive: true, force: true });
  }
});

test('restart promotes the last durable draft once and a full chunk supersedes its own checkpoint', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-checkpoint-'));
  const offline = () => { throw new Error('Core offline'); };
  const spool = new RecordingSpool(dir, offline);
  const restarted = new RecordingSpool(dir, offline);
  try {
    await spool.start();
    await Promise.all([spool.checkpoint(recording(0, 1000)), spool.checkpoint(recording(0, 2150)), spool.checkpoint(recording(0, 1500))]);
    assert.deepEqual(await readdir(dir), ['lecture-a~0.draft']);
    await spool.checkpoint(recording(1, 3000));
    await spool.save(recording(1, 5000));
    await spool.checkpoint(recording(1, 4500));
    await spool.stop();
    await restarted.start();
    const files = await readdir(dir);
    assert.equal(files.length, 2);
    assert.ok(files.every(file => file.endsWith('.json')));
    const stored = await Promise.all(files.map(async file => JSON.parse(await readFile(join(dir, file), 'utf8'))));
    assert.deepEqual(stored.map(chunk => [chunk.seqIndex, chunk.endMs]), [[0, 2150], [1, 5000]]);
    assert.deepEqual(restarted.getPendingPosition('lecture-a'), { nextSeqIndex: 2, endMs: 5000, count: 2 });
  } finally {
    await spool.stop();
    await restarted.stop();
    await rm(dir, { recursive: true, force: true });
  }
});

test('an unreadable draft blocks only its own lecture from reusing the unknown recording interval', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-unknown-interval-'));
  const offline = () => { throw new Error('Core offline'); };
  const spool = new RecordingSpool(dir, offline);
  const reopened = new RecordingSpool(dir, offline);
  try {
    await spool.start();
    await spool.checkpoint(recording());
    await spool.stop();
    const draft = join(dir, 'lecture-a~0.draft');
    const original = await readFile(draft, 'utf8');
    await writeFile(draft, '{ checkpoint interrupted');
    await reopened.start();
    assert.throws(() => reopened.getPendingPosition('lecture-a'), /录音暂存/);
    assert.equal(reopened.getPendingPosition('other-lecture').nextSeqIndex, 0);
    assert.equal(await readFile(draft, 'utf8'), '{ checkpoint interrupted');
    await writeFile(draft, original);
    await reopened.recoverDrafts();
    assert.deepEqual(reopened.getPendingPosition('lecture-a'), { nextSeqIndex: 1, endMs: 1000, count: 1 });
  } finally {
    await spool.stop();
    await reopened.stop();
    await rm(dir, { recursive: true, force: true });
  }
});

test('maintenance waits for an accepted save and rejects new recording writes', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-spool-maintenance-'));
  const spool = new RecordingSpool(dir, () => { throw new Error('Core offline'); });
  const chunk = {
    lectureId: 'lecture-a', seqIndex: 0, startMs: 0, endMs: 1000, translate: false,
    audio: Uint8Array.from(fixtureAudio()).buffer,
  };
  try {
    await spool.start();
    const saving = spool.save(chunk);
    await spool.stop();
    const filesAtStop = await readdir(dir);
    await saving;
    assert.equal(filesAtStop.length, 1);
    assert.match(filesAtStop[0], /\.json$/);
    await assert.rejects(spool.save({ ...chunk, seqIndex: 1 }), /维护|停/);
    assert.deepEqual(await readdir(dir), filesAtStop);
  } finally {
    await spool.stop();
    await rm(dir, { recursive: true, force: true });
  }
});

async function waitUntil(check) {
  const deadline = Date.now() + 2000;
  while (Date.now() < deadline) {
    if (await check()) return;
    await delay(20);
  }
  assert.fail('The recording queue did not reach the expected state');
}

test('a durable recording survives Core downtime and a desktop restart, and is removed only after ACK', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-spool-'));
  const received = [];
  let accept = false;
  const server = createServer(async (req, res) => {
    const body = [];
    for await (const chunk of req) body.push(chunk);
    received.push({ url: req.url, authorization: req.headers.authorization, body: Buffer.concat(body) });
    if (accept) await acknowledge(req, res, Buffer.concat(body));
    else res.writeHead(503).end();
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const getEndpoint = () => ({ baseUrl: `http://127.0.0.1:${server.address().port}`, token: 'fixture-token' });
  const first = new RecordingSpool(dir, getEndpoint);
  const restarted = new RecordingSpool(dir, getEndpoint);
  try {
    const bytes = fixtureAudio();
    await first.start();
    await first.save({ lectureId: 'lecture-a', captureId: 'capture-123', audioLocalOnly: true, seqIndex: 4, startMs: 17000, endMs: 18100, translate: false,
      audio: Uint8Array.from(bytes).buffer });
    assert.deepEqual(first.getPendingPosition('lecture-a'), { nextSeqIndex: 5, endMs: 18100, count: 1 });
    await first.stop();
    const [file] = await readdir(dir);
    assert.match(file, /\.json$/);

    // Simulate an interruption after the file is synced and before rename.
    await rename(join(dir, file), join(dir, file.replace(/\.json$/, '.tmp')));
    accept = true;
    await restarted.start();
    assert.deepEqual(restarted.getPendingPosition('lecture-a'), { nextSeqIndex: 5, endMs: 18100, count: 1 });
    const deadline = Date.now() + 4000;
    while ((await readdir(dir)).length > 0 && Date.now() < deadline) await delay(20);
    assert.deepEqual(await readdir(dir), []);
    const last = received.at(-1);
    assert.equal(last.url, '/api/v1/lectures/lecture-a/audio-chunks');
    assert.equal(last.authorization, 'Bearer fixture-token');
    assert.ok(last.body.includes(bytes));
    const multipart = last.body.toString('utf8');
    assert.match(multipart, /name="seq_index"\r\n\r\n4\r\n/);
    assert.match(multipart, /name="translate"\r\n\r\nfalse\r\n/);
    assert.match(multipart, /name="capture_id"\r\n\r\ncapture-123\r\n/);
    assert.match(multipart, /name="audio_local_only"\r\n\r\ntrue\r\n/);
    assert.deepEqual(restarted.getPendingPosition('lecture-a'), { nextSeqIndex: 0, endMs: 0, count: 0 });
  } finally {
    await first.stop();
    await restarted.stop();
    server.closeAllConnections();
    await new Promise(resolve => server.close(resolve));
    await rm(dir, { recursive: true, force: true });
  }
});

test('a damaged recording does not block later chunks and retains its position across restart', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-spool-damaged-'));
  const acknowledged = [];
  const server = createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const body = Buffer.concat(chunks);
    const seq = Number(body.toString('utf8').match(/name="seq_index"\r\n\r\n(\d+)\r\n/)[1]);
    if (req.url.includes('/lecture-b/')) {
      res.writeHead(409).end();
    } else {
      acknowledged.push(seq);
      await acknowledge(req, res, body);
    }
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  let available = false;
  const getEndpoint = () => {
    if (!available) throw new Error('Core offline');
    return { baseUrl: `http://127.0.0.1:${server.address().port}`, token: 'fixture-token' };
  };
  const first = new RecordingSpool(dir, getEndpoint);
  const restarted = new RecordingSpool(dir, getEndpoint);
  try {
    const audio = Uint8Array.from(fixtureAudio()).buffer;
    await first.start();
    await first.save({ lectureId: 'lecture-a', seqIndex: 1, startMs: 1000, endMs: 2000, translate: false, audio });
    const [damaged] = await readdir(dir);
    const path = join(dir, damaged);
    const original = await readFile(path, 'utf8');
    await first.save({ lectureId: 'lecture-a', seqIndex: 5, startMs: 2500, endMs: 3000, translate: false, audio });
    await first.save({ lectureId: 'lecture-b', seqIndex: 0, startMs: 0, endMs: 1000, translate: false, audio });
    await first.save({ lectureId: 'lecture-c', seqIndex: 7, startMs: 0, endMs: 800, translate: false, audio });
    await writeFile(path, '{ truncated');

    available = true;
    first.retryPending();
    await waitUntil(() => acknowledged.includes(5) && acknowledged.includes(7));
    await waitUntil(() => first.getPendingPosition('lecture-c').count === 0);
    assert.deepEqual(first.getRecordingIssues('lecture-a'), { lectureChunks: 1, unassignedChunks: 0 });
    await first.stop();

    await writeFile(join(dir, 'bad.tmp'), '{ legacy');
    await restarted.start();
    await waitUntil(() => restarted.getRecordingIssues('lecture-b').lectureChunks === 1);
    assert.deepEqual(restarted.getRecordingIssues('lecture-a'), { lectureChunks: 1, unassignedChunks: 1 });
    assert.deepEqual(restarted.getRecordingIssues('lecture-b'), { lectureChunks: 1, unassignedChunks: 1 });
    assert.deepEqual(restarted.getPendingPosition('lecture-a'), { nextSeqIndex: 2, endMs: 2000, count: 1 });
    assert.equal(await readFile(path, 'utf8'), '{ truncated');

    await writeFile(path, original);
    restarted.retryPending();
    await waitUntil(() => restarted.getPendingPosition('lecture-a').count === 0);
    assert.deepEqual(acknowledged, [5, 7, 1]);
    assert.deepEqual(restarted.getRecordingIssues('lecture-a'), { lectureChunks: 0, unassignedChunks: 1 });
  } finally {
    await first.stop();
    await restarted.stop();
    server.closeAllConnections();
    await new Promise(resolve => server.close(resolve));
    await rm(dir, { recursive: true, force: true });
  }
});

test('coalesced checkpoint waiters share a durable latest write, never skip a final or hide failure', async t => {
  const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-coalesce-'));
  const spool = new RecordingSpool(dir, () => { throw Error(); });
  t.after(async () => { await spool.stop(); await rm(dir, { recursive: true, force: true }); });
  await spool.start();
  const writes = [];
  const write = spool.writeJSON.bind(spool);
  spool.writeJSON = async (...args) => { writes.push(args[2].endMs); await write(...args); };
  await Promise.all([spool.checkpoint(recording(0, 1000)), spool.checkpoint(recording(0, 3000)),
    spool.checkpoint(recording(0, 2000)), spool.save(recording(0, 5000))]);
  assert.deepEqual(writes, [3000, 5000]);
  spool.writeJSON = async () => { throw new Error('disk full'); };
  const results = await Promise.allSettled([spool.checkpoint(recording(1)), spool.checkpoint(recording(1, 2000))]);
  assert.deepEqual(results.map(r => r.status), ['rejected', 'rejected']);
  assert.equal((await spool.quarantineDrafts('lecture-a')).moved, 0);
  spool.writeJSON = write;
  await spool.checkpoint(recording(1, 3000));
  await spool.recoverDrafts();
  assert.equal(spool.getPendingPosition('lecture-a').count, 2);
});

test('only damaged drafts move after revalidation, preserving healthy copies and other lectures', async t => {
  const dir = await mkdtemp(join(tmpdir(), 'lecture-lens-quarantine-'));
  const offline = () => { throw Error(); };
  const writer = new RecordingSpool(dir, offline);
  const spool = new RecordingSpool(dir, offline);
  t.after(async () => { await writer.stop(); await spool.stop(); await rm(dir, { recursive: true, force: true }); });
  await writer.start();
  await writer.checkpoint(recording());
  await writer.stop();
  await writeFile(join(dir, 'lecture-a~0.draft-123.tmp'), '{');
  await writeFile(join(dir, 'lecture-b~3.draft'), '{');
  await spool.start();
  assert.equal(spool.getRecordingIssues('lecture-a').drafts[0].reason, 'invalid_json');
  assert.equal((await spool.quarantineDrafts('lecture-a')).moved, 1);
  assert.equal((await spool.quarantineDrafts('lecture-a')).moved, 0);
  assert.equal(await readFile(join(dir, 'lecture-b~3.draft'), 'utf8'), '{');
  assert.throws(() => spool.getPendingPosition('lecture-b'));
  assert.equal(spool.getPendingPosition('lecture-a').endMs, 1000);
  const [file] = await readdir(join(dir, 'quarantine'));
  assert.match(file, /^lecture-a~0.*invalid_json/);
  assert.equal(await readFile(join(dir, 'quarantine', file), 'utf8'), '{');
});
