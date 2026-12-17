export type AudioInputMode = 'mic' | 'system' | 'mixed';

export interface CapturedAudioChunk {
  seqIndex: number;
  startMs: number;
  endMs: number;
  blob: Blob;
}

const TARGET_SAMPLE_RATE = 16000;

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
  const pcm = new Int16Array(outLen);
  for (let i = 0; i < outLen; i++) {
    const srcIdx = Math.min(merged.length - 1, i * ratio);
    const lo = Math.floor(srcIdx);
    const hi = Math.min(merged.length - 1, lo + 1);
    const frac = srcIdx - lo;
    const sample = (merged[lo] ?? 0) * (1 - frac) + (merged[hi] ?? 0) * frac;
    const clamped = Math.max(-1, Math.min(1, sample));
    pcm[i] = clamped < 0 ? Math.round(clamped * 0x8000) : Math.round(clamped * 0x7fff);
  }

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
  new Uint8Array(wav, 44).set(new Uint8Array(pcm.buffer));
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
  private timer: ReturnType<typeof setInterval> | null = null;
  private seqIndex = 0;
  private startedAt = 0;
  private chunkStartMs = 0;
  private baseOffsetMs = 0;
  private running = false;

  async start(options: {
    mode: AudioInputMode;
    chunkMs?: number;
    initialOffsetMs?: number;
    initialSeqIndex?: number;
    onChunk: (chunk: CapturedAudioChunk) => void;
    onLevel?: (level: number) => void;
  }): Promise<void> {
    if (this.running) return;
    const chunkMs = options.chunkMs ?? 5000;
    this.baseOffsetMs = Math.max(0, options.initialOffsetMs ?? 0);
    this.seqIndex = Math.max(0, options.initialSeqIndex ?? 0);

    const mediaStreams: MediaStream[] = [];
    try {
      if (options.mode === 'mic' || options.mode === 'mixed') {
        const mic = await navigator.mediaDevices.getUserMedia({
          audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true },
          video: false,
        });
        mediaStreams.push(mic);
      }
      if (options.mode === 'system' || options.mode === 'mixed') {
        const display = await navigator.mediaDevices.getDisplayMedia({ audio: true, video: true });
        for (const vTrack of display.getVideoTracks()) {
          vTrack.stop();
        }
        if (display.getAudioTracks().length === 0) {
          throw new Error('未获取到系统音频轨，请确认已勾选共享系统音频或切换麦克风模式。');
        }
        mediaStreams.push(display);
      }
    } catch (err) {
      for (const st of mediaStreams) st.getTracks().forEach(t => t.stop());
      throw err;
    }

    const audioCtx = new AudioContext();
    const mixer = audioCtx.createGain();
    mixer.gain.value = mediaStreams.length > 1 ? 0.8 : 1.0;

    for (const stream of mediaStreams) {
      const src = audioCtx.createMediaStreamSource(stream);
      src.connect(mixer);
    }

    const processor = audioCtx.createScriptProcessor(4096, 1, 1);
    const silentGain = audioCtx.createGain();
    silentGain.gain.value = 0;

    processor.onaudioprocess = ev => {
      if (!this.running) return;
      const input = ev.inputBuffer.getChannelData(0);
      const copy = new Float32Array(input.length);
      copy.set(input);
      this.buffers.push(copy);

      if (options.onLevel) {
        let sumSq = 0;
        for (let i = 0; i < copy.length; i += 8) {
          sumSq += copy[i] * copy[i];
        }
        const rms = Math.sqrt(sumSq / Math.max(1, Math.ceil(copy.length / 8)));
        options.onLevel(Math.min(1, rms * 4));
      }
    };

    mixer.connect(processor);
    processor.connect(silentGain);
    silentGain.connect(audioCtx.destination);

    this.ctx = audioCtx;
    this.processor = processor;
    this.streams = mediaStreams;
    this.buffers = [];
    this.startedAt = Date.now();
    this.chunkStartMs = this.baseOffsetMs;
    this.running = true;

    this.timer = setInterval(() => {
      this.flushSlice(options.onChunk);
    }, chunkMs);
  }

  private flushSlice(onChunk: (chunk: CapturedAudioChunk) => void): void {
    if (!this.ctx || this.buffers.length === 0) return;
    const batch = this.buffers;
    this.buffers = [];
    const endMs = this.baseOffsetMs + (Date.now() - this.startedAt);
    const startMs = this.chunkStartMs;
    this.chunkStartMs = Math.max(startMs + 250, endMs);
    const blob = encodeWav16kMono(batch, this.ctx.sampleRate);
    const seqIndex = this.seqIndex;
    this.seqIndex += 1;
    onChunk({ seqIndex, startMs, endMs: Math.max(startMs + 250, endMs), blob });
  }

  async stop(onFinalChunk?: (chunk: CapturedAudioChunk) => void): Promise<number> {
    if (!this.running) return this.baseOffsetMs;
    this.running = false;
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
    if (onFinalChunk) {
      this.flushSlice(onFinalChunk);
    }
    const totalMs = this.baseOffsetMs + (Date.now() - this.startedAt);
    this.processor?.disconnect();
    this.processor = null;
    for (const st of this.streams) {
      st.getTracks().forEach(t => t.stop());
    }
    this.streams = [];
    if (this.ctx) {
      await this.ctx.close().catch(() => undefined);
      this.ctx = null;
    }
    return totalMs;
  }
}
