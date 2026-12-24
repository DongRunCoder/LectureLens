import { Blob as NodeBlob } from 'node:buffer';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { App } from '../../App';
import type { CoreEndpoint, DesktopBridge } from '../../shared/desktop';

const lectures = [
  { id: 'lecture-a', course_id: 'course-a', title: 'Lecture A', duration_ms: 1000 },
  { id: 'lecture-b', course_id: 'course-a', title: 'Lecture B', duration_ms: 0 },
];

function setup(stopFailures = 0, persistDurationOnStop = true, liveStartMS = 9000, bailianConfigured = false) {
  const lectureFixtures = lectures.map(lecture => ({ ...lecture }));
  const posts: Array<{ path: string; body?: string; token?: string | null }> = [];
  class Track extends EventTarget {
    readyState = 'live';
    muted = false;
    stop = vi.fn(() => { this.readyState = 'ended'; });

    end() {
      this.readyState = 'ended';
      this.dispatchEvent(new Event('ended'));
    }

    setMuted(muted: boolean) {
      this.muted = muted;
      this.dispatchEvent(new Event(muted ? 'mute' : 'unmute'));
    }
  }
  const tracks = { mic: new Track(), system: new Track() };
  const getUserMedia = vi.fn().mockImplementation(async () => {
    tracks.mic = new Track();
    const audio = [tracks.mic];
    return { getTracks: () => audio, getAudioTracks: () => audio };
  });
  const getDisplayMedia = vi.fn().mockImplementation(async () => {
    tracks.system = new Track();
    const audio = [tracks.system];
    return { getTracks: () => audio, getAudioTracks: () => audio, getVideoTracks: () => [] };
  });
  vi.stubGlobal('Blob', NodeBlob);
  Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: { getUserMedia, getDisplayMedia } });
  const processor = {
    onaudioprocess: null as ((event: { inputBuffer: { getChannelData: () => Float32Array } }) => void) | null,
    connect: vi.fn(), disconnect: vi.fn(),
  };
  let audioContext: FakeAudioContext;
  class FakeAudioContext extends EventTarget {
    state = 'running';
    sampleRate = 16000;
    destination = {};
    resume = vi.fn().mockResolvedValue(undefined);
    close = vi.fn(async () => { this.setState('closed'); });
    createGain = () => ({ gain: { value: 0 }, connect: vi.fn() });
    createMediaStreamSource = () => ({ connect: vi.fn() });
    createScriptProcessor = () => processor;
    constructor() {
      super();
      audioContext = this;
    }

    setState(state: string) {
      this.state = state;
      this.dispatchEvent(new Event('statechange'));
    }
  }
  vi.stubGlobal('AudioContext', FakeAudioContext);
  function captureSamples(count: number) {
    processor.onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array(count).fill(0.1) } });
  }

  const sockets: FakeSocket[] = [];
  class FakeSocket {
    protocol = 'lecture-lens-asr';
    bufferedAmount = 0;
    onopen: (() => void) | null = null;
    onmessage: ((message: { data: string }) => void) | null = null;
    onerror: (() => void) | null = null;
    onclose: (() => void) | null = null;
    sent: Array<string | ArrayBuffer> = [];
    send = (payload: string | ArrayBuffer) => this.sent.push(payload);
    close = vi.fn();
    constructor(readonly url: URL, readonly protocols: string[]) { sockets.push(this); }
    receive(payload: unknown) { this.onmessage?.({ data: JSON.stringify(payload) }); }
  }
  vi.stubGlobal('WebSocket', FakeSocket);
  let sse: ReadableStreamDefaultController<Uint8Array> | undefined;

  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const path = new URL(String(input)).pathname;
    const ok = (payload: unknown) => Response.json(payload);
    if (init?.method === 'POST') posts.push({ path, body: String(init.body), token: new Headers(init.headers).get('Authorization') });
    if (path.endsWith('/system/status')) return ok({ providers: { deepseek: true }, db: {}, worker: {} });
    if (path.endsWith('/jobs/incomplete')) return ok({ jobs: [] });
    if (path.endsWith('/courses')) return ok({ courses: [{ id: 'course-a', code: 'AUDIT', title: 'Audit', lecture_count: 2 }] });
    if (path.endsWith('/lectures')) return ok({ lectures: lectureFixtures });
    if (path.endsWith('/bookmarks')) return ok({ bookmarks: [] });
    if (path.endsWith('/transcripts')) return ok({ segments: [], chunks: [], pending_offline: 0 });
    if (path.endsWith('/snapshots')) return ok({ snapshots: [] });
    if (path.endsWith('/glossary')) return ok({ terms: [] });
    if (path.endsWith('/intel')) return ok({ outline: [], radar: [] });
    if (path.endsWith('/live/stream')) return new Response(new ReadableStream({ start(controller) { sse = controller; } }));
    if (path.endsWith('/live/start')) {
      const parsed = init?.body ? JSON.parse(String(init.body)) : {};
      return ok({
        active: true,
        elapsed_ms: liveStartMS,
        next_seq_index: 4,
        bailian_asr_configured: bailianConfigured,
        capture_id: parsed.capture_id,
        audio_local_only: parsed.audio_local_only ?? false,
        text_cloud_allowed: true,
        paused: false,
      });
    }
    if (path.endsWith('/live/stop')) {
      if (stopFailures-- > 0) return new Response('{}', { status: 503 });
      const lecture = lectureFixtures.find(item => path.includes(`/lectures/${item.id}/`));
      if (lecture && persistDurationOnStop) lecture.duration_ms = JSON.parse(String(init?.body)).duration_ms;
    }
    return ok({});
  });

  let closeRecording: (() => Promise<boolean>) | undefined;
  let notifyCore: ((ep: CoreEndpoint | null) => void) | undefined;
  const bridge = {
    getCoreEndpoint: vi.fn().mockResolvedValue({ baseUrl: 'http://127.0.0.1:41234', token: 'test' }),
    toggleOverlay: vi.fn(), saveSecrets: vi.fn(),
    onShortcutAction: vi.fn().mockReturnValue(() => {}),
    onCoreConnection: vi.fn((handler: (ep: CoreEndpoint | null) => void) => {
      notifyCore = handler;
      return () => { notifyCore = undefined; };
    }),
    onRecordingClose: vi.fn((handler: () => Promise<boolean>) => {
      closeRecording = handler;
      return () => { closeRecording = undefined; };
    }),
    setRecordingActive: vi.fn().mockResolvedValue(undefined),
    saveRecordingCheckpoint: vi.fn().mockResolvedValue(undefined),
    saveRecordingChunk: vi.fn().mockResolvedValue(undefined),
    getPendingRecordingPosition: vi.fn().mockResolvedValue({ nextSeqIndex: 6, endMs: 12000, count: 2 }),
    getRecordingSpoolIssues: vi.fn().mockResolvedValue({ lectureChunks: 0, unassignedChunks: 0 }),
  } satisfies DesktopBridge;
  render(<App bridge={bridge} />);
  return { posts, bridge, getUserMedia, captureSamples, tracks, sockets, closeRecording: () => closeRecording?.(),
    emitLiveEvent: (type: string, data: unknown) => sse?.enqueue(new TextEncoder().encode(`data: ${JSON.stringify({ type, data })}\n\n`)),
    setAudioState: (state: string) => audioContext.setState(state),
    changeCore: (ep: CoreEndpoint | null) => {
      if (ep) bridge.getCoreEndpoint.mockResolvedValue(ep);
      notifyCore?.(ep);
    },
  };
}

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  Reflect.deleteProperty(navigator, 'mediaDevices');
});

