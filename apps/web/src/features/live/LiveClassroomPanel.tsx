import { useCallback, useEffect, useRef, useState } from 'react';
import type { Lecture } from '../../shared/api';
import type { AudioSourceItem, CoreEndpoint, DesktopBridge } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import {
  durableASRDraft,
  fetchLectureTranscripts,
  importAudioFile,
  importTranscriptContent,
  listGlossary,
  reprocessOfflineChunks,
  startLiveLecture,
  stopLiveLecture,
  uploadAudioChunk,
  upsertGlossary,
  type GlossaryTerm,
  type LiveASRDraft,
  type LiveSessionState,
  type TranscriptSegment,
} from '../../shared/liveApi';
import type { CatchupResult } from '../../shared/intelApi';
import { subscribeLiveEvents } from '../../shared/sse';
import { listLectureSnapshots, uploadLectureSnapshot, type SnapshotItem } from '../../shared/studyApi';
import { SnapshotTimeline } from '../study/SnapshotTimeline';
import { LiveAudioCapturer, type AudioCaptureIssue, type AudioInputMode, type CapturedAudioChunk } from './audioRecorder';
import { BailianLiveConnection } from './bailianLive';
import { LiveIntelPanel } from './LiveIntelPanel';
import { TranscriptStream, type LiveDraftTranslation } from './TranscriptStream';

interface ActiveCapture {
  lectureId: string;
  capturer: LiveAudioCapturer;
  writes: Set<Promise<void>>;
  checkpoints: Map<number, Promise<void>>;
  unsaved: Map<number, CapturedAudioChunk & { translate: boolean }>;
  startRequested: boolean;
  bailian?: BailianLiveConnection;
}

const INPUT_LABELS: Record<AudioCaptureIssue, string> = {
  mic: '麦克风输入',
  system: '系统音频输入',
  context: '音频采集',
};

