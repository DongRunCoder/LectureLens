import { readFileSync, renameSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { fitOverlay, readOverlay } from '../display';
import { app, BrowserWindow, screen, type Rectangle } from 'electron';
import { secureWindow } from './mainWindow';

export interface OverlayPreferences {
  opacity: number;
  fontSize: 'sm' | 'md' | 'lg';
  clickThrough: boolean;
}

export interface OverlayWindowOptions {
  preloadPath: string;
  devServerUrl?: string;
  webPagePath: string;
  onClosed: () => void;
}

const DEFAULT_PREFS: OverlayPreferences = {
  opacity: 0.92,
  fontSize: 'md',
  clickThrough: false,
};

let currentPrefs: OverlayPreferences = { ...DEFAULT_PREFS };

let savedBounds: Rectangle | undefined;
const prefsFile = () => join(app.getPath('userData'), 'overlay.json');

export function loadOverlayPreferences() {
  try {
    const loaded = readOverlay(readFileSync(prefsFile(), 'utf8'));
    savedBounds = loaded.bounds;
    normalizeOverlayPatch(loaded.prefs ?? {});
  } catch { /* First start uses defaults. */ }
}

export function saveOverlayPreferences(win: BrowserWindow | null) {
  if (win && !win.isDestroyed()) savedBounds = win.getBounds();
  const file = prefsFile();
  try {
    writeFileSync(file + '.tmp', JSON.stringify({ prefs: currentPrefs, bounds: savedBounds }), { flush: true });
    renameSync(file + '.tmp', file);
  } catch { console.warn('无法保存悬浮条位置。'); }
}

export function fitOverlayWindow(win: BrowserWindow, height?: number) {
  if (win.isDestroyed()) return;
  const current = win.getBounds();
  const area = screen.getDisplayMatching(current).workArea;
  const next = fitOverlay(area, current, height);
  if (current.x !== next.x || current.y !== next.y || current.width !== next.width || current.height !== next.height) {
    win.setBounds(next);
  }
}

export function getOverlayPreferences(): OverlayPreferences {
  return { ...currentPrefs };
}

export function normalizeOverlayPatch(patch: Partial<OverlayPreferences>): OverlayPreferences {
  const next: OverlayPreferences = { ...currentPrefs };
  if (typeof patch.opacity === 'number' && Number.isFinite(patch.opacity)) {
    next.opacity = Math.min(1, Math.max(0.45, Math.round(patch.opacity * 100) / 100));
  }
  if (patch.fontSize === 'sm' || patch.fontSize === 'md' || patch.fontSize === 'lg') {
    next.fontSize = patch.fontSize;
  }
  if (typeof patch.clickThrough === 'boolean') {
    next.clickThrough = patch.clickThrough;
  }
  currentPrefs = next;
  return { ...currentPrefs };
}

export function applyOverlayClickThrough(win: BrowserWindow | null, ignore: boolean): void {
  if (!win || win.isDestroyed()) return;
  if (ignore) {
    win.setIgnoreMouseEvents(true, { forward: true });
  } else {
    win.setIgnoreMouseEvents(false);
  }
}

export function createOverlayWindow(options: OverlayWindowOptions): BrowserWindow {
  const { workArea } = savedBounds ? screen.getDisplayMatching(savedBounds) : screen.getDisplayNearestPoint(screen.getCursorScreenPoint());
  const { x, y, width, height } = fitOverlay(workArea, savedBounds);

  const win = new BrowserWindow({
    width,
    height,
    minWidth: 420,
    minHeight: 132,
    x,
    y,
    frame: false,
    transparent: true,
    alwaysOnTop: true,
    skipTaskbar: true,
    resizable: true,
    hasShadow: false,
    show: false,
    webPreferences: {
      preload: options.preloadPath,
      contextIsolation: true,
      sandbox: true,
      nodeIntegration: false,
    },
  });

  secureWindow(win, options.devServerUrl);
  win.setAlwaysOnTop(true, process.platform === 'linux' ? 'floating' : 'screen-saver');
  if (process.platform === 'darwin') {
    win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true, skipTransformProcessType: true });
    win.setFullScreenable(false);
  }
  let timer: NodeJS.Timeout | undefined;
  const save = () => {
    savedBounds = win.getBounds();
    clearTimeout(timer);
    timer = setTimeout(() => saveOverlayPreferences(win), 350);
  };
  const refit = () => fitOverlayWindow(win);
  screen.on('display-removed', refit);
  screen.on('display-metrics-changed', refit);
  win.on('move', save);
  win.on('resize', save);
  applyOverlayClickThrough(win, currentPrefs.clickThrough);

  if (options.devServerUrl) {
    void win.loadURL(`${options.devServerUrl.replace(/\/$/, '')}/overlay.html`);
  } else {
    void win.loadFile(options.webPagePath);
  }

  win.on('closed', () => {
    screen.off('display-removed', refit);
    screen.off('display-metrics-changed', refit);
    clearTimeout(timer);
    saveOverlayPreferences(null);
    options.onClosed();
  });

  return win;
}