it('streams microphone PCM with F1 capture_id handshake, independent final subtitle and durable recording', async () => {
  const fixture = setup(0, true, 9000, true);
  fireEvent.change(await screen.findByLabelText('实时流式引擎'), { target: { value: 'bailian' } });
  fireEvent.click(screen.getByRole('button', { name: '更多课堂工具' }));
  fireEvent.click(await screen.findByRole('checkbox', { name: '句尾术语实时纠偏' }));
  fireEvent.click(screen.getByRole('button', { name: /开始上课录制/ }));
  await screen.findByRole('button', { name: /结束录制/ });
  const socket = fixture.sockets[0];
  expect(socket.url.href).toBe('ws://127.0.0.1:41234/api/v1/lectures/lecture-a/live/asr');
  expect(socket.protocols).toEqual(['lecture-lens-asr', 'test']);
  act(() => socket.onopen?.());
  expect(JSON.parse(String(socket.sent[0]))).toMatchObject({
    start_ms: 12000,
    hotwords: true,
    correction: false,
    translate: true,
    provider: 'bailian',
    audio_local_only: false,
  });
  expect(JSON.parse(String(socket.sent[0])).capture_id).toBeTruthy();

  act(() => socket.receive({ type: 'ready', hotwords: true }));
  expect(screen.getByRole('status', { name: '实时语音连接状态' })).toHaveAttribute('data-asr-hotwords', 'on');
  expect(socket.sent).toHaveLength(1);
  act(() => fixture.captureSamples(1600));
  const pcm = socket.sent[1] as ArrayBuffer;
  expect(pcm.byteLength).toBe(3200);
  expect(new DataView(pcm).getInt16(0, true)).toBe(3277);

  const sentence = { lecture_id: 'lecture-a', sentence_id: 'stream1-line1', start_ms: 12000, end_ms: 12080 };
  act(() => fixture.emitLiveEvent('asr_draft', { ...sentence, text: '特征值 eigen', final: false }));
  expect((await screen.findByText('特征值 eigen')).closest('article')).toHaveAttribute('data-asr-state', 'partial');
  act(() => fixture.emitLiveEvent('asr_draft', { ...sentence, text: '特征值 eigenvalue', final: true }));
  expect((await screen.findByText('特征值 eigenvalue')).closest('article')).toHaveAttribute('data-asr-state', 'final');
  expect(screen.queryByText('特征值 eigen')).not.toBeInTheDocument();
  act(() => fixture.emitLiveEvent('segment', { ...sentence, id: sentence.sentence_id, raw_text: '特征值 eigenvalue' }));
  await waitFor(() => expect(screen.getAllByText('特征值 eigenvalue')).toHaveLength(1));

  act(() => fixture.captureSamples(19200));
  await waitFor(() => expect(fixture.bridge.saveRecordingCheckpoint).toHaveBeenCalled());
  fireEvent.click(screen.getByRole('button', { name: /结束录制/ }));
  await waitFor(() => expect(socket.sent).toContain('{"type":"finish"}'));
  act(() => socket.onclose?.());
  await screen.findByRole('button', { name: /开始上课录制/ });
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledWith(expect.objectContaining({ seqIndex: 6, startMs: 12000, endMs: 13300 }));
});

