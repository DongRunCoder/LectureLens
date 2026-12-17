import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { FloatingOverlay } from '../../overlay';
import type { DesktopBridge } from '../../shared/desktop';
import { encodeWav16kMono } from './audioRecorder';

describe('Phase 1b WAV Encoder & Floating Overlay Live SSE', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('encodes 16kHz mono PCM WAV with valid RIFF/WAVE header', async () => {
    const samples = new Float32Array(4800);
    for (let i = 0; i < samples.length; i++) {
      samples[i] = Math.sin((2 * Math.PI * 440 * i) / 48000) * 0.5;
    }
    const blob = encodeWav16kMono([samples], 48000);
    expect(blob.type).toBe('audio/wav');
    const buf = await blob.arrayBuffer();
    const bytes = new Uint8Array(buf);
    expect(String.fromCharCode(...bytes.slice(0, 4))).toBe('RIFF');
    expect(String.fromCharCode(...bytes.slice(8, 12))).toBe('WAVE');
    const view = new DataView(buf);
    expect(view.getUint16(22, true)).toBe(1); // mono
    expect(view.getUint32(24, true)).toBe(16000); // 16kHz
    expect(buf.byteLength).toBe(44 + 1600 * 2);
  });

  it('streams live bilingual subtitles into FloatingOverlay and posts one-tap bookmark', async () => {
    let postedBody: Record<string, unknown> | null = null;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.endsWith('/api/v1/live/stream')) {
        const enc = new TextEncoder();
        const stream = new ReadableStream({
          start(controller) {
            controller.enqueue(enc.encode(
              'data: {"type":"session","data":{"active":true,"lecture_id":"lec-9","lecture_title":"Week 4 SVD","elapsed_ms":65000,"pending_offline":0,"updated_at":""}}\n\n' +
              'data: {"type":"segment","data":{"id":"s1","lecture_id":"lec-9","seq_index":0,"start_ms":60000,"end_ms":65000,"raw_text":"Singular value decomposition factorizes any matrix.","zh_translation":"奇异值分解可以分解任意矩阵。","repair_confidence":1,"is_user_verified":false,"created_at":""}}\n\n',
            ));
          },
        });
        return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      if (url.endsWith('/api/v1/lectures/lec-9/bookmarks') && init?.method === 'POST') {
        postedBody = JSON.parse(String(init.body));
        return new Response(JSON.stringify({ id: 'b1', lecture_id: 'lec-9', ...postedBody }), { status: 201 });
      }
      return new Response('{}', { status: 200 });
    });

    const bridge: DesktopBridge = {
      getCoreEndpoint: vi.fn().mockResolvedValue({ baseUrl: 'http://127.0.0.1:41234', token: 'tok' }),
      toggleOverlay: vi.fn().mockResolvedValue({ visible: false }),
      saveSecrets: vi.fn().mockResolvedValue({ saved: true, encryptedWithOS: true }),
      onShortcutAction: vi.fn().mockReturnValue(() => {}),
    };

    render(<FloatingOverlay bridge={bridge} />);

    await waitFor(() => {
      expect(screen.getByText('Singular value decomposition factorizes any matrix.')).toBeInTheDocument();
      expect(screen.getByText('奇异值分解可以分解任意矩阵。')).toBeInTheDocument();
    });

    await userEvent.click(screen.getByTitle('没听懂 (Alt+1)'));
    await waitFor(() => {
      expect(postedBody).toEqual({ tag: 'confused', timestamp_ms: 65000, note: '悬浮条一键打点' });
    });
  });
});
