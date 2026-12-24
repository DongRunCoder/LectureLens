import { createHash, randomUUID } from 'node:crypto';
import { lstat, mkdir, open, readdir, rename, unlink } from 'node:fs/promises';
import { join } from 'node:path';
import type { CoreEndpoint } from './sidecar';

interface ChunkTimeline {
  lectureId: string;
  seqIndex: number;
  startMs: number;
  endMs: number;
}

export interface CaptureSelection { captureId?: string; audioLocalOnly?: boolean }

export function validSelection(value: CaptureSelection): boolean {
  return !!value && typeof value === 'object' &&
    (value.captureId === undefined || typeof value.captureId === 'string' && /^[\w-]{1,64}$/.test(value.captureId)) &&
    (value.audioLocalOnly === undefined || typeof value.audioLocalOnly === 'boolean');
}

interface ChunkPosition extends ChunkTimeline, CaptureSelection {
  translate: boolean;
}

export interface RecordingChunk extends ChunkPosition {
  audio: ArrayBuffer;
}

interface StoredChunk extends ChunkPosition {
  wav: string;
  sha256?: string;
}

const MAX_AUDIO_BYTES = 2 * 1024 * 1024;
const MAX_ENCODED_AUDIO = Math.ceil(MAX_AUDIO_BYTES / 3) * 4;
const MAX_CHUNK_FILE_BYTES = MAX_ENCODED_AUDIO + 1024;
const legacyFileName = /^[a-f0-9-]+\.(json|tmp)$/;
const indexedFileName = /^([\w-]{1,128})~(\d+)\.(\d+)\.(\d+)\.[a-f0-9-]+\.(json|tmp)$/;
const draftFileName = /^([\w-]{1,128})~(\d+)\.draft(?:-[a-f0-9-]+\.tmp)?$/;

function chunkKey(chunk: Pick<ChunkTimeline, 'lectureId' | 'seqIndex'>): string {
  return `${chunk.lectureId}~${chunk.seqIndex}`;
}

function hasSameTime(a: ChunkTimeline, b: ChunkTimeline): boolean {
  return a.lectureId === b.lectureId && a.seqIndex === b.seqIndex && a.startMs === b.startMs && a.endMs === b.endMs;
}

function validTimeline(chunk: ChunkTimeline): boolean {
  return !!chunk && typeof chunk.lectureId === 'string' && /^[\w-]{1,128}$/.test(chunk.lectureId) &&
    Number.isSafeInteger(chunk.seqIndex) && chunk.seqIndex >= 0 &&
    Number.isSafeInteger(chunk.startMs) && chunk.startMs >= 0 && Number.isSafeInteger(chunk.endMs) && chunk.endMs > chunk.startMs;
}

function decodeAudio(chunk: StoredChunk): Uint8Array<ArrayBuffer> {
  if (!validSelection(chunk) || typeof chunk.translate !== 'boolean' || typeof chunk.wav !== 'string' || chunk.wav.length > MAX_ENCODED_AUDIO) {
    throw new Error('无效的本地录音分片。');
  }
  const audio = Buffer.from(chunk.wav, 'base64');
  if (audio.length <= 44 || audio.length > MAX_AUDIO_BYTES ||
      audio.toString('base64') !== chunk.wav || audio.toString('ascii', 0, 4) !== 'RIFF' || audio.toString('ascii', 8, 12) !== 'WAVE' ||
      audio.readUInt32LE(4) + 8 !== audio.length) {
    throw new Error('本地录音分片不完整。');
  }
  if (chunk.sha256 !== undefined && createHash('sha256').update(audio).digest('hex') !== chunk.sha256) {
    throw new Error('本地录音分片校验失败。');
  }
  return Uint8Array.from(audio);
}

class DamagedDraft extends Error {}
type DraftIssue = { seqIndex: number; reason: string; quarantinable: boolean };
export class RecordingSpool {
  private readonly draftIssues = new Map<string, DraftIssue>();
  private readonly queued = new Map<string, { latest: StoredChunk; done: Promise<void> }>();
  private readonly pending = new Map<string, ChunkTimeline | null>();
  private readonly issues = new Set<string>();
  private readonly saving = new Map<string, Promise<void>>();
  private readonly draftFiles = new Map<string, Set<string>>();
  private readonly blockedDrafts = new Set<string>();
  private readonly finalizedThrough = new Map<string, number>();
  private timer?: ReturnType<typeof setInterval>;
  private draining?: Promise<void>;
  private drainRequested = false;
  private stopping = false;

