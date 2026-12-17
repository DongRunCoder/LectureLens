import type { CoreEndpoint } from './desktop';

export interface LiveEventMessage {
  type: 'session' | 'segment' | 'bookmark' | 'catchup' | 'status';
  data: unknown;
}

export function subscribeLiveEvents(
  endpoint: CoreEndpoint,
  onEvent: (event: LiveEventMessage) => void,
  onConnectionChange?: (connected: boolean) => void,
): () => void {
  const controller = new AbortController();
  let stopped = false;

  async function runLoop() {
    let attempt = 0;
    while (!stopped) {
      try {
        const res = await fetch(`${endpoint.baseUrl}/api/v1/live/stream`, {
          headers: { Authorization: `Bearer ${endpoint.token}` },
          signal: controller.signal,
        });
        if (!res.ok || !res.body) {
          throw new Error(`SSE HTTP ${res.status}`);
        }
        attempt = 0;
        onConnectionChange?.(true);

        const reader = res.body.getReader();
        const decoder = new TextDecoder();
        let buffer = '';

        while (!stopped) {
          const { done, value } = await reader.read();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });
          const frames = buffer.split('\n\n');
          buffer = frames.pop() ?? '';
          for (const frame of frames) {
            const dataLines = frame
              .split('\n')
              .filter(line => line.startsWith('data:'))
              .map(line => line.slice(5).trim());
            if (dataLines.length === 0) continue;
            try {
              const parsed = JSON.parse(dataLines.join('\n')) as LiveEventMessage;
              if (parsed && typeof parsed.type === 'string') {
                onEvent(parsed);
              }
            } catch {
              // Ignore malformed frames or heartbeats.
            }
          }
        }
      } catch {
        // Reconnect with bounded backoff unless explicitly unsubscribed.
      }
      if (stopped) break;
      onConnectionChange?.(false);
      attempt += 1;
      const delayMs = Math.min(5000, 600 * attempt);
      await new Promise(resolve => setTimeout(resolve, delayMs));
    }
  }

  void runLoop();
  return () => {
    stopped = true;
    controller.abort();
  };
}
