import { safeStorage } from 'electron';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import type { SecretPayload } from './sidecar';

const SECRET_LIKE_RE = /^(?:sk|ds)-[A-Za-z0-9_-]{8,}$/i;

function isSecretLike(value: string | undefined): boolean {
  const s = (value ?? '').trim();
  return SECRET_LIKE_RE.test(s) || s.toLowerCase().startsWith('bearer ');
}

function cleanNonSecretField(value: string | undefined): string | undefined {
  const s = (value ?? '').trim();
  if (!s || isSecretLike(s)) return undefined;
  return s;
}

export class SecretStore {
  private readonly filePath: string;
  private memoryCache: SecretPayload = {};

  constructor(userDataDir: string) {
    this.filePath = join(userDataDir, 'secrets.enc');
  }

  load(): SecretPayload {
    if (!safeStorage.isEncryptionAvailable() || !existsSync(this.filePath)) {
      return { ...this.memoryCache };
    }
    try {
      const cipher = readFileSync(this.filePath);
      const plain = safeStorage.decryptString(cipher);
      const parsed = JSON.parse(plain) as SecretPayload;
      const embUrl = cleanNonSecretField(parsed.embedding_base_url);
      const embModel = cleanNonSecretField(parsed.embedding_model);
      const canvasUrl = cleanNonSecretField(parsed.canvas_base_url);
      const needsAutoHeal =
        Boolean(parsed.embedding_base_url && !embUrl) ||
        Boolean(parsed.embedding_model && !embModel) ||
        Boolean(parsed.canvas_base_url && !canvasUrl);
      this.memoryCache = {
        ...(parsed.deepseek ? { deepseek: parsed.deepseek } : {}),
        ...(parsed.siliconflow ? { siliconflow: parsed.siliconflow } : {}),
        ...(parsed.vision ? { vision: parsed.vision } : {}),
        ...(parsed.cloud_asr ? { cloud_asr: parsed.cloud_asr } : {}),
        ...(parsed.embedding ? { embedding: parsed.embedding } : {}),
        ...(embUrl ? { embedding_base_url: embUrl } : {}),
        ...(embModel ? { embedding_model: embModel } : {}),
        ...(parsed.canvas_token ? { canvas_token: parsed.canvas_token } : {}),
        ...(canvasUrl ? { canvas_base_url: canvasUrl } : {}),
      };
      if (needsAutoHeal) {
        mkdirSync(dirname(this.filePath), { recursive: true });
        writeFileSync(this.filePath, safeStorage.encryptString(JSON.stringify(this.memoryCache)), { mode: 0o600 });
      }
      return { ...this.memoryCache };
    } catch {
      return {};
    }
  }

  save(patch: SecretPayload): { encryptedWithOS: boolean; merged: SecretPayload } {
    const merged: SecretPayload = { ...this.load() };
    const nonSecretKeys = new Set(['embedding_base_url', 'embedding_model', 'canvas_base_url']);
    for (const key of [
      'deepseek',
      'siliconflow',
      'vision',
      'cloud_asr',
      'embedding',
      'embedding_base_url',
      'embedding_model',
      'canvas_token',
      'canvas_base_url',
    ] as const) {
      if (typeof patch[key] === 'string') {
        const trimmed = patch[key].trim();
        if (nonSecretKeys.has(key) && isSecretLike(trimmed)) {
          continue;
        }
        if (trimmed) merged[key] = trimmed;
        else delete merged[key];
      }
    }
    this.memoryCache = merged;

    if (!safeStorage.isEncryptionAvailable()) {
      return { encryptedWithOS: false, merged };
    }
    mkdirSync(dirname(this.filePath), { recursive: true });
    const cipher = safeStorage.encryptString(JSON.stringify(merged));
    writeFileSync(this.filePath, cipher, { mode: 0o600 });
    return { encryptedWithOS: true, merged };
  }
}
