import { safeStorage } from 'electron';
import { randomUUID } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, statSync, renameSync, unlinkSync, writeFileSync } from 'node:fs';
import { BlockList, isIP } from 'node:net';
import { dirname, join } from 'node:path';
import type { SecretPayload } from './sidecar';

const SECRET_LIKE_RE = /(?:^|[^a-z0-9])(?:sk|ds)-[A-Za-z0-9_-]{8,}/i;
const BAILIAN_WORKSPACE_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i;
const keyFields = ['custom_llm_api_key', 'deepseek', 'siliconflow', 'vision', 'cloud_asr', 'bailian_asr', 'embedding', 'canvas_token'] as const;
const advanced = ['deepseek_chat_model', 'deepseek_reasoner_model', 'deepseek_ocr_model', 'siliconflow_chat_model', 'siliconflow_ocr_model', 'dashscope_chat_model', 'dashscope_ocr_model', 'custom_llm_base_url', 'custom_llm_model', 'local_llm_base_url', 'local_llm_model', 'proxy_mode', 'proxy_url'] as const;
const optionalFields = new Set<string>(['custom_llm_api_key', ...advanced]);
const settingFields = [...advanced, 'embedding_base_url', 'embedding_model', 'canvas_base_url', 'bailian_asr_workspace', 'bailian_asr_region'] as const;
const fields = [...keyFields, ...settingFields] as const;

function isSecretLike(value: string | undefined): boolean {
  const s = (value ?? '').trim();
  return SECRET_LIKE_RE.test(s) || s.toLowerCase().startsWith('bearer ');
}

// Reject invalid destinations before persisting a key. Go also checks and
// pins all resolved addresses at request time, including DNS hostnames.
const blocked = new BlockList();
for (const [ip, prefix] of [
  ['0.0.0.0', 8], ['10.0.0.0', 8], ['100.64.0.0', 10], ['127.0.0.0', 8],
  ['169.254.0.0', 16], ['172.16.0.0', 12], ['192.0.0.0', 24], ['192.168.0.0', 16],
  ['198.18.0.0', 15], ['224.0.0.0', 3], ['168.63.129.16', 32],
] as const) blocked.addSubnet(ip, prefix);
for (const [ip, prefix] of [
  ['::', 128], ['::1', 128], ['fc00::', 7], ['fe80::', 10], ['ff00::', 8],
  ['2001::', 32], ['2002::', 16], ['64:ff9b::', 96],
] as const) blocked.addSubnet(ip, prefix, 'ipv6');

function publicHost(hostname: string): boolean {
  const host = hostname.replace(/^\[|\]$|\.$/g, '');
  const family = isIP(host);
  if (family) return !blocked.check(host, family === 6 ? 'ipv6' : 'ipv4');
  return host.includes('.') && !/\.(localhost|local)$/i.test(host);
}

function cleanNonSecretField(key: (typeof settingFields)[number], value: string | undefined): string | undefined {
  const s = typeof value === 'string' ? value.trim() : '';
  if (!s || isSecretLike(s)) return undefined;
  if (key === 'proxy_mode' && !['follow_system', 'direct', 'custom'].includes(s)) return undefined;
  if (key.endsWith('_model') && !/^[a-z0-9_.:/@+-]{1,160}$/i.test(s)) return undefined;
  if (key === 'proxy_url' || key === 'embedding_base_url' || key === 'custom_llm_base_url' || key === 'local_llm_base_url') {
    try {
      const u = new URL(s);
      if (!u.hostname || u.port === '0' || s.includes('?') || u.username || u.password || u.search || u.hash || isSecretLike(decodeURIComponent(u.pathname))) return undefined;
      if (key === 'proxy_url' && (!['http:', 'https:', 'socks5:'].includes(u.protocol) || (u.pathname && u.pathname !== '/'))) return undefined;
      if ((key === 'custom_llm_base_url' || key === 'embedding_base_url') && (u.protocol !== 'https:' || !publicHost(u.hostname))) return undefined;
      if (key === 'local_llm_base_url' && (!['http:', 'https:'].includes(u.protocol) || !['127.0.0.1', 'localhost'].includes(u.hostname))) return undefined;
    } catch { return undefined; }
  }
  if (key === 'bailian_asr_workspace' && !BAILIAN_WORKSPACE_RE.test(s)) return undefined;
  if (key === 'bailian_asr_region' && s !== 'cn-beijing' && s !== 'ap-southeast-1') return undefined;
  return s;
}

