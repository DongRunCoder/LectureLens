import { safeStorage } from 'electron';
import { createCipheriv, createDecipheriv, createHash, randomBytes, randomUUID, scrypt } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, readdirSync, renameSync, statSync, unlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import type { SecretStore } from './secretStore';
import type { SecretPayload } from './sidecar';

type Sync = (snapshot: SecretPayload) => Promise<void>;
const maxSize = 256 * 1024;
const params = { version: 1, kdf: 'scrypt', n: 32768, r: 8, p: 1, cipher: 'aes-256-gcm' } as const;
const header = Buffer.from(JSON.stringify(params));

function derive(password: string, salt: Buffer): Promise<Buffer> {
  if (typeof password !== 'string' || !password.trim() || password.length > 1024) throw new Error('请输入有效口令。');
  return new Promise((resolve, reject) => {
    scrypt(password, salt, 32, { N: params.n, r: params.r, p: params.p, maxmem: 64 * 1024 * 1024 },
      (error, key) => error ? reject(error) : resolve(key));
  });
}

function read(path: string) {
  const stat = statSync(path);
  if (!stat.isFile() || !stat.size || stat.size > maxSize) throw new Error('方案文件大小无效。');
  return readFileSync(path);
}

function atomicWrite(path: string, bytes: Buffer) {
  if (bytes.length > maxSize) throw new Error('方案文件过大。');
  const temporary = path + '.' + randomUUID() + '.tmp';
  try {
    writeFileSync(temporary, bytes, { flag: 'wx', mode: 0o600, flush: true });
    renameSync(temporary, path);
  } finally {
    if (existsSync(temporary)) unlinkSync(temporary);
  }
}

function decode(value: unknown, length?: number) {
  if (typeof value !== 'string' || !value) throw new Error();
  const result = Buffer.from(value, 'base64');
  if (result.toString('base64') !== value || (length && result.length !== length)) throw new Error();
  return result;
}

function profileID(name: string) {
  if (typeof name !== 'string' || !/^[\p{L}\p{N} _-]{1,60}$/u.test(name) || name !== name.trim()
    || /(?:sk|ds)-[a-z0-9_-]{8,}/i.test(name)) throw new Error('请使用简短的非敏感方案名称。');
  return createHash('sha256').update(name.normalize('NFC').toLowerCase()).digest('hex') + '.enc';
}

export class Profiles {
  private readonly dir: string;
  constructor(root: string, private readonly store: SecretStore) {
    this.dir = join(root, 'profiles');
  }

  save(name: string) {
    const path = join(this.dir, profileID(name));
    if (existsSync(path)) throw new Error('方案名已存在。');
    if (!safeStorage.isEncryptionAvailable()) throw new Error('系统加密存储暂不可用。');
    const settings = this.store.snapshot();
    if (Object.values(settings).includes(name)) throw new Error('请更换方案名称。');
    mkdirSync(this.dir, { recursive: true });
    atomicWrite(path, safeStorage.encryptString(JSON.stringify({ name, settings })));
  }

  private open(file: string): { name: string; settings: SecretPayload } {
    if (!safeStorage.isEncryptionAvailable()) throw new Error('系统加密存储暂不可用。');
    try {
      const item = JSON.parse(safeStorage.decryptString(read(join(this.dir, file))));
      if (profileID(item.name) !== file) throw new Error();
      return item;
    } catch { throw new Error('本机方案不可用。'); }
  }

  list() {
    if (!existsSync(this.dir)) return [];
    return readdirSync(this.dir).filter(file => /^[0-9a-f]{64}\.enc$/.test(file))
      .flatMap(file => {
        try { return [this.open(file).name]; } catch { return []; }
      }).sort();
  }

  async activate(name: string, sync: Sync) {
    return this.store.replace(this.open(profileID(name)).settings, sync);
  }

  async exportFile(path: string, password: string) {
    const snapshot = this.store.snapshot();
    const salt = randomBytes(16);
    const iv = randomBytes(12);
    const key = await derive(password, salt);
    try {
      const cipher = createCipheriv(params.cipher, key, iv);
      cipher.setAAD(header);
      const data = Buffer.concat([cipher.update(JSON.stringify(snapshot), 'utf8'), cipher.final()]);
      atomicWrite(path, Buffer.from(JSON.stringify({ ...params, salt: salt.toString('base64'),
        iv: iv.toString('base64'), data: data.toString('base64'), tag: cipher.getAuthTag().toString('base64') })));
    } finally { key.fill(0); }
  }

  async importFile(path: string, password: string, sync: Sync) {
    let profile: SecretPayload;
    try {
      const envelope = JSON.parse(read(path).toString('utf8'));
      if (Object.keys(envelope).length !== Object.keys(params).length + 4 ||
          Object.entries(params).some(([name, value]) => envelope[name] !== value)) throw new Error();
      const iv = decode(envelope.iv, 12);
      const tag = decode(envelope.tag, 16);
      const data = decode(envelope.data);
      const key = await derive(password, decode(envelope.salt, 16));
      try {
        const decipher = createDecipheriv(params.cipher, key, iv);
        decipher.setAAD(header);
        decipher.setAuthTag(tag);
        profile = JSON.parse(Buffer.concat([decipher.update(data), decipher.final()]).toString('utf8'));
      } finally { key.fill(0); }
    } catch { throw new Error('文件格式无效、已损坏或口令错误。'); }
    return this.store.replace(profile, sync);
  }
}
