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

test('capture power follows suspension, crash, duplicate release and explicit reactivation', () => {
  const { CapturePower } = createRequire(import.meta.url)('../dist/shortcuts.js');
  const events = [];
  const power = new CapturePower({
    start(kind) { events.push(kind); return 0; },
    stop(id) { events.push(id); },
  });
  power.active(true);
  power.active(true);
  assert.equal(power.suspend(), true);
  assert.equal(power.suspend(), false);
  power.active(true);
  assert.deepEqual(events, ['prevent-app-suspension', 0]);
  power.wake();
  power.active(false);
  assert.equal(events.length, 2);
  power.active(true);
  power.active(false);
  power.active(false);
  power.wake();
  assert.deepEqual(events, ['prevent-app-suspension', 0, 'prevent-app-suspension', 0]);
});

test('shortcut preferences disable or remap individual actions atomically', () => {
  const keys = new Set();
  const hot = new RecordingShortcuts({
    register(key) { keys.add(key); return true; },
    unregister(key) { keys.delete(key); },
  }, () => {});
  hot.setActive(true);
  hot.configure({ 'live:catchup': '', 'snapshot:capture': 'Control+Alt+F7' });
  assert.equal(keys.size, 6);
  assert.ok(!keys.has('Alt+M') && keys.has('Control+Alt+F7'));
  for (const invalid of ['Alt+1', 'A', 'Ctrl+X+Alt', 2]) {
    assert.throws(() => hot.configure({ 'snapshot:capture': invalid }));
  }
  assert.equal(hot.status().bindings['live:catchup'], '');
  assert.equal(keys.size, 6);
  hot.setActive(false);
  assert.equal(keys.size, 0);
});