it('reconnects only the live subtitle branch at the first newly sent frame after a drop', async () => {
  const fixture = setup(0, true, 9000, true);
  const clock = vi.spyOn(performance, 'now').mockReturnValue(0);
  fireEvent.change(await screen.findByLabelText('实时流式引擎'), { target: { value: 'bailian' } });
  fireEvent.click(screen.getByRole('button', { name: /开始上课录制/ }));
  await screen.findByRole('button', { name: /结束录制/ });
  act(() => fixture.captureSamples(1600));
  const first = fixture.sockets[0];
  act(() => {
    first.onopen?.();
    first.receive({ type: 'ready' });
    first.onclose?.();
    fixture.captureSamples(3200);
  });
  expect(fixture.sockets).toHaveLength(1);
  clock.mockReturnValue(600);
  act(() => fixture.captureSamples(1600));
  const replacement = fixture.sockets[1];
  act(() => replacement.onopen?.());
  expect(JSON.parse(String(replacement.sent[0]))).toMatchObject({ start_ms: 12300 });
  act(() => replacement.receive({ type: 'ready' }));
  expect(replacement.sent).toHaveLength(2);
  fireEvent.click(screen.getByRole('button', { name: /结束录制/ }));
  await waitFor(() => expect(replacement.sent).toContain('{"type":"finish"}'));
  act(() => replacement.onclose?.());
  await screen.findByRole('button', { name: /开始上课录制/ });
  expect(fixture.getUserMedia).toHaveBeenCalledTimes(1);
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledWith(expect.objectContaining({ seqIndex: 6, startMs: 12000, endMs: 12400 }));
});

