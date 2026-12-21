import assert from 'node:assert/strict';
import { once } from 'node:events';
import { createServer } from 'node:http';

// Check frames as they arrive. A buffered response would deadlock the first
// catch-up request because its provider waits for the downstream reader.
export async function readEvents(response, onEvent = () => {}) {
  assert.equal(response.status, 200);
  assert.match(response.headers.get('content-type') ?? '', /^text\/event-stream\b/);
  const events = [];
  let pending = '';
  for await (const text of response.body.pipeThrough(new TextDecoderStream('utf-8', { fatal: true }))) {
    pending = (pending + text).replaceAll('\r\n', '\n');
    let end;
    while ((end = pending.indexOf('\n\n')) !== -1) {
      const frame = pending.slice(0, end);
      pending = pending.slice(end + 2);
      const field = key => frame.split('\n').filter(line => line.startsWith(key + ':'))
        .map(line => line.slice(key.length + 1).trimStart()).join('\n');
      if (!field('data')) continue;
      const event = { name: field('event'), id: field('id'), data: JSON.parse(field('data')) };
      onEvent(event);
      events.push(event);
    }
  }
  assert.equal(pending, '', 'truncated SSE frame');
  return events;
}

export async function catchupProvider() {
  let finish;
  const server = createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const input = JSON.parse(Buffer.concat(chunks).toString());
    if (!input.stream || !input.messages.at(-1).content.includes('Vectors')) {
      res.writeHead(400).end();
      return;
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream' });
    const emit = delta => res.write('data: ' + JSON.stringify({ choices: [{ delta }] }) + '\n\n');
    emit({ reasoning_content: 'outline' });
    emit({ content: '{"summary_zh":"向量' });
    const end = () => {
      emit({ content: '有大小和方向。"}' });
      res.end('data: [DONE]\n\n');
    };
    if (!finish) finish = end;
    else end();
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  return {
    baseUrl: 'http://127.0.0.1:' + server.address().port,
    release: () => finish(),
    close() {
      server.close();
      server.closeAllConnections();
    },
  };
}

function checkReply(events, feature, answer) {
  assert.equal(events[0].name, 'meta');
  assert.equal(events[0].data.feature, feature);
  const budget = events[0].data.context_budget;
  assert(budget.max_context_tokens > budget.max_output_tokens && budget.max_output_tokens > 0);
  assert.deepEqual(events.slice(-3).map(e => e.name), ['citations', 'verification', 'done']);
  let visible = '';
  for (const { name, data } of events.slice(1, -3)) {
    if (name === 'reasoning_delta') continue;
    assert.equal(name, 'content_delta');
    visible = (data.replace ? '' : visible) + data.delta;
  }
  assert(visible);
  assert.equal(visible, answer);
}

export async function checkStreams(ep, post, courseId, provider) {
  const home = '/api/v1/courses/' + courseId;
  const lecture = await post(home + '/lectures', { title: 'Vectors' }, 201);
  const path = '/api/v1/lectures/' + lecture.id;
  const imported = await post(path + '/import-transcript', {
    content: '1\n00:00:00,000 --> 00:00:03,000\nVectors have magnitude and direction.\n',
  }, 201);
  assert.equal(imported.imported_count, 1);
  const stream = async (route, body, onEvent) => readEvents(await fetch(ep.baseUrl + route + '/stream', {
    method: 'POST', signal: AbortSignal.timeout(15_000), redirect: 'error',
    headers: { Authorization: 'Bearer ' + ep.token, 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  }), onEvent);
  const qa = await stream(home + '/qa', { question: 'Vectors' });
  checkReply(qa, 'grounded_qa', qa.at(-1).data.answer_zh);
  assert.match(qa.at(-1).data.answer_zh, /magnitude/);
  assert(qa.at(-3).data.citations.length);
  assert(qa.at(-1).data.trace_run_id);
  const invalid = await stream(home + '/qa', { question: '' });
  assert.deepEqual(invalid.map(e => e.name), ['meta', 'error']);
  const session = await post(home + '/tutor/sessions', { topic: 'Arithmetic' }, 201);
  const tutor = await stream('/api/v1/tutor/sessions/' + session.id + '/messages',
    { message: 'Calculate 2+2', request_reveal: true });
  checkReply(tutor, 'socratic_tutor', tutor.at(-1).data.reply_message.content);
  assert.match(tutor.at(-1).data.reply_message.content, /CodeAct.*4/);

  await post('/api/v1/secrets/sync', { deepseek: 'loopback-stream-fixture' });
  const recap = await stream(path + '/catchup', {}, event => {
    if (event.name === 'content_delta' && event.data.delta === '向量') provider.release();
  });
  checkReply(recap, 'live_catchup', recap.at(-1).data.summary_zh);
  assert.deepEqual(recap.slice(1, -3).map(e => e.name), ['reasoning_delta', 'content_delta', 'content_delta']);
  assert.equal(recap.at(-1).data.summary_zh, '向量有大小和方向。');
  assert.equal(recap.at(-1).data.degraded, false);
  console.log('PASS: authenticated QA, tutor and incremental catch-up SSE, context budget and error terminal');
}
