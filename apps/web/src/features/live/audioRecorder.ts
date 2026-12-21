export type AudioInputMode = 'mic' | 'system' | 'mixed';
export type AudioCaptureIssue = 'mic' | 'system' | 'context';

export interface CapturedAudioChunk {
  seqIndex: number;
  startMs: number;
  endMs: number;
  blob: Blob;
}

export interface LivePCMFrame {
  startMs: number;
  bytes: ArrayBuffer;
}

interface CaptureOptions {
  mode: AudioInputMode;
  chunkMs?: number;
  prepare: () => Promise<{ offsetMs: number; seqIndex: number }>;
  onChunk: (chunk: CapturedAudioChunk) => void;
  onCheckpoint?: (chunk: CapturedAudioChunk) => void;
  onPCMFrame?: (frame: LivePCMFrame) => void;
  onLevel?: (level: number) => void;
  onInputPause?: (issue: AudioCaptureIssue | null) => void;
  onInterrupted?: (issue: AudioCaptureIssue) => void;
}

const TARGET_SAMPLE_RATE = 16000;
const INPUT_TIMEOUT_MS = 3000;
const CHECKPOINT_MS = 1000;
const LIVE_FRAME_MS = 100;

function encodePCM16(input: Float32Array, inputSampleRate: number, sampleCount: number): ArrayBuffer {
  const ratio = inputSampleRate > 0 ? inputSampleRate / TARGET_SAMPLE_RATE : 1;
  const bytes = new ArrayBuffer(sampleCount * 2);
  const view = new DataView(bytes);
  for (let i = 0; i < sampleCount; i++) {
    const srcIdx = Math.min(input.length - 1, i * ratio);
    const lo = Math.floor(srcIdx);
    const hi = Math.min(input.length - 1, lo + 1);
    const frac = srcIdx - lo;
    const sample = (input[lo] ?? 0) * (1 - frac) + (input[hi] ?? 0) * frac;
    const clamped = Math.max(-1, Math.min(1, sample));
    view.setInt16(i * 2, clamped < 0 ? Math.round(clamped * 0x8000) : Math.round(clamped * 0x7fff), true);
  }
  return bytes;
}

// Both outputs consume the same accepted input samples. The PCM frame clock
// follows the capture timeline regardless of network and disk completion.
export class LivePCMFramer {
  private readonly buffer: Float32Array;
  private readonly samplesPerFrame: number;
  private pending = 0;
  private sent = 0;

  constructor(
    private readonly sampleRate: number,
    private readonly offsetMs: number,
    private readonly emit: (frame: LivePCMFrame) => void,
  ) {
    this.samplesPerFrame = sampleRate * LIVE_FRAME_MS / 1000;
    this.buffer = new Float32Array(Math.ceil(this.samplesPerFrame));
  }

  push(samples: Float32Array): void {
    let cursor = 0;
    while (cursor < samples.length) {
      const frameSize = Math.round((this.sent + 1) * this.samplesPerFrame) - Math.round(this.sent * this.samplesPerFrame);
      const count = Math.min(frameSize - this.pending, samples.length - cursor);
      this.buffer.set(samples.subarray(cursor, cursor + count), this.pending);
      this.pending += count;
      cursor += count;
      if (this.pending === frameSize) this.flush(TARGET_SAMPLE_RATE * LIVE_FRAME_MS / 1000);
    }
  }

  flush(sampleCount = Math.round(this.pending * TARGET_SAMPLE_RATE / this.sampleRate)): void {
    if (sampleCount === 0) return;
    const startMs = this.offsetMs + this.sent * LIVE_FRAME_MS;
    const bytes = encodePCM16(this.buffer.subarray(0, this.pending), this.sampleRate, sampleCount);
    this.sent++;
    this.pending = 0;
    this.emit({ startMs, bytes });
  }
}

export function encodeWav16kMono(buffers: Float32Array[], inputSampleRate: number): Blob {
  const totalLen = buffers.reduce((sum, b) => sum + b.length, 0);
  const merged = new Float32Array(totalLen);
  let offset = 0;
  for (const buf of buffers) {
    merged.set(buf, offset);
    offset += buf.length;
  }

  const ratio = inputSampleRate > 0 ? inputSampleRate / TARGET_SAMPLE_RATE : 1;
  const outLen = Math.max(1, Math.floor(merged.length / ratio));
  const pcm = encodePCM16(merged, inputSampleRate, outLen);
  const dataBytes = pcm.byteLength;
  const wav = new ArrayBuffer(44 + dataBytes);
  const view = new DataView(wav);
  writeAscii(view, 0, 'RIFF');
  view.setUint32(4, 36 + dataBytes, true);
  writeAscii(view, 8, 'WAVE');
  writeAscii(view, 12, 'fmt ');
  view.setUint32(16, 16, true); // PCM chunk size
  view.setUint16(20, 1, true); // Linear PCM
  view.setUint16(22, 1, true); // Mono
  view.setUint32(24, TARGET_SAMPLE_RATE, true);
  view.setUint32(28, TARGET_SAMPLE_RATE * 2, true); // ByteRate
  view.setUint16(32, 2, true); // BlockAlign
  view.setUint16(34, 16, true); // BitsPerSample
  writeAscii(view, 36, 'data');
  view.setUint32(40, dataBytes, true);
  new Uint8Array(wav, 44).set(new Uint8Array(pcm));
  return new Blob([wav], { type: 'audio/wav' });
}

