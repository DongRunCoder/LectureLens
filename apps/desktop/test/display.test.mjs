import assert from 'node:assert/strict';
import test from 'node:test';
import { createRequire } from 'node:module';
const { fitOverlay, captureSize, chooseSource, captureImages, readOverlay } = createRequire(import.meta.url)('../dist/display.js');
const area = { x: -1920, y: -200, width: 1920, height: 1040 };

test('overlay grows up and remains on screen after unplug or corrupt saved bounds', () => {
  const old = { x: -1400, y: 530, width: 680, height: 210 };
  assert.deepEqual(fitOverlay(area, old, 360), { ...old, y: 380, height: 360 });
  const placed = fitOverlay({ ...area, x: 0 }, old, 3000);
  assert.equal(placed.x, 0);
  assert.equal(placed.y, -200);
  assert.equal(placed.height, 1040);
  for (const bad of ['{', 'null', '{"bounds":{"x":null}}']) assert.equal(readOverlay(bad).bounds, undefined);
  assert.deepEqual(readOverlay(JSON.stringify({bounds: old})).bounds, old);
});
test('screen source follows explicit display, 4K physical size and safe single-screen fallback', () => {
  const sources = [{ display_id: '1' }, { display_id: '3' }];
  assert.equal(chooseSource(sources, 3), sources[1]);
  assert.equal(chooseSource(sources, 2), undefined);
  assert.equal(chooseSource([{ display_id: '' }], 1)?.display_id, '');
  assert.deepEqual(captureSize({ size: { width: 2560, height: 1440 }, scaleFactor: 1.5 }), { width: 3840, height: 2160 });
});
test('original and OCR thumbnail differ, bounded PNG compression is reported', () => {
  const image = width => ({
    getSize: () => ({ width, height: Math.round(width * .5625) }),
    toPNG: () => Buffer.from(String(width)), resize: ({ width }) => image(width),
  });
  const full = captureImages(image(3840));
  assert.equal(Buffer.from(full.pngBase64, 'base64').toString(), '3840');
  assert.equal(Buffer.from(full.ocrPngBase64, 'base64').toString(), '2048');
  assert.equal(full.compressed, false);
  const large = captureImages({ ...image(3840), toPNG: () => Buffer.alloc(15 * 1024 * 1024) });
  assert.equal(large.compressed, true);
  assert.ok(large.warning);
});