function applyOptions(dst: SecretPayload, src: SecretPayload) {
  for (const name of ['local_llm_enabled', 'rerank_enabled', 'siliconflow_reuse_disabled', 'bailian_asr_reuse_disabled'] as const) {
    if (typeof src[name] === 'boolean') dst[name] = src[name];
  }
  const n = src.local_llm_num_ctx;
  if (typeof n === 'number' && Number.isInteger(n) && n >= 0 && n <= 1048576) dst.local_llm_num_ctx = n || 8192;
}

const envFields = new Map<string, keyof SecretPayload>([
  ['DEEPSEEK_API_KEY', 'deepseek'], ['SILICONFLOW_API_KEY', 'siliconflow'],
  ['DASHSCOPE_API_KEY', 'vision'], ['DEEPGRAM_API_KEY', 'cloud_asr'],
  ['BAILIAN_ASR_API_KEY', 'bailian_asr'], ['EMBEDDING_API_KEY', 'embedding'],
  ['CUSTOM_LLM_API_KEY', 'custom_llm_api_key'], ['CANVAS_TOKEN', 'canvas_token'],
  ['LOCAL_LLM_ENABLED', 'local_llm_enabled'], ['LOCAL_LLM_NUM_CTX', 'local_llm_num_ctx'],
  ['RERANK_ENABLED', 'rerank_enabled'],
]);
for (const name of settingFields) envFields.set(name.toUpperCase(), name);

