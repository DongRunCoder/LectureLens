import { StrictMode, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { createBookmark, type BookmarkTag } from './shared/api';
import { getDesktopBridge, type CoreEndpoint, type DesktopBridge } from './shared/desktop';
import { requestActiveLiveCatchup, requestLectureCatchup, type CatchupResult } from './shared/intelApi';
import type { LiveSessionState, TranscriptSegment } from './shared/liveApi';
import { subscribeLiveEvents } from './shared/sse';
import './styles.css';

function formatClock(ms: number): string {
  const sec = Math.max(0, Math.floor(ms / 1000));
  return `${String(Math.floor(sec / 60)).padStart(2, '0')}:${String(sec % 60).padStart(2, '0')}`;
}

export function FloatingOverlay({ bridge = getDesktopBridge() }: { bridge?: DesktopBridge }) {
  const [endpoint, setEndpoint] = useState<CoreEndpoint | null>(null);
  const [session, setSession] = useState<LiveSessionState | null>(null);
  const [latestSeg, setLatestSeg] = useState<TranscriptSegment | null>(null);
  const [catchup, setCatchup] = useState<CatchupResult | null>(null);
  const [loadingCatchup, setLoadingCatchup] = useState(false);
  const [toast, setToast] = useState<string>('');

  useEffect(() => {
    if (!bridge) return;
    let active = true;
    let unsubSse: (() => void) | undefined;
    let currentEp: CoreEndpoint | null = null;
    let activeLectureId = '';

    void bridge.getCoreEndpoint().then(ep => {
      if (!active) return;
      currentEp = ep;
      setEndpoint(ep);
      unsubSse = subscribeLiveEvents(ep, ev => {
        if (ev.type === 'session') {
          const st = ev.data as LiveSessionState;
          activeLectureId = st.lecture_id ?? '';
          setSession(st);
        } else if (ev.type === 'segment') {
          setLatestSeg(ev.data as TranscriptSegment);
        } else if (ev.type === 'catchup') {
          setCatchup(ev.data as CatchupResult);
        } else if (ev.type === 'bookmark') {
          const bm = ev.data as { tag?: string; timestamp_ms?: number };
          setToast(`已打点 ${bm.tag ?? ''} @ ${formatClock(bm.timestamp_ms ?? 0)}`);
        }
      });
    }).catch(() => undefined);

    const unsubShortcut = bridge.onShortcutAction(action => {
      if (action === 'live:catchup' && currentEp) {
        setLoadingCatchup(true);
        const call = activeLectureId
          ? requestLectureCatchup(currentEp, activeLectureId, 3)
          : requestActiveLiveCatchup(currentEp, 3);
        void call
          .then(res => setCatchup(res))
          .catch(() => setToast('请先在主窗口开始一节课时再使用 Alt+M 回溯'))
          .finally(() => setLoadingCatchup(false));
        return;
      }
      setToast(`快捷指令：${action}`);
    });

    return () => {
      active = false;
      unsubSse?.();
      unsubShortcut();
    };
  }, [bridge]);

  async function quickTag(tag: BookmarkTag) {
    if (!endpoint || !session?.lecture_id) {
      setToast('请先在主窗口开始一节课时录制');
      return;
    }
    try {
      await createBookmark(endpoint, session.lecture_id, {
        tag,
        timestamp_ms: session.elapsed_ms,
        note: '悬浮条一键打点',
      });
      setToast(`已标记 ${tag} @ ${formatClock(session.elapsed_ms)}`);
    } catch {
      setToast('打点失败');
    }
  }

  async function handleCatchupClick() {
    if (!endpoint) return;
    setLoadingCatchup(true);
    try {
      const res = session?.lecture_id
        ? await requestLectureCatchup(endpoint, session.lecture_id, 3)
        : await requestActiveLiveCatchup(endpoint, 3);
      setCatchup(res);
    } catch {
      setToast('当前无活跃课时，请先在主窗口选择课时');
    } finally {
      setLoadingCatchup(false);
    }
  }

  const dotClass =
    session?.asr_mode === 'offline_queued' ? 'overlay-dot warn' :
    session?.active ? 'overlay-dot' : 'overlay-dot idle';

  const enLine = latestSeg?.repaired_text || latestSeg?.raw_text || 'Waiting for lecture audio stream...';
  const zhLine =
    latestSeg?.zh_translation ||
    toast ||
    session?.notice ||
    '悬浮字幕条已连接 · Alt+1 没听懂 · Alt+M 刚才没听懂回溯';

  return (
    <div className="overlay-bar" role="region" aria-label="实时双语字幕条">
      <div className="overlay-drag">
        <span className={dotClass} />
        <strong>{session?.lecture_title ? `${session.lecture_title} · ${formatClock(session.elapsed_ms)}` : 'LectureLens 悬浮字幕'}</strong>
        <div className="overlay-actions">
          <button
            type="button"
            className="overlay-tag"
            disabled={loadingCatchup}
            onClick={() => void handleCatchupClick()}
            title="刚才没听懂 (Alt+M)"
          >
            {loadingCatchup ? '…' : '⚡'}
          </button>
          <button type="button" className="overlay-tag" onClick={() => void quickTag('confused')} title="没听懂 (Alt+1)">❓</button>
          <button type="button" className="overlay-tag" onClick={() => void quickTag('important')} title="划重点 (Alt+2)">⭐</button>
          <button type="button" className="overlay-tag" onClick={() => void quickTag('ddl')} title="作业/DDL (Alt+3)">📝</button>
          <button
            type="button"
            className="overlay-close"
            onClick={() => void bridge?.toggleOverlay()}
            aria-label="收起悬浮条"
          >
            ×
          </button>
        </div>
      </div>
      <p className="overlay-en">{enLine}</p>
      <p className="overlay-zh">{zhLine}</p>

      {catchup ? (
        <div className="overlay-catchup" role="status" aria-label="悬浮条救场回溯">
          <div className="overlay-catchup-head">
            <span>⚡ 最近 {catchup.window_minutes} 分钟救场</span>
            <button type="button" className="overlay-close" aria-label="关闭悬浮救场卡" onClick={() => setCatchup(null)}>×</button>
          </div>
          <p className="overlay-catchup-text">{catchup.summary_zh}</p>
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
