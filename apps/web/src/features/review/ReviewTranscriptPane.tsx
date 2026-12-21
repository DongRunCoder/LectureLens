import { useEffect, useRef, useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import { playFromSentence, useSentenceReplay } from '../live/useSentenceReplay';
import {
  revertSegmentRepair,
  verifySegmentRepair,
  type LectureReviewData,
  type RepairDiffItem,
} from '../../shared/reviewApi';

function parseDiffs(raw?: string): RepairDiffItem[] {
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}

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
  const [decisionError, setDecisionError] = useState<string | null>(null);

  useEffect(() => setDecisionError(null), [lectureId, endpoint]);

  async function handleDecision(action: typeof verifySegmentRepair | typeof revertSegmentRepair, segmentId: string, revision: number) {
    setDecisionError(null);
    try {
      await action(endpoint, segmentId, revision);
    } catch (err) {
      setDecisionError(err instanceof Error ? err.message : '更新人工复核状态失败');
    } finally {
      onMutated();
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

  const visible = !showAll && selectedPageId
    ? segments.filter(s => s.slide_page_id === selectedPageId)
    : segments;

  return (
    <section className="card pane" aria-label="Diff 精修转写与原声回听">
      <div className="section-row">
        <h2>对齐转写与 Diff 精修</h2>
        <label className="inline-check">
          <input type="checkbox" checked={showAll} onChange={e => setShowAll(e.target.checked)} />
          显示整堂课全部 ({segments.length})
        </label>
      </div>

      {source ? (
        <div className="audio-player-bar" role="region" aria-label="精修原声回听播放器">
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
      {playErr ? <p role="alert" className="banner error">{playErr}</p> : null}
      {decisionError ? <p role="alert" className="banner error">{decisionError}</p> : null}

      <div className="transcript-list">
        {visible.map(seg => {
          const diffs = parseDiffs(seg.repair_diff_json);
          const hasRepair = Boolean(seg.repaired_text && seg.repaired_text !== seg.raw_text);
          const needsReview = hasRepair && !seg.is_user_verified && seg.repair_confidence < 0.7;
          const translation = seg.repair_zh_translation || seg.zh_translation;
          const revision = seg.repair_revision ?? 0;

          return (
            <article key={seg.id} className={needsReview ? 'transcript-row review-warn' : 'transcript-row'}>
              <div className="transcript-meta">
                <code className="time-pill">{formatClock(seg.start_ms)}</code>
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

              <div className="transcript-text">
                <p className="seg-en">{seg.repaired_text || seg.raw_text}</p>
                {hasRepair ? (
                  <p className="raw-origin">原始 ASR：{seg.raw_text}</p>
                ) : null}
                {translation ? <p className="seg-zh">{translation}</p> : null}

                {diffs.length > 0 ? (
                  <div className="diff-chips">
                    {diffs.map((d, i) => (
                      <span key={i} className={needsReview ? 'diff-chip warn' : 'diff-chip'} title={d.reason}>
                        {d.from} → <strong>{d.to}</strong>（{d.reason}）
                      </span>
                    ))}
                  </div>
                ) : null}

                {hasRepair ? (
                  <div className="repair-actions">
                    <span className="hint">
                      置信度 {Math.round(seg.repair_confidence * 100)}%
                      {needsReview ? ' · ⚠️ Diff Guard 建议人工复核' : seg.is_user_verified ? ' · ✓ 已人工确认' : ''}
                    </span>
                    <button
                      type="button"
                      className="btn secondary small"
                      disabled={revision === 0}
                      onClick={() => void handleDecision(revertSegmentRepair, seg.id, revision)}
                    >
                      还原原声词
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
                  </div>
                ) : null}
              </div>
            </article>
          );
        })}
        {visible.length === 0 ? (
          <p className="hint">当前幻灯片页暂无对齐转写段落；请先点击「一键对齐 PPT 并精修字幕」或勾选「显示整堂课全部」。</p>
        ) : null}
      </div>
    </section>
  );
}
