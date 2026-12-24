import type { Display, NativeImage, Rectangle } from 'electron';
import type { OverlayPreferences } from './windows/overlayWindow';

export function readOverlay(raw: string): { prefs?: Partial<OverlayPreferences>; bounds?: Rectangle } {
  try {
    const { prefs, bounds } = JSON.parse(raw);
    const result = { prefs: prefs && typeof prefs === 'object' ? prefs : undefined };
    if (bounds && [bounds.x, bounds.y, bounds.width, bounds.height].every(Number.isSafeInteger) &&
        bounds.width > 0 && bounds.height > 0 && Math.abs(bounds.x) < 100000 && Math.abs(bounds.y) < 100000) {
      return { ...result, bounds };
    }
    return result;
  } catch { return {}; }
}

export function fitOverlay(area: Rectangle, old?: Rectangle, requested?: number): Rectangle {
  const width = Math.min(area.width, Math.max(420, old?.width ?? Math.min(800, Math.round(area.width * .54))));
  const height = Math.min(area.height, Math.max(132, Math.ceil(requested ?? old?.height ?? 184)));
  const left = old?.x ?? area.x + Math.round((area.width - width) / 2);
  const bottom = old ? old.y + old.height : area.y + area.height - 24;
  return {
    x: Math.max(area.x, Math.min(area.x + area.width - width, left)),
    y: Math.max(area.y, Math.min(area.y + area.height - height, bottom - height)),
    width, height,
  };
}

export function captureSize(display: Pick<Display, 'size' | 'scaleFactor'>) {
  const { size, scaleFactor } = display;
  const scale = Math.min(scaleFactor, 8192 / Math.max(size.width, size.height));
  return { width: Math.round(size.width * scale), height: Math.round(size.height * scale) };
}

export function chooseSource<T extends { display_id: string }>(sources: T[], id: number) {
  return sources.find(src => src.display_id === String(id)) ??
    (sources.length === 1 && !sources[0]?.display_id ? sources[0] : undefined);
}

function shrink(image: NativeImage, edge: number) {
  const { width, height } = image.getSize();
  const factor = Math.min(1, edge / Math.max(width, height));
  if (factor === 1) return image;
  return image.resize({ width: Math.max(1, Math.round(width * factor)), height: Math.max(1, Math.round(height * factor)), quality: 'best' });
}

export function captureImages(image: NativeImage) {
  const maxBytes = 15 * 1024 * 1024 - 64 * 1024; // leave room for multipart fields
  let original = image;
  let bytes = image.toPNG();
  for (const edge of [3840, 3072, 2560, 2048, 1600]) {
    if (bytes.length <= maxBytes) break;
    original = shrink(image, edge);
    bytes = original.toPNG();
  }
  if (!bytes.length || bytes.length > maxBytes) throw new Error('截图超出大小限制，请缩小截取范围。');
  return { ok: true, pngBase64: bytes.toString('base64'), ...original.getSize(),
    ocrPngBase64: shrink(original, 2048).toPNG().toString('base64'), compressed: original !== image,
    warning: original === image ? undefined : '原图超过上传限制，已缩小截图。' };
}
