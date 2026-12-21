import { BrowserWindow, screen } from 'electron';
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
  const { workArea } = screen.getPrimaryDisplay();
  const width = Math.min(800, Math.max(480, Math.round(workArea.width * 0.54)));
  const height = 184;
  const x = Math.round(workArea.x + (workArea.width - width) / 2);
  const y = Math.round(workArea.y + workArea.height - height - 24);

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
  win.setAlwaysOnTop(true, 'floating');
  applyOverlayClickThrough(win, currentPrefs.clickThrough);

  if (options.devServerUrl) {
    void win.loadURL(`${options.devServerUrl.replace(/\/$/, '')}/overlay.html`);
  } else {
    void win.loadFile(options.webPagePath);
  }

  win.on('closed', () => {
    options.onClosed();
  });

  return win;
}
