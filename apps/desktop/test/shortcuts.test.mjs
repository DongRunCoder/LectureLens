import assert from 'node:assert/strict';
import test from 'node:test';
import { createRequire } from 'node:module';
const { CaptureGate, RecordingShortcuts } = createRequire(import.meta.url)('../dist/shortcuts.js');

test('register only while capturing, tolerate occupied keys and drop stale callbacks', () => {
  const bindings = new Map();
  const actions = [];
  let attempts = 0;
  const shortcuts = new RecordingShortcuts({
    register(key, callback) {
      attempts++;
      if (key === 'Alt+S') return false;
      if (key === 'Alt+M') throw new Error('unavailable');
      bindings.set(key, callback);
      return true;
    },
    unregister(key) { assert.ok(bindings.delete(key)); },
  }, action => actions.push(action));
  assert.equal(attempts, 0);
  shortcuts.setActive(true);
  shortcuts.setActive(true);
  assert.equal(attempts, 7);
  assert.deepEqual(shortcuts.status().conflicts.sort(), ['Alt+M', 'Alt+S']);
  const old = bindings.get('Alt+1');
  old();
  shortcuts.setActive(false);
  shortcuts.setActive(false);
  assert.equal(bindings.size, 0);
  shortcuts.setActive(true);
  old();
  bindings.get('Alt+1')();
  assert.deepEqual(actions, ['bookmark:confused', 'bookmark:confused']);
  shortcuts.setActive(false);
  assert.equal(bindings.size, 0);
});

test('permission denial, pause, saving, abandonment and late confirmations release capture', async () => {
  const changes = [];
  let confirm;
  const gate = new CaptureGate(() => new Promise(resolve => { confirm = resolve; }), v => changes.push(v));
  gate.intent(undefined);
  gate.intent('lesson', 'starting');
  await gate.checkpoint('lesson');
  gate.intent(undefined);
  assert.deepEqual(changes, []);
  gate.intent('lesson');
  await gate.checkpoint('other');
  const late = gate.checkpoint('lesson');
  gate.intent(undefined);
  confirm(true);
  await late;
  assert.deepEqual(changes, []);
  gate.intent('lesson', 'capturing');
  gate.intent('lesson', 'capturing');
  gate.intent('lesson', 'paused');
  gate.intent('lesson', 'capturing');
  gate.intent('lesson', 'saving');
  await gate.checkpoint('lesson');
  gate.intent(undefined);
  assert.deepEqual(changes, [true, false, true, false]);
});

test('legacy capture needs verified live session and ongoing checkpoints', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const changes = [];
  let verified = false;
  const gate = new CaptureGate(async () => verified, v => changes.push(v));
  gate.intent('lesson');
  await gate.checkpoint('lesson');
  assert.deepEqual(changes, []);
  verified = true;
  await gate.checkpoint('lesson');
  t.mock.timers.tick(2500);
  await gate.checkpoint('lesson');
  t.mock.timers.tick(2500);
  assert.deepEqual(changes, [true]);
  t.mock.timers.tick(2000);
  assert.deepEqual(changes, [true, false]);
  gate.intent(undefined);
});
