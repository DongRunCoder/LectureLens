import { Lock, LockOpen, SlidersHorizontal, Sparkles, X } from 'lucide-react';
import { StrictMode, useCallback, useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { streamLectureCatchup } from './services/streamingApi';
import { createBookmark, type Bookmark, type BookmarkTag } from './shared/api';
import { getDesktopBridge, type CoreEndpoint, type DesktopBridge, type OverlayPreferences } from './shared/desktop';
import { requestActiveLiveCatchup, requestLectureCatchup, type CatchupResult } from './shared/intelApi';
import { BOOKMARK_TAG_LABELS, labelOf, REASON_LABELS } from './shared/labels';
import { durableASRDraft, type LiveASRDraft, type LiveSessionState, type TranscriptSegment } from './shared/liveApi';
import { subscribeLiveEvents } from './shared/sse';
import './styles.css';

interface TranslationState {
  sentenceId: string;
  startMs: number;
  zh: string;
  latencyMs?: number;
}

function formatClock(ms: number): string {
  const sec = Math.max(0, Math.floor(ms / 1000));
  return `${String(Math.floor(sec / 60)).padStart(2, '0')}:${String(sec % 60).padStart(2, '0')}`;
}

export function FloatingOverlay({ bridge = getDesktopBridge() }: { bridge?: DesktopBridge }) {
  const [endpoint, setEndpoint] = useState<CoreEndpoint | null>(null);
  const [session, setSession] = useState<LiveSessionState | null>(null);
  const [prevSeg, setPrevSeg] = useState<TranscriptSegment | null>(null);
  const [latestSeg, setLatestSeg] = useState<TranscriptSegment | null>(null);
  const [latestDraft, setLatestDraft] = useState<LiveASRDraft | null>(null);
  const [liveTrans, setLiveTrans] = useState<TranslationState | null>(null);
  const [catchup, setCatchup] = useState<CatchupResult | null>(null);
  const [catchupStreamText, setCatchupStreamText] = useState('');
  const [loadingCatchup, setLoadingCatchup] = useState(false);
  const [toast, setToast] = useState('');
  const [prefsOpen, setPrefsOpen] = useState(false);
  const [prefs, setPrefs] = useState<OverlayPreferences>({ opacity: 0.92, fontSize: 'md', clickThrough: false });

  const containerRef = useRef<HTMLDivElement | null>(null);
  const lectureIdRef = useRef('');
  const catchupRequest = useRef(0);

  useEffect(() => {
    let active = true;
    void bridge?.getOverlayPreferences?.().then(p => {
      if (active && p) setPrefs(p);
    }).catch(() => undefined);
    const unsub = bridge?.onOverlayPreferencesChange?.(p => {
      if (active) setPrefs(p);
    });
    return () => {
      active = false;
      unsub?.();
    };
  }, [bridge]);

  // AUD-23 & F7: Report desired content height so main process expands overlay upward cleanly
  useEffect(() => {
    const el = containerRef.current;
    if (!el || !bridge?.setOverlayContentHeight) return;
    const report = () => {
      const measured = Math.ceil(el.scrollHeight);
      if (measured > 0) void bridge.setOverlayContentHeight?.(measured).catch(() => undefined);
    };
    report();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(report);
    observer.observe(el);
    return () => observer.disconnect();
  }, [bridge, catchup, catchupStreamText, prefs.fontSize, prefsOpen, prevSeg, latestSeg, latestDraft]);

  const updatePrefs = useCallback((patch: Partial<OverlayPreferences>) => {
    setPrefs(prev => ({ ...prev, ...patch }));
    void bridge?.setOverlayPreferences?.(patch).then(saved => {
      if (saved) setPrefs(saved);
    }).catch(() => undefined);
  }, [bridge]);

  const loadCatchup = useCallback(async (ep: CoreEndpoint) => {
    const lectureId = lectureIdRef.current;
    const request = ++catchupRequest.current;
    setLoadingCatchup(true);
    setCatchupStreamText('');
    try {
      let result: CatchupResult;
      if (lectureId) {
        try {
          result = await streamLectureCatchup(ep, lectureId, 3, {
            onContentDelta: (delta, meta) => {
              if (catchupRequest.current !== request) return;
              setCatchupStreamText(prev => (meta.replace ? delta : prev + delta));
            },
          });
        } catch {
          result = await requestLectureCatchup(ep, lectureId, 3);
        }
      } else {
        result = await requestActiveLiveCatchup(ep, 3);
      }
      if (catchupRequest.current === request && result.lecture_id === lectureIdRef.current) {
        setCatchup(result);
        setCatchupStreamText('');
      }
    } catch {
      if (catchupRequest.current === request) setToast('当前无活跃课时，请先在主窗口选择课时');
    } finally {
      if (catchupRequest.current === request) setLoadingCatchup(false);
    }
  }, []);

  useEffect(() => {
    if (!bridge) return;
    let active = true;
    let unsubSse: (() => void) | undefined;
    let currentEp: CoreEndpoint | null = null;
    let signaled = false;

    const connect = (ep: CoreEndpoint | null) => {
      if (!active) return;
      unsubSse?.();
      currentEp = ep;
      setEndpoint(ep);
      lectureIdRef.current = '';
      catchupRequest.current++;
      setSession(null);
      setPrevSeg(null);
      setLatestSeg(null);
      setLatestDraft(null);
      setLiveTrans(null);
      setCatchup(null);
      setCatchupStreamText('');
      setLoadingCatchup(false);
      setToast(ep ? '' : '正在重新连接 Go Core…');
      if (!ep) return;

      unsubSse = subscribeLiveEvents(ep, ev => {
        if (!active || currentEp !== ep) return;
        if (ev.type === 'session') {
          const st = ev.data as LiveSessionState;
          const lectureId = st.lecture_id ?? '';
          if (lectureId !== lectureIdRef.current) {
            lectureIdRef.current = lectureId;
            catchupRequest.current += 1;
            setPrevSeg(null);
            setLatestSeg(null);
            setLatestDraft(null);
            setLiveTrans(null);
            setCatchup(null);
            setCatchupStreamText('');
            setLoadingCatchup(false);
            setToast('');
          }
          setSession(st);
        } else if (ev.type === 'segment') {
          const segment = ev.data as TranscriptSegment;
          if (lectureIdRef.current && segment.lecture_id === lectureIdRef.current) {
            setLatestDraft(previous => (previous && durableASRDraft(previous, segment) ? null : previous));
            setLiveTrans(previous => (previous && previous.sentenceId === segment.id ? null : previous));
            setLatestSeg(previous => {
              if (previous && (previous.start_ms > segment.start_ms ||
                (previous.start_ms === segment.start_ms && previous.seq_index > segment.seq_index))) {
                return previous;
              }
              if (previous && previous.id !== segment.id) setPrevSeg(previous);
              return segment;
            });
          }
        } else if (ev.type === 'asr_draft' || ev.type === 'asr_final_preview') {
          const draft = ev.data as LiveASRDraft & { latency_ms?: number };
          if (lectureIdRef.current && draft.lecture_id === lectureIdRef.current) {
            setLatestDraft(previous => {
              if (draft.cleared) return previous?.final ? previous : null;
              if (draft.text && (!previous || previous.sentence_id === draft.sentence_id || previous.start_ms <= draft.start_ms)) {
                return draft;
              }
              return previous;
            });
          }
        } else if (ev.type === 'asr_translation_delta') {
          const d = ev.data as { lecture_id: string; sentence_id: string; start_ms?: number; delta?: string; text?: string; latency_ms?: number };
          if (lectureIdRef.current && d.lecture_id === lectureIdRef.current) {
            const incomingStart = d.start_ms ?? 0;
            setLiveTrans(prev => {
              // AUD-54: Ignore late translation chunks from an older sentence
              if (prev && prev.sentenceId !== d.sentence_id && incomingStart > 0 && prev.startMs > incomingStart) {
                return prev;
              }
              return {
                sentenceId: d.sentence_id,
                startMs: incomingStart || (prev?.sentenceId === d.sentence_id ? prev.startMs : 0),
                zh: prev && prev.sentenceId === d.sentence_id ? prev.zh + (d.delta ?? '') : (d.text ?? d.delta ?? ''),
                latencyMs: d.latency_ms ?? (prev?.sentenceId === d.sentence_id ? prev.latencyMs : undefined),
              };
            });
          }
        } else if (ev.type === 'asr_translation_final') {
          const d = ev.data as { lecture_id: string; sentence_id: string; start_ms?: number; zh_translation?: string; text?: string; latency_ms?: number };
          if (lectureIdRef.current && d.lecture_id === lectureIdRef.current) {
            const incomingStart = d.start_ms ?? 0;
            setLiveTrans(prev => {
              if (prev && prev.sentenceId !== d.sentence_id && incomingStart > 0 && prev.startMs > incomingStart) {
                return prev;
              }
              return {
                sentenceId: d.sentence_id,
                startMs: incomingStart || (prev?.sentenceId === d.sentence_id ? prev.startMs : 0),
                zh: d.zh_translation ?? d.text ?? '',
                latencyMs: d.latency_ms,
              };
            });
          }
        } else if (ev.type === 'catchup') {
          const result = ev.data as CatchupResult;
          if (lectureIdRef.current && result.lecture_id === lectureIdRef.current) setCatchup(result);
        } else if (ev.type === 'bookmark') {
          const bookmark = ev.data as Bookmark;
          if (lectureIdRef.current && bookmark.lecture_id === lectureIdRef.current) {
            const meta = BOOKMARK_TAG_LABELS[bookmark.tag];
            setToast(`已打点 ${meta ? meta.label : bookmark.tag} @ ${formatClock(bookmark.timestamp_ms)}`);
          }
        }
      });
    };

    const unsubCore = bridge.onCoreConnection?.(ep => { signaled = true; connect(ep); });
    void bridge.getCoreEndpoint().then(ep => { if (!signaled) connect(ep); }).catch(() => undefined);
    const unsubShortcut = bridge.onShortcutAction(action => {
      // The main window owns Alt+M. Its result arrives via the catchup SSE event.
      if (action === 'live:catchup') return;
      setToast(`快捷指令：${action}`);
    });
    return () => {
      active = false;
      catchupRequest.current += 1;
      unsubSse?.();
      unsubCore?.();
      unsubShortcut();
    };
  }, [bridge, loadCatchup]);

  async function quickTag(tag: BookmarkTag) {
    if (!endpoint || !session?.lecture_id) {
      setToast('请先在主窗口开始一节课时录制');
      return;
    }
    try {
      await createBookmark(endpoint, session.lecture_id, { tag, timestamp_ms: session.elapsed_ms, note: '悬浮条一键打点' });
      const meta = BOOKMARK_TAG_LABELS[tag];
      if (session.lecture_id === lectureIdRef.current) {
        setToast(`已标记 ${meta.label} @ ${formatClock(session.elapsed_ms)}`);
      }
    } catch {
      if (session.lecture_id === lectureIdRef.current) setToast('打点失败');
    }
  }

  const dotClass =
    session?.paused ? 'bg-amber-400' :
    session?.asr_mode === 'offline_queued' ? 'bg-amber-400' :
    session?.active ? 'bg-emerald-400 animate-pulse' : 'bg-slate-400';

  const visibleDraft = latestDraft && (!latestSeg ||
    (latestDraft.start_ms >= latestSeg.start_ms && !durableASRDraft(latestDraft, latestSeg))) ? latestDraft : null;

  const currentEn = visibleDraft?.text || latestSeg?.repaired_text || latestSeg?.raw_text || 'Waiting for lecture audio stream...';
  const matchedLiveZh = visibleDraft && liveTrans?.sentenceId === visibleDraft.sentence_id ? liveTrans.zh : '';
  const currentZh = matchedLiveZh || latestSeg?.zh_translation || toast || session?.notice || 'Alt+1 没听懂 · Alt+M 救场回溯 · Ctrl+Shift+U 解锁穿透';

  const historySeg = visibleDraft ? latestSeg : prevSeg;

  const fontClasses = prefs.fontSize === 'sm'
    ? { en: 'text-[12px]', zh: 'text-[13px]', prev: 'text-[11px]' }
    : prefs.fontSize === 'lg'
      ? { en: 'text-[15.5px]', zh: 'text-[17px]', prev: 'text-[12.5px]' }
      : { en: 'text-[13.5px]', zh: 'text-[14.5px]', prev: 'text-[11.5px]' };

  return (
    <div
      ref={containerRef}
      role="region"
      aria-label="实时双语字幕条"
      style={{ backgroundColor: `rgba(15, 20, 30, ${prefs.opacity})` }}
      className="group min-h-full rounded-2xl border border-white/15 px-3.5 py-2.5 text-slate-100 backdrop-blur-2xl shadow-2xl flex flex-col justify-between"
    >
      <div className="ll-drag flex items-center gap-2 text-[11.5px] text-slate-300">
        <span className={`w-2 h-2 rounded-full shrink-0 ${dotClass}`} />
        <strong className="font-semibold text-slate-100 truncate">
          {session?.lecture_title
            ? `${session.lecture_title} · ${formatClock(session.elapsed_ms)}${session.paused ? '（已暂停）' : ''}`
            : 'LectureLens 悬浮字幕'}
        </strong>
        {liveTrans?.latencyMs ? (
          <span className="ll-mono px-1.5 py-0.5 rounded bg-white/10 text-[10px] text-emerald-300 shrink-0">
            {liveTrans.latencyMs}ms
          </span>
        ) : null}

        <div className="ll-no-drag ml-auto flex items-center gap-1">
          {prefs.clickThrough ? (
            <button
              type="button"
              onMouseEnter={() => void bridge?.setOverlayMousePassthrough?.(false)}
              onMouseLeave={() => void bridge?.setOverlayMousePassthrough?.(true)}
              onClick={() => updatePrefs({ clickThrough: false })}
              title="点击或按 Ctrl+Shift+U 解锁悬浮条"
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-amber-500/90 text-slate-950 font-semibold text-[11px] border-0 cursor-pointer"
            >
              <LockOpen className="w-3 h-3" /> 解锁 (Ctrl+Shift+U)
            </button>
          ) : (
            <>
              <button
                type="button"
                onClick={() => setPrefsOpen(v => !v)}
                aria-expanded={prefsOpen}
                aria-label="外观设置"
                title="调整字号与透明度"
                className={`p-1 rounded-md border-0 cursor-pointer ${prefsOpen ? 'bg-blue-500/40 text-white' : 'bg-white/10 hover:bg-white/20 text-slate-200'}`}
              >
                <SlidersHorizontal className="w-3 h-3" />
              </button>
              <button
                type="button"
                onClick={() => updatePrefs({ clickThrough: true })}
                title="锁定点击穿透（按 Ctrl+Shift+U 解锁）"
                className="p-1 rounded-md bg-white/10 hover:bg-white/20 text-slate-200 border-0 cursor-pointer"
              >
                <Lock className="w-3 h-3" />
              </button>
              <button
                type="button"
                disabled={!endpoint || loadingCatchup}
                onClick={() => endpoint && void loadCatchup(endpoint)}
                title="刚才没听懂 (Alt+M)"
                className="p-1 rounded-md bg-blue-500/30 hover:bg-blue-500/50 text-blue-100 border-0 cursor-pointer disabled:opacity-50"
              >
                <Sparkles className="w-3 h-3" />
              </button>
              <button type="button" onClick={() => void quickTag('confused')} title="没听懂 (Alt+1)" className="px-1.5 py-0.5 rounded bg-white/10 hover:bg-white/20 text-slate-100 border-0 cursor-pointer text-[11px]">❓</button>
              <button type="button" onClick={() => void quickTag('important')} title="划重点 (Alt+2)" className="px-1.5 py-0.5 rounded bg-white/10 hover:bg-white/20 text-slate-100 border-0 cursor-pointer text-[11px]">⭐</button>
              <button type="button" onClick={() => void quickTag('ddl')} title="作业/DDL (Alt+3)" className="px-1.5 py-0.5 rounded bg-white/10 hover:bg-white/20 text-slate-100 border-0 cursor-pointer text-[11px]">📝</button>
              <button
                type="button"
                aria-label="收起悬浮条"
                onClick={() => void bridge?.toggleOverlay()}
                className="p-1 rounded-md bg-transparent hover:bg-white/15 text-slate-300 border-0 cursor-pointer"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            </>
          )}
        </div>
      </div>

      {!prefs.clickThrough && prefsOpen ? (
        <div className="ll-no-drag mt-1.5 px-2 py-1 rounded-lg bg-white/10 flex items-center justify-between gap-2 text-[11px]">
          <div className="flex items-center gap-1">
            <span className="text-slate-300">字号</span>
            {(['sm', 'md', 'lg'] as const).map(sz => (
              <button
                key={sz}
                type="button"
                onClick={() => updatePrefs({ fontSize: sz })}
                className={`px-1.5 py-0.5 text-[10.5px] rounded border-0 cursor-pointer ${
                  prefs.fontSize === sz ? 'bg-blue-500 text-white' : 'bg-transparent text-slate-300 hover:text-white'
                }`}
              >
                {sz === 'sm' ? '小' : sz === 'md' ? '中' : '大'}
              </button>
            ))}
          </div>
          <label className="flex items-center gap-1.5 text-slate-300">
            <span>透明度</span>
            <input
              type="range"
              aria-label="悬浮条透明度"
              min={45}
              max={100}
              value={Math.round(prefs.opacity * 100)}
              onChange={e => updatePrefs({ opacity: Number(e.target.value) / 100 })}
              className="w-20 accent-blue-400 cursor-pointer"
            />
          </label>
        </div>
      ) : null}

      <div className="space-y-1 my-1.5 min-h-0">
        {historySeg ? (
          <p className={`m-0 truncate text-slate-400/85 ${fontClasses.prev}`}>
            {historySeg.repaired_text || historySeg.raw_text}
            {historySeg.zh_translation ? ` · ${historySeg.zh_translation}` : ''}
          </p>
        ) : null}
        <p className={`m-0 leading-snug text-slate-200 line-clamp-2 ${fontClasses.en} ${visibleDraft && !visibleDraft.final ? 'italic text-blue-100/90' : ''}`}>
          {currentEn}
        </p>
        <p className={`m-0 leading-snug font-semibold text-white line-clamp-2 ${fontClasses.zh}`}>
          {currentZh}
        </p>
      </div>

      {catchup || catchupStreamText ? (
        <div role="status" aria-label="悬浮条救场回溯" className="ll-no-drag mt-1 pt-1.5 border-t border-white/15 text-[12px]">
          <div className="flex items-center justify-between text-blue-300 text-[11px] font-semibold">
            <span>
              ⚡ 最近 {catchup?.window_minutes ?? 3} 分钟救场
              {catchup?.degraded ? ` · ${labelOf(REASON_LABELS, catchup.degraded_reason, '本地降级')}` : ''}
            </span>
            <button type="button" aria-label="关闭悬浮救场卡" onClick={() => { setCatchup(null); setCatchupStreamText(''); }} className="bg-transparent border-0 text-slate-300 cursor-pointer">×</button>
          </div>
          <p className="m-0 mt-0.5 text-slate-100">{catchup?.summary_zh || catchupStreamText}</p>
        </div>
      ) : null}
    </div>
  );
}

const rootEl = document.getElementById('root');
if (rootEl) {
  createRoot(rootEl).render(
    <StrictMode>
      <FloatingOverlay />
    </StrictMode>,
  );
}
