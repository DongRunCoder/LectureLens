import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { mkdir, mkdtemp, realpath, rename, rm } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { basename, dirname, join, resolve } from 'node:path';
import { createInterface } from 'node:readline';
import { DatabaseSync } from 'node:sqlite';
import { setTimeout as delay } from 'node:timers/promises';
import { parseArgs } from 'node:util';
import { deflateSync } from 'node:zlib';
import { ROOT, PY_WORKER_DIR, GO_CORE_DIR, buildEnv, goBin, goCoreBinaryPath, stopChildTree } from './lib.mjs';
import { readSiliconFlowKey } from './windows/live-acceptance.mjs';

const { values } = parseArgs({ options: { package: { type: 'string' }, 'live-siliconflow': { type: 'boolean' } } });
const archive = values.package ? resolve(values.package) : undefined;
if (archive) assert.equal(process.platform, 'win32', 'Test a Windows package on Windows.');
const liveKey = values['live-siliconflow'] ? await readSiliconFlowKey(ROOT) : undefined;
const temp = await realpath(tmpdir());
const fixture = await mkdtemp(join(temp, 'll-content-pipeline-'));
const data = join(fixture, 'data');
const install = join(fixture, '安装 LectureLens');
const cwd = join(fixture, 'standalone');
const token = 'isolated-content-pipeline-fixture';
const query = 'prioritize incoming injuries';
const tail = 'Emergency triage treats severely injured patients before those with routine conditions.';
const transcriptText = 'The proof uses a weighted matrix factorization.';
const visionText = 'Lecture scan: the matrix is symmetric, so its eigenvectors give the principal directions.';
let activeCore;
let ocrRequests = 0;
let embeddingBatches = 0;
let asrRequests = 0;
let embeddingEvidence = 'routine conditions';

function gate() {
  let open;
  const wait = new Promise(resolve => { open = resolve; });
  return { wait, open };
}
let ocrPause = gate();
let embeddingPause = gate();
let holdOCR = true;
let holdEmbedding = true;