export function LiveClassroomPanel({
  endpoint,
  bridge,
  courseId,
  lecture,
  shortcutEvent,
  onCaptureLock,
  onRecordingWarning,
  onElapsedChange,
  onLectureUpdated,
  onBookmarksChanged,
}: {
  endpoint: CoreEndpoint;
  bridge?: DesktopBridge;
  courseId: string;
  lecture: Lecture | null;
  shortcutEvent?: { action: string; seq: number } | null;
  onCaptureLock?: (locked: boolean) => void;
  onRecordingWarning?: (message: string | null) => void;
  onElapsedChange: (ms: number) => void;
  onLectureUpdated: () => void;
  onBookmarksChanged?: () => void;
}) {
  const [mode, setMode] = useState<AudioInputMode>('mic');
  const [audioSources, setAudioSources] = useState<AudioSourceItem[]>([]);
  const [selectedSourceId, setSelectedSourceId] = useState('');
  const [phase, setPhase] = useState<'idle' | 'starting' | 'recording' | 'saving' | 'unsaved' | 'stop_pending'>('idle');
  const recording = phase === 'recording';
  const captureLocked = phase !== 'idle';
  const [elapsedMs, setElapsedMs] = useState(0);
  const [level, setLevel] = useState(0);
  const [translateOn, setTranslateOn] = useState(true);
  const [bailianOn, setBailianOn] = useState(false);
  const [liveProvider, setLiveProvider] = useState<'bailian' | 'auto' | 'deepgram' | 'local_vad'>('bailian');
  const [hotwordsOn, setHotwordsOn] = useState(true);
  const [correctionOn, setCorrectionOn] = useState(true);
  const [bailianStatus, setBailianStatus] = useState<{ state: 'connecting' | 'ready' | 'fallback'; notice?: string; hotwords?: boolean }>();
  const [liveTranslations, setLiveTranslations] = useState<Record<string, LiveDraftTranslation>>({});
  const [asrMode, setAsrMode] = useState('');
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [inputWarning, setInputWarning] = useState<{ lectureId: string; issue: AudioCaptureIssue; stopped: boolean } | null>(null);
  const [spoolIssues, setSpoolIssues] = useState<{ lectureId: string; lectureChunks: number; unassignedChunks: number } | null>(null);
  const [busy, setBusy] = useState(false);
  const [importing, setImporting] = useState(false);

  const [segments, setSegments] = useState<TranscriptSegment[]>([]);
  const [asrDrafts, setASRDrafts] = useState<LiveASRDraft[]>([]);
  const [pendingOffline, setPendingOffline] = useState(0);
  const [glossary, setGlossary] = useState<GlossaryTerm[]>([]);
  const [snapshots, setSnapshots] = useState<SnapshotItem[]>([]);
  const [incomingCatchup, setIncomingCatchup] = useState<CatchupResult | null>(null);
  const [termEn, setTermEn] = useState('');
  const [termZh, setTermZh] = useState('');
  const [phoneticHint, setPhoneticHint] = useState('');

  const captureRef = useRef<ActiveCapture | null>(null);
  const startingRef = useRef<Promise<void> | null>(null);
  const stoppingRef = useRef<Promise<boolean> | null>(null);
  const endpointRef = useRef(endpoint);
  const lastStopEndpoint = useRef('');
  endpointRef.current = endpoint;
  const importInFlight = useRef(false);
  const finishRef = useRef<() => Promise<boolean>>(async () => true);
  const savedPositionRef = useRef<{ lectureId: string; endMs: number } | null>(null);
  const translateRef = useRef(translateOn);
  translateRef.current = translateOn;
  const lastCaptureShortcut = useRef(shortcutEvent?.seq);
  const clockRef = useRef<ReturnType<typeof setInterval> | null>(null);

  const refreshTranscripts = useCallback(async (lectureId: string) => {
    try {
      const data = await fetchLectureTranscripts(endpoint, lectureId);
      setSegments(data.segments);
      setPendingOffline(data.pending_offline);
    } catch (err) {
      setError(err instanceof Error ? err.message : '加载字幕失败');
    }
  }, [endpoint]);

  const refreshGlossary = useCallback(async (cId: string) => {
    if (!cId) {
      setGlossary([]);
      return;
    }
    try {
      setGlossary(await listGlossary(endpoint, cId));
    } catch {
      // Non-critical
    }
  }, [endpoint]);

  useEffect(() => {
    if (lecture) {
      if (!captureRef.current) {
        const saved = savedPositionRef.current;
        const currentMs = Math.max(lecture.duration_ms, saved?.lectureId === lecture.id ? saved.endMs : 0);
        setElapsedMs(currentMs);
        onElapsedChange(currentMs);
      }
      void refreshTranscripts(lecture.id);
    } else {
      setSegments([]);
      setSnapshots([]);
      setPendingOffline(0);
      setElapsedMs(0);
      onElapsedChange(0);
    }
  }, [endpoint, lecture, onElapsedChange, refreshTranscripts]);

  const lectureId = lecture?.id;
  const currentInputWarning = inputWarning?.lectureId === lectureId ? inputWarning : null;
  const inputWarningMessage = currentInputWarning
    ? INPUT_LABELS[currentInputWarning.issue] + (currentInputWarning.stopped
      ? phase === 'idle' ? '已中断。恢复输入后可继续录制。' : '已中断。请查看录音保存状态。'
      : '暂时不可用，正在等待恢复。')
    : null;
  useEffect(() => {
    onRecordingWarning?.(inputWarningMessage);
    return () => onRecordingWarning?.(null);
  }, [inputWarningMessage, onRecordingWarning]);

  useEffect(() => {
    if (!lectureId || !bridge?.getRecordingSpoolIssues) return;
    let disposed = false;
    let timer: ReturnType<typeof setTimeout>;
    const checkSpool = async () => {
      try {
        const counts = await bridge.getRecordingSpoolIssues?.(lectureId);
        if (counts && !disposed) setSpoolIssues({ lectureId, ...counts });
      } catch {
        // A temporary IPC failure does not change the last known spool status.
      } finally {
        if (!disposed) timer = setTimeout(() => void checkSpool(), 3000);
      }
    };
    void checkSpool();
    return () => { disposed = true; clearTimeout(timer); };
  }, [bridge, lectureId]);

  useEffect(() => {
    if (!lectureId) return;
    const request = new AbortController();
    setSnapshots([]);
    void listLectureSnapshots(endpoint, lectureId, request.signal).then(items => {
      if (request.signal.aborted) return;
      setSnapshots(prev => {
        const known = new Set(items.map(item => item.id));
        return [...items, ...prev.filter(item => item.lecture_id === lectureId && !known.has(item.id))];
      });
    }).catch(() => {});
    return () => request.abort();
  }, [endpoint, lectureId]);

  useEffect(() => { void refreshGlossary(courseId); }, [courseId, refreshGlossary]);

  useEffect(() => {
    if ((mode === 'system' || mode === 'mixed') && bridge?.listAudioSources) {
      void bridge.listAudioSources().then(setAudioSources).catch(() => setAudioSources([]));
    }
  }, [mode, bridge]);

  useEffect(() => {
    if (!lecture) return;
    const lectureId = lecture.id;
    return subscribeLiveEvents(endpoint, ev => {
      if (ev.type === 'segment') {
        const seg = ev.data as TranscriptSegment;
        if (seg.lecture_id !== lectureId) return;
        setASRDrafts(prev => prev.filter(draft => !durableASRDraft(draft, seg)));
        setSegments(prev => {
          const idx = prev.findIndex(s => s.id === seg.id);
          if (idx >= 0) {
            const copy = [...prev];
            copy[idx] = seg;
            return copy;
          }
          return [...prev, seg];
        });
      } else if (ev.type === 'asr_draft' || ev.type === 'asr_final_preview') {
        const draft = ev.data as LiveASRDraft;
        if (draft.lecture_id !== lectureId) return;
        if (draft.cleared) {
          setASRDrafts(prev => prev.filter(item => item.lecture_id !== lectureId || item.sentence_id !== draft.sentence_id));
        } else if (draft.text && draft.sentence_id) {
          setASRDrafts(prev => (
            [...prev.filter(item => item.lecture_id === lectureId && item.sentence_id !== draft.sentence_id), draft]
              .sort((a, b) => a.start_ms - b.start_ms).slice(-32)
          ));
        }
      } else if (ev.type === 'asr_translation_delta') {
        const d = ev.data as { lecture_id: string; sentence_id: string; delta?: string; text?: string; latency_ms?: number };
        if (d.lecture_id !== lectureId || !d.sentence_id) return;
        setLiveTranslations(prev => ({
          ...prev,
          [d.sentence_id]: {
            zh: prev[d.sentence_id] ? prev[d.sentence_id].zh + (d.delta ?? '') : (d.text ?? d.delta ?? ''),
            latencyMs: d.latency_ms ?? prev[d.sentence_id]?.latencyMs,
          },
        }));
      } else if (ev.type === 'asr_translation_final') {
        const d = ev.data as { lecture_id: string; sentence_id: string; zh_translation?: string; text?: string; latency_ms?: number };
        if (d.lecture_id !== lectureId || !d.sentence_id) return;
        setLiveTranslations(prev => ({
          ...prev,
          [d.sentence_id]: {
            zh: d.zh_translation ?? d.text ?? prev[d.sentence_id]?.zh ?? '',
            latencyMs: d.latency_ms ?? prev[d.sentence_id]?.latencyMs,
          },
        }));
      } else if (ev.type === 'session' || ev.type === 'audio_processing') {
        const session = ev.data as LiveSessionState;
        if (session.lecture_id !== lectureId) return;
        setPendingOffline(session.pending_offline);
        if (session.asr_mode) setAsrMode(session.asr_mode);
        if (session.notice) setNotice(session.notice);
        else if (ev.type === 'audio_processing' && session.asr_mode) setNotice(null);
      } else if (ev.type === 'catchup') {
        const res = ev.data as CatchupResult;
        if (res.lecture_id === lectureId) {
          setIncomingCatchup(res);
        }
      }
    }, connected => {
      if (connected) void refreshTranscripts(lectureId);
      else setASRDrafts(prev => prev.filter(item => item.lecture_id !== lectureId));
    });
  }, [endpoint, lecture?.id, refreshTranscripts]);

  useEffect(() => {
    return () => {
      void finishRef.current();
    };
  }, []);

  useEffect(() => bridge?.onRecordingClose?.(() => finishRef.current()), [bridge]);

  async function saveChunk(capture: ActiveCapture, chunk: CapturedAudioChunk & { translate: boolean }) {
    try {
      await capture.checkpoints.get(chunk.seqIndex);
      capture.checkpoints.delete(chunk.seqIndex);
      if (bridge?.saveRecordingChunk) {
        const { blob, ...position } = chunk;
        await bridge.saveRecordingChunk({ ...position, lectureId: capture.lectureId, audio: await blob.arrayBuffer() });
      } else {
        await uploadAudioChunk(endpointRef.current, capture.lectureId, chunk);
      }
      capture.unsaved.delete(chunk.seqIndex);
    } catch {
      setError('暂时无法写入录音分片。录音数据仍在内存中，请检查磁盘空间后重试保存。');
      if (!stoppingRef.current) void finishRef.current();
    }
  }

  function handleStartRecording() {
    if (!lecture || captureRef.current || importInFlight.current) return;
    const capture: ActiveCapture = {
      lectureId: lecture.id,
      capturer: new LiveAudioCapturer(),
      writes: new Set(),
      checkpoints: new Map(),
      unsaved: new Map(),
      startRequested: false,
    };
    captureRef.current = capture;
    setError(null);
    setNotice(null);
    setInputWarning(null);
    setAsrMode('');
    setASRDrafts([]);
    setBailianStatus(undefined);
    setPhase('starting');
    onCaptureLock?.(true);
    startingRef.current = (async () => {
      let offsetMs = lecture.duration_ms;
      try {
        await bridge?.setRecordingActive?.(true);
        if ((mode === 'system' || mode === 'mixed') && bridge?.selectAudioSource) {
          await bridge.selectAudioSource(selectedSourceId || null);
        }
        await capture.capturer.start({
          mode,
          prepare: async () => {
            const pending = await bridge?.getPendingRecordingPosition?.(capture.lectureId);
            await bridge?.setRecordingActive?.(true, capture.lectureId);
            capture.startRequested = true;
            const current = bridge?.onCoreConnection ? await bridge.getCoreEndpoint() : endpointRef.current;
            const live = await startLiveLecture(current, capture.lectureId);
            offsetMs = Math.max(live.elapsed_ms ?? lecture.duration_ms, pending?.endMs ?? 0);
            if (bailianOn) {
              if (liveProvider !== 'bailian' || live.bailian_asr_configured) {
                const initialEndpoint = endpointRef.current;
                capture.bailian = new BailianLiveConnection(
                  capture.lectureId,
                  () => endpointRef.current === initialEndpoint ? current : endpointRef.current,
                  () => ({
                    hotwords: hotwordsOn,
                    correction: correctionOn,
                    translate: translateRef.current,
                    ...(liveProvider !== 'bailian' ? { provider: liveProvider } : {}),
                  }),
                  (state, notice, hotwords) => {
                    if (captureRef.current === capture) setBailianStatus({ state, notice, hotwords });
                  },
                );
                capture.bailian.start(offsetMs);
              } else {
                setBailianStatus({ state: 'fallback', notice: '请在设置中填写百炼 ASR API Key 和业务空间 ID。录音仍会保存。' });
              }
            }
            return { offsetMs, seqIndex: Math.max(live.next_seq_index ?? 0, pending?.nextSeqIndex ?? 0) };
          },
          onPCMFrame: bailianOn ? frame => capture.bailian?.push(frame) : undefined,
          onLevel: setLevel,
          onInputPause: issue => {
            if (captureRef.current === capture) {
              setInputWarning(issue ? { lectureId: capture.lectureId, issue, stopped: false } : null);
            }
          },
          onInterrupted: issue => {
            if (captureRef.current !== capture) return;
            setInputWarning({ lectureId: capture.lectureId, issue, stopped: true });
            void retryStop.current();
          },
          onCheckpoint: bridge?.saveRecordingCheckpoint ? audio => {
            const { blob, ...position } = audio;
            const translate = translateRef.current;
            const checkpoint = Promise.resolve(capture.checkpoints.get(audio.seqIndex)).then(async () => {
              await bridge.saveRecordingCheckpoint?.({ ...position, lectureId: capture.lectureId, translate, audio: await blob.arrayBuffer() });
            }).catch(() => {
              // Keep capturing. The next checkpoint or complete slice can still be written.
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
        onElapsedChange(offsetMs);
        setPhase('recording');
        clockRef.current = setInterval(() => {
          const cur = capture.capturer.elapsedMs;
          setElapsedMs(cur);
          onElapsedChange(cur);
        }, 500);
        onLectureUpdated();
      } catch (err) {
        void capture.bailian?.finish();
        await bridge?.setRecordingActive?.(false).catch(() => undefined);
        if (capture.startRequested) {
          const current = await bridge?.getCoreEndpoint().catch(() => endpointRef.current) ?? endpointRef.current;
          await stopLiveLecture(current, capture.lectureId, offsetMs).catch(() => undefined);
        }
        captureRef.current = null;
        setPhase('idle');
        onCaptureLock?.(false);
        setError(err instanceof Error ? err.message : '启动录音失败，请检查麦克风或系统音频权限。');
      }
    })().finally(() => { startingRef.current = null; });
  }

  function handleStopRecording(closing = false): Promise<boolean> {
    if (stoppingRef.current) return stoppingRef.current;
    stoppingRef.current = (async () => {
      await startingRef.current;
      const capture = captureRef.current;
      if (!capture) return true;
      if (clockRef.current) clearInterval(clockRef.current);
      clockRef.current = null;
      setPhase('saving');
      setLevel(0);
      setInputWarning(prev => prev?.stopped ? prev : null);
      const totalMs = await capture.capturer.stop();
      const finishingASR = capture.bailian?.finish();
      setElapsedMs(totalMs);
      onElapsedChange(totalMs);
      await Promise.all(capture.writes);
      await Promise.all([...capture.unsaved.values()].map(chunk => saveChunk(capture, chunk)));
      if (capture.unsaved.size > 0) {
        setPhase('unsaved');
        return false;
      }
      await finishingASR;
      savedPositionRef.current = { lectureId: capture.lectureId, endMs: totalMs };
      setError(null);
      try {
        // Saving already completed locally. Let the stop request time out on
        // the last known endpoint and retry after reconnection if still open.
        const current = endpointRef.current;
        lastStopEndpoint.current = current.token;
        await stopLiveLecture(current, capture.lectureId, totalMs);
        if (phase === 'stop_pending') setNotice(null);
      } catch {
        setNotice('原声已落盘，Go Core 尚未确认结束录制。可重试结束，或关闭应用后重新启动。');
        if (!closing) {
          setPhase('stop_pending');
          return false;
        }
      }
      captureRef.current = null;
      setBailianStatus(undefined);
      setASRDrafts(prev => prev.filter(item => item.lecture_id !== capture.lectureId || item.final));
      await bridge?.setRecordingActive?.(false).catch(() => undefined);
      setPhase('idle');
      onCaptureLock?.(false);
      if (!closing) {
        void refreshTranscripts(capture.lectureId);
        onLectureUpdated();
      }
      return true;
    })().finally(() => { stoppingRef.current = null; });
    return stoppingRef.current;
  }
  finishRef.current = () => handleStopRecording(true);
  const retryStop = useRef(handleStopRecording);
  retryStop.current = handleStopRecording;
  useEffect(() => {
    if (phase === 'stop_pending' && lastStopEndpoint.current !== endpoint.token) void retryStop.current();
  }, [phase, endpoint.token]);

  async function handleImportVtt(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !lecture || captureRef.current || importInFlight.current) return;
    importInFlight.current = true;
    setImporting(true);
    setError(null);
    try {
      const content = await file.text();
      const res = await importTranscriptContent(endpoint, lecture.id, content, translateOn);
      setNotice(`已成功导入 ${res.imported_count} 条时间轴字幕。`);
      await refreshTranscripts(lecture.id);
      onLectureUpdated();
    } catch (err) {
      setError(err instanceof Error ? err.message : '导入字幕失败');
    } finally {
      importInFlight.current = false;
      setImporting(false);
    }
  }

  async function handleImportAudio(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !lecture || captureRef.current || importInFlight.current) return;
    importInFlight.current = true;
    setImporting(true);
    setError(null);
    try {
      const pending = await bridge?.getPendingRecordingPosition?.(lecture.id);
      if (pending?.count) throw new Error('还有录音分片等待转交 Go Core，请稍后再导入录音文件。');
      const res = await importAudioFile(endpoint, lecture.id, file, translateOn);
      setAsrMode(res.asr_mode);
      setNotice(res.fallback_notice || `音频导入并转写完成（模式：${res.asr_mode}）。`);
      await refreshTranscripts(lecture.id);
      onLectureUpdated();
    } catch (err) {
      setError(err instanceof Error ? err.message : '导入音频失败');
    } finally {
      importInFlight.current = false;
      setImporting(false);
    }
  }

  async function handleReprocessOffline() {
    if (!lecture) return;
    setBusy(true);
    setError(null);
    try {
      const res = await reprocessOfflineChunks(endpoint, lecture.id);
      setNotice(res.fallback_notice || `已补转写 ${res.processed} 个离线分片，剩余 ${res.remaining} 个。`);
      await refreshTranscripts(lecture.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '补转写失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleAddGlossary(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !termEn.trim()) return;
    try {
      await upsertGlossary(endpoint, courseId, { term_en: termEn, term_zh: termZh, phonetic_hint: phoneticHint });
      setTermEn('');
      setTermZh('');
      setPhoneticHint('');
      await refreshGlossary(courseId);
    } catch (err) {
      setError(err instanceof Error ? err.message : '添加术语失败');
    }
  }

  const handleCaptureScreen = useCallback(async () => {
    if (!lecture || !bridge?.captureScreenPng) return;
    setBusy(true);
    setError(null);
    try {
      const cap = await bridge.captureScreenPng();
      if (!cap.ok || !cap.pngBase64) {
        setNotice('未获取到桌面屏幕画面，可改用右侧「上传黑板照片」按钮。');
        return;
      }
      const bin = atob(cap.pngBase64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      const snap = await uploadLectureSnapshot(endpoint, lecture.id, new Blob([bytes], { type: 'image/png' }), elapsedMs);
      setSnapshots(prev => [...prev, snap]);
      setNotice(`已截取黑板画面并挂载至 ${formatClock(snap.timestamp_ms)}（来源：${snap.parse_source}）。`);
    } catch (err) {
      setError(err instanceof Error ? err.message : '截屏 OCR 失败');
    } finally {
      setBusy(false);
    }
  }, [bridge, elapsedMs, endpoint, lecture]);

  async function handleUploadBoardPhoto(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !lecture) return;
    setBusy(true);
    setError(null);
    try {
      const snap = await uploadLectureSnapshot(endpoint, lecture.id, file, elapsedMs, file.name);
      setSnapshots(prev => [...prev, snap]);
      setNotice(`已上传黑板照片并挂载至 ${formatClock(snap.timestamp_ms)}（OCR 状态：${snap.parse_source}）。`);
    } catch (err) {
      setError(err instanceof Error ? err.message : '上传黑板照片失败');
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    if (shortcutEvent?.action === 'snapshot:capture' && shortcutEvent.seq !== lastCaptureShortcut.current) {
      lastCaptureShortcut.current = shortcutEvent.seq;
      void handleCaptureScreen();
    }
  }, [shortcutEvent, handleCaptureScreen]);

  if (!lecture) {
    return (
      <section className="card" aria-label="实时课堂转写工作台">
        <h2>课堂实时录制与双语字幕</h2>
        <p className="hint">请先在上方选择或新建课时，即可录制麦克风或系统音频，也可导入 Panopto / Zoom 字幕。</p>
      </section>
    );
  }

  const bailianReady = bailianStatus?.state === 'ready' ||
    (!bailianStatus && recording && asrMode === 'bailian_realtime');
  const modeBadge =
    bailianReady ? '🟢 百炼实时 ASR' :
    asrMode === 'cloud' ? '🟢 云端 ASR' :
    asrMode === 'local_whisper' ? '🔵 本地 Whisper' :
    asrMode === 'offline_queued' || pendingOffline > 0 ? '🟡 离线保险箱' : '⚪ 待机';
  const currentSpoolIssues = spoolIssues?.lectureId === lecture.id ? spoolIssues : null;
  const captureHint = bridge?.saveRecordingCheckpoint
    ? '录音约每 1 秒暂存，约每 5 秒提交分片，已保存的录音可在重启后继续转写'
    : '录音约每 5 秒落盘，已保存分片可在重启后继续转写';

  return (
    <section className="card live-panel" aria-label="实时课堂转写工作台">
      <div className="section-row">
        <div>
          <h2>课堂实时录制与双语字幕 · {lecture.title}</h2>
          <p className="hint">{captureHint} · 时长 <code>{formatClock(elapsedMs)}</code> · {modeBadge}</p>
        </div>
        <div className="live-controls">
          <select aria-label="音频输入模式" value={mode} onChange={e => setMode(e.target.value as AudioInputMode)} disabled={captureLocked}>
            <option value="mic">🎤 麦克风</option>
            <option value="system">🖥️ 系统内录（网课/Zoom）</option>
            <option value="mixed">🎛️ 麦克风 + 系统内录</option>
          </select>
          {(mode === 'system' || mode === 'mixed') && audioSources.length > 0 ? (
            <select aria-label="系统音频源" value={selectedSourceId} onChange={e => setSelectedSourceId(e.target.value)} disabled={captureLocked}>
              <option value="">默认主屏幕系统音频</option>
              {audioSources.map(s => <option key={s.id} value={s.id}>{s.name}</option>)}
            </select>
          ) : null}
          <label className="inline-check">
            <input type="checkbox" checked={translateOn} onChange={e => setTranslateOn(e.target.checked)} />
            实时中文意译
          </label>
          <label className="inline-check">
            <input type="checkbox" checked={bailianOn} onChange={e => setBailianOn(e.target.checked)} disabled={captureLocked} />
            百炼实时字幕
          </label>
          {phase === 'idle' || phase === 'starting' ? (
            <button type="button" className="btn primary" disabled={phase === 'starting' || importing} onClick={handleStartRecording}>
              {phase === 'starting' ? '正在启动录音…' : currentInputWarning?.stopped ? '继续录制' : '🎙️ 开始上课录制'}
            </button>
          ) : (
            <button type="button" className="btn danger" disabled={phase === 'saving'} onClick={() => void handleStopRecording()}>
              {phase === 'saving' ? '正在保存录音…' : phase === 'unsaved' ? '重试保存录音' : phase === 'stop_pending' ? '重试结束录制' : '⏹ 结束录制'}
            </button>
          )}
        </div>
      </div>

      {bailianOn ? (
        <div className="live-controls" aria-label="百炼实时字幕选项">
          <select
            aria-label="实时流式引擎"
            value={liveProvider}
            onChange={e => setLiveProvider(e.target.value as 'bailian' | 'auto' | 'deepgram' | 'local_vad')}
            disabled={captureLocked}
          >
            <option value="bailian">百炼 Fun-ASR 实时</option>
            <option value="auto">自动双云择优 (Auto)</option>
            <option value="deepgram">Deepgram Nova-3 Live</option>
            <option value="local_vad">本地 Whisper + VAD</option>
          </select>
          <label className="inline-check">
            <input type="checkbox" checked={hotwordsOn} onChange={e => setHotwordsOn(e.target.checked)} disabled={captureLocked} />
            启用课程热词
          </label>
          <label className="inline-check">
            <input type="checkbox" checked={correctionOn} onChange={e => setCorrectionOn(e.target.checked)} disabled={captureLocked} />
            句尾术语纠偏
          </label>
          {bailianStatus ? (
            <span
              role="status"
              aria-label="百炼连接状态"
              data-asr-status={bailianStatus.state}
              data-asr-hotwords={bailianStatus.hotwords === undefined ? 'unknown' : bailianStatus.hotwords ? 'on' : 'off'}
            >
              {bailianStatus.notice ?? (bailianStatus.state === 'connecting' ? '正在连接百炼…' : '百炼实时字幕已连接')}
            </span>
          ) : null}
        </div>
      ) : null}

      {recording ? (
        <div className="meter-wrap" aria-label="实时音量指示">
          <div className="meter-fill" style={{ width: `${Math.max(4, Math.round(level * 100))}%` }} />
        </div>
      ) : null}

      <div className="import-bar">
        <label className="btn secondary small file-btn">
          导入 .vtt / .srt 字幕
          <input type="file" accept=".vtt,.srt,text/vtt,text/plain" onChange={e => void handleImportVtt(e)} disabled={busy || importing || captureLocked} />
        </label>
        <label className="btn secondary small file-btn">
          导入录音文件 (.wav/.mp3/.m4a)
          <input type="file" accept=".wav,.mp3,.m4a,.webm,.ogg,.flac,audio/*" onChange={e => void handleImportAudio(e)} disabled={busy || importing || captureLocked} />
        </label>
        {bridge?.captureScreenPng ? (
          <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleCaptureScreen()}>
            📷 截屏黑板 OCR (Alt+S)
          </button>
        ) : null}
        <label className="btn secondary small file-btn">
          🖼️ 上传黑板/公式照片
          <input type="file" accept="image/png,image/jpeg,image/webp" onChange={e => void handleUploadBoardPhoto(e)} disabled={busy} />
        </label>
        {pendingOffline > 0 ? (
          <button type="button" className="btn primary small" disabled={busy || captureLocked} onClick={() => void handleReprocessOffline()}>
            一键补转写离线分片 ({pendingOffline})
          </button>
        ) : null}
      </div>

      {error ? <p role="alert" className="banner error">{error}</p> : null}
      {notice ? <p role="status" className="banner warn">{notice}</p> : null}
      {inputWarningMessage ? <p role="status" className="banner warn">{inputWarningMessage}</p> : null}
      {currentSpoolIssues && (currentSpoolIssues.lectureChunks > 0 || currentSpoolIssues.unassignedChunks > 0) ? (
        <p role="status" className="banner warn">
          {currentSpoolIssues.lectureChunks > 0 ? `本课时有 ${currentSpoolIssues.lectureChunks} 个录音分片未能同步，原文件已保留。` : ''}
          {currentSpoolIssues.unassignedChunks > 0 ? `另有 ${currentSpoolIssues.unassignedChunks} 个异常录音分片无法确定所属课时，原文件已保留。` : ''}
        </p>
      ) : null}

      <form className="glossary-bar" onSubmit={e => void handleAddGlossary(e)}>
        <span className="hint">课程热词（提升 ASR 与翻译命中率）：</span>
        <input placeholder="英文术语（如 Eigenvalue）" value={termEn} onChange={e => setTermEn(e.target.value)} aria-label="英文术语" />
        <input placeholder="中文释义（可选，如 特征值）" value={termZh} onChange={e => setTermZh(e.target.value)} aria-label="中文释义" />
        <input placeholder="误听词（可选，用 | 分隔）" value={phoneticHint} onChange={e => setPhoneticHint(e.target.value)} aria-label="误听词（用 | 分隔）" />
        <button type="submit" className="btn secondary small" disabled={!termEn.trim()}>+ 加入热词</button>
        {glossary.length > 0 ? (
          <div className="glossary-pills">
            {glossary.slice(0, 12).map(g => (
              <span key={g.id} className="pill" title={g.phonetic_hint ? `误听词：${g.phonetic_hint}` : undefined}>{g.term_en}{g.term_zh ? ` · ${g.term_zh}` : ''}</span>
            ))}
          </div>
        ) : null}
      </form>

      <TranscriptStream endpoint={endpoint} lectureId={lecture.id} segments={segments} asrDrafts={asrDrafts} liveTranslations={liveTranslations} />

      <SnapshotTimeline endpoint={endpoint} lectureId={lecture.id} snapshots={snapshots} />

      <LiveIntelPanel
        endpoint={endpoint}
        lectureId={lecture.id}
        segmentCount={segments.length}
        shortcutEvent={shortcutEvent ?? null}
        incomingCatchup={incomingCatchup}
        onBookmarksChanged={() => onBookmarksChanged?.()}
      />
    </section>
  );
}
