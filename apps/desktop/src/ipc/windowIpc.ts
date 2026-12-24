import { type BrowserWindow, ipcMain, nativeTheme } from 'electron';
import {
  applyOverlayClickThrough,
  getOverlayPreferences, fitOverlayWindow, loadOverlayPreferences, saveOverlayPreferences,
  normalizeOverlayPatch,
  type OverlayPreferences,
} from '../windows/overlayWindow';

export interface WindowIpcAccessors {
  mainWindow: () => BrowserWindow | null;
  overlayWindow: () => BrowserWindow | null;
}

export function broadcastOverlayPreferences(accessors: WindowIpcAccessors, prefs: OverlayPreferences): void {
  for (const win of [accessors.mainWindow(), accessors.overlayWindow()]) {
    if (win && !win.isDestroyed() && !win.webContents.isCrashed()) {
      win.webContents.send('overlay:preferences', prefs);
    }
  }
}

export function updateOverlayPreferences(
  accessors: WindowIpcAccessors,
  patch: Partial<OverlayPreferences>,
): OverlayPreferences {
  const prefs = normalizeOverlayPatch(patch);
  applyOverlayClickThrough(accessors.overlayWindow(), prefs.clickThrough);
  saveOverlayPreferences(accessors.overlayWindow());
  broadcastOverlayPreferences(accessors, prefs);
  return prefs;
}

export function registerWindowIpc(accessors: WindowIpcAccessors): void {
  ipcMain.handle('window:minimize', event => {
    const win = accessors.mainWindow();
    if (!win || win.isDestroyed() || event.sender !== win.webContents) return;
    win.minimize();
  });

  ipcMain.handle('window:toggle-maximize', event => {
    const win = accessors.mainWindow();
    if (!win || win.isDestroyed() || event.sender !== win.webContents) return { maximized: false };
    if (win.isMaximized()) {
      win.unmaximize();
    } else {
      win.maximize();
    }
    return { maximized: win.isMaximized() };
  });

  ipcMain.handle('window:close', event => {
    const win = accessors.mainWindow();
    if (!win || win.isDestroyed() || event.sender !== win.webContents) return;
    win.close();
  });

  ipcMain.handle('window:platform-info', () => {
    const win = accessors.mainWindow();
    return {
      platform: process.platform,
      isMaximized: Boolean(win && !win.isDestroyed() && win.isMaximized()),
      systemTheme: nativeTheme.shouldUseDarkColors ? 'dark' : 'light',
    };
  });

  loadOverlayPreferences();
  ipcMain.handle('overlay:content-height', (event, height: number) => {
    const overlay = accessors.overlayWindow();
    if (!overlay || overlay.isDestroyed() || event.sender !== overlay.webContents || !Number.isFinite(height) || height <= 0) return;
    fitOverlayWindow(overlay, height);
  });
  ipcMain.handle('overlay:get-preferences', () => getOverlayPreferences());

  ipcMain.handle('overlay:set-preferences', (event, patch: Partial<OverlayPreferences>) => {
    const main = accessors.mainWindow();
    const overlay = accessors.overlayWindow();
    if (event.sender !== main?.webContents && event.sender !== overlay?.webContents) {
      throw new Error('悬浮条偏好仅允许由应用窗口修改。');
    }
    return updateOverlayPreferences(accessors, patch ?? {});
  });

  ipcMain.handle('overlay:set-passthrough', (event, ignore: boolean) => {
    const overlay = accessors.overlayWindow();
    if (!overlay || overlay.isDestroyed() || event.sender !== overlay.webContents) return;
    if (!getOverlayPreferences().clickThrough) {
      applyOverlayClickThrough(overlay, false);
      return;
    }
    applyOverlayClickThrough(overlay, ignore === true);
  });

  nativeTheme.on('updated', () => {
    const systemTheme = nativeTheme.shouldUseDarkColors ? 'dark' : 'light';
    const main = accessors.mainWindow();
    if (main && !main.isDestroyed()) {
      main.setBackgroundColor(systemTheme === 'dark' ? '#141518' : '#f5f5f7');
    }
    for (const win of [accessors.mainWindow(), accessors.overlayWindow()]) {
      if (win && !win.isDestroyed() && !win.webContents.isCrashed()) {
        win.webContents.send('theme:system', { systemTheme });
      }
    }
  });
}
