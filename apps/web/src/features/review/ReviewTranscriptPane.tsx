import { useEffect, useRef, useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import { fetchAudioChunkBlobUrl } from '../../shared/liveApi';
import {
  revertSegmentRepair,
  verifySegmentRepair,
  type LectureReviewData,
  type RepairDiffItem,
} from '../../shared/reviewApi';

function formatClock(ms: number): string {
  const sec = Math.max(0, Math.floor(ms / 1000));
  return `${String(Math.floor(sec / 60)).padStart(2, '0')}:${String(sec % 60).padStart(2, '0')}`;
}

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
  const [audioUrl, setAudioUrl] = useState('');
  const [rate, setRate] = useState(1);
  const [seekOffsetSec, setSeekOffsetSec] = useState(0);
  const [playErr, setPlayErr] = useState<string | null>(null);
  const audioRef = useRef<HTMLAudioElement | null>(null);

  useEffect(() => {
    return () => {
      if (audioUrl) URL.revokeObjectURL(audioUrl);
    };
  }, [audioUrl]);

  useEffect(() => {
    if (audioRef.current) {
      audioRef.current.playbackRate = rate;
    }
  }, [rate, audioUrl]);

  const visible = !showAll && selectedPageId
    ? segments.filter(s => s.slide_page_id === selectedPageId)
    : segments;

  async function handleReplay(chunkId: string, segStartMs: number) {
    setPlayErr(null);
    try {
      const nextUrl = await fetchAudioChunkBlobUrl(endpoint, lectureId, chunkId);
      // Seek up to 5 seconds earlier inside the audio chunk for context replay.
      setSeekOffsetSec(Math.max(0, (segStartMs % 5000) / 1000 - 5));
      setAudioUrl(prev => {
        if (prev) URL.revokeObjectURL(prev);
        return nextUrl;
      });
    } catch (err) {
      setPlayErr(err instanceof Error ? err.message : '原声加载失败（可能已被自动清理）');
    }
  }

  return (
    <section className="card pane" aria-label="Diff 精修转写与原声回听">
      <div className="section-row">
        <h2>对齐转写与 Diff 精修</h2>
        <label className="inline-check">
          <input type="checkbox" checked={showAll} onChange={e => setShowAll(e.target.checked)} />
          显示整堂课全部 ({segments.length})
        </label>
      </div>

      {audioUrl ? (
        <div className="audio-player-bar" role="region" aria-label="精修原声回听播放器">
          <audio
            ref={audioRef}
            src={audioUrl}
            controls
            autoPlay
            onLoadedMetadata={e => {
              e.currentTarget.currentTime = seekOffsetSec;
              e.currentTarget.playbackRate = rate;
            }}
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

      <div className="transcript-list">
        {visible.map(seg => {
          const diffs = parseDiffs(seg.repair_diff_json);
          const hasRepair = Boolean(seg.repaired_text && seg.repaired_text !== seg.raw_text);
          const needsReview = hasRepair && !seg.is_user_verified && seg.repair_confidence < 0.7;

          return (
            <article key={seg.id} className={needsReview ? 'transcript-row review-warn' : 'transcript-row'}>
              <div className="transcript-meta">
                <code className="time-pill">{formatClock(seg.start_ms)}</code>
                {seg.chunk_id ? (
                  <button
                    type="button"
                    className="btn secondary small"
                    onClick={() => void handleReplay(seg.chunk_id!, seg.start_ms)}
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
                {seg.zh_translation ? <p className="seg-zh">{seg.zh_translation}</p> : null}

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
                      onClick={() => void revertSegmentRepair(endpoint, seg.id).then(onMutated)}
                    >
                      还原原声词
                    </button>
                    {!seg.is_user_verified ? (
                      <button
                        type="button"
                        className="btn primary small"
                        onClick={() => void verifySegmentRepair(endpoint, seg.id).then(onMutated)}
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
