import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import Module, { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

const require = createRequire(import.meta.url);
const originalLoad = Module._load;
const safeStorage = {
  isEncryptionAvailable: () => true,
  encryptString: (text) => Buffer.from(text.split('').reverse().join('')),
  decryptString: (buffer) => buffer.toString().split('').reverse().join(''),
};
test('advanced routes keep typed values and revoke an encrypted custom key', () => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-advanced-'));
  try {
    const store = new SecretStore(dir);
    const patch = { custom_llm_api_key: 'sk-fixture-gateway', custom_llm_base_url: 'https://gateway.example/v1',
      local_llm_enabled: false, local_llm_num_ctx: 8192, rerank_enabled: true, proxy_mode: 'direct' };
    store.save({ ...patch, deepseek_chat_model: 'sk-fixture-gateway', embedding_model: 'invalid model?' });
    assert.deepEqual(new SecretStore(dir).load(), patch);
    for (const bad of ['http://gateway.example', 'https://169.254.169.254', 'https://[::1]', 'https://127.1']) {
      assert.throws(() => store.save({ custom_llm_base_url: bad, custom_llm_api_key: 'new-key' }));
      assert.throws(() => store.save({ embedding_base_url: bad, embedding: 'new-key' }));
      assert.deepEqual(new SecretStore(dir).load(), patch);
    }
    assert.equal(store.save({ custom_llm_api_key: '' }).syncPayload.custom_llm_api_key, '');
    assert.doesNotMatch(readFileSync(join(dir, 'secrets.enc'), 'utf8'), /sk-fixture/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

let SecretStore, Profiles;
try {
  Module._load = function (specifier, ...args) {
    if (specifier === 'electron') return { safeStorage };
    return originalLoad.call(this, specifier, ...args);
  };
  ({ SecretStore } = require('../dist/secretStore.js'));
  ({ Profiles } = require('../dist/profiles.js'));
} finally {
  Module._load = originalLoad;
}

test('revocation persists across desktop sessions and emits explicit Go Core deletion fields', () => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-key-test-'));
  try {
    const store = new SecretStore(dir);
    const key = 'sk-fixture-alias-0123';
    const retained = 'sk-fixture-other-4567';
    store.save({ embedding: key, embedding_base_url: 'https://api.siliconflow.cn/v1', deepseek: key, vision: retained });
    const result = store.save({ siliconflow: '', embedding_base_url: '', embedding_model: '' });
    assert.equal(result.encryptedWithOS, true);
    assert.deepEqual(result.syncPayload, {
      bailian_asr_reuse_disabled: false, siliconflow_reuse_disabled: false,
      deepseek: key, siliconflow: '', vision: retained, cloud_asr: '', bailian_asr: '', embedding: '', canvas_token: '',
      embedding_base_url: '', embedding_model: '', canvas_base_url: '', bailian_asr_workspace: '', bailian_asr_region: '',
    });
    assert.deepEqual(new SecretStore(dir).load(), { deepseek: key, vision: retained });
    assert.doesNotMatch(readFileSync(join(dir, 'secrets.enc'), 'utf8'), /sk-fixture/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('saves independent Bailian ASR credentials and cancels them without clearing Deepgram', () => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-key-test-'));
  try {
    const store = new SecretStore(dir);
    const key = 'sk-bailian-fixture-only';
    store.save({ bailian_asr: key, bailian_asr_workspace: 'llm-fixture', bailian_asr_region: 'ap-southeast-1', cloud_asr: 'fixture-deepgram' });
    assert.doesNotMatch(readFileSync(join(dir, 'secrets.enc'), 'utf8'), /sk-bailian/);
    const reopened = new SecretStore(dir);
    assert.equal(reopened.load().bailian_asr, key);
    const invalid = reopened.save({ bailian_asr_workspace: 'https://example.invalid', bailian_asr_region: key });
    assert.equal(invalid.syncPayload.bailian_asr_workspace, 'llm-fixture');
    assert.equal(invalid.syncPayload.bailian_asr_region, 'ap-southeast-1');
    const revoked = reopened.save({ bailian_asr: '', bailian_asr_workspace: '', bailian_asr_region: '' });
    assert.equal(revoked.syncPayload.bailian_asr, '');
    assert.equal(revoked.syncPayload.bailian_asr_workspace, '');
    assert.equal(revoked.syncPayload.bailian_asr_region, '');
    assert.deepEqual(new SecretStore(dir).load(), { cloud_asr: 'fixture-deepgram' });
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('protected files survive unavailable storage, failed recovery and restart', t => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-recovery-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const path = join(dir, 'secrets.enc');
  const s = new SecretStore(dir);
  assert.equal(s.status().state, 'empty');
  s.save({ vision: 'private-fixture' });
  const original = readFileSync(path);
  const lock = t.mock.method(safeStorage, 'isEncryptionAvailable', () => false);
  assert.equal(s.status().state, 'locked');
  assert.throws(() => s.save({ vision: 'changed' }));
  assert.throws(() => s.recover(true));
  assert.deepEqual(readFileSync(path), original);
  lock.mock.restore();
  assert.equal(new SecretStore(dir).load().vision, 'private-fixture');
  writeFileSync(path, 'damaged');
  assert.equal(s.status().state, 'corrupt');
  assert.deepEqual(s.load(), {});
  assert.throws(() => s.recover(false));
  assert.throws(() => s.save({ vision: 'changed' }));
  assert.deepEqual(readdirSync(dir), ['secrets.enc']);
  const failure = t.mock.method(safeStorage, 'encryptString', () => { throw new Error('locked'); });
  assert.throws(() => s.recover(true));
  assert.equal(readFileSync(path, 'utf8'), 'damaged');
  failure.mock.restore();
  const recovered = s.recover(true);
  assert.equal(recovered.syncPayload.vision, '');
  assert.equal(readFileSync(join(dir, recovered.backup), 'utf8'), 'damaged');
  assert.equal(new SecretStore(dir).status().state, 'ready');
  assert.deepEqual(new SecretStore(dir).load(), {});
  assert.throws(() => s.recover(true));
});

test('a session without OS storage never writes plaintext', t => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-memory-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  t.mock.method(safeStorage, 'isEncryptionAvailable', () => false);
  const store = new SecretStore(dir);
  assert.equal(store.save({ deepseek: 'memory-only' }).encryptedWithOS, false);
  assert.equal(store.status().state, 'memory');
  assert.equal(store.load().deepseek, 'memory-only');
  assert.deepEqual(readdirSync(dir), []);
});

test('revoking inherited capabilities preserves independent keys after restart', t => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-sources-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const s = new SecretStore(dir);
  s.save({ vision: 'same', embedding: 'same', embedding_base_url: 'https://api.siliconflow.cn/v1' });
  s.save({ siliconflow: '', bailian_asr: '' });
  const disk = new SecretStore(dir).load();
  assert.equal(disk.vision, 'same');
  assert.equal(disk.embedding, 'same');
  assert.equal(disk.siliconflow_reuse_disabled, true);
  assert.equal(disk.bailian_asr_reuse_disabled, true);
  const saved = s.save({ vision: 'new', embedding: 'new' });
  assert.equal(saved.syncPayload.siliconflow_reuse_disabled, false);
  assert.equal(saved.syncPayload.bailian_asr_reuse_disabled, false);
});

test('dev seed runs once, explicit file is session-only, manual sync is persisted', t => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-dev-env-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const local = join(dir, '.env.local');
  const explicit = join(dir, 'manual');
  writeFileSync(local, '\uFEFFDEEPSEEK_API_KEY="first"\r\nDASHSCOPE_API_KEY=vision\r\nIGNORED=never');
  const store = new SecretStore(dir);
  store.configureEnv(false, dir);
  assert.deepEqual(store.load(), { deepseek: 'first', vision: 'vision' });
  store.save({ deepseek: '' });
  writeFileSync(local, 'DEEPSEEK_API_KEY=second');
  const reopened = new SecretStore(dir);
  reopened.configureEnv(false, dir);
  assert.deepEqual(reopened.load(), { vision: 'vision' });
  writeFileSync(explicit, 'DEEPSEEK_API_KEY=session\nRERANK_ENABLED=false');
  reopened.configureEnv(false, dir, explicit);
  assert.equal(reopened.load().deepseek, 'session');
  assert.equal(reopened.save({ cloud_asr: 'speech' }).syncPayload.deepseek, 'session');
  assert.equal(reopened.load().rerank_enabled, false);
  assert.deepEqual(new SecretStore(dir).load(), { vision: 'vision', cloud_asr: 'speech' });
  assert.equal(reopened.loadLocalEnv().syncPayload.deepseek, 'session');
  assert.equal(new SecretStore(dir).load().deepseek, 'second');
});

test('packaged and damaged stores cannot be seeded, invalid input never replaces disk', t => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-block-env-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const file = join(dir, '.env.local');
  writeFileSync(file, 'DEEPSEEK_API_KEY=fixture');
  const packaged = new SecretStore(dir);
  packaged.configureEnv(true, dir, file);
  assert.deepEqual(packaged.load(), {});
  assert.throws(() => packaged.loadLocalEnv());
  writeFileSync(join(dir, 'secrets.enc'), 'bad');
  const dev = new SecretStore(dir);
  dev.configureEnv(false, dir);
  assert.equal(dev.status().state, 'corrupt');
  assert.throws(() => dev.loadLocalEnv());
  dev.recover(true);
  for (const text of ['DEEPSEEK_API_KEY=$' + '{BAD}', 'EMBEDDING_BASE_URL=http://localhost',
    'DEEPSEEK_API_KEY=one\nDEEPSEEK_API_KEY=two', 'LOCAL_LLM_NUM_CTX=bad']) {
    writeFileSync(file, text);
    assert.throws(() => dev.loadLocalEnv());
    assert.deepEqual(dev.load(), {});
  }
});

test('named profiles and authenticated portable files keep all secret fields encrypted', async t => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-profiles-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const store = new SecretStore(join(dir, 'data'));
  const profiles = new Profiles(dir, store);
  const path = join(dir, 'transfer.llconfig');
  const sample = { vision: 'fixture-value', custom_llm_model: 'example', rerank_enabled: false };
  store.save(sample);
  profiles.save('课程 A');
  assert.throws(() => profiles.save('课程 A'));
  assert.throws(() => profiles.save('../test'));
  assert.deepEqual(profiles.list(), ['课程 A']);
  await profiles.exportFile(path, 'fixture long password');
  assert.doesNotMatch(readFileSync(path, 'utf8'), /fixture-value|custom_llm/);
  store.save({ vision: 'old', custom_llm_api_key: 'old-key', custom_llm_base_url: 'https://old.example' });
  const before = store.load();
  await assert.rejects(profiles.importFile(path, 'wrong password', async () => {}));
  assert.deepEqual(store.load(), before);
  const seen = [];
  await assert.rejects(profiles.activate('课程 A', async payload => {
    seen.push(payload);
    if (seen.length === 1) throw new Error('rejected');
  }));
  assert.deepEqual(store.load(), before);
  assert.equal(seen.at(-1).vision, 'old');
  await profiles.importFile(path, 'fixture long password', async payload => {
    assert.equal(payload.custom_llm_api_key, '');
    assert.equal(payload.custom_llm_base_url, '');
    assert.equal(payload.vision, sample.vision);
  });
  assert.deepEqual(new SecretStore(join(dir, 'data')).load(), sample);
  const envelope = JSON.parse(readFileSync(path, 'utf8'));
  for (const patch of [{ version: 2 }, { n: 1 }, { tag: 'invalid' }, { data: envelope.data.slice(4) }]) {
    writeFileSync(path, JSON.stringify({ ...envelope, ...patch }));
    await assert.rejects(profiles.importFile(path, 'fixture long password', async () => {}));
  }
  writeFileSync(path, Buffer.alloc(300000));
  await assert.rejects(profiles.importFile(path, 'fixture long password', async () => {}));
  assert.deepEqual(store.load(), sample);
});

test('full profile replacement validates every field before changing disk or Core', async t => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-validation-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const store = new SecretStore(dir);
  store.save({ deepseek: 'original' });
  let calls = 0;
  for (const bad of [
    { custom_llm_base_url: 'https://127.0.0.1' }, { embedding_base_url: 'https://user@example.com' },
    { canvas_base_url: 'http://localhost' }, { deepseek_chat_model: 'invalid name' },
    { rerank_enabled: 'true' }, { deepseek: {} }, { system_proxies: {} }, { bad: 1 },
  ]) {
    await assert.rejects(store.replace(bad, async () => { calls++; }));
  }
  t.mock.method(safeStorage, 'encryptString', () => { throw new Error('locked'); });
  await assert.rejects(store.replace({ vision: 'new' }, async () => { calls++; }));
  assert.equal(calls, 0);
  assert.deepEqual(store.load(), { deepseek: 'original' });
});

test('explicit opt-outs survive before the first source key and through unrelated saves', t => {
  const dir = mkdtempSync(join(tmpdir(), 'lecture-lens-reuse-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  new SecretStore(dir).save({ siliconflow_reuse_disabled: true, bailian_asr_reuse_disabled: true });
  const store = new SecretStore(dir);
  for (const patch of [
    { deepseek_chat_model: 'lesson-chat' },
    { vision: 'first-source', embedding: 'first-source', embedding_base_url: 'https://api.siliconflow.cn/v1' },
  ]) {
    const { syncPayload } = store.save(patch);
    assert.equal(syncPayload.siliconflow_reuse_disabled, true);
    assert.equal(syncPayload.bailian_asr_reuse_disabled, true);
  }
  const cleared = store.save({ siliconflow_reuse_disabled: false, bailian_asr_reuse_disabled: false });
  assert.equal(cleared.syncPayload.siliconflow_reuse_disabled, false);
  assert.equal(cleared.syncPayload.bailian_asr_reuse_disabled, false);
});