function writeAscii(view: DataView, offset: number, text: string): void {
  for (let i = 0; i < text.length; i++) {
    view.setUint8(offset + i, text.charCodeAt(i));
  }
}

export class LiveAudioCapturer {
  private ctx: AudioContext | null = null;
  private processor: ScriptProcessorNode | null = null;
  private streams: MediaStream[] = [];
  private buffers: Float32Array[] = [];
  private bufferedSamples = 0;
  private emittedSamples = 0;
  private initialOffsetMs = 0;
  private seqIndex = 0;
  private chunkStartMs = 0;
  private onChunk?: (chunk: CapturedAudioChunk) => void;
  private livePCM?: LivePCMFramer;
  private disposeInputMonitoring?: () => void;
  private stopping?: Promise<number>;
  private running = false;

  get elapsedMs(): number {
    if (!this.ctx || this.bufferedSamples === 0) return this.chunkStartMs;
    return Math.max(this.chunkStartMs, this.initialOffsetMs +
      Math.round((this.emittedSamples + this.bufferedSamples) * 1000 / this.ctx.sampleRate));
  }

  async start(options: CaptureOptions): Promise<void> {
    if (this.running) return;
    if (this.stopping) await this.stopping;
    const chunkMs = options.chunkMs ?? 5000;
    const mediaStreams: MediaStream[] = [];
    let audioCtx: AudioContext | undefined;
    try {
      if (options.mode === 'mic' || options.mode === 'mixed') {
        const mic = await navigator.mediaDevices.getUserMedia({
          audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true },
          video: false,
        });
        mediaStreams.push(mic);
        if (mic.getAudioTracks().length === 0) throw new Error('未获取到麦克风音频轨。');
      }
      if (options.mode === 'system' || options.mode === 'mixed') {
        const display = await navigator.mediaDevices.getDisplayMedia({ audio: true, video: true });
        mediaStreams.push(display);
        for (const vTrack of display.getVideoTracks()) {
          vTrack.stop();
        }
        if (display.getAudioTracks().length === 0) {
          throw new Error('未获取到系统音频轨，请确认已勾选共享系统音频或切换麦克风模式。');
        }
      }
      audioCtx = new AudioContext();
      await audioCtx.resume();
      const position = await options.prepare();
      this.initialOffsetMs = position.offsetMs;
      this.chunkStartMs = position.offsetMs;
      this.seqIndex = position.seqIndex;
      this.emittedSamples = 0;
      this.connect(audioCtx, mediaStreams, options, chunkMs);
    } catch (err) {
      for (const st of mediaStreams) st.getTracks().forEach(t => t.stop());
      await audioCtx?.close().catch(() => undefined);
      throw err;
    }
  }

  private connect(
    audioCtx: AudioContext,
    mediaStreams: MediaStream[],
    options: CaptureOptions,
    chunkMs: number,
  ): void {
    const { mode, onChunk, onCheckpoint, onPCMFrame, onLevel, onInputPause, onInterrupted } = options;
    this.livePCM = onPCMFrame && new LivePCMFramer(audioCtx.sampleRate, this.initialOffsetMs, onPCMFrame);
    const audioInputs = mediaStreams.flatMap((stream, index) => {
      const source = mode === 'system' || index > 0 ? 'system' as const : 'mic' as const;
      return stream.getAudioTracks().map(track => ({ source, track }));
    });
    const mixer = audioCtx.createGain();
    mixer.gain.value = mediaStreams.length > 1 ? 0.8 : 1.0;

    for (const stream of mediaStreams) {
      const src = audioCtx.createMediaStreamSource(stream);
      src.connect(mixer);
    }

    const processor = audioCtx.createScriptProcessor(4096, 1, 1);
    const silentGain = audioCtx.createGain();
    silentGain.gain.value = 0;
    const chunkSamples = Math.round(audioCtx.sampleRate * chunkMs / 1000);
    const checkpointSamples = Math.round(audioCtx.sampleRate * CHECKPOINT_MS / 1000);
    let checkpointedSamples = 0;
    let lastAudioAt = performance.now();
    let pausedSince = lastAudioAt;
    let pausedIssue: AudioCaptureIssue | null = null;

    const interrupt = (issue: AudioCaptureIssue) => {
      void this.stop();
      onInterrupted?.(issue);
    };
    const checkInputs = (hasAudioCallback = false) => {
      if (!this.running) return;
      const ended = audioInputs.find(({ track }) => track.readyState === 'ended');
      if (ended) {
        interrupt(ended.source);
        return;
      }
      if (audioCtx.state === 'closed') {
        interrupt('context');
        return;
      }

      const now = performance.now();
      const muted = audioInputs.find(({ track }) => track.muted);
      const issue = muted?.source ?? (audioCtx.state === 'running' ? null : 'context');
      if (issue !== pausedIssue) {
        if (!pausedIssue) pausedSince = now;
        pausedIssue = issue;
        if (issue) onLevel?.(0);
        onInputPause?.(issue);
      }
      if (issue && now - pausedSince >= INPUT_TIMEOUT_MS) {
        interrupt(issue);
        return;
      }
      // An AudioContext can still say "running" after the audio callback stops.
      if (!issue && now - lastAudioAt >= INPUT_TIMEOUT_MS) {
        interrupt('context');
        return;
      }
      if (hasAudioCallback) lastAudioAt = now;
    };

    processor.onaudioprocess = ev => {
      checkInputs(true);
      if (!this.running || audioCtx.state !== 'running' || audioInputs.every(({ track }) => track.muted)) return;
      const input = ev.inputBuffer.getChannelData(0);
      const copy = new Float32Array(input);
      this.buffers.push(copy);
      this.bufferedSamples += copy.length;
      if (this.bufferedSamples >= chunkSamples) {
        this.flushSlice();
        checkpointedSamples = 0;
      } else if (onCheckpoint && this.bufferedSamples - checkpointedSamples >= checkpointSamples) {
        checkpointedSamples = this.bufferedSamples;
        onCheckpoint({
          seqIndex: this.seqIndex,
          startMs: this.chunkStartMs,
          endMs: this.elapsedMs,
          blob: encodeWav16kMono(this.buffers, audioCtx.sampleRate),
        });
      }
      this.livePCM?.push(copy);

      if (onLevel) {
        let sumSq = 0;
        for (let i = 0; i < copy.length; i += 8) {
          sumSq += copy[i] * copy[i];
        }
        const rms = Math.sqrt(sumSq / Math.max(1, Math.ceil(copy.length / 8)));
        onLevel(Math.min(1, rms * 4));
      }
    };

    mixer.connect(processor);
    processor.connect(silentGain);
    silentGain.connect(audioCtx.destination);

    this.ctx = audioCtx;
    this.processor = processor;
    this.streams = mediaStreams;
    this.buffers = [];
    this.bufferedSamples = 0;
    this.onChunk = onChunk;
    this.running = true;
    const onInputChange = () => checkInputs();
    const events = ['ended', 'mute', 'unmute'] as const;
    for (const { track } of audioInputs) {
      for (const event of events) track.addEventListener(event, onInputChange);
    }
    audioCtx.addEventListener('statechange', onInputChange);
    const watchdog = setInterval(onInputChange, 500);
    this.disposeInputMonitoring = () => {
      clearInterval(watchdog);
      audioCtx.removeEventListener('statechange', onInputChange);
      for (const { track } of audioInputs) {
        for (const event of events) track.removeEventListener(event, onInputChange);
      }
    };
    checkInputs();
  }

  private flushSlice(): void {
    if (!this.ctx || !this.onChunk || this.bufferedSamples === 0) return;
    const batch = this.buffers;
    const startMs = this.chunkStartMs;
    const endMs = Math.max(startMs + 1, this.elapsedMs);
    this.emittedSamples += this.bufferedSamples;
    this.buffers = [];
    this.bufferedSamples = 0;
    this.chunkStartMs = endMs;
    const blob = encodeWav16kMono(batch, this.ctx.sampleRate);
    const seqIndex = this.seqIndex;
    this.seqIndex += 1;
    this.onChunk({ seqIndex, startMs, endMs, blob });
  }

  stop(): Promise<number> {
    if (!this.running) return this.stopping ?? Promise.resolve(this.chunkStartMs);
    this.running = false;
    this.disposeInputMonitoring?.();
    this.disposeInputMonitoring = undefined;
    this.flushSlice();
    this.onChunk = undefined;
    this.livePCM?.flush();
    this.livePCM = undefined;
    if (this.processor) {
      this.processor.onaudioprocess = null;
      this.processor.disconnect();
    }
    this.processor = null;
    for (const st of this.streams) {
      st.getTracks().forEach(t => t.stop());
    }
    this.streams = [];
    const context = this.ctx;
    this.ctx = null;
    const elapsed = this.chunkStartMs;
    this.stopping = (context?.close().catch(() => undefined) ?? Promise.resolve()).then(() => elapsed);
    return this.stopping;
  }
}
