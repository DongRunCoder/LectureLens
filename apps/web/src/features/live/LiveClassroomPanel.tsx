import * as Popover from '@radix-ui/react-popover';
import {
  BookMarked,
  Camera,
  FileAudio,
  FileText,
  Mic,
  MoreHorizontal,
  Pause,
  Play,
  Radio,
  Search,
  ShieldAlert,
  Square,
  Upload,
} from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import type { Lecture } from '../../shared/api';
import type { AudioSourceItem, CoreEndpoint, DesktopBridge, RecordingIssues } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import type { CatchupResult } from '../../shared/intelApi';
import { ASR_MODE_LABELS, JOB_STATE_LABELS, labelOf } from '../../shared/labels';
import {
  durableASRDraft,
  fetchLectureTranscripts,
  importAudioFile,
  importMedia,
  importTranscriptContent,
  listGlossary,
  reprocessOfflineChunks,
  upsertGlossary,
  type GlossaryTerm,
  type LiveASRDraft,
  type LiveSessionState,
  type TranscriptSegment,
} from '../../shared/liveApi';
import { subscribeLiveEvents, type JobProgress } from '../../shared/sse';
import { listLectureSnapshots, uploadLectureSnapshot, type SnapshotItem } from '../../shared/studyApi';
import { useLiveCapture, type StreamingEngineOption } from '../../stores/LiveCaptureContext';
import { Badge, Button, EmptyState, Modal } from '../../ui/primitives';
import type { AudioInputMode } from './audioRecorder';
import { TranscriptStream, type LiveDraftTranslation } from './TranscriptStream';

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
  onSnapshotsChange,
  onIncomingCatchup,
  onSegmentCountChange,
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
  onSnapshotsChange?: (items: SnapshotItem[]) => void;
  onIncomingCatchup?: (res: CatchupResult | null) => void;
  onSegmentCountChange?: (count: number) => void;
}) {
  const capture = useLiveCapture();

  const [mode, setMode] = useState<AudioInputMode>('mic');
  const [micDevices, setMicDevices] = useState<MediaDeviceInfo[]>([]);
  const [selectedMicId, setSelectedMicId] = useState('');
  const [audioSources, setAudioSources] = useState<AudioSourceItem[]>([]);
  const [selectedSourceId, setSelectedSourceId] = useState('');
  const [farField, setFarField] = useState(false);

  const [translateOn, setTranslateOn] = useState(true);
  const [engine, setEngine] = useState<StreamingEngineOption>('auto');
  const [hotwordsOn, setHotwordsOn] = useState(true);
  const [correctionOn, setCorrectionOn] = useState(true);

  const [asrMode, setAsrMode] = useState('');
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [spoolIssues, setSpoolIssues] = useState<(RecordingIssues & { lectureId: string }) | null>(null);
  const [busy, setBusy] = useState(false);
  const [importing, setImporting] = useState(false);
  const [activeImportJob, setActiveImportJob] = useState<JobProgress | null>(null);
  const [lastImportId, setLastImportId] = useState<string | null>(null);
  const [vttReplaceMode, setVttReplaceMode] = useState(false);

  const [segments, setSegments] = useState<TranscriptSegment[]>([]);
  const [asrDrafts, setASRDrafts] = useState<LiveASRDraft[]>([]);
  const [liveTranslations, setLiveTranslations] = useState<Record<string, LiveDraftTranslation>>({});
  const [pendingOffline, setPendingOffline] = useState(0);
  const [glossary, setGlossary] = useState<GlossaryTerm[]>([]);
  const [glossaryModalOpen, setGlossaryModalOpen] = useState(false);
  const [glossarySearch, setGlossarySearch] = useState('');
  const [termEn, setTermEn] = useState('');
  const [termZh, setTermZh] = useState('');
  const [phoneticHint, setPhoneticHint] = useState('');

  const importInFlight = useRef(false);
  const transcriptReqRef = useRef(0);
  const lastCaptureShortcut = useRef(shortcutEvent?.seq);

  // AUD-39: 50ms coalesced buffer for high-frequency streaming translation deltas
  const pendingTransRef = useRef<Map<string, { delta?: string; replace?: string; startMs?: number; latencyMs?: number }>>(new Map());
  const transFlushTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const lectureId = lecture?.id;
  const isThisLectureCapturing = Boolean(lectureId && capture.activeLectureId === lectureId && capture.captureLocked);
  const captureLocked = capture.captureLocked;
  const recording = isThisLectureCapturing && capture.recording;
  const paused = isThisLectureCapturing && capture.paused;

  const displayElapsedMs = isThisLectureCapturing
    ? capture.elapsedMs
    : lecture
      ? Math.max(lecture.duration_ms, capture.savedPositionFor(lecture.id))
      : 0;

  useEffect(() => {
    onElapsedChange(displayElapsedMs);
  }, [displayElapsedMs, onElapsedChange]);

  useEffect(() => {
    onCaptureLock?.(captureLocked);
  }, [captureLocked, onCaptureLock]);

  useEffect(() => {
    capture.setTranslatePreference(translateOn);
  }, [translateOn, capture]);

  const inputWarningMessage = capture.inputWarningMessageFor(lectureId);
  useEffect(() => {
    onRecordingWarning?.(inputWarningMessage);
    return () => onRecordingWarning?.(null);
  }, [inputWarningMessage, onRecordingWarning]);

  useEffect(() => {
    onSegmentCountChange?.(segments.length);
  }, [segments.length, onSegmentCountChange]);

  // Enumerate microphones (AUD-45)
  useEffect(() => {
    if (typeof navigator === 'undefined' || !navigator.mediaDevices?.enumerateDevices) return;
    let active = true;
    const loadMics = () => {
      void navigator.mediaDevices.enumerateDevices().then(list => {
        if (!active) return;
        setMicDevices(list.filter(d => d.kind === 'audioinput' && d.deviceId));
      }).catch(() => undefined);
    };
    loadMics();
    navigator.mediaDevices.addEventListener?.('devicechange', loadMics);
    return () => {
      active = false;
      navigator.mediaDevices.removeEventListener?.('devicechange', loadMics);
    };
  }, []);

  // Enumerate system audio / display sources
  useEffect(() => {
    if ((mode === 'system' || mode === 'mixed') && bridge?.listAudioSources) {
      void bridge.listAudioSources().then(setAudioSources).catch(() => setAudioSources([]));
    }
  }, [mode, bridge]);

  // Request-generation guarded transcript loader (Codex handoff race fix)
  const refreshTranscripts = useCallback(async (targetLectureId: string) => {
    const req = ++transcriptReqRef.current;
    try {
      const data = await fetchLectureTranscripts(endpoint, targetLectureId);
      if (req !== transcriptReqRef.current) return;
      setSegments(data.segments);
      setPendingOffline(data.pending_offline);
      const importIds = data.segments.map(s => s.import_id).filter((id): id is string => Boolean(id));
      if (importIds.length > 0) setLastImportId(importIds[importIds.length - 1]);
    } catch (err) {
      if (req === transcriptReqRef.current) {
        setError(err instanceof Error ? err.message : '加载字幕失败');
      }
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

  const refreshSnapshots = useCallback(async (targetLectureId: string, signal?: AbortSignal) => {
    try {
      const items = await listLectureSnapshots(endpoint, targetLectureId, signal);
      if (!signal?.aborted) onSnapshotsChange?.(items);
    } catch {
      // ignore
    }
  }, [endpoint, onSnapshotsChange]);

  useEffect(() => {
    // Immediately wipe transient translation map on lecture switch (AUD-39)
    pendingTransRef.current.clear();
    if (transFlushTimerRef.current) {
      clearTimeout(transFlushTimerRef.current);
      transFlushTimerRef.current = null;
    }
    setLiveTranslations({});
    setASRDrafts([]);
    setLastImportId(null);
    setVttReplaceMode(false);
    setSegments([]);
    setPendingOffline(0);
    setActiveImportJob(null);
    if (lectureId) {
      void refreshTranscripts(lectureId);
      const ctrl = new AbortController();
      void refreshSnapshots(lectureId, ctrl.signal);
      return () => ctrl.abort();
    } else {
      onSnapshotsChange?.([]);
    }
  }, [endpoint, lectureId, refreshTranscripts, refreshSnapshots, onSnapshotsChange]);

  useEffect(() => { void refreshGlossary(courseId); }, [courseId, refreshGlossary]);

  // Poll desktop recording spool issues (F3 / AUD-35)
  useEffect(() => {
    if (!lectureId || !bridge?.getRecordingSpoolIssues) return;
    let disposed = false;
    let timer: ReturnType<typeof setTimeout>;
    const checkSpool = async () => {
      try {
        const issues = await bridge.getRecordingSpoolIssues?.(lectureId);
        if (issues && !disposed) setSpoolIssues({ lectureId, ...issues });
      } catch {
        // Temporary IPC error keeps last state
      } finally {
        if (!disposed) timer = setTimeout(() => void checkSpool(), 3000);
      }
    };
    void checkSpool();
    return () => { disposed = true; clearTimeout(timer); };
  }, [bridge, lectureId]);

  // Flush batched translation deltas every 50ms
  const scheduleTransFlush = useCallback(() => {
    if (transFlushTimerRef.current) return;
    transFlushTimerRef.current = setTimeout(() => {
      transFlushTimerRef.current = null;
      const batch = pendingTransRef.current;
      if (batch.size === 0) return;
      const entries = [...batch.entries()];
      batch.clear();
      setLiveTranslations(prev => {
        const next = { ...prev };
        for (const [sid, update] of entries) {
          const cur = next[sid];
          const zh = update.replace !== undefined
            ? update.replace
            : (cur ? cur.zh : '') + (update.delta ?? '');
          next[sid] = {
            zh,
            startMs: update.startMs ?? cur?.startMs,
            latencyMs: update.latencyMs ?? cur?.latencyMs,
          };
        }
        return next;
      });
    }, 50);
  }, []);

  // SSE subscription (AUD-39, K2, K3)
  useEffect(() => {
    if (!lectureId) return;
    return subscribeLiveEvents(endpoint, ev => {
      if (ev.type === 'resync_required') {
        void refreshTranscripts(lectureId);
        void refreshSnapshots(lectureId);
        onBookmarksChanged?.();
      } else if (ev.type === 'bookmark') {
        if ((ev.data as { lecture_id?: string })?.lecture_id === lectureId) onBookmarksChanged?.();
      } else if (ev.type === 'segment') {
        const seg = ev.data as TranscriptSegment;
        if (seg.lecture_id !== lectureId) return;
        setASRDrafts(prev => prev.filter(draft => !durableASRDraft(draft, seg)));
        // AUD-39: Immediately purge transient live translation once segment persists
        pendingTransRef.current.delete(seg.id);
        setLiveTranslations(prev => {
          if (!(seg.id in prev)) return prev;
          const copy = { ...prev };
          delete copy[seg.id];
          return copy;
        });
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
              .sort((a, b) => a.start_ms - b.start_ms)
              .slice(-32)
          ));
        }
      } else if (ev.type === 'asr_translation_delta') {
        const d = ev.data as { lecture_id: string; sentence_id: string; start_ms?: number; delta?: string; text?: string; latency_ms?: number };
        if (d.lecture_id !== lectureId || !d.sentence_id) return;
        const prev = pendingTransRef.current.get(d.sentence_id);
        if (prev?.replace !== undefined) {
          pendingTransRef.current.set(d.sentence_id, {
            replace: prev.replace + (d.delta ?? ''),
            startMs: d.start_ms ?? prev.startMs,
            latencyMs: d.latency_ms ?? prev.latencyMs,
          });
        } else {
          pendingTransRef.current.set(d.sentence_id, {
            delta: (prev?.delta ?? '') + (d.delta ?? d.text ?? ''),
            startMs: d.start_ms ?? prev?.startMs,
            latencyMs: d.latency_ms ?? prev?.latencyMs,
          });
        }
        scheduleTransFlush();
      } else if (ev.type === 'asr_translation_final') {
        const d = ev.data as { lecture_id: string; sentence_id: string; start_ms?: number; zh_translation?: string; text?: string; latency_ms?: number };
        if (d.lecture_id !== lectureId || !d.sentence_id) return;
        pendingTransRef.current.set(d.sentence_id, {
          replace: d.zh_translation ?? d.text ?? '',
          startMs: d.start_ms,
          latencyMs: d.latency_ms,
        });
        scheduleTransFlush();
      } else if (ev.type === 'session' || ev.type === 'audio_processing') {
        const session = ev.data as LiveSessionState;
        if (session.lecture_id !== lectureId) return;
        setPendingOffline(session.pending_offline);
        if (session.asr_mode) setAsrMode(session.asr_mode);
        if (session.notice) setNotice(session.notice);
        else if (ev.type === 'audio_processing' && session.asr_mode) setNotice(null);
      } else if (ev.type === 'catchup') {
        const res = ev.data as CatchupResult;
        if (res.lecture_id === lectureId) onIncomingCatchup?.(res);
      } else if (ev.type === 'job_progress') {
        const jp = ev.data as JobProgress;
        if (jp.target_id === lectureId && ['media_split', 'subtitle_translation'].includes(jp.job_type)) {
          setActiveImportJob(jp);
          if (jp.state === 'done' || jp.state === 'failed' || jp.state === 'cancelled') {
            void refreshTranscripts(lectureId);
            void refreshSnapshots(lectureId);
            onLectureUpdated();
          }
        }
      }
    }, connected => {
      if (connected) {
        void refreshTranscripts(lectureId);
      } else {
        setASRDrafts(prev => prev.filter(item => item.lecture_id !== lectureId));
      }
    });
  }, [endpoint, lectureId, refreshTranscripts, refreshSnapshots, scheduleTransFlush, onIncomingCatchup, onLectureUpdated, onBookmarksChanged]);

  function handleStartRecording() {
    if (!lecture || captureLocked || importInFlight.current) return;
    setError(null);
    setNotice(null);
    setAsrMode('');
    setASRDrafts([]);
    capture.startRecording(lecture, {
      mode,
      deviceId: selectedMicId || undefined,
      selectedSourceId: selectedSourceId || undefined,
      farField,
      translate: translateOn,
      engine,
      hotwords: hotwordsOn,
      correction: correctionOn,
      onLectureUpdated,
      onTranscriptsNeedRefresh: id => { void refreshTranscripts(id); },
    });
  }

  async function handleImportVtt(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !lecture || captureLocked || importInFlight.current) return;
    importInFlight.current = true;
    setImporting(true);
    setError(null);
    try {
      const content = await file.text();
      const opts = vttReplaceMode && lastImportId
        ? { mode: 'replace' as const, replace_import_id: lastImportId, async: true }
        : { mode: 'append' as const, async: true };
      const res = await importTranscriptContent(endpoint, lecture.id, content, translateOn, opts);
      if (res.import_id) setLastImportId(res.import_id);
      setNotice(
        res.duplicate
          ? '检测到重复导入相同字幕，已自动去重跳过。'
          : `已成功导入 ${res.imported_count} 条时间轴字幕${res.job_id ? '，后台正在翻译中…' : ''}。`,
      );
      await refreshTranscripts(lecture.id);
      onLectureUpdated();
    } catch (err) {
      setError(err instanceof Error ? err.message : '导入字幕失败');
    } finally {
      importInFlight.current = false;
      setImporting(false);
    }
  }

  async function handleImportMediaFile(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !lecture || captureLocked || importInFlight.current) return;
    importInFlight.current = true;
    setImporting(true);
    setError(null);
    try {
      const pending = await bridge?.getPendingRecordingPosition?.(lecture.id);
      if (pending?.count) throw new Error('还有录音分片等待转交 Go Core，请稍后再导入音视频文件。');
      const isLargeOrVideo = file.size > 15 * 1024 * 1024 || /\.(mp4|mov|mkv|avi)$/i.test(file.name);
      if (isLargeOrVideo) {
        const res = await importMedia(endpoint, lecture.id, file, {
          translate: translateOn,
          audio_local_only: engine === 'local_vad',
        });
        setNotice(`已提交长音视频分片转写任务（${res.job_id.slice(0, 8)}），后台将按解码采样精确切片处理。`);
      } else {
        try {
          const res = await importAudioFile(endpoint, lecture.id, file, translateOn, engine === 'local_vad');
          setAsrMode(res.asr_mode);
          setNotice(res.fallback_notice || `音频导入并转写完成（${labelOf(ASR_MODE_LABELS, res.asr_mode)}）。`);
        } catch {
          const res = await importMedia(endpoint, lecture.id, file, {
            translate: translateOn,
            audio_local_only: engine === 'local_vad',
          });
          setNotice(`已切换至异步长媒体任务处理（${res.job_id.slice(0, 8)}）。`);
        }
      }
      await refreshTranscripts(lecture.id);
      onLectureUpdated();
    } catch (err) {
      setError(err instanceof Error ? err.message : '导入音视频失败');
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

  async function handleQuarantineDrafts() {
    if (!lecture || !bridge?.quarantineRecordingDrafts) return;
    setBusy(true);
    setError(null);
    try {
      const res = await bridge.quarantineRecordingDrafts(lecture.id);
      setSpoolIssues({ lectureId: lecture.id, ...res.issues });
      setNotice(`已隔离 ${res.moved} 个损坏录音草稿，原文件已移入隔离目录，可继续正常录制。`);
    } catch (err) {
      setError(err instanceof Error ? err.message : '隔离损坏草稿失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleAddGlossary(e: React.FormEvent) {
    e.preventDefault();
    if (!courseId || !termEn.trim()) return;
    try {
      await upsertGlossary(endpoint, courseId, { term_en: termEn.trim(), term_zh: termZh.trim(), phonetic_hint: phoneticHint.trim() });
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
      const displayId = audioSources.find(s => s.id === selectedSourceId)?.displayId;
      const cap = await bridge.captureScreenPng(displayId);
      if (!cap.ok || !cap.pngBase64) {
        setNotice('未获取到桌面屏幕画面，可改用右侧「板书快照」中的上传照片按钮。');
        return;
      }
      const bin = atob(cap.pngBase64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      await uploadLectureSnapshot(endpoint, lecture.id, new Blob([bytes], { type: 'image/png' }), displayElapsedMs, 'board.png', true);
      await refreshSnapshots(lecture.id);
      setNotice(`已保存黑板原图并挂载至 ${formatClock(displayElapsedMs)}${cap.warning ? `（${cap.warning}）` : ''}，后台正在识别公式…`);
    } catch (err) {
      setError(err instanceof Error ? err.message : '截屏 OCR 失败');
    } finally {
      setBusy(false);
    }
  }, [audioSources, bridge, displayElapsedMs, endpoint, lecture, refreshSnapshots, selectedSourceId]);

  useEffect(() => {
    if (shortcutEvent?.action === 'snapshot:capture' && shortcutEvent.seq !== lastCaptureShortcut.current) {
      lastCaptureShortcut.current = shortcutEvent.seq;
      void handleCaptureScreen();
    }
  }, [shortcutEvent, handleCaptureScreen]);

  if (!lecture) {
    return (
      <div className="ll-pane-scroll flex-1">
        <div className="ll-pane-body flex items-center justify-center">
          <EmptyState
            icon={<Mic className="w-8 h-8" />}
            title="选择或新建一节课时开始记录"
            description="在顶部工具栏选择课程与课时，即可开启实时双语字幕、课堂打点、板书公式截屏与救场回溯。"
          />
        </div>
      </div>
    );
  }

  const currentSpoolIssues = spoolIssues?.lectureId === lecture.id ? spoolIssues : null;
  const quarantinableCount = currentSpoolIssues?.drafts?.filter(d => d.quarantinable).length ?? 0;
  const filteredGlossary = glossary.filter(g =>
    !glossarySearch.trim() || `${g.term_en} ${g.term_zh} ${g.phonetic_hint ?? ''}`.toLowerCase().includes(glossarySearch.trim().toLowerCase()),
  );

  const displayError = error || capture.captureError;
  const displayNotice = notice || capture.captureNotice;
  const liveStatusBadge = paused
    ? { tone: 'warn' as const, text: '已暂停静音' }
    : recording
      ? { tone: 'success' as const, text: labelOf(ASR_MODE_LABELS, asrMode || engine) }
      : pendingOffline > 0
        ? { tone: 'warn' as const, text: `离线待补转 (${pendingOffline})` }
        : { tone: 'neutral' as const, text: '待机' };

  return (
    <section className="ll-pane-scroll flex-1 min-h-0" aria-label="实时课堂转写工作台">
      {/* Pinned Compact Recording Header */}
      <div className="ll-pane-header flex-col items-stretch gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2 min-w-0">
            <Radio className={`w-4 h-4 shrink-0 ${recording ? 'text-[var(--ll-danger)] animate-pulse' : paused ? 'text-[var(--ll-warn)]' : 'text-[var(--ll-muted)]'}`} />
            <h2 className="m-0 text-[14.5px] font-semibold truncate">{lecture.title}</h2>
            <code className="time-pill ll-mono">时长 {formatClock(displayElapsedMs)}</code>
            <Badge tone={liveStatusBadge.tone}>{liveStatusBadge.text}</Badge>
          </div>

          {/* Streamlined Single-Row Primary Controls */}
          <div className="flex flex-wrap items-center gap-1.5">
            <select
              aria-label="音频输入模式"
              value={mode}
              onChange={e => setMode(e.target.value as AudioInputMode)}
              disabled={captureLocked}
              className="px-2 py-1 rounded-lg border text-[12px]"
            >
              <option value="mic">🎤 麦克风</option>
              <option value="system">🖥️ 系统内录</option>
              <option value="mixed">🎛️ 混合采集</option>
            </select>

            {(mode === 'mic' || mode === 'mixed') && micDevices.length > 1 ? (
              <select
                aria-label="选择麦克风设备"
                value={selectedMicId}
                onChange={e => setSelectedMicId(e.target.value)}
                disabled={captureLocked}
                className="px-2 py-1 rounded-lg border text-[12px] max-w-[150px] truncate"
              >
                <option value="">默认麦克风</option>
                {micDevices.map(d => (
                  <option key={d.deviceId} value={d.deviceId}>{d.label || `麦克风 ${d.deviceId.slice(0, 6)}`}</option>
                ))}
              </select>
            ) : null}

            {(mode === 'system' || mode === 'mixed') && audioSources.length > 0 ? (
              <select
                aria-label="系统音频源"
                value={selectedSourceId}
                onChange={e => setSelectedSourceId(e.target.value)}
                disabled={captureLocked}
                className="px-2 py-1 rounded-lg border text-[12px] max-w-[150px] truncate"
              >
                <option value="">默认主屏音频</option>
                {audioSources.map(s => <option key={s.id} value={s.id}>{s.name}</option>)}
              </select>
            ) : null}

            {/* Unified Streaming ASR Engine Selector (AUD-32) */}
            <select
              aria-label="实时流式引擎"
              value={engine}
              onChange={e => setEngine(e.target.value as StreamingEngineOption)}
              disabled={captureLocked}
              className="px-2 py-1 rounded-lg border text-[12px]"
            >
              <option value="auto">自动双云择优</option>
              <option value="bailian">百炼 Fun-ASR 实时</option>
              <option value="deepgram">Deepgram Nova-3 实时</option>
              <option value="local_vad">本地 Whisper + VAD</option>
              <option value="off">仅分片落盘（不推流）</option>
            </select>

            <label className="inline-check text-[12px] px-1">
              <input type="checkbox" checked={translateOn} onChange={e => setTranslateOn(e.target.checked)} />
              实时意译
            </label>

            {capture.phase === 'idle' || capture.phase === 'starting' ? (
              <Button
                size="sm"
                variant="primary"
                disabled={capture.phase === 'starting' || importing}
                onClick={handleStartRecording}
              >
                <Mic className="w-3.5 h-3.5" />
                {capture.phase === 'starting' ? '正在启动…' : capture.inputWarning?.stopped && capture.inputWarning.lectureId === lecture.id ? '继续录制' : '开始上课录制'}
              </Button>
            ) : (
              <>
                {recording ? (
                  <Button size="sm" variant="secondary" onClick={() => void capture.pauseRecording()}>
                    <Pause className="w-3.5 h-3.5" /> 暂停静音
                  </Button>
                ) : paused ? (
                  <Button size="sm" variant="primary" onClick={() => void capture.resumeRecording()}>
                    <Play className="w-3.5 h-3.5" /> 恢复录制
                  </Button>
                ) : null}
                <Button
                  size="sm"
                  variant="danger"
                  disabled={capture.phase === 'saving'}
                  onClick={() => void capture.stopRecording(false)}
                >
                  <Square className="w-3.5 h-3.5" />
                  {capture.phase === 'saving'
                    ? '正在保存…'
                    : capture.phase === 'unsaved'
                      ? '重试保存录音'
                      : capture.phase === 'stop_pending'
                        ? '重试结束录制'
                        : '结束录制'}
                </Button>
              </>
            )}

            {/* More Tools Popover: Import VTT/Media, Hotwords, Far-field, ASR Options */}
            <Popover.Root>
              <Popover.Trigger asChild>
                <Button size="sm" variant="secondary" aria-label="更多课堂工具">
                  <MoreHorizontal className="w-4 h-4" /> 工具
                </Button>
              </Popover.Trigger>
              <Popover.Portal>
                <Popover.Content
                  align="end"
                  sideOffset={6}
                  className="z-50 w-[300px] rounded-2xl bg-[var(--ll-surface)] border border-[var(--ll-border-strong)] shadow-[var(--ll-shadow-lg)] p-3.5 space-y-3"
                >
                  <div className="space-y-2">
                    <p className="m-0 text-[11.5px] font-semibold uppercase tracking-wide text-[var(--ll-muted)]">导入字幕与音视频</p>
                    <div className="flex flex-col gap-1.5">
                      <label className="btn secondary small file-btn justify-center">
                        <FileText className="w-3.5 h-3.5" />
                        导入 .vtt / .srt 字幕
                        <input type="file" accept=".vtt,.srt,text/vtt,text/plain" onChange={e => void handleImportVtt(e)} disabled={busy || importing || captureLocked} />
                      </label>
                      {lastImportId ? (
                        <label className="inline-check text-[11.5px] px-1">
                          <input type="checkbox" checked={vttReplaceMode} onChange={e => setVttReplaceMode(e.target.checked)} />
                          覆盖替换上次导入的字幕批次
                        </label>
                      ) : null}
                      <label className="btn secondary small file-btn justify-center">
                        <FileAudio className="w-3.5 h-3.5" />
                        导入录音/录像 (.wav/.mp3/.m4a/.mp4)
                        <input type="file" accept=".wav,.mp3,.m4a,.webm,.ogg,.flac,.mp4,.mov,.mkv,audio/*,video/*" onChange={e => void handleImportMediaFile(e)} disabled={busy || importing || captureLocked} />
                      </label>
                    </div>
                  </div>

                  <div className="pt-2 border-t border-[var(--ll-border)] space-y-2">
                    <p className="m-0 text-[11.5px] font-semibold uppercase tracking-wide text-[var(--ll-muted)]">课堂声学与热词选项</p>
                    <label className="inline-check text-[12px]">
                      <input type="checkbox" checked={hotwordsOn} onChange={e => setHotwordsOn(e.target.checked)} disabled={captureLocked} />
                      启用课程热词表（{glossary.length} 词）
                    </label>
                    <label className="inline-check text-[12px]">
                      <input type="checkbox" checked={correctionOn} onChange={e => setCorrectionOn(e.target.checked)} disabled={captureLocked} />
                      句尾术语实时纠偏
                    </label>
                    <label className="inline-check text-[12px]">
                      <input type="checkbox" checked={farField} onChange={e => setFarField(e.target.checked)} disabled={captureLocked} />
                      大教室远场收音（关闭激进降噪）
                    </label>
                    <Button size="xs" variant="secondary" className="w-full" onClick={() => setGlossaryModalOpen(true)}>
                      <BookMarked className="w-3.5 h-3.5" /> 管理全部课程热词 ({glossary.length})
                    </Button>
                  </div>

                  {bridge?.captureScreenPng ? (
                    <div className="pt-2 border-t border-[var(--ll-border)]">
                      <Button size="xs" variant="secondary" className="w-full" disabled={busy} onClick={() => void handleCaptureScreen()}>
                        <Camera className="w-3.5 h-3.5" /> 截屏黑板 OCR (Alt+S)
                      </Button>
                    </div>
                  ) : null}
                </Popover.Content>
              </Popover.Portal>
            </Popover.Root>
          </div>
        </div>

        {/* Audio level bar when actively recording */}
        {recording ? (
          <div className="meter-wrap" aria-label="实时音量指示">
            <div className="meter-fill" style={{ width: `${Math.max(4, Math.round(capture.level * 100))}%` }} />
          </div>
        ) : null}

        {/* D7 explicit privacy clarity when Local Whisper + VAD selected */}
        {engine === 'local_vad' ? (
          <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
            🔒 本地语音模式：音频仅在本机转写不上云；若开启「实时意译」或云端检索，转写文字仍会发送至所选云端模型。
          </p>
        ) : null}

        {/* Live ASR status / auth failure notice */}
        {capture.asrStatus ? (
          <div
            role="status"
            aria-label="实时语音连接状态"
            data-asr-status={capture.asrStatus.state}
            data-asr-hotwords={capture.asrStatus.hotwords === undefined ? 'unknown' : capture.asrStatus.hotwords ? 'on' : 'off'}
            className={`text-[12px] px-2.5 py-1.5 rounded-lg flex items-center justify-between gap-2 ${
              capture.asrStatus.nonRetryable
                ? 'bg-[var(--ll-danger-soft)] text-[var(--ll-danger)]'
                : capture.asrStatus.state === 'ready'
                  ? 'bg-[var(--ll-success-soft)] text-[var(--ll-success)]'
                  : 'bg-[var(--ll-warn-soft)] text-[var(--ll-warn)]'
            }`}
          >
            <span>
              {capture.asrStatus.notice ?? (capture.asrStatus.state === 'connecting' ? '正在连接实时语音引擎…' : '实时语音引擎已就绪')}
            </span>
          </div>
        ) : null}

        {/* Offline reprocess & import progress */}
        <div className="flex flex-wrap items-center gap-2">
          {pendingOffline > 0 ? (
            <Button size="xs" variant="primary" disabled={busy || captureLocked} onClick={() => void handleReprocessOffline()}>
              <Upload className="w-3 h-3" /> 一键补转写离线分片 ({pendingOffline})
            </Button>
          ) : null}
          {activeImportJob && activeImportJob.state !== 'done' ? (
            <Badge tone="accent">
              导入处理：{labelOf(JOB_STATE_LABELS, activeImportJob.state)}
              {activeImportJob.progress_total > 0 ? ` (${activeImportJob.progress_current}/${activeImportJob.progress_total})` : ''}
            </Badge>
          ) : null}
        </div>
      </div>

      {/* Scrollable Body: Alerts + Virtualized Bilingual Stream */}
      <div className="ll-pane-body flex flex-col gap-2.5 overflow-hidden">
        {displayError ? <p role="alert" className="banner error shrink-0">{displayError}</p> : null}
        {displayNotice ? <p role="status" className="banner info shrink-0">{displayNotice}</p> : null}
        {inputWarningMessage ? <p role="status" className="banner warn shrink-0">{inputWarningMessage}</p> : null}

        {currentSpoolIssues && (currentSpoolIssues.lectureChunks > 0 || currentSpoolIssues.unassignedChunks > 0 || quarantinableCount > 0) ? (
          <div role="status" className="banner warn shrink-0 flex flex-wrap items-center justify-between gap-2">
            <span className="flex items-center gap-1.5">
              <ShieldAlert className="w-4 h-4 shrink-0" />
              <span>
                {currentSpoolIssues.lectureChunks > 0 ? `本课时有 ${currentSpoolIssues.lectureChunks} 个录音分片未能同步，原文件已保留。` : ''}
                {currentSpoolIssues.unassignedChunks > 0 ? `另有 ${currentSpoolIssues.unassignedChunks} 个异常录音分片无法确定所属课时，原文件已保留。` : ''}
                {quarantinableCount > 0 ? ` 检测到 ${quarantinableCount} 个损坏暂存草稿可能阻塞录制。` : ''}
              </span>
            </span>
            {quarantinableCount > 0 && bridge?.quarantineRecordingDrafts ? (
              <Button size="xs" variant="secondary" disabled={busy} onClick={() => void handleQuarantineDrafts()}>
                一键隔离损坏草稿
              </Button>
            ) : null}
          </div>
        ) : null}

        <TranscriptStream
          endpoint={endpoint}
          lectureId={lecture.id}
          segments={segments}
          asrDrafts={asrDrafts}
          liveTranslations={liveTranslations}
        />
      </div>

      {/* Full Glossary Manager Modal (AUD-32: no 12-item truncation!) */}
      <Modal
        open={glossaryModalOpen}
        onOpenChange={setGlossaryModalOpen}
        title={`课程专业热词管理（共 ${glossary.length} 条）`}
        description="热词会注入实时语音识别与意译上下文，显著降低教授口音导致的专业术语误听。"
        maxWidthClass="max-w-[640px]"
      >
        <div className="space-y-4">
          <form className="grid grid-cols-1 sm:grid-cols-4 gap-2 text-[12.5px]" onSubmit={e => void handleAddGlossary(e)}>
            <input placeholder="英文术语（如 Eigenvalue）" value={termEn} onChange={e => setTermEn(e.target.value)} aria-label="英文术语" className="px-2.5 py-1.5 rounded-lg border" />
            <input placeholder="中文释义（如 特征值）" value={termZh} onChange={e => setTermZh(e.target.value)} aria-label="中文释义" className="px-2.5 py-1.5 rounded-lg border" />
            <input placeholder="误听词（用 | 分隔）" value={phoneticHint} onChange={e => setPhoneticHint(e.target.value)} aria-label="误听词（用 | 分隔）" className="px-2.5 py-1.5 rounded-lg border" />
            <Button type="submit" size="sm" variant="primary" disabled={!termEn.trim()}>+ 加入热词</Button>
          </form>

          {glossary.length > 5 ? (
            <div className="flex items-center gap-2 px-2.5 py-1.5 rounded-lg border bg-[var(--ll-surface-subtle)]">
              <Search className="w-3.5 h-3.5 text-[var(--ll-muted)]" />
              <input
                value={glossarySearch}
                onChange={e => setGlossarySearch(e.target.value)}
                placeholder="搜索已录入的术语或误听词…"
                className="w-full bg-transparent border-0 text-[12.5px] focus:outline-none focus:shadow-none"
              />
            </div>
          ) : null}

          <div className="max-h-[300px] overflow-y-auto ll-scrollbar space-y-1.5">
            {filteredGlossary.map(g => (
              <div key={g.id} className="px-3 py-2 rounded-lg bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] flex flex-wrap items-center justify-between gap-2 text-[12.5px]">
                <div>
                  <strong>{g.term_en}</strong>
                  {g.term_zh ? <span className="text-[var(--ll-text-secondary)]"> · {g.term_zh}</span> : null}
                  {g.phonetic_hint ? <span className="ml-2 text-[11.5px] text-[var(--ll-muted)]">误听：{g.phonetic_hint}</span> : null}
                </div>
                <Badge>频次 {g.frequency}</Badge>
              </div>
            ))}
            {filteredGlossary.length === 0 ? (
              <p className="hint text-center py-4">暂无匹配热词。</p>
            ) : null}
          </div>
        </div>
      </Modal>
    </section>
  );
}
