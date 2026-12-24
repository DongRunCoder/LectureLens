import type { CoreEndpoint } from './desktop';

export interface LiveTranslationEvent {
  lecture_id: string;
  sentence_id: string;
  start_ms?: number;
  end_ms?: number;
  latency_ms: number;
  text: string;
  delta?: string;
  zh_translation?: string;
}

export interface JobProgress {
  result_ref?: string;
  job_id: string;
  job_type: string;
  target_id: string;
  state: string;
  progress_current: number;
  progress_total: number;
  generation: number;
  error_code?: string;
  pause_reason?: string;
}

export interface DocumentProgress extends JobProgress {
  document_id: string;
}

export interface LiveEventMessage {
  id?: string;
  type:
    | 'resync_required'
    | 'job_progress'
    | 'document_progress'
    | 'session'
    | 'segment'
    | 'asr_draft'
    | 'asr_final_preview'
    | 'asr_translation_delta'
    | 'asr_translation_final'
    | 'audio_processing'
    | 'bookmark'
    | 'catchup'
    | 'status';
  data: unknown;
}

export interface NamedSSEFrame {
  event: string;
  id?: string;
  data: string;
}

export async function consumeSSEStream(
  endpoint: CoreEndpoint,
  path: string,
  options: {
    method?: 'GET' | 'POST';
    body?: unknown;
    lastEventId?: string;
    signal?: AbortSignal;
    onFrame: (frame: NamedSSEFrame) => void;
  },
): Promise<void> {
  const headers: Record<string, string> = {
    Authorization: `Bearer ${endpoint.token}`,
    Accept: 'text/event-stream',
  };
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json';
  }
  if (options.lastEventId) {
    headers['Last-Event-ID'] = options.lastEventId;
  }

  const res = await fetch(`${endpoint.baseUrl}${path}`, {
    method: options.method ?? 'GET',
    headers,
    body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    signal: options.signal,
  });

  if (!res.ok) {
    const text = await res.text().catch(() => '');
    let message = `流式请求失败（HTTP ${res.status}）`;
    try {
      const parsed = text ? JSON.parse(text) : null;
      if (parsed?.error?.message) message = parsed.error.message;
    } catch {
      // Keep default status message.
    }
    throw new Error(message);
  }
  if (!res.body) {
    throw new Error('后端未返回流式响应体。');
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';

  const flushBlock = (rawBlock: string) => {
    const block = rawBlock.replace(/\r\n/g, '\n');
    let eventName = 'message';
    let id: string | undefined;
    const dataLines: string[] = [];
    for (const line of block.split('\n')) {
      if (!line || line.startsWith(':')) continue;
      if (line.startsWith('event:')) {
        eventName = line.slice(6).trim() || 'message';
      } else if (line.startsWith('id:')) {
        id = line.slice(3).trim();
      } else if (line.startsWith('data:')) {
        dataLines.push(line.slice(5).trimStart());
      }
    }
    if (dataLines.length > 0) {
      options.onFrame({ event: eventName, id, data: dataLines.join('\n') });
    }
  };

  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const normalized = buffer.replace(/\r\n/g, '\n');
    const blocks = normalized.split('\n\n');
    buffer = blocks.pop() ?? '';
    for (const block of blocks) {
      flushBlock(block);
    }
  }
  if (buffer.trim()) {
    flushBlock(buffer);
  }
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
    let disconnected = false;
    let lastEventId: string | undefined;
    const delivered = new Set<string>();
    while (!stopped) {
      try {
        await consumeSSEStream(endpoint, '/api/v1/live/stream', {
          method: 'GET',
          lastEventId,
          signal: controller.signal,
          onFrame: frame => {
            if (stopped) return;
            try {
              const parsed = JSON.parse(frame.data) as LiveEventMessage;
              if (parsed && typeof parsed.type === 'string') {
                attempt = 0;
                if (disconnected) {
                  disconnected = false;
                  onConnectionChange?.(true);
                }
                if (stopped) return;
                // A session snapshot may share the last replayed event's cursor.
                if (frame.id && parsed.type !== 'session' && parsed.type !== 'resync_required') {
                  if (delivered.has(frame.id)) return;
                  delivered.add(frame.id);
                  if (delivered.size > 256) delivered.delete(delivered.values().next().value!);
                }
                if (frame.id) lastEventId = frame.id;
                onEvent(parsed);
              }
            } catch {
              // Ignore malformed frames or heartbeats.
            }
          },
        });
      } catch {
        // Reconnect with bounded backoff unless explicitly unsubscribed.
      }
      if (stopped) break;
      if (!disconnected) {
        disconnected = true;
        onConnectionChange?.(false);
        if (stopped) break;
      }
      attempt += 1;
      const delayMs = Math.min(5000, 600 * attempt);
      await new Promise<void>(resolve => {
        const finish = () => {
          clearTimeout(timer);
          controller.signal.removeEventListener('abort', finish);
          resolve();
        };
        const timer = setTimeout(finish, delayMs);
        controller.signal.addEventListener('abort', finish, { once: true });
      });
    }
  }

  void runLoop();
  return () => {
    stopped = true;
    controller.abort();
  };
}
