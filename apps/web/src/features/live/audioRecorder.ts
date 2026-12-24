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

export interface AudioCapturerStartOptions {
  mode: AudioInputMode;
  deviceId?: string;
  farField?: boolean;
  chunkMs?: number;
  prepare: () => Promise<{ offsetMs: number; seqIndex: number }>;
  onChunk: (chunk: CapturedAudioChunk) => void;
  onCheckpoint?: (chunk: CapturedAudioChunk) => void;
  onPCMFrame?: (frame: LivePCMFrame) => void;
  onLevel?: (level: number) => void;
  onInputPause?: (issue: AudioCaptureIssue | null) => void;
  onInterrupted?: (issue: AudioCaptureIssue) => void;
  onDeviceSwitched?: (label: string) => void;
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
    this.samplesPerFrame = (sampleRate * LIVE_FRAME_MS) / 1000;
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
      if (this.pending === frameSize) this.flush((TARGET_SAMPLE_RATE * LIVE_FRAME_MS) / 1000);
    }
  }

  flush(sampleCount = Math.round((this.pending * TARGET_SAMPLE_RATE) / this.sampleRate)): void {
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
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true);
  view.setUint16(22, 1, true);
  view.setUint32(24, TARGET_SAMPLE_RATE, true);
  view.setUint32(28, TARGET_SAMPLE_RATE * 2, true);
  view.setUint16(32, 2, true);
  view.setUint16(34, 16, true);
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

function buildMicConstraints(deviceId?: string, farField?: boolean): MediaTrackConstraints {
  const base: MediaTrackConstraints = farField
    ? { echoCancellation: false, noiseSuppression: false, autoGainControl: true }
    : { echoCancellation: true, noiseSuppression: true, autoGainControl: true };
  if (deviceId) {
    return { ...base, deviceId: { ideal: deviceId } };
  }
  return base;
}

export class LiveAudioCapturer {
  private ctx: AudioContext | null = null;
  private processor: ScriptProcessorNode | null = null;
  private workletNode: AudioWorkletNode | null = null;
  private mixer: GainNode | null = null;
  private micSource: MediaStreamAudioSourceNode | null = null;
  private streams: MediaStream[] = [];
  private buffers: Float32Array[] = [];
  private bufferedSamples = 0;
  private emittedSamples = 0;
  private initialOffsetMs = 0;
  private seqIndex = 0;
  private chunkStartMs = 0;
  private paused = false;
  private farField = false;
  private activeOptions?: AudioCapturerStartOptions;
  private onChunk?: (chunk: CapturedAudioChunk) => void;
  private onPCMFrame?: (frame: LivePCMFrame) => void;
  private livePCM?: LivePCMFramer;
  private disposeInputMonitoring?: () => void;
  private stopping?: Promise<number>;
  private running = false;
  private hotSwitching = false;

  get elapsedMs(): number {
    if (!this.ctx || this.bufferedSamples === 0) return this.chunkStartMs;
    return Math.max(
      this.chunkStartMs,
      this.initialOffsetMs + Math.round(((this.emittedSamples + this.bufferedSamples) * 1000) / this.ctx.sampleRate),
    );
  }

  get isPaused(): boolean {
    return this.paused;
  }

