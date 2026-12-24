import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import {
  LiveAudioCapturer,
  type AudioCaptureIssue,
  type AudioInputMode,
  type CapturedAudioChunk,
} from '../features/live/audioRecorder';
import { BailianLiveConnection, type LiveConnectionStatus } from '../features/live/bailianLive';
import type { Lecture } from '../shared/api';
import type { CoreEndpoint, DesktopBridge } from '../shared/desktop';
import {
  pauseLiveLecture,
  resumeLiveLecture,
  startLiveLecture,
  stopLiveLecture,
  uploadAudioChunk,
} from '../shared/liveApi';

export type CapturePhase = 'idle' | 'starting' | 'recording' | 'paused' | 'saving' | 'unsaved' | 'stop_pending';
export type StreamingEngineOption = 'off' | 'bailian' | 'auto' | 'deepgram' | 'local_vad';

export interface StartCaptureConfig {
  mode: AudioInputMode;
  deviceId?: string;
  selectedSourceId?: string;
  farField?: boolean;
  translate: boolean;
  engine: StreamingEngineOption;
  hotwords: boolean;
  correction: boolean;
  onLectureUpdated?: () => void;
  onTranscriptsNeedRefresh?: (lectureId: string) => void;
}

export interface LiveASRStatusState {
  state: LiveConnectionStatus;
  notice?: string;
  hotwords?: boolean;
  nonRetryable?: boolean;
}

interface ActiveCapture {
  lectureId: string;
  captureId: string;
  audioLocalOnly: boolean;
  engine: StreamingEngineOption;
  provider: 'auto' | 'local_vad' | 'deepgram' | 'bailian';
  hotwords: boolean;
  correction: boolean;
  capturer: LiveAudioCapturer;
  writes: Set<Promise<void>>;
  checkpoints: Map<number, Promise<void>>;
  pendingCheckpoint: Map<number, CapturedAudioChunk & { translate: boolean }>;
  unsaved: Map<number, CapturedAudioChunk & { translate: boolean }>;
  startRequested: boolean;
  bailian?: BailianLiveConnection;
  onLectureUpdated?: () => void;
  onTranscriptsNeedRefresh?: (lectureId: string) => void;
}

const INPUT_LABELS: Record<AudioCaptureIssue, string> = {
  mic: '麦克风输入',
  system: '系统音频输入',
  context: '音频采集',
};

