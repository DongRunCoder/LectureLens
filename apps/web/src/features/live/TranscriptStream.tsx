import { ArrowDownToLine, Volume2 } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import { durableASRDraft, type LiveASRDraft, type TranscriptSegment } from '../../shared/liveApi';
import { Button, EmptyState } from '../../ui/primitives';
import { playFromSentence, useSentenceReplay } from './useSentenceReplay';

export interface LiveDraftTranslation {
  zh: string;
  startMs?: number;
  latencyMs?: number;
}

type StreamEntry =
  | { kind: 'segment'; key: string; startMs: number; seg: TranscriptSegment }
  | { kind: 'draft'; key: string; startMs: number; draft: LiveASRDraft };

const VIRTUALIZE_THRESHOLD = 80;
const ESTIMATED_ROW_PX = 92;
const OVERSCAN = 12;

export function TranscriptStream({
  endpoint,
  lectureId,
  segments,
  asrDrafts = [],
  liveTranslations = {},
}: {
  endpoint: CoreEndpoint;
  lectureId: string;
  segments: TranscriptSegment[];
  asrDrafts?: LiveASRDraft[];
  liveTranslations?: Record<string, LiveDraftTranslation>;
}) {
  const { source, error: playError, playSentence } = useSentenceReplay(endpoint, lectureId);
  const [rate, setRate] = useState<number>(1);
  const [autoFollow, setAutoFollow] = useState(true);
  const [scrollTop, setScrollTop] = useState(0);
  const [viewportHeight, setViewportHeight] = useState(520);
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);

  const visibleDrafts = useMemo(
    () =>
      asrDrafts.filter(
        draft => draft.lecture_id === lectureId && !segments.some(segment => durableASRDraft(draft, segment)),
      ),
    [asrDrafts, lectureId, segments],
  );

  const entries = useMemo<StreamEntry[]>(() => {
    const list: StreamEntry[] = segments.map(seg => ({
      kind: 'segment',
      key: seg.id,
      startMs: seg.start_ms,
      seg,
    }));
    for (const draft of visibleDrafts) {
      list.push({
        kind: 'draft',
        key: `draft:${draft.sentence_id}`,
        startMs: draft.start_ms,
        draft,
      });
    }
    return list;
  }, [segments, visibleDrafts]);

  useEffect(() => {
    if (audioRef.current) {
      audioRef.current.playbackRate = rate;
    }
  }, [rate, source]);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const obs = new ResizeObserver(() => {
      if (el.clientHeight > 0) setViewportHeight(el.clientHeight);
    });
    obs.observe(el);
    return () => obs.disconnect();
  }, []);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el || !autoFollow) return;
    el.scrollTop = el.scrollHeight;
  }, [entries.length, autoFollow]);

  function handleScroll(e: React.UIEvent<HTMLDivElement>) {
    const el = e.currentTarget;
    setScrollTop(el.scrollTop);
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 64;
    if (nearBottom !== autoFollow) setAutoFollow(nearBottom);
  }

  const shouldVirtualize = entries.length > VIRTUALIZE_THRESHOLD;
  const startIndex = shouldVirtualize
    ? Math.max(0, Math.floor(scrollTop / ESTIMATED_ROW_PX) - OVERSCAN)
    : 0;
  const visibleCount = shouldVirtualize
    ? Math.ceil(viewportHeight / ESTIMATED_ROW_PX) + OVERSCAN * 2
    : entries.length;
  const endIndex = Math.min(entries.length, startIndex + visibleCount);
  const topSpacer = shouldVirtualize ? startIndex * ESTIMATED_ROW_PX : 0;
  const bottomSpacer = shouldVirtualize ? Math.max(0, (entries.length - endIndex) * ESTIMATED_ROW_PX) : 0;
  const rendered = entries.slice(startIndex, endIndex);

  return (
    <div className="transcript-box min-h-0 flex-1 flex flex-col">
      {source ? (
        <div className="audio-player-bar shrink-0" role="region" aria-label="原声回听播放器">
          <audio ref={audioRef} src={source.url} controls onLoadedMetadata={e => playFromSentence(e.currentTarget, source.offset, rate)} />
          <div className="speed-group" aria-label="回放倍速">
            {[0.75, 1, 1.25].map(v => (
              <button
                key={v}
                type="button"
                className={rate === v ? 'btn primary small' : 'btn secondary small'}
                onClick={() => setRate(v)}
              >
                {v}x
              </button>
            ))}
          </div>
        </div>
      ) : null}
      {playError ? <p role="alert" className="banner error shrink-0">{playError}</p> : null}

      <div className="relative flex-1 min-h-0 flex flex-col">
        <div
          ref={scrollRef}
          onScroll={handleScroll}
          className="transcript-list ll-scrollbar flex-1 min-h-0 pr-1"
          aria-label="实时双语课堂字幕"
        >
          {entries.length === 0 ? (
            <EmptyState
              icon={<Volume2 className="w-7 h-7" />}
              title="暂无课堂转写字幕"
              description="点击上方「开始上课录制」开启实时双语字幕，或在「更多工具」中导入 Panopto / Zoom 导出的 .vtt / .srt 字幕与音视频文件。"
            />
          ) : (
            <>
              {topSpacer > 0 ? <div style={{ height: topSpacer }} aria-hidden="true" /> : null}
              {rendered.map(entry => {
                if (entry.kind === 'segment') {
                  const seg = entry.seg;
                  return (
                    <article key={entry.key} className="transcript-row">
                      <div className="transcript-meta">
                        <code className="time-pill ll-mono">{formatClock(seg.start_ms)}</code>
                        {seg.chunk_id ? (
                          <button
                            type="button"
                            className={source?.chunkId === seg.chunk_id ? 'btn primary small' : 'btn secondary small'}
                            onClick={() => void playSentence(seg.chunk_id!, seg.start_ms)}
                          >
                            ▶ 听原声
                          </button>
                        ) : null}
                      </div>
                      <div className="transcript-text">
                        <p className="seg-en">{seg.repaired_text || seg.raw_text}</p>
                        {seg.zh_translation ? (
                          <p className="seg-zh">{seg.zh_translation}</p>
                        ) : (
                          <p className="seg-zh muted">（等待中文意译或未配置云端翻译密钥）</p>
                        )}
                      </div>
                    </article>
                  );
                }

                const draft = entry.draft;
                const liveZh = liveTranslations[draft.sentence_id];
                return (
                  <article
                    key={entry.key}
                    className="transcript-row"
                    data-asr-state={draft.final ? 'final' : 'partial'}
                    data-asr-sentence-id={draft.sentence_id}
                    data-start-ms={draft.start_ms}
                    data-end-ms={draft.end_ms}
                  >
                    <div className="transcript-meta">
                      <code className="time-pill ll-mono">{formatClock(draft.start_ms)}</code>
                      <span className="text-[11px] text-[var(--ll-muted)]">{draft.final ? '已定稿' : '识别中…'}</span>
                      {liveZh?.latencyMs ? <code className="time-pill ll-mono">{liveZh.latencyMs}ms</code> : null}
                    </div>
                    <div className="transcript-text">
                      <p className={`seg-en ${draft.final ? '' : 'italic opacity-90'}`}>{draft.text}</p>
                      {liveZh?.zh ? <p className="seg-zh">{liveZh.zh}</p> : null}
                    </div>
                  </article>
                );
              })}
              {bottomSpacer > 0 ? <div style={{ height: bottomSpacer }} aria-hidden="true" /> : null}
            </>
          )}
        </div>

        {!autoFollow && entries.length > 8 ? (
          <div className="absolute bottom-2 right-3">
            <Button
              size="xs"
              variant="primary"
              onClick={() => {
                setAutoFollow(true);
                if (scrollRef.current) scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
              }}
            >
              <ArrowDownToLine className="w-3.5 h-3.5" /> 回到底部最新字幕
            </Button>
          </div>
        ) : null}
      </div>
    </div>
  );
}