it('keeps capturing across a Core restart and stops through the replacement endpoint', async () => {
  const fixture = setup();
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  await screen.findByRole('button', { name: /结束录制/ });
  act(() => fixture.changeCore(null));
  expect(screen.getByText(/录音仍会保存到本地/)).toBeInTheDocument();
  act(() => fixture.captureSamples(80000));
  await waitFor(() => expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledWith(expect.objectContaining({ lectureId: 'lecture-a', seqIndex: 6 })));
  act(() => fixture.changeCore({ baseUrl: 'http://127.0.0.1:41235', token: 'replacement' }));
  await waitFor(() => expect(screen.queryByText(/录音仍会保存到本地/)).toBeNull());
  act(() => fixture.captureSamples(4000));
  fireEvent.click(screen.getByRole('button', { name: /结束录制/ }));
  await screen.findByRole('button', { name: /开始上课录制/ });
  expect(fixture.posts).toContainEqual(expect.objectContaining({ path: '/api/v1/lectures/lecture-a/live/stop', token: 'Bearer replacement' }));
  expect(fixture.getUserMedia).toHaveBeenCalledTimes(1);
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenLastCalledWith(expect.objectContaining({ lectureId: 'lecture-a', seqIndex: 7 }));
});

it('checkpoints the current slice without consuming its sequence or extending its final timeline', async () => {
  const fixture = setup();
  let acknowledge: (() => void) | undefined;
  fixture.bridge.saveRecordingCheckpoint.mockImplementationOnce(() => new Promise<void>(resolve => { acknowledge = resolve; }));
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  const stop = await screen.findByRole('button', { name: /结束录制/ });
  act(() => fixture.captureSamples(15999));
  expect(fixture.bridge.saveRecordingCheckpoint).not.toHaveBeenCalled();
  act(() => fixture.captureSamples(1));
  await waitFor(() => expect(fixture.bridge.saveRecordingCheckpoint).toHaveBeenCalledWith(expect.objectContaining({
    lectureId: 'lecture-a', seqIndex: 6, startMs: 12000, endMs: 13000,
  })));
  act(() => fixture.captureSamples(64000));
  expect(fixture.bridge.saveRecordingChunk).not.toHaveBeenCalled();
  await act(async () => { acknowledge?.(); });
  await waitFor(() => expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledWith(expect.objectContaining({
    lectureId: 'lecture-a', seqIndex: 6, startMs: 12000, endMs: 17000,
  })));

  act(() => fixture.captureSamples(4000));
  fireEvent.click(stop);
  await screen.findByRole('button', { name: /开始上课录制/ });
  expect(fixture.bridge.saveRecordingCheckpoint).toHaveBeenCalledOnce();
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenLastCalledWith(expect.objectContaining({
    lectureId: 'lecture-a', seqIndex: 7, startMs: 17000, endMs: 17250,
  }));
});

it('allows closing after saving the tail without waiting for a new Core process', async () => {
  const fixture = setup(1);
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  await screen.findByRole('button', { name: /结束录制/ });
  act(() => fixture.changeCore(null));
  act(() => fixture.captureSamples(4000));
  const earlierLookups = fixture.bridge.getCoreEndpoint.mock.calls.length;
  fixture.bridge.getCoreEndpoint.mockRejectedValueOnce(new Error('still reconnecting'));
  await act(async () => {
    expect(await fixture.closeRecording()).toBe(true);
  });
  expect(fixture.bridge.getCoreEndpoint).toHaveBeenCalledTimes(earlierLookups);
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ endMs: 12250 }));
  expect(fixture.posts.at(-1)?.path).toBe('/api/v1/lectures/lecture-a/live/stop');
});

it('resumes from the Core timeline after the previous displayed duration was corrected', async () => {
  const fixture = setup(0, true, 750);
  fixture.bridge.getPendingRecordingPosition.mockResolvedValue({ nextSeqIndex: 0, endMs: 0, count: 0 });
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  const stop = await screen.findByRole('button', { name: /结束录制/ });
  act(() => fixture.captureSamples(4000));
  fireEvent.click(stop);
  await screen.findByRole('button', { name: /开始上课录制/ });
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
    lectureId: 'lecture-a', seqIndex: 4, startMs: 750, endMs: 1000,
  }));
});

it('keeps consecutive chunk boundaries tied to the total captured samples', async () => {
  const fixture = setup();
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  const stop = await screen.findByRole('button', { name: /结束录制/ });
  act(() => {
    fixture.captureSamples(80007);
    fixture.captureSamples(80007);
    fixture.captureSamples(80007);
  });
  fireEvent.click(stop);
  await screen.findByRole('button', { name: /开始上课录制/ });
  expect(fixture.bridge.saveRecordingChunk.mock.calls.map(([chunk]) => [chunk.seqIndex, chunk.startMs, chunk.endMs])).toEqual([
    [6, 12000, 17000], [7, 17000, 22001], [8, 22001, 27001],
  ]);
});