  constructor(private readonly dir: string, private readonly getEndpoint: () => CoreEndpoint) {}

  async start(): Promise<void> {
    await mkdir(this.dir, { recursive: true, mode: 0o700 });
    for (const { name } of (await readdir(this.dir, { withFileTypes: true })).filter(entry => entry.isFile())) {
      const draft = draftFileName.exec(name);
      if (draft) {
        this.trackDraft(`${draft[1]}~${draft[2]}`, name);
        continue;
      }
      const indexed = indexedFileName.exec(name);
      if (indexed) {
        const [, lectureId, seq, start, end] = indexed;
        const timeline = { lectureId, seqIndex: Number(seq), startMs: Number(start), endMs: Number(end) };
        this.pending.set(name, validTimeline(timeline) ? timeline : null);
      } else if (legacyFileName.test(name)) {
        this.pending.set(name, null);
      } else {
        continue;
      }
      // Restore legacy positions and surface unreadable files even when Core is offline.
      const loaded = await this.readChunk(name);
      if (loaded) this.markFinalized(loaded.chunk);
    }
    await this.recoverDrafts();
    this.timer = setInterval(() => this.scheduleDrain(), 3000);
    this.timer.unref();
    this.scheduleDrain();
  }

  getPendingPosition(lectureId: string): { nextSeqIndex: number; endMs: number; count: number } {
    for (const key of this.blockedDrafts) {
      if (key.startsWith(`${lectureId}~`)) throw new Error('本课时仍有未能恢复的录音暂存，原文件已保留。请检查磁盘和恢复状态后重试。');
    }
    let nextSeqIndex = 0;
    let endMs = 0;
    const sequences = new Set<number>();
    for (const chunk of this.pending.values()) {
      if (chunk?.lectureId !== lectureId) continue;
      nextSeqIndex = Math.max(nextSeqIndex, chunk.seqIndex + 1);
      endMs = Math.max(endMs, chunk.endMs);
      sequences.add(chunk.seqIndex);
    }
    return { nextSeqIndex, endMs, count: sequences.size };
  }

  getRecordingIssues(lectureId: string): { lectureChunks: number; unassignedChunks: number; drafts?: DraftIssue[] } {
    let lectureChunks = 0;
    let unassignedChunks = 0;
    for (const name of this.issues) {
      const chunk = this.pending.get(name);
      const owner = chunk?.lectureId ?? draftFileName.exec(name)?.[1];
      if (!owner) unassignedChunks++;
      else if (owner === lectureId) lectureChunks++;
    }
    const drafts = Array.from(this.draftIssues).filter(([name]) => draftFileName.exec(name)?.[1] === lectureId)
      .map(([, issue]) => ({ ...issue }));
    return { lectureChunks, unassignedChunks, ...(drafts.length ? { drafts } : {}) };
  }

  async save(chunk: RecordingChunk): Promise<void> {
    const stored = this.encodeChunk(chunk);
    this.queued.delete(chunkKey(stored));
    return this.serialize(chunkKey(stored), () => this.writeFinal(stored));
  }

  async checkpoint(chunk: RecordingChunk): Promise<void> {
    const stored = this.encodeChunk(chunk);
    const key = chunkKey(stored);
    const pending = this.queued.get(key);
    if (pending) {
      const prior = pending.latest;
      if (prior.startMs !== stored.startMs || prior.captureId !== stored.captureId ||
          prior.audioLocalOnly !== stored.audioLocalOnly) throw new Error('录音暂存位置或代次不一致。');
      if (prior.endMs < stored.endMs) pending.latest = stored;
      return pending.done;
    }
    const batch = { latest: stored, done: Promise.resolve() };
    this.queued.set(key, batch);
    batch.done = this.serialize(key, async () => {
      if (this.queued.get(key) === batch) this.queued.delete(key);
      const stored = batch.latest;
      if (stored.seqIndex <= (this.finalizedThrough.get(stored.lectureId) ?? -1)) return;
      const name = `${key}.draft`;
      if (this.draftFiles.get(key)?.has(name)) {
        const previous = await this.readDraft(key, name);
        if (!previous || previous.startMs !== stored.startMs || previous.captureId !== stored.captureId || previous.audioLocalOnly !== stored.audioLocalOnly) throw new Error('录音暂存位置不一致。');
        if (previous && previous.endMs >= stored.endMs) return;
      }
      const temporary = `${key}.draft-${randomUUID()}.tmp`;
      this.trackDraft(key, temporary);
      try {
        await this.writeJSON(name, temporary, stored);
      } catch (err) {
        const missing = await lstat(join(this.dir, temporary)).then(() => false,
          (failure: NodeJS.ErrnoException) => failure.code === 'ENOENT');
        if (missing) this.draftFiles.get(key)?.delete(temporary);
        else this.issues.add(temporary);
        if (!this.draftFiles.get(key)?.size) this.draftFiles.delete(key);
        throw err;
      }
      this.draftFiles.get(key)?.delete(temporary);
      this.trackDraft(key, name);
      this.issues.delete(name);
    });
    return batch.done;
  }

