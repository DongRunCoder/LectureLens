import { safeStorage } from 'electron';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import type { SecretPayload } from './sidecar';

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
      this.memoryCache = {
        ...(parsed.deepseek ? { deepseek: parsed.deepseek } : {}),
        ...(parsed.vision ? { vision: parsed.vision } : {}),
        ...(parsed.cloud_asr ? { cloud_asr: parsed.cloud_asr } : {}),
        ...(parsed.embedding ? { embedding: parsed.embedding } : {}),
        ...(parsed.embedding_base_url ? { embedding_base_url: parsed.embedding_base_url } : {}),
        ...(parsed.embedding_model ? { embedding_model: parsed.embedding_model } : {}),
        ...(parsed.canvas_token ? { canvas_token: parsed.canvas_token } : {}),
        ...(parsed.canvas_base_url ? { canvas_base_url: parsed.canvas_base_url } : {}),
      };
      return { ...this.memoryCache };
    } catch {
      return {};
    }
  }

  save(patch: SecretPayload): { encryptedWithOS: boolean; merged: SecretPayload } {
    const merged: SecretPayload = { ...this.load() };
    for (const key of [
      'deepseek',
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