  async start(options: AudioCapturerStartOptions): Promise<void> {
    if (this.running) return;
    if (this.stopping) await this.stopping;
    const chunkMs = options.chunkMs ?? 5000;
    this.farField = Boolean(options.farField);
    this.activeOptions = options;
    this.paused = false;
    const mediaStreams: MediaStream[] = [];
    let audioCtx: AudioContext | undefined;
    try {
      if (options.mode === 'mic' || options.mode === 'mixed') {
        const mic = await navigator.mediaDevices.getUserMedia({
          audio: buildMicConstraints(options.deviceId, options.farField),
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
      await this.connect(audioCtx, mediaStreams, options, chunkMs);
    } catch (err) {
      for (const st of mediaStreams) st.getTracks().forEach(t => t.stop());
      await audioCtx?.close().catch(() => undefined);
      throw err;
    }
  }

  // AUD-45: Pause capture without tearing down streams; flushes current audio so 0 bytes stream while paused
  pause(): number {
    if (!this.running || this.paused) return this.elapsedMs;
    this.paused = true;
    this.flushSlice();
    this.livePCM?.flush();
    this.livePCM = undefined;
    this.activeOptions?.onLevel?.(0);
    return this.chunkStartMs;
  }

  resume(onPCMFrame?: (frame: LivePCMFrame) => void): void {
    if (!this.running || !this.paused || !this.ctx) return;
    if (onPCMFrame !== undefined) this.onPCMFrame = onPCMFrame;
    this.initialOffsetMs = this.chunkStartMs;
    this.emittedSamples = 0;
    this.bufferedSamples = 0;
    this.buffers = [];
    this.livePCM = this.onPCMFrame ? new LivePCMFramer(this.ctx.sampleRate, this.chunkStartMs, this.onPCMFrame) : undefined;
    this.paused = false;
    if (this.ctx.state === 'suspended') {
      void this.ctx.resume().catch(() => undefined);
    }
  }

  async checkAfterWake(): Promise<boolean> {
    if (!this.running || !this.ctx) return true;
    if (this.ctx.state === 'closed') return false;
    if (this.ctx.state === 'suspended') {
      try {
        await this.ctx.resume();
      } catch {
        return false;
      }
    }
    return this.streams.every(st => st.getAudioTracks().some(t => t.readyState === 'live'));
  }

  private async connect(
    audioCtx: AudioContext,
    mediaStreams: MediaStream[],
    options: AudioCapturerStartOptions,
    chunkMs: number,
  ): Promise<void> {
    const { mode, onChunk, onCheckpoint, onPCMFrame, onLevel, onInputPause, onInterrupted, onDeviceSwitched } = options;
    this.onPCMFrame = onPCMFrame;
    this.livePCM = onPCMFrame && new LivePCMFramer(audioCtx.sampleRate, this.initialOffsetMs, onPCMFrame);
    let audioInputs = mediaStreams.flatMap((stream, index) => {
      const source = mode === 'system' || index > 0 ? ('system' as const) : ('mic' as const);
      return stream.getAudioTracks().map(track => ({ source, track }));
    });

    const mixer = audioCtx.createGain();
    mixer.gain.value = mediaStreams.length > 1 ? 0.8 : 1.0;
    this.mixer = mixer;

    mediaStreams.forEach((stream, index) => {
      const src = audioCtx.createMediaStreamSource(stream);
      src.connect(mixer);
      if (index === 0 && (mode === 'mic' || mode === 'mixed')) {
        this.micSource = src;
      }
    });

    const silentGain = audioCtx.createGain();
    silentGain.gain.value = 0;
    const chunkSamples = Math.round((audioCtx.sampleRate * chunkMs) / 1000);
    const checkpointSamples = Math.round((audioCtx.sampleRate * CHECKPOINT_MS) / 1000);
    let checkpointedSamples = 0;
    let lastAudioAt = performance.now();
    let pausedSince = lastAudioAt;
    let pausedIssue: AudioCaptureIssue | null = null;

    const interrupt = (issue: AudioCaptureIssue) => {
      void this.stop();
      onInterrupted?.(issue);
    };

    const tryHotSwitchMic = async (endedTrack: MediaStreamTrack): Promise<boolean> => {
      if (this.hotSwitching || !this.running || !this.ctx || !this.mixer) return false;
      if (typeof navigator.mediaDevices?.enumerateDevices !== 'function') return false;
      this.hotSwitching = true;
      try {
        const devices = await navigator.mediaDevices.enumerateDevices();
        const inputs = devices.filter(d => d.kind === 'audioinput' && d.deviceId);
        // Only hot-switch if there is a distinct available fallback microphone
        const fallback = inputs.find(d => d.label !== endedTrack.label) ?? (inputs.length > 0 && endedTrack.label ? inputs[0] : undefined);
        if (!fallback) return false;
        const replacement = await navigator.mediaDevices.getUserMedia({
          audio: buildMicConstraints(fallback.deviceId === 'default' ? undefined : fallback.deviceId, this.farField),
          video: false,
        });
        const newTrack = replacement.getAudioTracks()[0];
        if (!newTrack || !this.running || !this.ctx || !this.mixer) {
          replacement.getTracks().forEach(t => t.stop());
          return false;
        }
        try { this.micSource?.disconnect(); } catch { /* ignore */ }
        const oldStream = this.streams[0];
        oldStream?.getTracks().forEach(t => t.stop());
        this.streams[0] = replacement;
        const newSrc = this.ctx.createMediaStreamSource(replacement);
        newSrc.connect(this.mixer);
        this.micSource = newSrc;
        audioInputs = this.streams.flatMap((stream, index) => {
          const source = mode === 'system' || index > 0 ? ('system' as const) : ('mic' as const);
          return stream.getAudioTracks().map(track => ({ source, track }));
        });
        for (const event of ['ended', 'mute', 'unmute'] as const) {
          newTrack.addEventListener(event, onInputChange);
        }
        lastAudioAt = performance.now();
        pausedIssue = null;
        onInputPause?.(null);
        onDeviceSwitched?.(newTrack.label || fallback.label || '内置麦克风');
        return true;
      } catch {
        return false;
      } finally {
        this.hotSwitching = false;
      }
    };

    const checkInputs = (hasAudioCallback = false) => {
      if (!this.running) return;
      if (this.paused) {
        if (hasAudioCallback) lastAudioAt = performance.now();
        return;
      }
      const ended = audioInputs.find(({ track }) => track.readyState === 'ended');
      if (ended) {
        if (ended.source === 'mic' && typeof navigator.mediaDevices?.enumerateDevices === 'function') {
          void tryHotSwitchMic(ended.track).then(switched => {
            if (!switched && this.running) interrupt('mic');
          });
          return;
        }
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
      if (!issue && !this.hotSwitching && now - lastAudioAt >= INPUT_TIMEOUT_MS) {
        interrupt('context');
        return;
      }
      if (hasAudioCallback) lastAudioAt = now;
    };

    const handleAudioSamples = (input: Float32Array) => {
      checkInputs(true);
      if (!this.running || this.paused || audioCtx.state !== 'running' || audioInputs.every(({ track }) => track.muted)) return;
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

    // AUD-34: Prefer off-main-thread AudioWorkletNode when available, gracefully fall back to ScriptProcessorNode
    let usedWorklet = false;
    if (typeof AudioWorkletNode !== 'undefined' && audioCtx.audioWorklet && typeof audioCtx.audioWorklet.addModule === 'function') {
      try {
        const workletUrl = new URL('./pcm-capture-worklet.js', window.location.href).toString();
        await audioCtx.audioWorklet.addModule(workletUrl);
        const node = new AudioWorkletNode(audioCtx, 'lecture-lens-pcm-capture', {
          numberOfInputs: 1,
          numberOfOutputs: 1,
          channelCount: 1,
        });
        node.port.onmessage = event => {
          if (event.data instanceof Float32Array) {
            handleAudioSamples(event.data);
          }
        };
        mixer.connect(node);
        node.connect(silentGain);
        silentGain.connect(audioCtx.destination);
        this.workletNode = node;
        usedWorklet = true;
      } catch {
        usedWorklet = false;
      }
    }

    if (!usedWorklet) {
      const processor = audioCtx.createScriptProcessor(4096, 1, 1);
      processor.onaudioprocess = ev => {
        handleAudioSamples(ev.inputBuffer.getChannelData(0));
      };
      mixer.connect(processor);
      processor.connect(silentGain);
      silentGain.connect(audioCtx.destination);
      this.processor = processor;
    }

    this.ctx = audioCtx;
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
    this.paused = false;
    this.disposeInputMonitoring?.();
    this.disposeInputMonitoring = undefined;
    this.flushSlice();
    this.onChunk = undefined;
    this.onPCMFrame = undefined;
    this.livePCM?.flush();
    this.livePCM = undefined;
    if (this.workletNode) {
      this.workletNode.port.onmessage = null;
      this.workletNode.disconnect();
      this.workletNode = null;
    }
    if (this.processor) {
      this.processor.onaudioprocess = null;
      this.processor.disconnect();
      this.processor = null;
    }
    this.micSource = null;
    this.mixer = null;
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
