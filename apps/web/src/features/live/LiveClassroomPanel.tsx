import { useCallback, useEffect, useRef, useState } from 'react';
import type { Lecture } from '../../shared/api';
import type { AudioSourceItem, CoreEndpoint, DesktopBridge } from '../../shared/desktop';
import {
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
  type TranscriptSegment,
} from '../../shared/liveApi';
import type { CatchupResult } from '../../shared/intelApi';
import { subscribeLiveEvents } from '../../shared/sse';
import { listLectureSnapshots, uploadLectureSnapshot, type SnapshotItem } from '../../shared/studyApi';
import { LiveAudioCapturer, type AudioInputMode, type CapturedAudioChunk } from './audioRecorder';
import { LiveIntelPanel } from './LiveIntelPanel';
import { TranscriptStream } from './TranscriptStream';

function formatClock(ms: number): string {
  const sec = Math.max(0, Math.floor(ms / 1000));
  return `${String(Math.floor(sec / 60)).padStart(2, '0')}:${String(sec % 60).padStart(2, '0')}`;
}

export function LiveClassroomPanel({
  endpoint,
  bridge,
  courseId,
  lecture,
  shortcutEvent,
  onElapsedChange,
  onLectureUpdated,
  onBookmarksChanged,
}: {
  endpoint: CoreEndpoint;
  bridge?: DesktopBridge;
  courseId: string;
  lecture: Lecture | null;
  shortcutEvent?: { action: string; seq: number } | null;
  onElapsedChange: (ms: number) => void;
  onLectureUpdated: () => void;
  onBookmarksChanged?: () => void;
}) {
  const [mode, setMode] = useState<AudioInputMode>('mic');
  const [audioSources, setAudioSources] = useState<AudioSourceItem[]>([]);
  const [selectedSourceId, setSelectedSourceId] = useState('');
  const [recording, setRecording] = useState(false);
  const [elapsedMs, setElapsedMs] = useState(0);
  const [level, setLevel] = useState(0);
  const [translateOn, setTranslateOn] = useState(true);
  const [asrMode, setAsrMode] = useState('');
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const [segments, setSegments] = useState<TranscriptSegment[]>([]);
  const [chunkCount, setChunkCount] = useState(0);
  const [pendingOffline, setPendingOffline] = useState(0);
  const [glossary, setGlossary] = useState<GlossaryTerm[]>([]);
  const [snapshots, setSnapshots] = useState<SnapshotItem[]>([]);
  const [incomingCatchup, setIncomingCatchup] = useState<CatchupResult | null>(null);
  const [termEn, setTermEn] = useState('');
  const [termZh, setTermZh] = useState('');

  const capturerRef = useRef<LiveAudioCapturer | null>(null);
  const uploadQueueRef = useRef<Promise<void>>(Promise.resolve());
  const clockRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const startedAtRef = useRef<number>(0);
  const baseOffsetRef = useRef<number>(0);

  const refreshTranscripts = useCallback(async (lectureId: string) => {
    try {
      const data = await fetchLectureTranscripts(endpoint, lectureId);
      setSegments(data.segments);
      setChunkCount(data.chunks.length);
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
      setElapsedMs(lecture.duration_ms);
      onElapsedChange(lecture.duration_ms);
      void refreshTranscripts(lecture.id);
      void listLectureSnapshots(endpoint, lecture.id).then(setSnapshots).catch(() => setSnapshots([]));
    } else {
      setSegments([]);
      setSnapshots([]);
      setChunkCount(0);
      setPendingOffline(0);
      setElapsedMs(0);
      onElapsedChange(0);
    }
  }, [endpoint, lecture, onElapsedChange, refreshTranscripts]);

  useEffect(() => { void refreshGlossary(courseId); }, [courseId, refreshGlossary]);

  useEffect(() => {
    if ((mode === 'system' || mode === 'mixed') && bridge?.listAudioSources) {
      void bridge.listAudioSources().then(setAudioSources).catch(() => setAudioSources([]));
    }
  }, [mode, bridge]);

  useEffect(() => {
    if (!lecture) return;
    return subscribeLiveEvents(endpoint, ev => {
      if (ev.type === 'segment') {
        const seg = ev.data as TranscriptSegment;
        if (seg.lecture_id !== lecture.id) return;
        setSegments(prev => {
          const idx = prev.findIndex(s => s.id === seg.id);
          if (idx >= 0) {
            const copy = [...prev];
            copy[idx] = seg;
            return copy;
          }
          return [...prev, seg];
        });
      } else if (ev.type === 'catchup') {
        const res = ev.data as CatchupResult;
        if (res.lecture_id === lecture.id) {
          setIncomingCatchup(res);
        }
      }
    });
  }, [endpoint, lecture]);

  useEffect(() => {
    return () => {
      if (clockRef.current) clearInterval(clockRef.current);
      void capturerRef.current?.stop();
    };
  }, []);

  function enqueueChunkUpload(lectureId: string, chunk: CapturedAudioChunk) {
    uploadQueueRef.current = uploadQueueRef.current.then(async () => {
      try {
        const res = await uploadAudioChunk(endpoint, lectureId, { ...chunk, translate: translateOn });
        setAsrMode(res.asr_mode);
        setChunkCount(prev => prev + 1);
        if (res.asr_mode === 'offline_queued') {
          setPendingOffline(prev => prev + 1);
        }
        if (res.fallback_notice) setNotice(res.fallback_notice);
      } catch (err) {
        setNotice(err instanceof Error ? `分片上传异常：${err.message}` : '分片上传暂遇波动，请稍后补转写。');
      }
    });
  }

  async function handleStartRecording() {
    if (!lecture || recording) return;
    setError(null);
    setNotice(null);
    try {
      if ((mode === 'system' || mode === 'mixed') && bridge?.selectAudioSource) {
        await bridge.selectAudioSource(selectedSourceId || null);
      }
      await startLiveLecture(endpoint, lecture.id);
      const capturer = new LiveAudioCapturer();
      capturerRef.current = capturer;
      baseOffsetRef.current = lecture.duration_ms;
      startedAtRef.current = Date.now();

      await capturer.start({
        mode,
        chunkMs: 5000,
        initialOffsetMs: lecture.duration_ms,
        initialSeqIndex: chunkCount,
        onLevel: setLevel,
        onChunk: chunk => enqueueChunkUpload(lecture.id, chunk),
      });
      setRecording(true);
      clockRef.current = setInterval(() => {
        const cur = baseOffsetRef.current + (Date.now() - startedAtRef.current);
        setElapsedMs(cur);
        onElapsedChange(cur);
      }, 500);
      onLectureUpdated();
    } catch (err) {
      setError(err instanceof Error ? err.message : '启动录音失败，请检查麦克风或系统音频权限。');
    }
  }

  async function handleStopRecording() {
    if (!lecture || !recording) return;
    if (clockRef.current) {
      clearInterval(clockRef.current);
      clockRef.current = null;
    }
    setRecording(false);
    setLevel(0);
    const totalMs = (await capturerRef.current?.stop(chunk => enqueueChunkUpload(lecture.id, chunk))) ?? elapsedMs;
    setElapsedMs(totalMs);
    onElapsedChange(totalMs);
    await uploadQueueRef.current;
    await stopLiveLecture(endpoint, lecture.id, totalMs).catch(() => undefined);
    await refreshTranscripts(lecture.id);
    onLectureUpdated();
  }

  async function handleImportVtt(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !lecture) return;
    setBusy(true);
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
      setBusy(false);
    }
  }

  async function handleImportAudio(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !lecture) return;
    setBusy(true);
    setError(null);
    try {
      const res = await importAudioFile(endpoint, lecture.id, file, translateOn);
      setAsrMode(res.asr_mode);
      setNotice(res.fallback_notice || `音频导入并转写完成（模式：${res.asr_mode}）。`);
      await refreshTranscripts(lecture.id);
      onLectureUpdated();
    } catch (err) {
      setError(err instanceof Error ? err.message : '导入音频失败');
    } finally {
      setBusy(false);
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
      await upsertGlossary(endpoint, courseId, { term_en: termEn, term_zh: termZh });
      setTermEn('');
      setTermZh('');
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
    if (shortcutEvent?.action === 'snapshot:capture') {
      void handleCaptureScreen();
    }
  }, [shortcutEvent, handleCaptureScreen]);

  if (!lecture) {
    return (
      <section className="card" aria-label="实时课堂转写工作台">
        <h2>课堂实时录制与双语字幕</h2>
        <p className="hint">请先在上方选择或新建一节课时，即可开始 5 秒防丢分片录音、系统内录，或导入 Panopto/Zoom `.vtt/.srt` 字幕。</p>
      </section>
    );
  }

  const modeBadge =
    asrMode === 'cloud' ? '🟢 云端 ASR' :
    asrMode === 'local_whisper' ? '🔵 本地 Whisper' :
    asrMode === 'offline_queued' || pendingOffline > 0 ? '🟡 离线保险箱' : '⚪ 待机';

  return (
    <section className="card live-panel" aria-label="实时课堂转写工作台">
      <div className="section-row">
        <div>
          <h2>课堂实时录制与双语字幕 · {lecture.title}</h2>
          <p className="hint">每 5 秒先写入本地音频保险箱再转写，断网或闪退零丢失 · 时长 <code>{formatClock(elapsedMs)}</code> · {modeBadge}</p>
        </div>
        <div className="live-controls">
          <select aria-label="音频输入模式" value={mode} onChange={e => setMode(e.target.value as AudioInputMode)} disabled={recording}>
            <option value="mic">🎤 麦克风</option>
            <option value="system">🖥️ 系统内录（网课/Zoom）</option>
            <option value="mixed">🎛️ 麦克风 + 系统内录</option>
          </select>
          {(mode === 'system' || mode === 'mixed') && audioSources.length > 0 ? (
            <select aria-label="系统音频源" value={selectedSourceId} onChange={e => setSelectedSourceId(e.target.value)} disabled={recording}>
              <option value="">默认主屏幕系统音频</option>
              {audioSources.map(s => <option key={s.id} value={s.id}>{s.name}</option>)}
            </select>
          ) : null}
          <label className="inline-check">
            <input type="checkbox" checked={translateOn} onChange={e => setTranslateOn(e.target.checked)} />
            实时中文意译
          </label>
          {!recording ? (
            <button type="button" className="btn primary" onClick={() => void handleStartRecording()}>🎙️ 开始上课录制</button>
          ) : (
            <button type="button" className="btn danger" onClick={() => void handleStopRecording()}>⏹ 结束录制</button>
          )}
        </div>
      </div>

      {recording ? (
        <div className="meter-wrap" aria-label="实时音量指示">
          <div className="meter-fill" style={{ width: `${Math.max(4, Math.round(level * 100))}%` }} />
        </div>
      ) : null}

      <div className="import-bar">
        <label className="btn secondary small file-btn">
          导入 .vtt / .srt 字幕
          <input type="file" accept=".vtt,.srt,text/vtt,text/plain" onChange={e => void handleImportVtt(e)} disabled={busy || recording} />
        </label>
        <label className="btn secondary small file-btn">
          导入录音文件 (.wav/.mp3/.m4a)
          <input type="file" accept=".wav,.mp3,.m4a,.webm,.ogg,.flac,audio/*" onChange={e => void handleImportAudio(e)} disabled={busy || recording} />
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
          <button type="button" className="btn primary small" disabled={busy || recording} onClick={() => void handleReprocessOffline()}>
            一键补转写离线分片 ({pendingOffline})
          </button>
        ) : null}
      </div>

      {error ? <p role="alert" className="banner error">{error}</p> : null}
      {notice ? <p role="status" className="banner warn">{notice}</p> : null}

      <form className="glossary-bar" onSubmit={e => void handleAddGlossary(e)}>
        <span className="hint">课程热词（提升 ASR 与翻译命中率）：</span>
        <input placeholder="英文术语（如 Eigenvalue）" value={termEn} onChange={e => setTermEn(e.target.value)} aria-label="英文术语" />
        <input placeholder="中文释义（可选，如 特征值）" value={termZh} onChange={e => setTermZh(e.target.value)} aria-label="中文释义" />
        <button type="submit" className="btn secondary small" disabled={!termEn.trim()}>+ 加入热词</button>
        {glossary.length > 0 ? (
          <div className="glossary-pills">
            {glossary.slice(0, 12).map(g => (
              <span key={g.id} className="pill">{g.term_en}{g.term_zh ? ` · ${g.term_zh}` : ''}</span>
            ))}
          </div>
        ) : null}
      </form>

      <TranscriptStream endpoint={endpoint} lectureId={lecture.id} segments={segments} />

      {snapshots.length > 0 ? (
        <div className="intel-box" aria-label="黑板截屏时间轴快照">
          <h3>📷 黑板/公式截屏快照（{snapshots.length}）</h3>
          <ul className="item-list">
            {snapshots.map(snap => (
              <li key={snap.id} className="item outline-item">
                <div className="bm-body">
                  <span><code className="time-pill">{formatClock(snap.timestamp_ms)}</code> <strong>解析来源：{snap.parse_source}</strong></span>
                  <pre className="slide-pre">{snap.ocr_markdown || '（已保存原图至本地，配置 Qwen 视觉 Key 或本地 RapidOCR 可自动提取公式与板书文字）'}</pre>
                </div>
              </li>
            ))}
          </ul>
        </div>
      ) : null}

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