const provider = createServer(async (req, res) => {
  function reply(status, body) {
    res.writeHead(status, { 'Content-Type': 'application/json' }).end(JSON.stringify(body));
  }
  try {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    if (req.url.startsWith('/v1/listen?')) {
      assert.equal(Buffer.concat(chunks).subarray(0, 4).toString(), 'RIFF');
      asrRequests++;
      if (asrRequests === 1) return reply(503, { error: 'temporary fixture outage' });
      return reply(200, {
        metadata: { duration: 1 },
        results: { utterances: [{ start: 0, end: 0.875, transcript: transcriptText }] },
      });
    }
    const body = JSON.parse(Buffer.concat(chunks).toString());
    if (req.url === '/ocr/chat/completions') {
      assert.ok(body.messages.some(message => Array.isArray(message.content)
        && message.content.some(item => item.type === 'image_url')));
      ocrRequests++;
      const attempt = ocrRequests;
      if (holdOCR && attempt > 1) await ocrPause.wait;
      return reply(200, {
        choices: [{ message: { content: visionText + ' Fixture recognition attempt ' + attempt + '.' }, finish_reason: 'stop' }],
        usage: { prompt_tokens: 10, completion_tokens: 12 },
      });
    }
    if (req.url === '/embedding/embeddings') {
      assert.ok(Array.isArray(body.input) && body.input.length > 0);
      if (body.input.length > 1) {
        embeddingBatches++;
        if (holdEmbedding && embeddingBatches > 1) await embeddingPause.wait;
      }
      return reply(200, {
        data: body.input.map((text, index) => ({ index, embedding: text.trim() === query || text.includes(embeddingEvidence) ? [0, 1] : [1, 0] })),
        model: 'semantic-fixture',
      });
    }
    if (req.url === '/live/embeddings' && liveKey) {
      assert.equal(body.model, 'BAAI/bge-m3');
      const response = await fetch('https://api.siliconflow.cn/v1/embeddings', {
        method: 'POST', redirect: 'error', signal: AbortSignal.timeout(45_000),
        headers: { Authorization: 'Bearer ' + liveKey, 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
      if (!response.ok) {
        await response.body?.cancel();
        return reply(response.status, { error: 'SiliconFlow returned HTTP ' + response.status });
      }
      return reply(200, await response.json());
    }
    return reply(404, { error: 'Unexpected fixture path' });
  } catch (err) {
    console.error('Local content fixture failed:', err.message);
    if (!res.headersSent) reply(502, { error: 'fixture request failed' });
    else res.end();
  }
});

async function until(fn, label, timeout = 90_000) {
  let error;
  const end = Date.now() + timeout;
  while (Date.now() < end) {
    try {
      const result = await fn();
      if (result) return result;
    } catch (err) { error = err; }
    await delay(100);
  }
  throw new Error('Timed out waiting for ' + label, { cause: error });
}

async function installedRuntime() {
  const system = join(process.env.SystemRoot, 'System32');
  const env = {
    SystemRoot: process.env.SystemRoot,
    WINDIR: process.env.SystemRoot,
    ComSpec: join(system, 'cmd.exe'),
    PATH: system,
    APPDATA: join(fixture, 'roaming'),
    LOCALAPPDATA: join(fixture, 'local'),
    USERPROFILE: join(fixture, 'home'),
    TEMP: join(fixture, 'temp'),
    TMP: join(fixture, 'temp'),
  };
  await Promise.all([cwd, env.APPDATA, env.LOCALAPPDATA, env.USERPROFILE, env.TEMP].map(path => mkdir(path)));
  const options = { cwd, env, windowsHide: true, stdio: 'inherit', timeout: 120_000 };
  execFileSync(join(system, 'tar.exe'), ['-xf', archive, '-C', fixture], options);
  const bundle = join(fixture, 'lecture-lens-windows-x64');
  execFileSync(join(bundle, 'Install LectureLens.exe'), ['--silent', '--destination', install], options);
  await rename(bundle, join(fixture, 'disabled installation source'));
  const resources = join(install, 'resources');
  return {
    env,
    cwd,
    core: join(resources, 'lecture-lens-core.exe'),
    worker: ['--worker-dir', join(resources, 'worker'), '--worker-python', join(resources, 'python', 'python.exe')],
  };
}

async function start(base, runtime) {
  const env = {
    ...runtime.env,
    CLOUD_ASR_BASE_URL: base,
    LECTURE_LENS_VISION_BASE_URL: base + '/ocr',
    LECTURE_LENS_VISION_MODEL: 'ocr-fixture',
    LECTURE_LENS_TOKEN: token,
  };
  // This suite supplies only its own provider settings and synthetic inputs.
  delete env.DEEPSEEK_BASE_URL;
  activeCore = spawn(runtime.core, runtime.args ?? ['--data-dir', data, '--watch-stdin', ...runtime.worker], {
    cwd: runtime.cwd, env, stdio: ['pipe', 'pipe', 'inherit'], windowsHide: true,
  });
  const child = activeCore;
  const lines = createInterface({ input: child.stdout });
  const boot = await new Promise((resolve, reject) => {
    const timer = setTimeout(() => fail(new Error('Go Core startup timed out')), 40_000);
    const onExit = code => fail(new Error('Go Core exited at startup: ' + code));
    const onLine = line => {
      try {
        const parsed = JSON.parse(line);
        if (parsed.event !== 'ready') return;
        clearTimeout(timer);
        child.removeListener('exit', onExit);
        lines.removeListener('line', onLine);
        resolve(parsed);
      } catch { /* stdout can contain an informational line */ }
    };
    function fail(err) {
      clearTimeout(timer);
      reject(err);
    }
    child.once('error', fail);
    child.once('exit', onExit);
    lines.on('line', onLine);
  });
  assert.equal(boot.host, '127.0.0.1');
  assert.equal(boot.pid, child.pid);
  const port = boot.port;
  return async (path, body, method = body === undefined ? 'GET' : 'POST') => {
    const headers = { Authorization: 'Bearer ' + token };
    if (body !== undefined && !(body instanceof FormData)) headers['Content-Type'] = 'application/json';
    const response = await fetch('http://127.0.0.1:' + port + '/api/v1' + path, {
      method, headers, signal: AbortSignal.timeout(120_000), redirect: 'error',
      body: body instanceof FormData ? body : JSON.stringify(body),
    });
    if (!response.ok) throw new Error(path + ' returned ' + response.status + ': ' + await response.text());
    return response.headers.get('Content-Type')?.includes('application/json') ? response.json() : response.arrayBuffer();
  };
}

async function crash() {
  const child = activeCore;
  assert.ok(child?.pid && child.exitCode === null);
  await stopChildTree(child);
  activeCore = undefined;
}

function readDB(sql) {
  const db = new DatabaseSync(join(data, 'lecture-lens.db'), { readOnly: true });
  try { return db.prepare(sql).get(); } finally { db.close(); }
}

function pdf(pages, imageOnly = false) {
  const objects = [Buffer.from('<< /Type /Catalog /Pages 2 0 R >>'), null, Buffer.from('<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>')];
  if (imageOnly) {
    const raster = Buffer.alloc(80 * 64);
    for (let i = 0; i < raster.length; i++) raster[i] = i % 13 < 4 && i % 400 < 260 ? 12 : 245;
    const bitmap = deflateSync(raster);
    objects.push(Buffer.concat([Buffer.from(
      '<< /Type /XObject /Subtype /Image /Width 80 /Height 64 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length ' +
        bitmap.length + ' >>\nstream\n'), bitmap, Buffer.from('\nendstream')]));
  }
  const ids = [];
  for (const lines of pages) {
    const pageID = objects.length + 1;
    const resource = imageOnly ? '/XObject << /Scan 4 0 R >>' : '/Font << /F1 3 0 R >>';
    ids.push(pageID + ' 0 R');
    objects.push(Buffer.from('<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 1700] /Resources << ' +
      resource + ' >> /Contents ' + (pageID + 1) + ' 0 R >>'));
    const text = lines.map(line => '(' + line.replace(/[()\\]/g, '\\$&') + ') Tj T*').join('\n');
    // Distinct scan positions keep Beamer frame folding from coalescing all 27 pages.
    const stream = imageOnly ? `q 540 0 0 950 30 ${500 + ids.length * 3} cm /Scan Do Q` : 'BT /F1 9 Tf 14 TL 30 1660 Td\n' + text + '\nET';
    objects.push(Buffer.from('<< /Length ' + Buffer.byteLength(stream) + ' >>\nstream\n' + stream + '\nendstream'));
  }
  objects[1] = Buffer.from('<< /Type /Pages /Count ' + pages.length + ' /Kids [' + ids.join(' ') + '] >>');
  const chunks = [Buffer.from('%PDF-1.4\n')];
  const offsets = [];
  let length = chunks[0].length;
  for (const [index, object] of objects.entries()) {
    offsets.push(length);
    const bytes = Buffer.concat([Buffer.from((index + 1) + ' 0 obj\n'), object, Buffer.from('\nendobj\n')]);
    chunks.push(bytes);
    length += bytes.length;
  }
  chunks.push(Buffer.from('xref\n0 ' + (objects.length + 1) + '\n0000000000 65535 f \n' +
    offsets.map(value => String(value).padStart(10, '0') + ' 00000 n \n').join('') +
    'trailer\n<< /Size ' + (objects.length + 1) + ' /Root 1 0 R >>\nstartxref\n' + length + '\n%%EOF\n'));
  return Buffer.concat(chunks);
}

function wav() {
  const bytes = Buffer.alloc(44 + 32000);
  bytes.write('RIFF'); bytes.writeUInt32LE(bytes.length - 8, 4);
  bytes.write('WAVEfmt ', 8); bytes.writeUInt32LE(16, 16); bytes.writeUInt16LE(1, 20); bytes.writeUInt16LE(1, 22);
  bytes.writeUInt32LE(16000, 24); bytes.writeUInt32LE(32000, 28); bytes.writeUInt16LE(2, 32); bytes.writeUInt16LE(16, 34);
  bytes.write('data', 36); bytes.writeUInt32LE(bytes.length - 44, 40);
  for (let sample = 0; sample < 16000; sample++) bytes.writeInt16LE(Math.round(1000 * Math.sin(2 * Math.PI * 440 * sample / 16000)), 44 + sample * 2);
  return bytes;
}

function fileForm(bytes, name, mime, field = 'file') {
  const body = new FormData();
  body.append(field, new Blob([bytes], { type: mime }), name);
  return body;
}
const sha256 = bytes => createHash('sha256').update(bytes).digest('hex');

try {
  await mkdir(data);
  const runtime = archive ? await installedRuntime() : {
    env: buildEnv({ UV_OFFLINE: '1' }), cwd: fixture, core: goCoreBinaryPath(), worker: ['--worker-dir', PY_WORKER_DIR],
  };
  if (archive) console.log('Content pipeline runtime: installed from ' + basename(archive) + '.');
  provider.listen(0, '127.0.0.1');
  await once(provider, 'listening');
  const base = 'http://127.0.0.1:' + provider.address().port;
  const vision = { vision: 'isolated-vision-fixture' };
  const embedding = { embedding: 'isolated-embedding-fixture', embedding_base_url: 'https://vector.example/embedding', embedding_model: 'semantic-fixture' };
  const asr = { cloud_asr: 'isolated-asr-fixture' };
  let api = await start(base, runtime);
  await until(async () => (await api('/system/status')).worker.state === 'ready', 'real Python worker');

  const course = await api('/courses', { code: 'SCAN', title: 'Image-only slides' });
  const home = '/courses/' + course.id;
  const total = 27;
  const scanned = pdf(Array.from({ length: total }, () => []), true);
  const uploadScan = () => api(home + '/documents', fileForm(scanned, 'image-only.pdf', 'application/pdf'));
  const initial = await uploadScan();
  const documentID = initial.document.id;
  const statusPath = '/documents/' + documentID + '/process';
  const pagesPath = '/documents/' + documentID + '/pages';
  await until(async () => (await api(pagesPath)).pages?.length === total, 'all scan pages discovered without OCR');
  assert.equal(ocrRequests, 0);
  const storedPages = (await api(pagesPath)).pages;
  assert.ok(storedPages.every(page => !page.raw_text && !page.enhanced_markdown));

  // Model an older import that reported a ready document but had no durable job
  // and was missing its final page row. Leave the real uploaded PDF intact.
  const legacy = new DatabaseSync(join(data, 'lecture-lens.db'));
  try {
    legacy.exec('PRAGMA busy_timeout=5000; BEGIN IMMEDIATE');
    legacy.prepare('DELETE FROM jobs WHERE target_id=?').run(documentID);
    legacy.prepare("UPDATE documents SET parse_status='ready' WHERE id=?").run(documentID);
    legacy.prepare('DELETE FROM document_pages WHERE document_id=? AND page_no=?').run(documentID, total);
    legacy.exec('COMMIT');
  } finally { legacy.close(); }
  await api('/secrets/sync', vision);
  assert.equal(ocrRequests, 0, 'configuring a key alone must not queue a legacy document');
  const duplicate = await uploadScan();
  assert.equal(duplicate.deduplicated, true);
  assert.equal(duplicate.document.id, documentID);
  const quote = await until(async () => {
    const state = await api(statusPath);
    return state.job?.state === 'awaiting_confirmation' && state.quote_id && state;
  }, 'explicit OCR approval for a large scan');
  assert.equal(quote.pending_pages, total);
  assert.equal(ocrRequests, 0, 'no cloud OCR before accepting the quote');
  await api('/documents/' + documentID + '/confirm-ocr', { mode: 'all', quote_id: quote.quote_id });
  const persisted = await until(async () => {
    const pages = (await api(pagesPath)).pages;
    return ocrRequests > 1 && pages.some(page => page.vision_status === 'vision_api') && pages;
  }, 'a committed OCR page with a second page in flight');
  const committed = persisted.filter(page => page.vision_status === 'vision_api');
  assert.ok(committed.length > 0 && committed.length < total);
  await crash();
  holdOCR = false;
  ocrPause.open();
  api = await start(base, runtime);
  await api('/secrets/sync', vision);
  await until(async () => {
    const state = await api(statusPath);
    return state.document.parse_status === 'ready' && state.job?.state === 'done';
  }, 'OCR completion from a persisted page checkpoint');
  const pages = (await api(pagesPath)).pages;
  assert.deepEqual(pages.map(page => page.page_no), Array.from({ length: total }, (_, index) => index + 1));
  assert.deepEqual(pages.map(page => page.id), persisted.map(page => page.id));
  assert.deepEqual(pages.slice(0, -1).map(page => page.id), storedPages.slice(0, -1).map(page => page.id));
  assert.ok(pages.every(page => page.vision_status === 'vision_api' && page.enhanced_markdown.includes('principal directions')));
  for (const prior of committed) {
    assert.equal(pages.find(page => page.id === prior.id).enhanced_markdown, prior.enhanced_markdown);
  }
  const beforeDedup = ocrRequests;
  assert.equal((await uploadScan()).document.id, documentID);
  await delay(300);
  assert.equal(ocrRequests, beforeDedup);
  assert.equal((await api(home + '/documents')).documents.length, 1);
  console.log('OCR: one image-only PDF, same document/page IDs, ' + total + '/' + total +
    ' pages recognized, including the tail. Committed pages at interruption: ' + committed.length + '.');

  const lecture = await api(home + '/lectures', { title: 'Recorded fixture' });
  const lecturePath = '/lectures/' + lecture.id;
  await api('/secrets/sync', asr);
  const originalAudio = wav();
  const audioUpload = fileForm(originalAudio, 'local.wav', 'audio/wav', 'audio');
  audioUpload.append('translate', 'false');
  await api(lecturePath + '/import-audio', audioUpload);
  await until(() => asrRequests === 1 && readDB('SELECT asr_attempts, asr_retry_at_ms FROM audio_chunks LIMIT 1')?.asr_attempts > 0,
    'persisted ASR retry after a transient 503');
  const paused = readDB('SELECT asr_attempts, asr_retry_at_ms FROM audio_chunks LIMIT 1');
  assert.ok(paused.asr_retry_at_ms > 0);
  await crash();
  api = await start(base, runtime);
  await api('/secrets/sync', asr);
  const transcribed = await until(async () => {
    const value = await api(lecturePath + '/transcripts');
    return value.chunks[0]?.asr_status === 'done' && value;
  }, 'ASR resumed after Core interruption');
  assert.equal(transcribed.segments.length, 1);
  assert.equal(transcribed.segments[0].raw_text, transcriptText);
  assert.equal(transcribed.segments[0].end_ms, 875);
  assert.equal(sha256(Buffer.from(await api(lecturePath + '/audio/' + transcribed.chunks[0].id))), sha256(originalAudio));
  console.log('ASR: temporary failure survived restart, produced exactly one timed subtitle, and preserved the original WAV.');

  await api('/secrets/sync', { vision: '' });
  const semanticCourse = await api('/courses', { code: 'RAGTAIL', title: 'Long course handout' });
  const resources = '/courses/' + semanticCourse.id;
  const search = () => api(resources + '/rag/search', { query, limit: 4 });
  const filler = (index) => 'Seminar notebook section ' + index + ' lists opening hours, campus directions, workshops, and calendars.';
  const text = pdf([
    ...Array.from({ length: 27 }, (_, index) => [filler(index + 1)]),
    [...Array.from({ length: 60 }, (_, index) => filler(index + 101)), tail],
  ]);
  const imported = await api(resources + '/documents', fileForm(text, 'long-handout.pdf', 'application/pdf'));
  const endPage = await until(async () => {
    const pages = (await api('/documents/' + imported.document.id + '/pages')).pages;
    return pages.find(page => page.page_no === 28 && page.raw_text.includes(tail));
  }, 'physical PDF tail beyond page 25');
  assert.ok(endPage.raw_text.indexOf(tail) > 4000, 'the semantic marker must be far past the prefix');
  assert.equal((await search()).hits.length, 0, 'the query must have no keyword-only hit');

  // PublicTransport must never be relaxed for the local provider. Verify the
  // production rejection, then isolate only the vector phase in a Go test host.
  await assert.rejects(api('/secrets/sync', { ...embedding, embedding_base_url: base + '/embedding' }), /400: .*invalid_route/);
  await crash();
  const vectorCore = join(fixture, process.platform === 'win32' ? 'vector-test.exe' : 'vector-test');
  execFileSync(goBin(), ['test', '-c', '-tags=contentpipeline', '-o', vectorCore, './internal/server'], {
    cwd: GO_CORE_DIR, env: buildEnv(), windowsHide: true, stdio: 'inherit',
  });
  const vectorRuntime = {
    core: vectorCore, cwd: fixture, args: ['-test.run=^TestContentPipelineServer$'],
    env: buildEnv({ LL_FIXTURE_PORT: String(provider.address().port) }),
  };
  console.log('Vector phase: Go integration test server, persisted SQLite workspace and loopback embedding fixture.');
  api = await start(base, vectorRuntime);
  await api('/secrets/sync', embedding);
  // Attach a rejection handler before deliberately ending the server.
  const interrupted = api(resources + '/rag/index', {}).then(() => false, () => true);
  await until(() => embeddingBatches > 1 && readDB('SELECT COUNT(*) AS count FROM course_embedding_batches').count > 0,
    'a committed vector batch while a later batch is in flight');
  assert.equal(readDB('SELECT COUNT(*) AS count FROM course_embedding_publications').count, 0);
  await crash();
  assert.ok(await interrupted, 'the initial build was interrupted');
  holdEmbedding = false;
  embeddingPause.open();
  api = await start(base, vectorRuntime);
  await api('/secrets/sync', embedding);
  // A recovered queue entry owns the single-flight slot. A manual rebuild
  // must not steal it, and must reuse its committed batches after cancellation.
  const recovered = (await api('/jobs/incomplete')).jobs.find(j =>
    j.job_type === 'rag_index' && j.target_id === semanticCourse.id);
  assert.equal(recovered?.state, 'queued');
  await assert.rejects(api(resources + '/rag/index', {}), /409: .*job_conflict/);
  await api('/jobs/' + recovered.id + '/cancel', {});
  assert.ok(readDB('SELECT COUNT(*) AS count FROM course_embedding_batches').count > 0);
  const report = await api(resources + '/rag/index', {});
  assert.ok(report.resumed_passages > 0, 'the interrupted embedding batch must be reused');
  const coverage = await api(resources + '/rag/index');
  assert.equal(coverage.indexed_items, coverage.total_items);
  const hit = (await search()).hits[0];
  assert.equal(hit.source_id, endPage.id);
  assert.equal(hit.page_no, 28);
  assert.ok(hit.vector_score > 0 && hit.snippet.includes('routine conditions'));
  console.log('Index: resumed ' + report.resumed_passages + ' passages, then found page 28 by vectors alone; keyword baseline was zero.');

  const publication = () => readDB('SELECT generation_id FROM course_embedding_publications').generation_id;
  const priorGeneration = publication();
  const priorBatches = embeddingBatches;
  embeddingEvidence = 'section 1 lists opening hours';
  embeddingPause = gate();
  holdEmbedding = true;
  const refresh = api(resources + '/rag/index', {});
  void refresh.catch(() => {});
  await until(() => embeddingBatches > priorBatches, 'a fresh provider request for the same-model rebuild');
  assert.equal(publication(), priorGeneration);
  assert.equal((await search()).hits[0]?.source_id, endPage.id, 'unfinished refresh must leave the prior complete index active');
  holdEmbedding = false;
  embeddingPause.open();
  await refresh;
  assert.notEqual(publication(), priorGeneration);
  const refreshedHits = (await search()).hits;
  assert.equal(refreshedHits[0]?.page_no, 1);
  assert.ok(refreshedHits.every(value => value.source_id !== endPage.id), 'published rebuild must not reuse stale vectors');
  console.log('Index: same-model rebuild served the previous generation while in progress, then used only the refreshed vectors.');

  if (liveKey) {
    await api('/secrets/sync', { ...embedding, embedding_base_url: 'https://vector.example/live', embedding_model: 'BAAI/bge-m3' });
    const live = await api(resources + '/rag/index', {});
    assert.ok(!live.degraded_reason, live.degraded_reason);
    const actual = (await search()).hits[0];
    assert.equal(actual.source_id, endPage.id);
    assert.equal(actual.page_no, 28);
    assert.ok(actual.vector_score > 0 && actual.snippet.includes('routine conditions'));
    console.log('SiliconFlow BAAI/bge-m3: page 28 ranked first, cosine ' + actual.vector_score.toFixed(3) + ', with the tail evidence.');
  }
} finally {
  ocrPause.open();
  embeddingPause.open();
  if (activeCore) await stopChildTree(activeCore);
  if (provider.listening) {
    provider.closeAllConnections();
    await new Promise(resolve => provider.close(resolve));
  }
  const verified = await realpath(fixture);
  if (dirname(verified).toLowerCase() === temp.toLowerCase() && basename(verified).startsWith('ll-content-pipeline-')) {
    await rm(verified, { recursive: true, force: true, maxRetries: 4 });
  }
}