  async recoverDrafts(): Promise<void> {
    await Promise.allSettled(this.saving.values());
    for (const [key, names] of this.draftFiles) {
      await this.serialize(key, () => this.recoverKey(key, names));
    }
    this.scheduleDrain();
  }

  private async recoverKey(key: string, names: Set<string>) {
    try {
      const existing = await this.findFinal(key);
      if (existing) {
        await this.removeDrafts(existing);
        return;
      }
      let latest: StoredChunk | undefined;
      for (const name of names) {
        const candidate = await this.readDraft(key, name);
        if (!candidate) continue;
        if (!latest || candidate.endMs > latest.endMs) latest = candidate;
      }
      if (!latest || [...names].some(name => this.draftIssues.has(name))) throw new Error('没有完整的录音暂存。');
      await this.writeFinal(latest);
    } catch {
      this.blockedDrafts.add(key);
      for (const name of names) this.issues.add(name);
    }
  }

  async quarantineDrafts(lectureId: string) {
    if (typeof lectureId !== 'string' || !/^[\w-]{1,128}$/.test(lectureId)) throw new Error('无效课时。');
    let moved = 0;
    const dir = join(this.dir, 'quarantine');
    for (const [key, names] of this.draftFiles) {
      if (!key.startsWith(lectureId + '~') || !this.blockedDrafts.has(key)) continue;
      await this.serialize(key, async () => {
        for (const name of names) {
          if (!this.draftIssues.get(name)?.quarantinable || draftFileName.exec(name)?.[1] !== lectureId) continue;
          if (await this.readDraft(key, name)) continue;
          const issue = this.draftIssues.get(name);
          if (!issue?.quarantinable) continue;
          await mkdir(dir, { recursive: true, mode: 0o700 });
          if (!(await lstat(dir)).isDirectory() || !(await lstat(join(this.dir, name))).isFile()) continue;
          await rename(join(this.dir, name), join(dir, [name, issue.reason, randomUUID()].join('.')));
          this.draftIssues.delete(name);
          this.issues.delete(name);
          names.delete(name);
          moved++;
        }
        if (names.size) await this.recoverKey(key, names);
        else {
          this.draftFiles.delete(key);
          this.blockedDrafts.delete(key);
        }
      });
    }
    if (moved) await this.syncDirectory();
    this.scheduleDrain();
    return { moved, issues: this.getRecordingIssues(lectureId) };
  }

  private encodeChunk(chunk: RecordingChunk): StoredChunk {
    if (!validTimeline(chunk) || !validSelection(chunk) || typeof chunk.translate !== 'boolean' || !(chunk.audio instanceof ArrayBuffer) ||
        chunk.audio.byteLength <= 44 || chunk.audio.byteLength > MAX_AUDIO_BYTES) {
      throw new Error('录音分片参数无效。');
    }
    const { audio, ...position } = chunk;
    const bytes = Buffer.from(audio);
    const stored: StoredChunk = { ...position, wav: bytes.toString('base64'), sha256: createHash('sha256').update(bytes).digest('hex') };
    decodeAudio(stored);
    return stored;
  }

  private async serialize(key: string, operation: () => Promise<void>): Promise<void> {
    if (this.stopping) throw new Error('录音队列已停止，无法保存新分片。');
    const saved = (this.saving.get(key)?.catch(() => undefined) ?? Promise.resolve()).then(operation);
    this.saving.set(key, saved);
    try { await saved; } finally {
      if (this.saving.get(key) === saved) this.saving.delete(key);
    }
  }

