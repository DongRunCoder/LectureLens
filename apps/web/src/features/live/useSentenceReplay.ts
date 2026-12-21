import { useEffect, useRef, useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import { fetchAudioChunkBlob } from '../../shared/liveApi';

export function useSentenceReplay(endpoint: CoreEndpoint, lectureId: string) {
  const [source, setSource] = useState<{ url: string; chunkId: string; offset: number; scope: string } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const pending = useRef<AbortController | null>(null);
  const loadedUrl = useRef('');
  const scope = JSON.stringify([endpoint.baseUrl, endpoint.token, lectureId]);

  useEffect(() => {
    setError(null);
    return () => {
      pending.current?.abort();
      if (loadedUrl.current) URL.revokeObjectURL(loadedUrl.current);
      loadedUrl.current = '';
    };
  }, [scope]);

  async function playSentence(chunkId: string, startMs: number) {
    pending.current?.abort();
    const request = new AbortController();
    pending.current = request;
    setError(null);
    try {
      const { blob, startMs: chunkStart } = await fetchAudioChunkBlob(endpoint, lectureId, chunkId, request.signal);
      if (request.signal.aborted) return;
      const url = URL.createObjectURL(blob);
      if (loadedUrl.current) URL.revokeObjectURL(loadedUrl.current);
      loadedUrl.current = url;
      const offset = Math.max(0, (startMs - chunkStart) / 1000);
      setSource({ url, chunkId, offset: Number.isFinite(offset) ? offset : 0, scope });
    } catch (err) {
      if (!request.signal.aborted) setError(err instanceof Error ? err.message : '原声加载失败');
    }
  }

  return { source: source?.scope === scope ? source : null, error, playSentence };
}

export function playFromSentence(audio: HTMLAudioElement, offset: number, rate: number) {
  const end = Number.isFinite(audio.duration) && audio.duration > 0 ? Math.max(0, audio.duration - 0.01) : offset;
  audio.currentTime = Math.min(offset, end);
  audio.playbackRate = rate;
  void audio.play()?.catch(() => undefined); // The player remains usable if autoplay is blocked.
}
