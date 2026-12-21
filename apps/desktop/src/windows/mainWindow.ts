import { app, BrowserWindow, nativeTheme } from 'electron';
import { join } from 'node:path';

export interface MainWindowOptions {
  preloadPath: string;
  devServerUrl?: string;
  webPagePath: string;
  isQuitting: () => boolean;
  onAbandonCapture: () => Promise<void>;
  onClosed: () => void;
}

export function secureWindow(win: BrowserWindow, devServerUrl?: string): void {
  win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  win.webContents.on('will-navigate', (event, targetUrl) => {
    if (devServerUrl && targetUrl.startsWith(devServerUrl)) return;
    if (targetUrl.startsWith('file://')) return;
    event.preventDefault();
  });
}

export function createMainWindow(options: MainWindowOptions): BrowserWindow {
  const isMac = process.platform === 'darwin';
  const win = new BrowserWindow({
    width: 1280,
    height: 820,
    minWidth: 880,
    minHeight: 600,
    title: 'LectureLens',
    titleBarStyle: isMac ? 'hiddenInset' : 'hidden',
    ...(isMac ? { trafficLightPosition: { x: 16, y: 14 } } : {}),
    autoHideMenuBar: true,
    backgroundColor: nativeTheme.shouldUseDarkColors ? '#141518' : '#f5f5f7',
    webPreferences: {
      preload: options.preloadPath,
      contextIsolation: true,
      sandbox: true,
      nodeIntegration: false,
      backgroundThrottling: false,
    },
  });

  secureWindow(win, options.devServerUrl);

  const emitWindowState = () => {
    if (!win.isDestroyed() && !win.webContents.isCrashed()) {
      win.webContents.send('window:state', { isMaximized: win.isMaximized() });
    }
  };
  win.on('maximize', emitWindowState);
  win.on('unmaximize', emitWindowState);
  win.on('enter-full-screen', emitWindowState);
  win.on('leave-full-screen', emitWindowState);

  if (options.devServerUrl) {
    void win.loadURL(options.devServerUrl);
  } else {
    void win.loadFile(options.webPagePath);
  }

  win.on('close', event => {
    if (options.isQuitting()) return;
    event.preventDefault();
    app.quit();
  });

  let lastReload = -Infinity;
  win.webContents.on('render-process-gone', (_event, details) => {
    void options.onAbandonCapture().then(() => {
      if (details.reason === 'clean-exit' || options.isQuitting() || win.isDestroyed()) return;
      const now = performance.now();
      if (now - lastReload < 30_000) return;
      lastReload = now;
      win.webContents.reload();
    });
  });

  win.on('closed', () => {
    options.onClosed();
  });

  return win;
}

export function resolvePreloadPath(baseDir: string): string {
  return join(baseDir, 'preload.js');
}
