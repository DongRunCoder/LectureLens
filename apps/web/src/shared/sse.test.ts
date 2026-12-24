import { afterEach, expect, it, vi } from 'vitest';
import { subscribeLiveEvents } from './sse';

const endpoint = { baseUrl: 'http://localhost', token: 'test' };
const frame = 'data: {"type":"status","data":1}\n\n';

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it('reports each outage and recovery once, including consecutive EOFs and bad frames', async () => {
  vi.useFakeTimers();
  const responses = [frame.repeat(1000), '', 'data: bad\n\ndata: {}\n\n', frame.repeat(3)];
  const fetch = vi.fn(async () => new Response(responses.shift()));
  vi.stubGlobal('fetch', fetch);
  const event = vi.fn();
  const change = vi.fn();
  const stop = subscribeLiveEvents(endpoint, event, change);
  await vi.advanceTimersByTimeAsync(0);
  expect(event).toHaveBeenCalledTimes(1000);
  expect(change).toHaveBeenCalledTimes(1);
  expect(change.mock.calls).toEqual([[false]]);
  await vi.advanceTimersByTimeAsync(3599);
  expect(change.mock.calls).toEqual([[false]]);
  await vi.advanceTimersByTimeAsync(1);
  expect(change.mock.calls).toEqual([[false], [true], [false]]);
  expect(event).toHaveBeenCalledTimes(1003);
  stop();
  await vi.runAllTimersAsync();
  expect(fetch).toHaveBeenCalledTimes(4);
});

it('stops delivering buffered events immediately on unsubscribe', async () => {
  vi.useFakeTimers();
  vi.stubGlobal('fetch', async () => new Response(frame.repeat(3)));
  const change = vi.fn();
  const event = vi.fn(() => stop());
  const stop = subscribeLiveEvents(endpoint, event, change);
  await vi.advanceTimersByTimeAsync(0);
  expect(event).toHaveBeenCalledTimes(1);
  expect(change).not.toHaveBeenCalled();
});

it('resumes from the last complete event and suppresses duplicate deltas', async () => {
  vi.useFakeTimers();
  const delta = 'id: first:7\ndata: {"type":"asr_translation_delta","data":"hi"}\n\n';
  const responses = [delta + 'id: first:8\ndata: bad\n\n', delta + 'id: next:1\ndata: {"type":"resync_required"}\n\n'];
  const fetch = vi.fn(async (_url: string, _init: RequestInit) => new Response(responses.shift()));
  vi.stubGlobal('fetch', fetch);
  const event = vi.fn();
  const stop = subscribeLiveEvents(endpoint, event);
  await vi.advanceTimersByTimeAsync(600);
  stop();
  expect(new Headers(fetch.mock.calls[1][1].headers).get('Last-Event-ID')).toBe('first:7');
  expect(event.mock.calls.map(([e]) => e.type)).toEqual(['asr_translation_delta', 'resync_required']);
});