it('keeps the original recording alive across workspaces and flushes its tail before allowing close', async () => {
  const fixture = setup();
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  await screen.findByRole('button', { name: /结束录制/ });
  expect(screen.getByLabelText('选择课时')).toBeDisabled();

  fireEvent.click(screen.getByRole('button', { name: '学习工具箱' }));
  expect(screen.getByRole('button', { name: '返回录音控制' })).toBeInTheDocument();
  act(() => fixture.captureSamples(80000));
  await waitFor(() => expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledWith(expect.objectContaining({
    lectureId: 'lecture-a', seqIndex: 6, startMs: 12000, endMs: 17000,
  })));
  act(() => fixture.captureSamples(4000));

  let completeSave: (() => void) | undefined;
  fixture.bridge.saveRecordingChunk.mockImplementationOnce(() => new Promise<void>(resolve => { completeSave = resolve; }));
  let closed: Promise<boolean> | undefined;
  await act(async () => { closed = fixture.closeRecording(); });
  await waitFor(() => expect(fixture.bridge.saveRecordingChunk).toHaveBeenLastCalledWith(expect.objectContaining({
    lectureId: 'lecture-a', seqIndex: 7, startMs: 17000, endMs: 17250,
  })));
  expect(fixture.posts.some(post => post.path.endsWith('/live/stop'))).toBe(false);
  await act(async () => {
    completeSave?.();
    expect(await closed).toBe(true);
  });
  const stopPost = fixture.posts.at(-1)!;
  expect(stopPost.path).toBe('/api/v1/lectures/lecture-a/live/stop');
  expect(JSON.parse(String(stopPost.body))).toMatchObject({ duration_ms: 17250 });
  expect(fixture.tracks.mic.stop).toHaveBeenCalledOnce();
});

it('leaves Core idle when media permission is denied', async () => {
  const fixture = setup();
  fixture.getUserMedia.mockRejectedValueOnce(new Error('录音权限被拒绝'));
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  expect(await screen.findByText('录音权限被拒绝')).toBeInTheDocument();
  expect(fixture.posts).toEqual([]);
  expect(fixture.bridge.setRecordingActive).toHaveBeenLastCalledWith(false);
  expect(screen.getByLabelText('选择课时')).toBeEnabled();
});

it('allows an idempotent stop retry without recording the final chunk twice', async () => {
  const fixture = setup(1);
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  const stop = await screen.findByRole('button', { name: /结束录制/ });
  act(() => fixture.captureSamples(4000));
  fireEvent.click(stop);
  const retry = await screen.findByRole('button', { name: '重试结束录制' });
  expect(screen.getByLabelText('选择课时')).toBeDisabled();
  fireEvent.click(retry);
  expect(await screen.findByRole('button', { name: /开始上课录制/ })).toBeEnabled();
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledOnce();
  const stopPosts = fixture.posts.filter(post => post.path.endsWith('/live/stop'));
  expect(stopPosts).toHaveLength(2);
  expect(JSON.parse(String(stopPosts[0].body))).toMatchObject({ duration_ms: 12250 });
  expect(JSON.parse(String(stopPosts[1].body))).toMatchObject({ duration_ms: 12250 });
});

it('prevents a new recording while an audio import is waiting for pending chunks', async () => {
  const fixture = setup();
  let finishCheck: ((value: { nextSeqIndex: number; endMs: number; count: number }) => void) | undefined;
  fixture.bridge.getPendingRecordingPosition.mockImplementationOnce(() => new Promise(resolve => { finishCheck = resolve; }));
  const start = await screen.findByRole('button', { name: /开始上课录制/ });
  fireEvent.click(screen.getByRole('button', { name: '更多课堂工具' }));
  const input = await screen.findByLabelText(/导入录音\/录像/);
  fireEvent.change(input, { target: { files: [new File(['audio'], 'lecture.wav')] } });
  expect(start).toBeDisabled();
  await act(async () => { finishCheck?.({ nextSeqIndex: 6, endMs: 12000, count: 1 }); });
  expect(start).toBeEnabled();
  expect(fixture.posts).toEqual([]);
});

