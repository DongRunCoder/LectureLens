import type { CoreEndpoint } from '../../shared/desktop';
import type { LivePCMFrame } from './audioRecorder';

export type LiveConnectionStatus = 'connecting' | 'ready' | 'fallback';

interface Attempt {
  endpoint: CoreEndpoint;
  socket: WebSocket;
  pending: ArrayBuffer[];
  pendingBytes: number;
  ready: boolean;
  timer?: ReturnType<typeof setTimeout>;
}

const PCM_BACKLOG_BYTES = 480_000; // At most 15 seconds of 16 kHz mono PCM16.
const START_TIMEOUT_MS = 15_000;
const FINISH_TIMEOUT_MS = 5_200;

function sameEndpoint(a: CoreEndpoint | undefined, b: CoreEndpoint): boolean {
  return a?.baseUrl === b.baseUrl && a.token === b.token;
}

export interface LiveASRHandshakeSettings {
  hotwords: boolean;
  correction: boolean;
  translate: boolean;
  provider?: 'auto' | 'bailian' | 'deepgram' | 'local_vad';
  capture_id?: string;
  audio_local_only?: boolean;
}

// The socket is disposable. The caller always continues to save the original
// audio, including any interval this best-effort connection cannot deliver.
export class BailianLiveConnection {
  private attempt?: Attempt;
  private blockedEndpoint?: CoreEndpoint;
  private retryAt = 0;
  private failures = 0;
  private ended = false;
  private finishPromise?: Promise<void>;
  private finishResolve?: () => void;
  private finishTimer?: ReturnType<typeof setTimeout>;

  constructor(
    private readonly lectureId: string,
    private readonly endpoint: () => CoreEndpoint,
    private readonly settings: () => LiveASRHandshakeSettings,
    private readonly status: (
      status: LiveConnectionStatus,
      notice?: string,
      hotwordsApplied?: boolean,
      nonRetryable?: boolean,
    ) => void,
  ) {}

  start(startMs: number): void {
    if (this.ended) return;
    const ep = this.endpoint();
    if (this.attempt && !sameEndpoint(this.attempt.endpoint, ep)) {
      this.retire(this.attempt);
      this.retryAt = 0;
    }
    if (sameEndpoint(this.blockedEndpoint, ep) || performance.now() < this.retryAt) return;
    this.attempt ??= this.connect(ep, startMs);
  }

  push(frame: LivePCMFrame): void {
    if (this.ended) return;
    this.start(frame.startMs);
    const attempt = this.attempt;
    if (!attempt) return;
    try {
      if (attempt.pendingBytes + attempt.socket.bufferedAmount + frame.bytes.byteLength > PCM_BACKLOG_BYTES) {
        this.fail(attempt, '实时字幕积压，正在重连。录音仍会保存。');
        return;
      }
      if (attempt.ready) {
        attempt.socket.send(frame.bytes);
      } else {
        attempt.pending.push(frame.bytes);
        attempt.pendingBytes += frame.bytes.byteLength;
      }
    } catch {
      this.fail(attempt, '实时字幕连接中断，正在重连。录音仍会保存。');
    }
  }

  private connect(endpoint: CoreEndpoint, startMs: number): Attempt | undefined {
    try {
      const url = new URL(`/api/v1/lectures/${encodeURIComponent(this.lectureId)}/live/asr`, endpoint.baseUrl);
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
      const socket = new WebSocket(url, ['lecture-lens-asr', endpoint.token]);
      const attempt: Attempt = { endpoint, socket, pending: [], pendingBytes: 0, ready: false };
      attempt.timer = setTimeout(() => this.fail(attempt, '实时字幕连接超时，录音仍会保存。'), START_TIMEOUT_MS);
      socket.onopen = () => {
        if (this.attempt !== attempt) return;
        if (socket.protocol !== 'lecture-lens-asr') {
          this.blockedEndpoint = endpoint;
          this.fail(attempt, '实时字幕接口不可用，录音仍会保存。', true);
          return;
        }
        try {
          socket.send(JSON.stringify({ start_ms: startMs, ...this.settings() }));
        } catch {
          this.fail(attempt);
        }
      };
      socket.onmessage = ({ data }) => {
        if (this.attempt !== attempt || typeof data !== 'string') return;
        try {
          const message = JSON.parse(data) as {
            type?: string;
            message?: string;
            retryable?: boolean;
            hotwords?: boolean;
          } | null;
          if (message?.type === 'error') {
            const nonRetryable = message.retryable === false;
            if (nonRetryable) this.blockedEndpoint = endpoint;
            this.fail(
              attempt,
              message.message || (nonRetryable ? '实时语音鉴权未通过，请先在设置中更新配置。录音仍会保存。' : undefined),
              nonRetryable,
            );
          } else if (message?.type === 'ready' && !attempt.ready) {
            clearTimeout(attempt.timer);
            attempt.ready = true;
            for (const pcm of attempt.pending) socket.send(pcm);
            attempt.pending = [];
            attempt.pendingBytes = 0;
            this.failures = 0;
            if (this.ended) socket.send(JSON.stringify({ type: 'finish' }));
            else this.status('ready', message.message, message.hotwords, false);
          }
        } catch {
          this.fail(attempt);
        }
      };
      socket.onerror = () => this.fail(attempt);
      socket.onclose = () => this.fail(attempt);
      this.status('connecting');
      return attempt;
    } catch {
      this.retryLater();
      this.status('fallback', '无法启动实时字幕，录音仍会保存。');
      return undefined;
    }
  }

  private retryLater(): void {
    const delay = Math.min(8000, 500 * 2 ** Math.min(this.failures++, 4));
    this.retryAt = performance.now() + delay;
  }

  private fail(attempt: Attempt, notice = '实时字幕暂不可用，录音仍会保存。', nonRetryable = false): void {
    if (this.attempt !== attempt) return;
    this.retire(attempt);
    if (!this.ended) {
      if (!nonRetryable) this.retryLater();
      this.status('fallback', notice, undefined, nonRetryable);
    }
  }

  private retire(attempt: Attempt): void {
    this.attempt = undefined;
    clearTimeout(attempt.timer);
    attempt.pending = [];
    attempt.socket.onopen = attempt.socket.onmessage = attempt.socket.onerror = attempt.socket.onclose = null;
    try { attempt.socket.close(); } catch { /* Closing old sockets never interrupts capture. */ }
    clearTimeout(this.finishTimer);
    this.finishResolve?.();
    this.finishResolve = undefined;
  }

  finish(): Promise<void> {
    if (this.ended) return this.finishPromise ?? Promise.resolve();
    this.ended = true;
    const attempt = this.attempt;
    if (!attempt) return Promise.resolve();
    if (!attempt.ready) {
      this.retire(attempt);
      return Promise.resolve();
    }
    this.finishPromise = new Promise(resolve => {
      this.finishResolve = resolve;
      this.finishTimer = setTimeout(() => this.retire(attempt), FINISH_TIMEOUT_MS);
      try {
        attempt.socket.send(JSON.stringify({ type: 'finish' }));
      } catch {
        this.retire(attempt);
      }
    });
    return this.finishPromise;
  }
}
