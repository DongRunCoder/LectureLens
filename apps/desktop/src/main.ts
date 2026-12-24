import { app, type BrowserWindow, dialog, globalShortcut, ipcMain } from 'electron';
import { RecordingShortcuts } from './shortcuts';
import { randomUUID } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { isAbsolute, join, resolve } from 'node:path';
import { registerWindowIpc, updateOverlayPreferences } from './ipc/windowIpc';
import { startWorkspaceIpc, stopWorkspace, dataMaintenance, recordingActive, abandonCapture } from './ipc/workspaceIpc';
import { createMainWindow, resolvePreloadPath } from './windows/mainWindow';
import { createOverlayWindow } from './windows/overlayWindow';

let mainWindow: BrowserWindow | null = null;
let overlayWindow: BrowserWindow | null = null;
let preparingQuit = false;
let allowQuit = false;

const devServerUrl = app.isPackaged ? undefined : process.env.LECTURE_LENS_DEV_URL;
const customProfile = app.commandLine.getSwitchValue('user-data-dir');
if (customProfile && isAbsolute(customProfile)) {
  mkdirSync(customProfile, { recursive: true });
  app.setPath('userData', customProfile);
  app.setPath('sessionData', customProfile);
}

function resolveRepoRoot(): string {
  return resolve(__dirname, '../../..');
}

function resolveWebPage(name: string): string {
  return app.isPackaged
    ? join(app.getAppPath(), 'web', name)
    : join(resolveRepoRoot(), 'apps', 'web', 'dist', name);
}

const windowAccessors = {
  mainWindow: () => mainWindow,
  overlayWindow: () => overlayWindow,
};

function toggleOverlay(): { visible: boolean } {
  if (!overlayWindow || overlayWindow.isDestroyed()) {
    overlayWindow = createOverlayWindow({
      preloadPath: resolvePreloadPath(__dirname),
      devServerUrl,
      webPagePath: resolveWebPage('overlay.html'),
      onClosed: () => { overlayWindow = null; },
    });
  }
  if (overlayWindow.isVisible()) {
    overlayWindow.hide();
    return { visible: false };
  }
  overlayWindow.showInactive();
  return { visible: true };
}

function broadcastShortcut(action: string): void {
  if (dataMaintenance) return;
  for (const win of [mainWindow, overlayWindow]) {
    if (win && !win.isDestroyed()) {
      win.webContents.send('shortcut:action', action);
    }
  }
}

function finishRecordingBeforeQuit(): Promise<boolean> {
  if (!recordingActive || !mainWindow || mainWindow.isDestroyed() || mainWindow.webContents.isCrashed()) {
    return Promise.resolve(true);
  }
  const sender = mainWindow.webContents;
  const requestId = randomUUID();
  return new Promise(resolveResult => {
    const finish = (ready: boolean) => {
      clearTimeout(timer);
      ipcMain.removeListener('recording:close-result', receive);
      resolveResult(ready);
    };
    const receive = (event: Electron.IpcMainEvent, id: string, ready: boolean) => {
      if (event.sender === sender && id === requestId) finish(ready === true);
    };
    const timer = setTimeout(() => finish(!recordingActive || sender.isDestroyed() || sender.isCrashed()), 15_000);
    ipcMain.on('recording:close-result', receive);
    try { sender.send('recording:prepare-close', requestId); } catch { finish(false); }
  });
}

const shortcuts = new RecordingShortcuts(globalShortcut, action => {
  if (action === 'overlay:toggle') toggleOverlay();
  else if (action === 'overlay:unlock') updateOverlayPreferences(windowAccessors, { clickThrough: false });
  else broadcastShortcut(action);
});

function captureChanged(active: boolean) {
  shortcuts.setActive(active);
  const status = shortcuts.status();
  for (const win of [mainWindow, overlayWindow]) {
    if (win && !win.isDestroyed() && !win.webContents.isCrashed()) {
      win.webContents.send('shortcut:status', status);
    }
  }
}

if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.on('second-instance', () => {
    if (mainWindow) {
      if (mainWindow.isMinimized()) mainWindow.restore();
      mainWindow.focus();
    }
  });

  app.whenReady().then(async () => {
    await startWorkspaceIpc(windowAccessors.mainWindow, windowAccessors.overlayWindow, () => preparingQuit, captureChanged);
    ipcMain.handle('overlay:toggle', () => toggleOverlay());
    registerWindowIpc(windowAccessors);
    mainWindow = createMainWindow({
      preloadPath: resolvePreloadPath(__dirname),
      devServerUrl,
      webPagePath: resolveWebPage('index.html'),
      isQuitting: () => allowQuit || preparingQuit,
      onAbandonCapture: abandonCapture,
      onClosed: () => {
        shortcuts.setActive(false);
        mainWindow = null;
        if (overlayWindow && !overlayWindow.isDestroyed()) overlayWindow.close();
      },
    });
    ipcMain.handle('shortcut:status', () => shortcuts.status());
  }).catch(err => {
    console.error('LectureLens desktop boot failed:', err);
    if (app.isPackaged) {
      dialog.showErrorBox('LectureLens 无法启动', err instanceof Error ? err.message : '本地服务启动失败。');
    }
    app.quit();
  });

  app.on('before-quit', event => {
    if (allowQuit) return;
    event.preventDefault();
    if (preparingQuit || dataMaintenance) return;
    preparingQuit = true;
    void finishRecordingBeforeQuit().then(async ready => {
      if (!ready) return;
      shortcuts.setActive(false);
      try {
        await stopWorkspace();
      } finally {
        allowQuit = true;
        app.quit();
      }
    }).catch(err => {
      console.error('LectureLens desktop shutdown failed:', err);
    }).finally(() => { preparingQuit = false; });
  });

  app.on('window-all-closed', () => app.quit());
}
