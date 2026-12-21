import { useEffect, useRef, useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import { durableASRDraft, type LiveASRDraft, type TranscriptSegment } from '../../shared/liveApi';
import { playFromSentence, useSentenceReplay } from './useSentenceReplay';

export interface LiveDraftTranslation {
  zh: string;
  latencyMs?: number;
}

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
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const visibleDrafts = asrDrafts.filter(draft => draft.lecture_id === lectureId &&
    !segments.some(segment => durableASRDraft(draft, segment)));

  useEffect(() => {
    if (audioRef.current) {
      audioRef.current.playbackRate = rate;
    }
  }, [rate, source]);

  return (
    <div className="transcript-box">
      {source ? (
        <div className="audio-player-bar" role="region" aria-label="原声回听播放器">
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
      {playError ? <p role="alert" className="banner error">{playError}</p> : null}

      <div className="transcript-list" aria-label="实时双语课堂字幕">
        {segments.map(seg => (
          <article key={seg.id} className="transcript-row">
            <div className="transcript-meta">
              <code className="time-pill">{formatClock(seg.start_ms)}</code>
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
                <p className="seg-zh muted">（等待 DeepSeek 中文意译或未配置密钥）</p>
              )}
            </div>
          </article>
        ))}
        {visibleDrafts.map(draft => {
          const liveZh = liveTranslations[draft.sentence_id];
          return (
            <article
              key={draft.sentence_id}
              className="transcript-row"
              data-asr-state={draft.final ? 'final' : 'partial'}
              data-asr-sentence-id={draft.sentence_id}
              data-start-ms={draft.start_ms}
              data-end-ms={draft.end_ms}
            >
              <div className="transcript-meta">
                <code className="time-pill">{formatClock(draft.start_ms)}</code>
                <span className="muted">{draft.final ? '已定稿' : '识别中'}</span>
                {liveZh?.latencyMs ? <code className="time-pill">{liveZh.latencyMs}ms</code> : null}
              </div>
              <div className="transcript-text">
                <p className="seg-en">{draft.text}</p>
                {liveZh?.zh ? <p className="seg-zh">{liveZh.zh}</p> : null}
              </div>
            </article>
          );
        })}
        {segments.length === 0 && visibleDrafts.length === 0 ? (
          <p className="hint">
            暂无课堂转写字幕。点击上方「开始上课录制」，或直接导入 Panopto / Zoom 导出的 `.vtt / .srt` 字幕与录音文件。
          </p>
        ) : null}
      </div>
    </div>
  );
}
