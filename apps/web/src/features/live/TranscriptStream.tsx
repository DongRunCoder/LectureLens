import { useEffect, useRef, useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import { fetchAudioChunkBlobUrl, type TranscriptSegment } from '../../shared/liveApi';

function formatClock(ms: number): string {
  const sec = Math.max(0, Math.floor(ms / 1000));
  return `${String(Math.floor(sec / 60)).padStart(2, '0')}:${String(sec % 60).padStart(2, '0')}`;
}

export function TranscriptStream({
  endpoint,
  lectureId,
  segments,
}: {
  endpoint: CoreEndpoint;
  lectureId: string;
  segments: TranscriptSegment[];
}) {
  const [playingChunkId, setPlayingChunkId] = useState<string>('');
  const [audioUrl, setAudioUrl] = useState<string>('');
  const [rate, setRate] = useState<number>(1);
  const [playError, setPlayError] = useState<string | null>(null);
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

  async function handleReplay(chunkId: string) {
    setPlayError(null);
    try {
      const nextUrl = await fetchAudioChunkBlobUrl(endpoint, lectureId, chunkId);
      setAudioUrl(prev => {
        if (prev) URL.revokeObjectURL(prev);
        return nextUrl;
      });
      setPlayingChunkId(chunkId);
    } catch (err) {
      setPlayError(err instanceof Error ? err.message : '音频加载失败');
    }
  }

  return (
    <div className="transcript-box">
      {audioUrl ? (
        <div className="audio-player-bar" role="region" aria-label="原声回听播放器">
          <audio ref={audioRef} src={audioUrl} controls autoPlay onLoadedMetadata={e => { e.currentTarget.playbackRate = rate; }} />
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
                  className={playingChunkId === seg.chunk_id ? 'btn primary small' : 'btn secondary small'}
                  onClick={() => void handleReplay(seg.chunk_id!)}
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
        {segments.length === 0 ? (
          <p className="hint">
            暂无课堂转写字幕。点击上方「开始上课录制」，或直接导入 Panopto / Zoom 导出的 `.vtt / .srt` 字幕与录音文件。
          </p>
        ) : null}
      </div>
    </div>
  );
}
