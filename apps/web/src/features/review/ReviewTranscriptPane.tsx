import { AlertTriangle, Check, Edit3, RotateCcw, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import {
  editSegment,
  revertSegmentRepair,
  verifySegmentRepair,
  type LectureReviewData,
  type RepairDiffItem,
} from '../../shared/reviewApi';
import { Badge, Button, EmptyState } from '../../ui/primitives';
import { playFromSentence, useSentenceReplay } from '../live/useSentenceReplay';

function parseDiffs(raw?: string): RepairDiffItem[] {
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}

function isSemanticRiskDiff(diff: RepairDiffItem): boolean {
  const r = `${diff.reason} ${diff.from} ${diff.to}`.toLowerCase();
  return /极性|否定|反义|数值|比较|符号|polarity|negat|number|compar|math|sign/.test(r);
}

const VIRTUALIZE_THRESHOLD = 80;
const ESTIMATED_ROW_PX = 128;
const OVERSCAN = 10;

export function ReviewTranscriptPane({
  endpoint,
  lectureId,
  segments,
  selectedPageId,
  onMutated,
}: {
  endpoint: CoreEndpoint;
  lectureId: string;
  segments: LectureReviewData['segments'];
  selectedPageId: string;
  onMutated: () => void;
}) {
  const [showAll, setShowAll] = useState(false);
  const [offSlideOnly, setOffSlideOnly] = useState(false);
  const [decisionError, setDecisionError] = useState<string | null>(null);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editText, setEditText] = useState('');
  const [savingEdit, setSavingEdit] = useState(false);

  const [scrollTop, setScrollTop] = useState(0);
  const [viewportHeight, setViewportHeight] = useState(520);
  const scrollRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    setDecisionError(null);
    setEditingId(null);
  }, [lectureId, endpoint]);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const obs = new ResizeObserver(() => {
      if (el.clientHeight > 0) setViewportHeight(el.clientHeight);
    });
    obs.observe(el);
    return () => obs.disconnect();
  }, []);

  async function handleDecision(
    action: typeof verifySegmentRepair | typeof revertSegmentRepair,
    segmentId: string,
    revision: number,
  ) {
    setDecisionError(null);
    try {
      await action(endpoint, segmentId, revision);
    } catch (err) {
      setDecisionError(err instanceof Error ? err.message : '更新人工复核状态失败');
    } finally {
      onMutated();
    }
  }

  async function handleSaveEdit(segmentId: string, revision: number) {
    if (!editText.trim() || savingEdit) return;
    setSavingEdit(true);
    setDecisionError(null);
    try {
      await editSegment(endpoint, segmentId, revision, editText.trim());
      setEditingId(null);
      setEditText('');
      onMutated();
    } catch (err) {
      setDecisionError(err instanceof Error ? err.message : '保存字幕修改失败（可能发生版本冲突，已刷新）');
      onMutated();
    } finally {
      setSavingEdit(false);
    }
  }

  const { source, error: playErr, playSentence } = useSentenceReplay(endpoint, lectureId);
  const [rate, setRate] = useState(1);
  const audioRef = useRef<HTMLAudioElement | null>(null);

  useEffect(() => {
    if (audioRef.current) {
      audioRef.current.playbackRate = rate;
    }
  }, [rate, source]);

  const offSlideCount = useMemo(() => segments.filter(s => s.off_slide).length, [segments]);

  const visible = useMemo(() => {
    if (offSlideOnly) return segments.filter(s => s.off_slide);
    if (!showAll && selectedPageId) return segments.filter(s => s.slide_page_id === selectedPageId);
    return segments;
  }, [offSlideOnly, showAll, selectedPageId, segments]);

  const shouldVirtualize = visible.length > VIRTUALIZE_THRESHOLD;
  const startIndex = shouldVirtualize
    ? Math.max(0, Math.floor(scrollTop / ESTIMATED_ROW_PX) - OVERSCAN)
    : 0;
  const visibleCount = shouldVirtualize
    ? Math.ceil(viewportHeight / ESTIMATED_ROW_PX) + OVERSCAN * 2
    : visible.length;
  const endIndex = Math.min(visible.length, startIndex + visibleCount);
  const topSpacer = shouldVirtualize ? startIndex * ESTIMATED_ROW_PX : 0;
  const bottomSpacer = shouldVirtualize ? Math.max(0, (visible.length - endIndex) * ESTIMATED_ROW_PX) : 0;
  const rendered = visible.slice(startIndex, endIndex);

  return (
    <section className="ll-pane-scroll min-h-0" aria-label="Diff 精修转写与原声回听">
      <div className="ll-pane-header">
        <h2 className="m-0 text-[14.5px] font-semibold">对齐转写与 Diff 精修</h2>
        <div className="flex flex-wrap items-center gap-2 text-[12px]">
          <label className="inline-check">
            <input
              type="checkbox"
              checked={showAll}
              onChange={e => {
                setShowAll(e.target.checked);
                if (e.target.checked) setOffSlideOnly(false);
              }}
            />
            显示整堂课全部 ({segments.length})
          </label>
          {offSlideCount > 0 ? (
            <label className="inline-check">
              <input
                type="checkbox"
                checked={offSlideOnly}
                onChange={e => {
                  setOffSlideOnly(e.target.checked);
                  if (e.target.checked) setShowAll(false);
                }}
              />
              仅脱稿 ({offSlideCount})
            </label>
          ) : null}
        </div>
      </div>

      <div className="ll-pane-body flex flex-col gap-2.5 overflow-hidden">
        {source ? (
          <div className="audio-player-bar shrink-0" role="region" aria-label="精修原声回听播放器">
            <audio
              ref={audioRef}
              src={source.url}
              controls
              onLoadedMetadata={e => playFromSentence(e.currentTarget, source.offset, rate)}
            />
            <div className="speed-group">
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
        {playErr ? <p role="alert" className="banner error shrink-0">{playErr}</p> : null}
        {decisionError ? <p role="alert" className="banner error shrink-0">{decisionError}</p> : null}

        <div
          ref={scrollRef}
          onScroll={e => setScrollTop(e.currentTarget.scrollTop)}
          className="transcript-list ll-scrollbar flex-1 min-h-0 pr-1"
        >
          {visible.length === 0 ? (
            <EmptyState
              title="当前幻灯片页暂无对齐转写段落"
              description="请先点击顶部「一键对齐 PPT 并精修字幕」，或勾选「显示整堂课全部」查看未对齐与脱稿内容。"
            />
          ) : (
            <>
              {topSpacer > 0 ? <div style={{ height: topSpacer }} aria-hidden="true" /> : null}
              {rendered.map(seg => {
                const diffs = parseDiffs(seg.repair_diff_json);
                const hasRepair = Boolean(seg.repaired_text && seg.repaired_text !== seg.raw_text);
                const hasSemanticRisk = diffs.some(isSemanticRiskDiff);
                const needsReview = (hasRepair || hasSemanticRisk) && !seg.is_user_verified && seg.repair_confidence < 0.7;
                const translation = seg.repair_zh_translation || seg.zh_translation;
                const revision = seg.repair_revision ?? 0;
                const isEditing = editingId === seg.id;

                return (
                  <article key={seg.id} className={needsReview ? 'transcript-row review-warn' : 'transcript-row'}>
                    <div className="transcript-meta">
                      <code className="time-pill ll-mono">{formatClock(seg.start_ms)}</code>
                      {seg.off_slide ? <Badge tone="warn">脱稿</Badge> : null}
                      {seg.chunk_id ? (
                        <button
                          type="button"
                          className="btn secondary small"
                          onClick={() => void playSentence(seg.chunk_id!, seg.start_ms)}
                        >
                          ▶ 听原声
                        </button>
                      ) : null}
                    </div>

                    <div className="transcript-text space-y-1">
                      {isEditing ? (
                        <div className="space-y-1.5">
                          <textarea
                            rows={2}
                            value={editText}
                            onChange={e => setEditText(e.target.value)}
                            aria-label="人工修改字幕文本"
                            className="w-full px-2.5 py-1.5 rounded-lg border text-[13px]"
                          />
                          <div className="flex items-center gap-1.5">
                            <Button size="xs" variant="primary" disabled={savingEdit || !editText.trim()} onClick={() => void handleSaveEdit(seg.id, revision)}>
                              <Check className="w-3 h-3" /> {savingEdit ? '保存中…' : '保存修改'}
                            </Button>
                            <Button size="xs" variant="secondary" disabled={savingEdit} onClick={() => setEditingId(null)}>
                              <X className="w-3 h-3" /> 取消
                            </Button>
                          </div>
                        </div>
                      ) : (
                        <p className="seg-en">{seg.repaired_text || seg.raw_text}</p>
                      )}

                      {hasRepair ? (
                        <p className="raw-origin">原始 ASR：{seg.raw_text}</p>
                      ) : null}
                      {translation ? <p className="seg-zh">{translation}</p> : null}

                      {diffs.length > 0 ? (
                        <div className="diff-chips">
                          {diffs.map((d, i) => {
                            const risky = needsReview || isSemanticRiskDiff(d);
                            return (
                              <span key={i} className={risky ? 'diff-chip warn' : 'diff-chip'} title={d.reason}>
                                {risky ? <AlertTriangle className="w-3 h-3 inline mr-1" /> : null}
                                {d.from} → <strong>{d.to}</strong>（{d.reason}）
                              </span>
                            );
                          })}
                        </div>
                      ) : null}

                      <div className="repair-actions">
                        {hasRepair ? (
                          <span className="hint">
                            置信度 {Math.round(seg.repair_confidence * 100)}%
                            {needsReview
                              ? hasSemanticRisk
                                ? ' · ⚠️ 疑似数学/极性变化，Diff Guard 建议人工复核'
                                : ' · ⚠️ Diff Guard 建议人工复核'
                              : seg.is_user_verified
                                ? ' · ✓ 已人工确认（受保护）'
                                : ''}
                          </span>
                        ) : seg.is_user_verified ? (
                          <span className="hint">✓ 已人工确认（受保护）</span>
                        ) : null}

                        {!isEditing ? (
                          <button
                            type="button"
                            className="btn secondary small inline-flex items-center gap-1"
                            onClick={() => {
                              setEditingId(seg.id);
                              setEditText(seg.repaired_text || seg.raw_text);
                            }}
                          >
                            <Edit3 className="w-3 h-3" /> 编辑
                          </button>
                        ) : null}

                        {hasRepair ? (
                          <>
                            <button
                              type="button"
                              className="btn secondary small inline-flex items-center gap-1"
                              disabled={revision === 0}
                              onClick={() => void handleDecision(revertSegmentRepair, seg.id, revision)}
                            >
                              <RotateCcw className="w-3 h-3" /> 还原原声词
                            </button>
                            {!seg.is_user_verified ? (
                              <button
                                type="button"
                                className="btn primary small"
                                disabled={revision === 0}
                                onClick={() => void handleDecision(verifySegmentRepair, seg.id, revision)}
                              >
                                确认无误
                              </button>
                            ) : null}
                          </>
                        ) : null}
                      </div>
                    </div>
                  </article>
                );
              })}
              {bottomSpacer > 0 ? <div style={{ height: bottomSpacer }} aria-hidden="true" /> : null}
            </>
          )}
        </div>
      </div>
    </section>
  );
}
