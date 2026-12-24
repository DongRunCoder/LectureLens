import { afterEach, expect, it, vi } from 'vitest';
import { fetchAnkiCsvText } from './studyApi';

afterEach(() => { vi.unstubAllGlobals(); });

it('keeps the existing browser download at one UTF-8 BOM with either server format', async () => {
  const plain = 'Front,Back,Tags\n"矩阵, A",\\(x\\),math\n';
  const urls: string[] = [];
  vi.stubGlobal('fetch', async (url: string) => {
    urls.push(url);
    return new Response((url.includes('bom=1') ? '\ufeff' : '') + plain);
  });
  const ep = { baseUrl: 'http://localhost', token: 'test' };
  for (const options of [undefined, { format: 'mathjax' as const, bom: true }]) {
    const text = await fetchAnkiCsvText(ep, 'c', options);
    expect(text).toBe(plain);
    const downloaded = new TextEncoder().encode('\ufeff' + text);
    expect([...downloaded.slice(0, 4)]).toEqual([239, 187, 191, 70]);
  }
  expect(urls[0]).toMatch(/anki\.csv$/);
  expect(urls[1]).toMatch(/anki\.csv\?format=mathjax&bom=1$/);
});
