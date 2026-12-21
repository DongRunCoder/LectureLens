// Used by test-sprint-recovery.mjs --stress, always inside its disposable profile.
import assert from 'node:assert/strict';
import { setTimeout as delay } from 'node:timers/promises';
import { readEvents } from './smoke-streams.mjs';

export async function streamFixture(messages, res) {
  const marker = messages.at(-1).content.match(/section\d+/)?.[0];
  if (!marker) return res.writeHead(400).end();
  res.writeHead(200, { 'Content-Type': 'text/event-stream' });
  const send = delta => res.write('data: ' + JSON.stringify({ choices: [{ delta }] }) + '\n\n');
  send({ reasoning_content: 'outline' });
  send({ content: '{"summary_zh":"向量' });
  await delay(10);
  send({ content: ' ' + marker + '"}' });
  res.end('data: [DONE]\n\n');
}

function stats(samples) {
  const sorted = [...samples].sort((a, b) => a - b);
  const percentile = p => Math.round(sorted[Math.ceil(p * sorted.length) - 1]);
  return { count: sorted.length, p50_ms: percentile(0.5), p95_ms: percentile(0.95), max_ms: percentile(1) };
}

export async function exerciseLoad({ api, request, watch, calls }) {
  const clients = 12, rounds = 100, sprintRounds = 4, questions = 3;
  const courses = [];
  for (let i = 0; i < 3; i++) {
    const marker = 'section' + i;
    const course = await api('courses', { code: 'LOAD' + i, title: marker });
    const home = 'courses/' + course.id;
    const lecture = await api(home + '/lectures', { title: marker });
    const path = 'lectures/' + lecture.id;
    const imported = await api(path + '/import-transcript', {
      content: '1\n00:00:00,000 --> 00:00:03,000\nVectors have magnitude and direction in ' + marker + '.\n',
    });
    courses.push({ course, home, marker, path, lecture, segment: imported.segments[0] });
  }
  const initialCalls = calls.length;
  const streaming = [], firstText = [], search = [], sprints = [];
  const start = performance.now();
  async function reader(index) {
    for (let i = 0; i < rounds; i++) {
      const { home, path, marker, lecture, segment } = courses[(index + i) % courses.length];
      let t = performance.now();
      const { hits } = await api(home + '/rag/search', { query: 'vectors', limit: 4 });
      search.push(performance.now() - t);
      assert.deepEqual(hits.map(hit => hit.source_id), [segment.id]);
      t = performance.now();
      let first;
      const events = await readEvents(await request(path + '/catchup/stream', {}), event => {
        if (event.name === 'content_delta') first ??= performance.now() - t;
      });
      streaming.push(performance.now() - t);
      assert.deepEqual(events.map(e => e.name),
        ['meta', 'reasoning_delta', 'content_delta', 'content_delta', 'citations', 'verification', 'done']);
      firstText.push(first);
      const { data } = events.at(-1);
      assert.equal(data.lecture_id, lecture.id);
      assert.equal(data.degraded, false);
      assert.equal(data.summary_zh, '向量 ' + marker);
      assert.equal(events[2].data.delta + events[3].data.delta, data.summary_zh);
      // Spread the reads across the Python verification and publication phases.
      await delay(125);
    }
  }
  async function writer({ course, home, marker }) {
    const published = [];
    for (let i = 0; i < sprintRounds; i++) {
      const t = performance.now();
      const { run_id: id } = await api('workflows/exam-sprint', {
        course_id: course.id, days: 1, question_count: questions,
      });
      const waiting = await watch(id, 'waiting_approval');
      const approve = async () => {
        const response = await request('workflows/' + id + '/approve', {
          focus_topics: ['vectors'], question_types: { calculation: 1 },
        });
        await response.json();
        return response.status;
      };
      assert.deepEqual((await Promise.all([approve(), approve()])).sort(), [202, 409]);
      const result = await watch(id, 'completed', waiting.steps[0].id);
      sprints.push(performance.now() - t);
      assert.equal(result.course_id, course.id);
      assert.equal(result.llm_calls, 3 + questions * 2);
      assert(result.cost_usd <= result.max_cost_usd);
      const sources = result.steps.find(s => s.step === 'retriever').output.sources.vectors;
      assert.equal(sources.length, 1);
      assert(sources[0].excerpt.includes(marker));
      const verified = result.steps.filter(s => s.step === 'verifier' && s.output.codeact === 'passed');
      assert.equal(new Set(verified.map(s => s.question_index)).size, questions);
      published.push(result.exam_id);
    }
    const { mock_exams: exams } = await api(home + '/exam/dashboard');
    assert.deepEqual(exams.map(exam => exam.id).sort(), published.sort());
    assert(exams.every(exam => exam.questions.length === questions));
  }
  await Promise.all([...courses.map(writer), ...Array.from({ length: clients }, (_, i) => reader(i))]);
  assert.equal(calls.slice(initialCalls).filter(name => name === 'Catchup').length, clients * rounds);
  assert.equal(calls.length - initialCalls, streaming.length + sprints.length * (3 + questions * 2));
  assert.equal((await api('system/status')).worker.state, 'ready');
  console.log('PASS: loopback load, no retries, duplicate approvals rejected, isolated course evidence', JSON.stringify({
    readers: clients, writers: courses.length, duration_ms: Math.round(performance.now() - start),
    search: stats(search), first_text: stats(firstText), stream: stats(streaming), sprint: stats(sprints),
  }));
}