it('saves the captured tail before finishing a disconnected microphone and resumes from the durable position', async () => {
  const fixture = setup(0, false);
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  await screen.findByRole('button', { name: /结束录制/ });
  act(() => {
    fixture.captureSamples(4000);
    fixture.tracks.mic.end();
    fixture.captureSamples(80000);
  });
  const resume = await screen.findByRole('button', { name: '继续录制' });
  expect(screen.getByText(/麦克风输入已中断/)).toBeInTheDocument();
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
    lectureId: 'lecture-a', seqIndex: 6, startMs: 12000, endMs: 12250,
  }));
  const stopPost = fixture.posts.find(p => p.path === '/api/v1/lectures/lecture-a/live/stop');
  expect(stopPost).toBeDefined();
  expect(JSON.parse(String(stopPost!.body))).toMatchObject({ duration_ms: 12250 });
  expect(screen.getByRole('region', { name: '实时课堂转写工作台' })).toHaveTextContent(/时长 00:12/);

  fixture.bridge.getPendingRecordingPosition.mockResolvedValue({ nextSeqIndex: 7, endMs: 12250, count: 3 });
  fireEvent.click(resume);
  const stop = await screen.findByRole('button', { name: /结束录制/ });
  expect(screen.queryByText(/麦克风输入已中断/)).toBeNull();
  act(() => fixture.captureSamples(4000));
  fireEvent.click(stop);
  await screen.findByRole('button', { name: /开始上课录制/ });
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenLastCalledWith(expect.objectContaining({
    lectureId: 'lecture-a', seqIndex: 7, startMs: 12250, endMs: 12500,
  }));
});

it('ignores synthetic callbacks during a transient system mute and saves real samples on system disconnect', async () => {
  const fixture = setup();
  fireEvent.change(await screen.findByLabelText('音频输入模式'), { target: { value: 'system' } });
  fireEvent.click(screen.getByRole('button', { name: /开始上课录制/ }));
  await screen.findByRole('button', { name: /结束录制/ });
  act(() => {
    fixture.captureSamples(1600);
    fixture.tracks.system.setMuted(true);
    fixture.captureSamples(80000);
  });
  expect(screen.getByText(/系统音频输入暂时不可用/)).toBeInTheDocument();
  expect(fixture.bridge.saveRecordingChunk).not.toHaveBeenCalled();
  act(() => {
    fixture.tracks.system.setMuted(false);
    fixture.captureSamples(3200);
  });
  expect(screen.queryByText(/系统音频输入暂时不可用/)).toBeNull();
  act(() => fixture.tracks.system.end());
  await screen.findByRole('button', { name: '继续录制' });
  expect(screen.getByText(/系统音频输入已中断/)).toBeInTheDocument();
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ endMs: 12300 }));
});

it.each(['suspended', 'no callbacks'])('stops after the audio pipeline stalls (%s) and reports it outside the classroom', async failure => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'performance'] });
  const fixture = setup();
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  await screen.findByRole('button', { name: /结束录制/ });
  fireEvent.click(screen.getByRole('button', { name: '学习工具箱' }));
  act(() => {
    fixture.captureSamples(4800);
    if (failure === 'suspended') fixture.setAudioState('suspended');
    vi.advanceTimersByTime(2000);
  });
  expect(fixture.posts.some(post => post.path.endsWith('/live/stop'))).toBe(false);
  act(() => vi.advanceTimersByTime(1500));
  expect(await screen.findByText('音频采集已中断。恢复输入后可继续录制。', { selector: 'div' })).toBeVisible();
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ endMs: 12300 }));
  const stopPost = fixture.posts.find(p => p.path === '/api/v1/lectures/lecture-a/live/stop');
  expect(stopPost).toBeDefined();
  expect(JSON.parse(String(stopPost!.body))).toMatchObject({ duration_ms: 12300 });
  fireEvent.click(screen.getByRole('button', { name: '返回录音控制' }));
  expect(screen.getByRole('button', { name: '继续录制' })).toBeEnabled();
});