function readEnv(path: string): SecretPayload {
  const stat = statSync(path);
  if (!stat.isFile() || stat.size > 64 * 1024) throw new Error('配置文件无效或过大。');
  const result: Record<string, string | number | boolean> = {};
  for (const raw of readFileSync(path, 'utf8').replace(/^\uFEFF/, '').split(/\r?\n/)) {
    const line = raw.trim();
    if (!line || line.startsWith('#')) continue;
    const match = /^([A-Z_][A-Z_0-9]*)\s*=\s*(.*)$/.exec(line);
    if (!match) throw new Error('配置文件格式无效。');
    const key = envFields.get(match[1]);
    if (!key) continue;
    if (key in result) throw new Error('配置项重复。');
    const value = match[2].replace(/^(["'])(.*)\1$/, '$2').trim();
    if (!value) continue;
    if (/[\x00-\x1f\x60]|\$[({]/.test(value)) throw new Error('配置文件仅支持字面量。');
    if (key === 'local_llm_enabled' || key === 'rerank_enabled') {
      if (!/^(true|false)$/.test(value)) throw new Error('开关配置无效。');
      result[key] = value === 'true';
    } else if (key === 'local_llm_num_ctx') {
      if (!/^\d+$/.test(value) || Number(value) > 1048576) throw new Error('上下文长度无效。');
      result[key] = Number(value);
    } else {
      const field = settingFields.find(f => f === key);
      if (field && !cleanNonSecretField(field, value)) throw new Error('模型或端点配置无效。');
      result[key] = value;
    }
  }
  if (!Object.keys(result).length) throw new Error('配置文件没有可导入的字段。');
  return result;
}

class CorruptStore extends Error {}

export class SecretStore {
  private readonly filePath: string;
  private memoryCache: SecretPayload = {};
  private localEnv?: string;
  private session?: SecretPayload;
  private envState: 'disabled' | 'idle' | 'seeded' | 'session' | 'failed' = 'disabled';

  configureEnv(packaged: boolean, root: string, explicit?: string) {
    this.localEnv = undefined;
    this.session = undefined;
    this.envState = 'disabled';
    if (packaged) return;
    this.localEnv = join(root, '.env.local');
    this.envState = 'idle';
    if (explicit) {
      this.session = readEnv(explicit);
      this.envState = 'session';
      return;
    }
    const status = this.status();
    if (status.state === 'empty' && status.encryptedWithOS && existsSync(this.localEnv)) {
      try {
        this.loadLocalEnv();
        this.envState = 'seeded';
      } catch { this.envState = 'failed'; }
    }
  }

  loadLocalEnv() {
    if (!this.localEnv) throw new Error('打包版本不读取本地环境文件。');
    if (!safeStorage.isEncryptionAvailable()) throw new Error('系统加密存储暂不可用。');
    const saved = this.save(readEnv(this.localEnv));
    if (!this.session) this.envState = 'seeded';
    return saved;
  }

  get envStatus() { return this.envState; }

  constructor(userDataDir: string) {
    this.filePath = join(userDataDir, 'secrets.enc');
  }

  status() {
    const encryptedWithOS = safeStorage.isEncryptionAvailable();
    if (!existsSync(this.filePath)) {
      return { state: Object.keys(this.memoryCache).length ? 'memory' : 'empty', encryptedWithOS };
    }
    if (!encryptedWithOS) return { state: 'locked', encryptedWithOS };
    try {
      this.read();
      return { state: 'ready', encryptedWithOS };
    } catch (err) {
      return { state: err instanceof CorruptStore ? 'corrupt' : 'unavailable', encryptedWithOS };
    }
  }

  recover(confirmed: boolean) {
    if (confirmed !== true || this.status().state !== 'corrupt') throw new Error('请先确认恢复损坏的密钥文件。');
    const backup = 'secrets.enc.' + randomUUID() + '.corrupt';
    const saved = this.persist({}, {}, {}, backup);
    return { ...saved, backup };
  }

  load(): SecretPayload {
    try {
      this.memoryCache = this.read();
      return this.session ? this.merge(this.memoryCache, this.session) : { ...this.memoryCache };
    } catch {
      return this.session ? this.merge({}, this.session) : {};
    }
  }

  private read(): SecretPayload {
    if (!existsSync(this.filePath)) return { ...this.memoryCache };
    if (!safeStorage.isEncryptionAvailable()) throw new Error('系统加密存储暂不可用。');
    const encrypted = readFileSync(this.filePath);
    let stored: SecretPayload;
    try {
      stored = JSON.parse(safeStorage.decryptString(encrypted));
      if (!stored || typeof stored !== 'object' || Array.isArray(stored)) throw new Error();
    } catch {
      throw new CorruptStore('无法解密或解析密钥文件，已保留原件。');
    }
    const clean: SecretPayload = {};
    for (const key of keyFields) {
      if (typeof stored[key] === 'string' && stored[key].trim()) clean[key] = stored[key].trim();
    }
    for (const key of settingFields) {
      const value = cleanNonSecretField(key, stored[key]);
      if (value) clean[key] = value;
    }
    if (stored.embedding_base_url && !clean.embedding_base_url) delete clean.embedding;
    applyOptions(clean, stored);
    return clean;
  }

  // Strict import is a full replacement. Never carry a credential across profiles.
  private validateProfile(input: SecretPayload) {
    const invalid = () => new Error('方案包含不支持的字段或无效设置。');
    if (!input || typeof input !== 'object' || Array.isArray(input)) throw invalid();
    for (const [name, value] of Object.entries(input)) {
      if (['local_llm_enabled', 'rerank_enabled', 'siliconflow_reuse_disabled', 'bailian_asr_reuse_disabled'].includes(name)) {
        if (typeof value !== 'boolean') throw invalid();
      } else if (name === 'local_llm_num_ctx') {
        if (!Number.isInteger(value) || value < 0 || value > 1048576) throw invalid();
      } else {
        if (typeof value !== 'string' || value.length > 8192 || /[\x00-\x1f]/.test(value)) throw invalid();
        if (keyFields.some(k => k === name)) continue;
        const field = settingFields.find(k => k === name);
        if (!field || (value && !cleanNonSecretField(field, value))) throw invalid();
        if (field === 'canvas_base_url' && value && !cleanNonSecretField('embedding_base_url', value)) throw invalid();
      }
    }
  }

  snapshot(): SecretPayload {
    const stored = this.read();
    this.validateProfile(stored);
    return stored;
  }

  async replace(profile: SecretPayload, sync: (settings: SecretPayload) => Promise<void>) {
    if (!safeStorage.isEncryptionAvailable()) throw new Error('系统加密存储暂不可用。');
    const previous = this.read();
    const original = existsSync(this.filePath) ? readFileSync(this.filePath) : undefined;
    const saved = this.save(profile, true);
    try {
      await sync(saved.syncPayload);
    } catch {
      if (original) this.writeCipher(original);
      else unlinkSync(this.filePath);
      this.memoryCache = previous;
      const rollback = this.session ? this.merge(previous, this.session) : previous;
      await sync(this.fullSync(rollback));
      throw new Error('方案同步失败，已恢复原配置。');
    }
    return { saved: true, synced: true, encryptedWithOS: true };
  }

  private fullSync(settings: SecretPayload): SecretPayload {
    return {
      ...Object.fromEntries(fields.map(key => [key, ''])),
      local_llm_enabled: true, local_llm_num_ctx: 8192, rerank_enabled: true,
      siliconflow_reuse_disabled: false, bailian_asr_reuse_disabled: false, ...settings,
    };
  }

  save(patch: SecretPayload, replace = false): { encryptedWithOS: boolean; syncPayload: SecretPayload } {
    const current = this.read();
    if (replace) this.validateProfile(patch);
    const merged = this.merge(replace ? {} : current, patch);
    const saved = this.persist(merged, current, patch);
    if (replace) saved.syncPayload = this.fullSync(this.session ? this.merge(merged, this.session) : merged);
    return saved;
  }

  private merge(current: SecretPayload, patch: SecretPayload) {
    const merged = { ...current };
    applyOptions(merged, patch);
    for (const key of keyFields) {
      const value = patch[key];
      if (typeof value !== 'string') continue;
      const trimmed = value.trim();
      if (trimmed) merged[key] = trimmed;
      else delete merged[key];
    }
    for (const key of settingFields) {
      const value = patch[key];
      if (typeof value !== 'string') continue;
      if (!value.trim()) {
        delete merged[key];
        continue;
      }
      const cleaned = cleanNonSecretField(key, value);
      if (cleaned) merged[key] = cleaned;
      else if (key === 'custom_llm_base_url' || key === 'embedding_base_url') throw new Error('自定义模型地址必须是有效的公网 HTTPS 地址。');
    }
    if (merged.embedding_base_url !== current.embedding_base_url && patch.embedding === undefined) delete merged.embedding;
    if (merged.custom_llm_base_url !== current.custom_llm_base_url && patch.custom_llm_api_key === undefined) {
      delete merged.custom_llm_api_key;
    }

    // A user can revoke an inherited capability without deleting the source key.
    // Never infer ownership from equal plaintext values.
    const canReuseSF = merged.embedding && /^https:\/\/api\.siliconflow\.cn\/v1(?:\/embeddings)?\/?$/i.test(merged.embedding_base_url ?? '');
    for (const [key, source, allowed, disabled] of [
      ['siliconflow', 'embedding', canReuseSF, 'siliconflow_reuse_disabled'],
      ['bailian_asr', 'vision', merged.vision, 'bailian_asr_reuse_disabled'],
    ] as const) {
      // Explicit opt-outs can precede the first source key. A revocation tied to
      // an existing source still expires when that source is replaced.
      if (current[source] && merged[source] !== current[source]) delete merged[disabled];
      if (allowed && patch[key]?.trim() === '' && patch[source] === undefined) merged[disabled] = true;
      if (typeof patch[disabled] === 'boolean') merged[disabled] = patch[disabled];
    }
    return merged;
  }

  private writeCipher(cipher: Buffer, backup?: string) {
    mkdirSync(dirname(this.filePath), { recursive: true });
    const temporary = `${this.filePath}.${randomUUID()}.tmp`;
    try {
      writeFileSync(temporary, cipher, { flag: 'wx', mode: 0o600, flush: true });
      if (backup) {
        if (this.status().state !== 'corrupt') throw new Error('密钥文件状态已改变，请刷新后重试。');
        writeFileSync(join(dirname(this.filePath), backup), readFileSync(this.filePath),
          { flag: 'wx', mode: 0o600, flush: true });
      }
      renameSync(temporary, this.filePath);
    } finally {
      if (existsSync(temporary)) unlinkSync(temporary);
    }
  }

  private persist(merged: SecretPayload, current: SecretPayload, patch: SecretPayload, backup?: string) {
    const encryptedWithOS = safeStorage.isEncryptionAvailable();
    if (!encryptedWithOS && (backup || existsSync(this.filePath))) throw new Error('系统加密存储暂不可用。');
    if (encryptedWithOS) {
      this.writeCipher(safeStorage.encryptString(JSON.stringify(merged)), backup);
    }
    this.memoryCache = merged;
    if (this.session) {
      merged = this.merge(merged, this.session);
      patch = { ...patch, ...this.session };
    }
    // Send explicit empty fields so a running Core can discard previously loaded values.
    const syncPayload = Object.fromEntries(fields
      .filter(key => backup || !optionalFields.has(key) || key in current || key in patch || key in merged)
      .map(key => [key, merged[key] ?? ''])) as SecretPayload;
    if (backup) Object.assign(syncPayload, { local_llm_enabled: false, local_llm_num_ctx: 8192, rerank_enabled: false });
    applyOptions(syncPayload, merged);
    syncPayload.siliconflow_reuse_disabled = !!merged.siliconflow_reuse_disabled;
    syncPayload.bailian_asr_reuse_disabled = !!merged.bailian_asr_reuse_disabled;
    return { encryptedWithOS, syncPayload };
  }
}