function generateCaptureId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `cap-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

function sendSystemNotification(title: string, body: string) {
  try {
    if (typeof Notification !== 'undefined' && Notification.permission === 'granted') {
      new Notification(title, { body });
    }
  } catch {
    // Best-effort OS notification
  }
}

export interface LiveCaptureContextValue {
  phase: CapturePhase;
  recording: boolean;
  paused: boolean;
  captureLocked: boolean;
  activeLectureId: string | null;
  elapsedMs: number;
  level: number;
  asrStatus?: LiveASRStatusState;
  captureNotice: string | null;
  captureError: string | null;
  inputWarning: { lectureId: string; issue: AudioCaptureIssue; stopped: boolean } | null;
  inputWarningMessageFor: (lectureId?: string) => string | null;
  savedPositionFor: (lectureId: string) => number;
  setTranslatePreference: (enabled: boolean) => void;
  startRecording: (lecture: Lecture, config: StartCaptureConfig) => void;
  pauseRecording: () => Promise<void>;
  resumeRecording: () => Promise<void>;
  stopRecording: (closing?: boolean) => Promise<boolean>;
  clearCaptureMessages: () => void;
}

const DEFAULT_CTX: LiveCaptureContextValue = {
  phase: 'idle',
  recording: false,
  paused: false,
  captureLocked: false,
  activeLectureId: null,
  elapsedMs: 0,
  level: 0,
  captureNotice: null,
  captureError: null,
  inputWarning: null,
  inputWarningMessageFor: () => null,
  savedPositionFor: () => 0,
  setTranslatePreference: () => undefined,
  startRecording: () => undefined,
  pauseRecording: async () => undefined,
  resumeRecording: async () => undefined,
  stopRecording: async () => true,
  clearCaptureMessages: () => undefined,
};

const LiveCaptureContext = createContext<LiveCaptureContextValue>(DEFAULT_CTX);

export function LiveCaptureProvider({
  endpoint,
  bridge,
  onCaptureLockChange,
  onGlobalWarningChange,
  children,
}: {
  endpoint: CoreEndpoint | null;
  bridge?: DesktopBridge;
  onCaptureLockChange?: (locked: boolean) => void;
  onGlobalWarningChange?: (message: string | null) => void;
  children: ReactNode;
}) {
  const [phase, setPhase] = useState<CapturePhase>('idle');
  const [activeLectureId, setActiveLectureId] = useState<string | null>(null);
  const [elapsedMs, setElapsedMs] = useState(0);
  const [level, setLevel] = useState(0);
  const [asrStatus, setAsrStatus] = useState<LiveASRStatusState | undefined>(undefined);
  const [captureNotice, setCaptureNotice] = useState<string | null>(null);
  const [captureError, setCaptureError] = useState<string | null>(null);
  const [inputWarning, setInputWarning] = useState<{ lectureId: string; issue: AudioCaptureIssue; stopped: boolean } | null>(null);

  const captureRef = useRef<ActiveCapture | null>(null);
  const startingRef = useRef<Promise<void> | null>(null);
  const transitionRef = useRef<Promise<void> | null>(null);
  const stoppingRef = useRef<Promise<boolean> | null>(null);
  const endpointRef = useRef<CoreEndpoint | null>(endpoint);
  endpointRef.current = endpoint;
  const lastStopEndpoint = useRef('');
  const savedPositionRef = useRef<{ lectureId: string; endMs: number } | null>(null);
  const translateRef = useRef(true);
  const clockRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const phaseRef = useRef(phase);
  phaseRef.current = phase;

  const setPhaseAndNotify = useCallback((next: CapturePhase) => {
    phaseRef.current = next;
    setPhase(next);
    onCaptureLockChange?.(next !== 'idle');
  }, [onCaptureLockChange]);

  const inputWarningMessageFor = useCallback((lectureId?: string): string | null => {
    if (!inputWarning) return null;
    if (lectureId && inputWarning.lectureId !== lectureId) return null;
    return INPUT_LABELS[inputWarning.issue] + (inputWarning.stopped
      ? phase === 'idle' ? '已中断。恢复输入后可继续录制。' : '已中断。请查看录音保存状态。'
      : '暂时不可用，正在等待恢复。');
  }, [inputWarning, phase]);

  useEffect(() => {
    onGlobalWarningChange?.(inputWarningMessageFor());
  }, [inputWarningMessageFor, onGlobalWarningChange]);

  const createLiveSocket = useCallback((
    capture: ActiveCapture,
    initialEndpoint: CoreEndpoint,
    fallbackEndpoint: CoreEndpoint,
    startMs: number,
  ) => {
    const conn = new BailianLiveConnection(
      capture.lectureId,
      () => {
        const cur = endpointRef.current;
        if (!cur || cur === initialEndpoint) return fallbackEndpoint;
        return cur;
      },
      () => ({
        hotwords: capture.hotwords,
        correction: capture.correction,
        translate: translateRef.current,
        provider: capture.provider,
        capture_id: capture.captureId,
        audio_local_only: capture.audioLocalOnly,
      }),
      (state, notice, hotwords, nonRetryable) => {
        if (captureRef.current === capture) {
          setAsrStatus({ state, notice, hotwords, nonRetryable });
        }
      },
    );
    conn.start(startMs);
    return conn;
  }, []);

  const stopRecording = useCallback((closing = false): Promise<boolean> => {
    if (stoppingRef.current) return stoppingRef.current;
    stoppingRef.current = (async () => {
      await startingRef.current;
      await transitionRef.current;
      const capture = captureRef.current;
      if (!capture) return true;
      if (clockRef.current) {
        clearInterval(clockRef.current);
        clockRef.current = null;
      }
      const selection = { captureId: capture.captureId, audioLocalOnly: capture.audioLocalOnly };
      await bridge?.setRecordingActive?.(true, capture.lectureId, 'saving', selection).catch(() => undefined);
      setPhaseAndNotify('saving');
      setLevel(0);
      setInputWarning(prev => (prev?.stopped ? prev : null));
      const totalMs = await capture.capturer.stop();
      const finishingASR = capture.bailian?.finish();
      setElapsedMs(totalMs);
      await Promise.all(capture.writes);
      await Promise.all([...capture.unsaved.values()].map(chunk => saveChunk(capture, chunk)));
      if (capture.unsaved.size > 0) {
        setPhaseAndNotify('unsaved');
        return false;
      }
      await finishingASR;
      savedPositionRef.current = { lectureId: capture.lectureId, endMs: totalMs };
      setCaptureError(null);
      try {
        const current = endpointRef.current;
        if (current) {
          lastStopEndpoint.current = current.token;
          await stopLiveLecture(current, capture.lectureId, totalMs, capture.captureId);
          if (phaseRef.current === 'stop_pending') setCaptureNotice(null);
        }
      } catch {
        setCaptureNotice('原声已落盘，Go Core 尚未确认结束录制。可重试结束，或关闭应用后重新启动。');
        if (!closing) {
          setPhaseAndNotify('stop_pending');
          return false;
        }
      }
      const finishedLecture = capture.lectureId;
      const onRefresh = capture.onTranscriptsNeedRefresh;
      const onUpdated = capture.onLectureUpdated;
      captureRef.current = null;
      setActiveLectureId(null);
      setAsrStatus(undefined);
      await bridge?.setRecordingActive?.(false).catch(() => undefined);
      setPhaseAndNotify('idle');
      if (!closing) {
        onRefresh?.(finishedLecture);
        onUpdated?.();
      }
      return true;
    })().finally(() => { stoppingRef.current = null; });
    return stoppingRef.current;
  }, [bridge, setPhaseAndNotify]);

  const stopRecordingRef = useRef(stopRecording);
  stopRecordingRef.current = stopRecording;

  async function saveChunk(capture: ActiveCapture, chunk: CapturedAudioChunk & { translate: boolean }) {
    try {
      await capture.checkpoints.get(chunk.seqIndex);
      capture.checkpoints.delete(chunk.seqIndex);
      capture.pendingCheckpoint.delete(chunk.seqIndex);
      if (bridge?.saveRecordingChunk) {
        const { blob, ...position } = chunk;
        await bridge.saveRecordingChunk({
          ...position,
          lectureId: capture.lectureId,
          captureId: capture.captureId,
          audioLocalOnly: capture.audioLocalOnly,
          audio: await blob.arrayBuffer(),
        });
      } else if (endpointRef.current) {
        await uploadAudioChunk(endpointRef.current, capture.lectureId, {
          ...chunk,
          captureId: capture.captureId,
          audioLocalOnly: capture.audioLocalOnly,
        });
      }
      capture.unsaved.delete(chunk.seqIndex);
    } catch {
      setCaptureError('暂时无法写入录音分片。录音数据仍在内存中，请检查磁盘空间后重试保存。');
      if (!stoppingRef.current) void stopRecordingRef.current(false);
    }
  }

  const startRecording = useCallback((lecture: Lecture, config: StartCaptureConfig) => {
    if (!endpointRef.current || captureRef.current) return;
    const captureId = generateCaptureId();
    const provider: 'auto' | 'local_vad' | 'deepgram' | 'bailian' =
      config.engine === 'off' ? 'auto' : config.engine;
    const audioLocalOnly = config.engine === 'local_vad';
    const selection = { captureId, audioLocalOnly };

    const capture: ActiveCapture = {
      lectureId: lecture.id,
      captureId,
      audioLocalOnly,
      engine: config.engine,
      provider,
      hotwords: config.hotwords,
      correction: config.correction,
      capturer: new LiveAudioCapturer(),
      writes: new Set(),
      checkpoints: new Map(),
      pendingCheckpoint: new Map(),
      unsaved: new Map(),
      startRequested: false,
      onLectureUpdated: config.onLectureUpdated,
      onTranscriptsNeedRefresh: config.onTranscriptsNeedRefresh,
    };
    captureRef.current = capture;
    translateRef.current = config.translate;
    setActiveLectureId(lecture.id);
    setCaptureError(null);
    setCaptureNotice(null);
    setInputWarning(null);
    setAsrStatus(undefined);
    setPhaseAndNotify('starting');

    startingRef.current = (async () => {
      let offsetMs = lecture.duration_ms;
      try {
        await bridge?.setRecordingActive?.(true, lecture.id, 'starting', selection);
        if ((config.mode === 'system' || config.mode === 'mixed') && bridge?.selectAudioSource) {
          await bridge.selectAudioSource(config.selectedSourceId || null);
        }
        await capture.capturer.start({
          mode: config.mode,
          deviceId: config.deviceId,
          farField: config.farField,
          prepare: async () => {
            const pending = await bridge?.getPendingRecordingPosition?.(capture.lectureId);
            await bridge?.setRecordingActive?.(true, capture.lectureId, 'starting', selection);
            capture.startRequested = true;
            const current = bridge?.onCoreConnection ? await bridge.getCoreEndpoint() : endpointRef.current!;
            // F1 / AUD-61: Persist capture_id & audio_local_only BEFORE streaming audio or chunks
            const live = await startLiveLecture(current, capture.lectureId, {
              capture_id: capture.captureId,
              audio_local_only: capture.audioLocalOnly,
              provider: capture.provider,
              paused: false,
            });
            if (live.capture_id) capture.captureId = live.capture_id;
            if (live.audio_local_only !== undefined) capture.audioLocalOnly = live.audio_local_only;
            offsetMs = Math.max(live.elapsed_ms ?? lecture.duration_ms, pending?.endMs ?? 0);

            if (config.engine !== 'off') {
              if (config.engine !== 'bailian' || live.bailian_asr_configured) {
                capture.bailian = createLiveSocket(capture, endpointRef.current!, current, offsetMs);
              } else {
                setAsrStatus({
                  state: 'fallback',
                  notice: '请在设置中配置阿里云百炼 API Key（或在语音与转写 ASR 页配置百炼实时 ASR）。录音仍会保存。',
                  nonRetryable: true,
                });
              }
            }
            return { offsetMs, seqIndex: Math.max(live.next_seq_index ?? 0, pending?.nextSeqIndex ?? 0) };
          },
          onPCMFrame: config.engine !== 'off' ? frame => capture.bailian?.push(frame) : undefined,
          onLevel: setLevel,
          onDeviceSwitched: label => {
            const msg = `原麦克风已断开，已自动无缝切换至「${label}」继续录制。`;
            setCaptureNotice(msg);
            sendSystemNotification('LectureLens 录音设备已切换', msg);
          },
          onInputPause: issue => {
            if (captureRef.current === capture) {
              setInputWarning(issue ? { lectureId: capture.lectureId, issue, stopped: false } : null);
            }
          },
          onInterrupted: issue => {
            if (captureRef.current !== capture) return;
            setInputWarning({ lectureId: capture.lectureId, issue, stopped: true });
            void bridge?.notifyRecordingInterrupted?.().catch(() => undefined);
            sendSystemNotification('LectureLens 录音已中断', `${INPUT_LABELS[issue]}已断开，已完成尾段音频落盘保存。`);
            void stopRecordingRef.current(false);
          },
          onCheckpoint: bridge?.saveRecordingCheckpoint ? audio => {
            // F3: Coalesce queued checkpoints so only the latest snapshot per seqIndex writes
            const entry = { ...audio, translate: translateRef.current };
            capture.pendingCheckpoint.set(audio.seqIndex, entry);
            if (capture.checkpoints.has(audio.seqIndex)) return;
            const drain = async () => {
              while (capture.pendingCheckpoint.has(audio.seqIndex)) {
                const next = capture.pendingCheckpoint.get(audio.seqIndex)!;
                capture.pendingCheckpoint.delete(audio.seqIndex);
                const { blob, ...position } = next;
                await bridge.saveRecordingCheckpoint?.({
                  ...position,
                  lectureId: capture.lectureId,
                  captureId: capture.captureId,
                  audioLocalOnly: capture.audioLocalOnly,
                  audio: await blob.arrayBuffer(),
                });
              }
            };
            const checkpoint = drain().catch(() => undefined).finally(() => {
              capture.checkpoints.delete(audio.seqIndex);
            });
            capture.checkpoints.set(audio.seqIndex, checkpoint);
          } : undefined,
          onChunk: audio => {
            const chunk = { ...audio, translate: translateRef.current };
            capture.unsaved.set(chunk.seqIndex, chunk);
            const write = saveChunk(capture, chunk).finally(() => capture.writes.delete(write));
            capture.writes.add(write);
          },
        });
        setElapsedMs(offsetMs);
        await bridge?.setRecordingActive?.(true, capture.lectureId, 'capturing', {
          captureId: capture.captureId,
          audioLocalOnly: capture.audioLocalOnly,
        });
        setPhaseAndNotify('recording');
        clockRef.current = setInterval(() => {
          const cur = capture.capturer.elapsedMs;
          setElapsedMs(cur);
        }, 500);
        capture.onLectureUpdated?.();
      } catch (err) {
        void capture.bailian?.finish();
        await bridge?.setRecordingActive?.(false).catch(() => undefined);
        if (capture.startRequested) {
          const current = (await bridge?.getCoreEndpoint().catch(() => endpointRef.current)) ?? endpointRef.current;
          if (current) {
            await stopLiveLecture(current, capture.lectureId, offsetMs, capture.captureId).catch(() => undefined);
          }
        }
        captureRef.current = null;
        setActiveLectureId(null);
        setPhaseAndNotify('idle');
        setCaptureError(err instanceof Error ? err.message : '启动录音失败，请检查麦克风或系统音频权限。');
      }
    })().finally(() => { startingRef.current = null; });
  }, [bridge, createLiveSocket, setPhaseAndNotify]);

  // AUD-45 / F1: Pause recording cleanly (0 cloud ASR bytes while paused)
  const transition = useCallback((run: () => Promise<void>) => {
    if (stoppingRef.current) return Promise.resolve();
    transitionRef.current ??= run().finally(() => { transitionRef.current = null; });
    return transitionRef.current;
  }, []);

  const pauseRecording = useCallback(() => transition(async () => {
    const capture = captureRef.current;
    if (!capture || phaseRef.current !== 'recording') return;
    if (clockRef.current) {
      clearInterval(clockRef.current);
      clockRef.current = null;
    }
    const totalMs = capture.capturer.pause();
    setElapsedMs(totalMs);
    setLevel(0);
    await capture.bailian?.finish();
    capture.bailian = undefined;
    const selection = { captureId: capture.captureId, audioLocalOnly: capture.audioLocalOnly };
    await bridge?.setRecordingActive?.(true, capture.lectureId, 'paused', selection).catch(() => undefined);
    const ep = endpointRef.current;
    const confirmed = ep && await pauseLiveLecture(ep, capture.lectureId, totalMs, capture.captureId)
      .then(() => true, () => false);
    setPhaseAndNotify('paused');
    setCaptureNotice(confirmed ? '录音已暂停（隐私静音中，云端实时语音计费已停止）。'
      : '本机已停止采集和推流，尚未收到本地服务的暂停确认。');
  }), [bridge, setPhaseAndNotify, transition]);

  const resumeRecording = useCallback(() => transition(async () => {
    const capture = captureRef.current;
    if (!capture || phaseRef.current !== 'paused') return;
    setCaptureError(null);
    const ep = endpointRef.current;
    if (ep) {
      try {
        await resumeLiveLecture(ep, capture.lectureId, capture.captureId);
      } catch (err) {
        setCaptureError(err instanceof Error ? err.message : '恢复录制失败');
        return;
      }
    }
    const resumeAt = capture.capturer.elapsedMs;
    if (capture.engine !== 'off' && ep) {
      capture.bailian = createLiveSocket(capture, ep, ep, resumeAt);
      capture.capturer.resume(frame => capture.bailian?.push(frame));
    } else {
      capture.capturer.resume();
    }
    const selection = { captureId: capture.captureId, audioLocalOnly: capture.audioLocalOnly };
    await bridge?.setRecordingActive?.(true, capture.lectureId, 'capturing', selection).catch(() => undefined);
    setPhaseAndNotify('recording');
    setCaptureNotice(null);
    clockRef.current = setInterval(() => {
      setElapsedMs(capture.capturer.elapsedMs);
    }, 500);
  }), [bridge, createLiveSocket, setPhaseAndNotify, transition]);

  // Retry pending stop when Core reconnects
  useEffect(() => {
    if (phase === 'stop_pending' && endpoint && lastStopEndpoint.current !== endpoint.token) {
      void stopRecordingRef.current(false);
    }
  }, [phase, endpoint]);

  // App-level close & power wake handlers (F2)
  useEffect(() => {
    const unsubClose = bridge?.onRecordingClose?.(() => stopRecordingRef.current(true));
    const unsubPower = bridge?.onPowerState?.(state => {
      const capture = captureRef.current;
      if (!capture) return;
      if (state.state === 'suspend' && phaseRef.current === 'recording') {
        setCaptureNotice('检测到系统即将休眠，正在保护当前录音分片…');
      } else if (state.state === 'resume' && state.requiresDeviceCheck && phaseRef.current === 'recording') {
        void capture.capturer.checkAfterWake().then(ok => {
          if (!ok && captureRef.current === capture) {
            setInputWarning({ lectureId: capture.lectureId, issue: 'context', stopped: true });
            void bridge?.notifyRecordingInterrupted?.().catch(() => undefined);
            void stopRecordingRef.current(false);
          } else if (ok) {
            setCaptureNotice('系统已从休眠唤醒，录音采集已自动恢复。');
          }
        });
      }
    });
    return () => {
      unsubClose?.();
      unsubPower?.();
    };
  }, [bridge]);

  useEffect(() => {
    return () => {
      void stopRecordingRef.current(true);
    };
  }, []);

  return (
    <LiveCaptureContext.Provider
      value={{
        phase,
        recording: phase === 'recording',
        paused: phase === 'paused',
        captureLocked: phase !== 'idle',
        activeLectureId,
        elapsedMs,
        level,
        asrStatus,
        captureNotice,
        captureError,
        inputWarning,
        inputWarningMessageFor,
        savedPositionFor: lectureId => (savedPositionRef.current?.lectureId === lectureId ? savedPositionRef.current.endMs : 0),
        setTranslatePreference: enabled => { translateRef.current = enabled; },
        startRecording,
        pauseRecording,
        resumeRecording,
        stopRecording,
        clearCaptureMessages: () => {
          setCaptureNotice(null);
          setCaptureError(null);
        },
      }}
    >
      {children}
    </LiveCaptureContext.Provider>
  );
}

export function useLiveCapture(): LiveCaptureContextValue {
  return useContext(LiveCaptureContext);
}