it('preserves the remaining channel before ending a mixed capture with a persistently muted input', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'performance'] });
  const fixture = setup();
  fireEvent.change(await screen.findByLabelText('音频输入模式'), { target: { value: 'mixed' } });
  fireEvent.click(screen.getByRole('button', { name: /开始上课录制/ }));
  await screen.findByRole('button', { name: /结束录制/ });
  act(() => {
    fixture.captureSamples(1600);
    fixture.tracks.system.setMuted(true);
    vi.advanceTimersByTime(2000);
    fixture.captureSamples(3200);
  });
  expect(screen.getByText(/系统音频输入暂时不可用/)).toBeVisible();
  expect(fixture.posts.some(post => post.path.endsWith('/live/stop'))).toBe(false);
  act(() => vi.advanceTimersByTime(1500));
  await screen.findByRole('button', { name: '继续录制' });
  expect(screen.getByText(/系统音频输入已中断/)).toBeVisible();
  expect(fixture.bridge.saveRecordingChunk).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ endMs: 12300 }));
  expect(fixture.tracks.mic.stop).toHaveBeenCalledOnce();
  expect(fixture.tracks.system.stop).toHaveBeenCalledOnce();
  fireEvent.change(screen.getByLabelText('选择课时'), { target: { value: 'lecture-b' } });
  expect(screen.queryByText(/系统音频输入已中断/)).toBeNull();
  expect(screen.getByRole('button', { name: /开始上课录制/ })).toBeEnabled();
});

it('warns about retained failed chunks and refreshes the count when switching lectures', async () => {
  const fixture = setup();
  fixture.bridge.getRecordingSpoolIssues.mockImplementation(async lectureId => ({
    lectureChunks: lectureId === 'lecture-a' ? 1 : 0, unassignedChunks: 2,
  }));
  expect(await screen.findByText(/本课时有 1 个录音分片未能同步/)).toHaveTextContent(/2 个异常录音分片无法确定所属课时/);
  expect(screen.getByRole('button', { name: /开始上课录制/ })).toBeEnabled();
  fireEvent.change(screen.getByLabelText('选择课时'), { target: { value: 'lecture-b' } });
  await waitFor(() => expect(fixture.bridge.getRecordingSpoolIssues).toHaveBeenCalledWith('lecture-b'));
  expect(screen.queryByText(/本课时有 1 个录音分片未能同步/)).toBeNull();
  expect(screen.getByText(/2 个异常录音分片无法确定所属课时/)).toBeVisible();
});

it('keeps local-only audio private on the short WAV upload path', async () => {
  const fixture = setup();
  fixture.bridge.getPendingRecordingPosition.mockResolvedValue({ count: 0, endMs: 0, nextSeqIndex: 0 });
  fireEvent.change(await screen.findByLabelText('实时流式引擎'), { target: { value: 'local_vad' } });
  fireEvent.click(screen.getByRole('button', { name: '更多课堂工具' }));
  const input = await screen.findByLabelText(/导入录音\/录像/);
  fireEvent.change(input, { target: { files: [new File(['audio'], 'short.wav')] } });
  await waitFor(() => expect(fixture.posts.some(p => p.path.endsWith('/import-audio'))).toBe(true));
  const upload = vi.mocked(fetch).mock.calls.find(([url]) => String(url).endsWith('/import-audio'));
  expect((upload?.[1]?.body as FormData).get('audio_local_only')).toBe('true');
});

it('serializes duplicate pause commands and waits for pause before stopping', async () => {
  const fixture = setup();
  fireEvent.click(await screen.findByRole('button', { name: /开始上课录制/ }));
  const pause = await screen.findByRole('button', { name: '暂停静音' });
  fireEvent.click(pause);
  fireEvent.click(pause);
  fireEvent.click(screen.getByRole('button', { name: /结束录制/ }));
  await waitFor(() => expect(fixture.posts.some(p => p.path.endsWith('/live/stop'))).toBe(true));
  expect(fixture.posts.filter(p => p.path.endsWith('/live/pause'))).toHaveLength(1);
  expect(await screen.findByRole('button', { name: /开始上课录制/ })).toBeEnabled();
});

it('refreshes overlay bookmarks on the active lecture only and after an SSE history gap', async () => {
  const { emitLiveEvent } = setup();
  await screen.findByRole('button', { name: /开始上课录制/ });
  const reads = () => vi.mocked(fetch).mock.calls.filter(([url]) => String(url).endsWith('/lectures/lecture-a/bookmarks')).length;
  const before = reads();
  expect(before).toBeGreaterThan(0);
  await act(async () => emitLiveEvent('bookmark', { lecture_id: 'lecture-b' }));
  expect(reads()).toBe(before);
  await act(async () => emitLiveEvent('bookmark', { lecture_id: 'lecture-a' }));
  await waitFor(() => expect(reads()).toBe(before + 1));
  await act(async () => emitLiveEvent('resync_required', { reason: 'history_gap' }));
  await waitFor(() => expect(reads()).toBe(before + 2));
});
