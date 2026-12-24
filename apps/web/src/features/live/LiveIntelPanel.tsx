import { useCallback, useEffect, useRef, useState } from 'react';
import { createBookmark, type BookmarkTag } from '../../shared/api';
import type { CoreEndpoint } from '../../shared/desktop';
import {
  fetchLectureIntel,
  requestLectureCatchup,
  type CatchupResult,
  type LiveIntelResult,
  type RadarItem,
} from '../../shared/intelApi';
import { labelOf, REASON_LABELS } from '../../shared/labels';
import { MarkdownMath } from '../../ui/MarkdownMath';
import { Badge } from '../../ui/primitives';

function formatClock(ms: number): string {
  const sec = Math.max(0, Math.floor(ms / 1000));
  return `${String(Math.floor(sec / 60)).padStart(2, '0')}:${String(sec % 60).padStart(2, '0')}`;
}

const RADAR_META: Record<string, { label: string; badge: string; tag: BookmarkTag }> = {
  exam_cue: { label: '口头考点', badge: '🎯 考点', tag: 'important' },
  ddl: { label: '作业/截止', badge: '⏰ DDL', tag: 'ddl' },
  admin: { label: '行政通知', badge: '📢 行政', tag: 'ddl' },
};

export function LiveIntelPanel({
  endpoint,
  lectureId,
  segmentCount,
  shortcutEvent,
  incomingCatchup,
  onBookmarksChanged,
  compact = false,
}: {
  endpoint: CoreEndpoint;
  lectureId: string;
  segmentCount: number;
  shortcutEvent: { action: string; seq: number } | null;
  incomingCatchup: CatchupResult | null;
  onBookmarksChanged: () => void;
  compact?: boolean;
}) {
  const [windowMin, setWindowMin] = useState(3);
  const [catchup, setCatchup] = useState<CatchupResult | null>(null);
  const [intel, setIntel] = useState<LiveIntelResult | null>(null);
  const [loadingCatchup, setLoadingCatchup] = useState(false);
  const [loadingIntel, setLoadingIntel] = useState(false);
  const [savedKeys, setSavedKeys] = useState<Record<string, boolean>>({});
  const [error, setError] = useState<string | null>(null);

  const lastCatchup = useRef<number | undefined>(undefined);
  const intelRequest = useRef(0);

  useEffect(() => {
    setCatchup(null);
    setSavedKeys({});
  }, [lectureId]);

  useEffect(() => {
    if (incomingCatchup && incomingCatchup.lecture_id === lectureId) {
      setCatchup(incomingCatchup);
    }
  }, [incomingCatchup, lectureId]);

  const loadIntel = useCallback(async (useAI: boolean) => {
    const request = ++intelRequest.current;
    setLoadingIntel(true);
    setError(null);
    try {
      const result = await fetchLectureIntel(endpoint, lectureId, useAI);
      if (intelRequest.current === request) setIntel(result);
    } catch (err) {
      if (intelRequest.current !== request) return;
      setError(err instanceof Error ? err.message : '加载大纲与雷达失败');
    } finally {
      if (intelRequest.current === request) setLoadingIntel(false);
    }
  }, [endpoint, lectureId]);

  useEffect(() => {
    void loadIntel(false);
  }, [lectureId, segmentCount, loadIntel]);

  const triggerCatchup = useCallback(async () => {
    setLoadingCatchup(true);
    setError(null);
    try {
      const res = await requestLectureCatchup(endpoint, lectureId, windowMin);
      setCatchup(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : '回溯生成失败');
    } finally {
      setLoadingCatchup(false);
    }
  }, [endpoint, lectureId, windowMin]);

  useEffect(() => {
    if (shortcutEvent?.action === 'live:catchup' && shortcutEvent.seq !== lastCatchup.current) {
      lastCatchup.current = shortcutEvent.seq;
      void triggerCatchup();
    }
  }, [shortcutEvent, triggerCatchup]);

  async function saveRadarToBookmark(item: RadarItem, idx: number) {
    const meta = RADAR_META[item.kind] ?? RADAR_META.admin;
    try {
      await createBookmark(endpoint, lectureId, {
        tag: meta.tag,
        timestamp_ms: item.timestamp_ms,
        note: `${meta.badge} ${item.summary_zh}｜${item.quote_en}`.slice(0, 240),
      });
      setSavedKeys(prev => ({ ...prev, [String(idx)]: true }));
      onBookmarksChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存打点失败');
    }
  }

  return (
    <div className="intel-stack">
      <div className="intel-toolbar">
        <div className="live-controls">
          <select aria-label="回溯时间窗口" value={windowMin} onChange={e => setWindowMin(Number(e.target.value))}>
            <option value={2}>最近 2 分钟</option>
            <option value={3}>最近 3 分钟</option>
            <option value={5}>最近 5 分钟</option>
          </select>
          <button
            type="button"
            className="btn primary small"
            disabled={loadingCatchup}
            onClick={() => void triggerCatchup()}
          >
            {loadingCatchup ? '正在提炼…' : '⚡ 刚才没听懂 (Alt+M)'}
          </button>
          <button
            type="button"
            className="btn secondary small"
            disabled={loadingIntel || segmentCount === 0}
            onClick={() => void loadIntel(true)}
          >
            {loadingIntel ? '分析中…' : '🔄 AI 提炼大纲与雷达'}
          </button>
        </div>
      </div>

      {error ? <p role="alert" className="banner error">{error}</p> : null}

      {intel?.degraded ? (
        <p role="status" className="banner warn">
          大纲与雷达已降级为本地分段：{labelOf(REASON_LABELS, intel.degraded_reason, '云端模型暂不可用')}
        </p>
      ) : null}

      {catchup ? (
        <article className="catchup-card" aria-label="刚才没听懂救场卡">
          <div className="section-row">
            <div className="flex flex-wrap items-center gap-1.5">
              <strong>⚡ 刚才 {catchup.window_minutes} 分钟核心救场（{formatClock(catchup.start_ms)} - {formatClock(catchup.end_ms)}）</strong>
              {catchup.degraded ? (
                <Badge tone="warn">本地降级：{labelOf(REASON_LABELS, catchup.degraded_reason, '未调用云端')}</Badge>
              ) : null}
            </div>
            <button type="button" className="icon-del" aria-label="关闭救场卡" onClick={() => setCatchup(null)}>×</button>
          </div>
          <MarkdownMath content={catchup.summary_zh} className="text-[13px] font-medium" />
          {catchup.key_points.length > 0 ? (
            <ul className="catchup-points">
              {catchup.key_points.map((pt, i) => (
                <li key={i}><MarkdownMath content={pt} className="inline" /></li>
              ))}
            </ul>
          ) : null}
          {catchup.terms.length > 0 ? (
            <div className="glossary-pills">
              {catchup.terms.map((t, i) => <span key={i} className="pill">{t.term_en} · {t.term_zh}</span>)}
            </div>
          ) : null}
          {catchup.suggested_question_en ? (
            <p className="hint">💬 课上可举手追问：<code>{catchup.suggested_question_en}</code></p>
          ) : null}
        </article>
      ) : null}

      <div className={compact ? 'space-y-3' : 'two-col'}>
        <div className="intel-box" aria-label="5 分钟滚动大纲">
          <h3>5 分钟实时滚动大纲 {intel?.generated_with_ai ? '· ✨ AI 提炼' : '· 本地分段'}</h3>
          <ul className="item-list">
            {(intel?.outline ?? []).map((b, i) => (
              <li key={i} className="item outline-item">
                <div className="bm-body">
                  <span><code className="time-pill ll-mono">{formatClock(b.start_ms)}-{formatClock(b.end_ms)}</code> <strong>{b.title_zh}</strong></span>
                  <MarkdownMath content={b.summary_zh} className="text-[12.5px] text-[var(--ll-text-secondary)]" />
                  {b.key_terms && b.key_terms.length > 0 ? (
                    <div className="glossary-pills">
                      {b.key_terms.map((k, j) => <span key={j} className="pill">{k}</span>)}
                    </div>
                  ) : null}
                </div>
              </li>
            ))}
            {(!intel || intel.outline.length === 0) ? <li className="hint">有字幕段落后自动按每 5 分钟切分课堂主题脉络。</li> : null}
          </ul>
        </div>

        <div className="intel-box" aria-label="口头考点与 DDL 雷达">
          <h3>口头考点 & DDL 行政雷达（{intel?.radar.length ?? 0}）</h3>
          <ul className="item-list">
            {(intel?.radar ?? []).map((r, i) => {
              const meta = RADAR_META[r.kind] ?? RADAR_META.admin;
              return (
                <li key={i} className={r.urgency === 'high' ? 'item radar-high' : 'item'}>
                  <div className="bm-body">
                    <span><strong>{meta.badge}</strong> · <code className="time-pill ll-mono">{formatClock(r.timestamp_ms)}</code></span>
                    <p className="bm-note">{r.summary_zh}</p>
                    <small className="hint">“{r.quote_en}”</small>
                  </div>
                  <button
                    type="button"
                    className="btn secondary small"
                    disabled={Boolean(savedKeys[String(i)])}
                    onClick={() => void saveRadarToBookmark(r, i)}
                  >
                    {savedKeys[String(i)] ? '已存打点' : '+ 存为打点'}
                  </button>
                </li>
              );
            })}
            {(!intel || intel.radar.length === 0) ? <li className="hint">教授口头提及 midterm / final / homework due / office hours 时将自动高亮捕获。</li> : null}
          </ul>
        </div>
      </div>
    </div>
  );
}