  private async findFinal(key: string): Promise<StoredChunk | undefined> {
    for (const [name, position] of this.pending) {
      if (!position || chunkKey(position) !== key) continue;
      const loaded = await this.readChunk(name);
      if (loaded) return loaded.chunk;
    }
  }

  private markFinalized(chunk: ChunkTimeline): void {
    this.finalizedThrough.set(chunk.lectureId, Math.max(chunk.seqIndex, this.finalizedThrough.get(chunk.lectureId) ?? -1));
  }

  private async writeFinal(stored: StoredChunk): Promise<void> {
    const key = chunkKey(stored);
    const existing = await this.findFinal(key);
    if (existing) {
      if (!hasSameTime(existing, stored) || existing.wav !== stored.wav || existing.translate !== stored.translate ||
          existing.captureId !== stored.captureId || existing.audioLocalOnly !== stored.audioLocalOnly) {
        throw new Error('录音序号已保存其他内容，请保留原声并检查恢复位置。');
      }
    } else {
      // The name reserves its timeline even if a temporary file is incomplete.
      const id = `${key}.${stored.startMs}.${stored.endMs}.${stored.sha256 ?? createHash('sha256').update(decodeAudio(stored)).digest('hex')}`;
      const name = `${id}.json`;
      await this.writeJSON(name, `${id}-${randomUUID()}.tmp`, stored);
      const { lectureId, seqIndex, startMs, endMs } = stored;
      this.pending.set(name, { lectureId, seqIndex, startMs, endMs });
    }
    this.markFinalized(stored);
    // A final copy is durable before removing its preceding checkpoints.
    await this.removeDrafts(stored).catch(() => undefined);
    this.scheduleDrain();
  }

  private async writeJSON(name: string, temporary: string, chunk: StoredChunk): Promise<void> {
    const temp = join(this.dir, temporary);
    const file = await open(temp, 'wx', 0o600);
    try {
      await file.writeFile(JSON.stringify(chunk));
      await file.sync();
    } finally {
      await file.close();
    }
    await rename(temp, join(this.dir, name));
    await this.syncDirectory();
  }

  private async syncDirectory(): Promise<void> {
    if (process.platform !== 'win32') {
      const directory = await open(this.dir, 'r');
      try { await directory.sync(); } finally { await directory.close(); }
    }
  }

  private trackDraft(key: string, name: string): void {
    const names = this.draftFiles.get(key) ?? new Set<string>();
    names.add(name);
    this.draftFiles.set(key, names);
  }

  private async readStored(name: string): Promise<StoredChunk> {
    const file = await open(join(this.dir, name), 'r');
    try {
      if ((await file.stat()).size > MAX_CHUNK_FILE_BYTES) throw new DamagedDraft('oversized');
      const chunk = JSON.parse(await file.readFile('utf8')) as StoredChunk;
      if (!validTimeline(chunk)) throw new DamagedDraft('invalid_timeline');
      return chunk;
    } finally { await file.close(); }
  }

  private async readDraft(key: string, name: string): Promise<StoredChunk | undefined> {
    try {
      const chunk = await this.readStored(name);
      if (chunkKey(chunk) !== key) throw new Error('owner_mismatch');
      try { decodeAudio(chunk); } catch { throw new DamagedDraft('invalid_audio'); }
      this.draftIssues.delete(name);
      this.issues.delete(name);
      return chunk;
    } catch (err) {
      const reason = err instanceof SyntaxError ? 'invalid_json' : err instanceof DamagedDraft ? err.message : 'unverified';
      this.draftIssues.set(name, { seqIndex: Number(draftFileName.exec(name)?.[2]), reason, quarantinable: reason !== 'unverified' });
      this.issues.add(name);
      return undefined;
    }
  }

