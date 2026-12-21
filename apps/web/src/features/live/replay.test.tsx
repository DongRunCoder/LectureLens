import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { ReviewTranscriptPane } from '../review/ReviewTranscriptPane';
import type { TranscriptSegment } from '../../shared/liveApi';
import { TranscriptStream } from './TranscriptStream';

describe('sentence replay', () => {
  const endpoint = { baseUrl: 'http://127.0.0.1:12345', token: 'fixture' };
  const segment = {
    id: 'sentence', lecture_id: 'lecture', chunk_id: 'long-audio', start_ms: 22100, end_ms: 23200,
    seq_index: 1, raw_text: 'Example late in the lecture', zh_translation: '', created_at: '',
    repair_confidence: 1, is_user_verified: false,
  } satisfies TranscriptSegment;

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it.each(['live', 'review'])('seeks from the actual file start in the %s view', async view => {
    const fetcher = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(new Uint8Array([82, 73, 70, 70]), {
      headers: { 'X-Audio-Start-Ms': '13600', 'content-type': 'audio/wav' },
    }));
    const revoke = vi.fn();
    vi.stubGlobal('URL', class extends URL {
      static createObjectURL() { return 'blob:isolated-recording'; }
      static revokeObjectURL = revoke;
    });
    const play = vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue();
    const { container, unmount } = render(view === 'review'
      ? <ReviewTranscriptPane endpoint={endpoint} lectureId="lecture" segments={[segment]} selectedPageId="" onMutated={vi.fn()} />
      : <TranscriptStream endpoint={endpoint} lectureId="lecture" segments={[segment]} />);

    await userEvent.click(screen.getByRole('button', { name: '▶ 听原声' }));
    const audio = await waitFor(() => {
      const element = container.querySelector('audio');
      if (!element) throw new Error('player still loading');
      return element;
    });
    Object.defineProperty(audio, 'duration', { value: 12 });
    fireEvent.loadedMetadata(audio);
    expect(fetcher.mock.calls[0][0]).toMatch(/\/lectures\/lecture\/audio\/long-audio$/);
    expect(audio.currentTime).toBe(8.5);
    expect(play).toHaveBeenCalledOnce();
    unmount();
    expect(revoke).toHaveBeenCalledWith('blob:isolated-recording');
  });

  it('reports missing original timing instead of playing an arbitrary position', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(new Uint8Array([82, 73, 70, 70])));
    const createObjectURL = vi.fn(() => 'blob:isolated-recording');
    vi.stubGlobal('URL', class extends URL { static createObjectURL = createObjectURL; });
    render(<ReviewTranscriptPane endpoint={endpoint} lectureId="lecture" segments={[segment]} selectedPageId="" onMutated={vi.fn()} />);

    await userEvent.click(screen.getByRole('button', { name: '▶ 听原声' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('原声时间轴缺失');
    expect(createObjectURL).not.toHaveBeenCalled();
  });
});