  private async removeDrafts(final: StoredChunk): Promise<void> {
    const key = chunkKey(final);
    const names = this.draftFiles.get(key);
    if (!names) return;
    for (const name of names) {
      const draft = await this.readDraft(key, name);
      if (!draft || draft.captureId !== final.captureId || draft.startMs !== final.startMs || draft.endMs > final.endMs) {
        this.blockedDrafts.add(key);
        this.issues.add(name);
        throw new Error('录音暂存超出已提交的时间范围。');
      }
      try {
        await unlink(join(this.dir, name));
      } catch (err) {
        if ((err as NodeJS.ErrnoException).code !== 'ENOENT') {
          this.issues.add(name);
          throw err;
        }
      }
      this.issues.delete(name);
      names.delete(name);
    }
    await this.syncDirectory();
    this.draftFiles.delete(key);
    this.blockedDrafts.delete(key);
  }

  async stop(): Promise<void> {
    this.stopping = true;
    clearInterval(this.timer);
    await Promise.allSettled(this.saving.values());
    await this.draining;
  }

  retryPending(): void {
    this.scheduleDrain();
  }

  private scheduleDrain(): void {
    if (this.stopping || this.pending.size === 0) return;
    if (this.draining) { this.drainRequested = true; return; }
    this.drainRequested = false;
    this.draining = this.drain().catch(() => {
      // Retry from disk on the next tick or application launch.
    }).finally(() => {
      this.draining = undefined;
      if (this.drainRequested) this.scheduleDrain();
    });
  }

  private async readChunk(name: string): Promise<{ chunk: StoredChunk; audio: Uint8Array<ArrayBuffer> } | undefined> {
    try {
      const chunk = await this.readStored(name);
      const { lectureId, seqIndex, startMs, endMs } = chunk;
      const known = this.pending.get(name);
      if (known && !hasSameTime(known, chunk)) {
        throw new Error('本地录音分片位置不一致。');
      }
      // Retain the position even if the audio cannot be decoded.
      this.pending.set(name, { lectureId, seqIndex, startMs, endMs });
      return { chunk, audio: decodeAudio(chunk) };
    } catch {
      // Keep the source file available for recovery and retry it on later scans.
      if (this.pending.has(name)) this.issues.add(name);
      return undefined;
    }
  }

  private async drain(): Promise<void> {
    const entries = [...this.pending.entries()].sort(([, a], [, b]) =>
      (a?.lectureId ?? '').localeCompare(b?.lectureId ?? '') || (a?.seqIndex ?? 0) - (b?.seqIndex ?? 0));
    for (const [name] of entries) {
      if (this.stopping) return;
      const loaded = await this.readChunk(name);
      if (!loaded) continue;
      const endpoint = this.getEndpoint();
      const { chunk: position, audio } = loaded;
      const form = new FormData();
      form.append('seq_index', String(position.seqIndex));
      form.append('start_ms', String(position.startMs));
      form.append('end_ms', String(position.endMs));
      form.append('translate', String(position.translate));
        if (position.captureId) form.append('capture_id', position.captureId);
        if (position.audioLocalOnly !== undefined) form.append('audio_local_only', String(position.audioLocalOnly));
      form.append('audio', new Blob([audio], { type: 'audio/wav' }), `chunk-${position.seqIndex}.wav`);
      const response = await fetch(`${endpoint.baseUrl}/api/v1/lectures/${encodeURIComponent(position.lectureId)}/audio-chunks`, {
        method: 'POST', body: form, headers: { Authorization: `Bearer ${endpoint.token}` },
        signal: AbortSignal.timeout(5000),
      });
      if (!response.ok) {
        await response.body?.cancel().catch(() => {});
        if (response.status >= 400 && response.status < 500 && response.status !== 401) this.issues.add(name);
        continue;
      }
      try {
        const ack = (await response.json()).chunk;
        if (!ack?.id || ack.lecture_id !== position.lectureId || ack.seq_index !== position.seqIndex ||
            (position.captureId && ack.capture_id !== position.captureId) ||
              (position.audioLocalOnly && ack.audio_local_only !== true) ||
              ack.start_ms !== position.startMs || ack.end_ms !== position.endMs ||
            ack.sha256 !== (position.sha256 ?? createHash('sha256').update(audio).digest('hex'))) {
          throw new Error('录音落盘确认与原始分片不一致。');
        }
        // Keep the final file if a preceding draft still needs cleanup, so a
        // restart never mistakes that draft for a new unsent chunk.
        await this.removeDrafts(position);
        await unlink(join(this.dir, name));
        this.pending.delete(name);
        this.issues.delete(name);
      } catch {
        this.issues.add(name);
      }
    }
  }
}
