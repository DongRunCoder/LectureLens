import { app, type BrowserWindow, dialog, globalShortcut, ipcMain } from 'electron';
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

function registerShortcuts(): void {
  globalShortcut.register('CommandOrControl+Shift+L', () => {
    toggleOverlay();
  });
  globalShortcut.register('CommandOrControl+Shift+U', () => {
    updateOverlayPreferences(windowAccessors, { clickThrough: false });
  });
  const actions: Array<[string, string]> = [
    ['Alt+1', 'bookmark:confused'],
    ['Alt+2', 'bookmark:important'],
    ['Alt+3', 'bookmark:ddl'],
    ['Alt+M', 'live:catchup'],
    ['Alt+S', 'snapshot:capture'],
  ];
  for (const [accelerator, action] of actions) {
    globalShortcut.register(accelerator, () => broadcastShortcut(action));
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
    await startWorkspaceIpc(windowAccessors.mainWindow, windowAccessors.overlayWindow, () => preparingQuit);
    ipcMain.handle('overlay:toggle', () => toggleOverlay());
    registerWindowIpc(windowAccessors);
    mainWindow = createMainWindow({
      preloadPath: resolvePreloadPath(__dirname),
      devServerUrl,
      webPagePath: resolveWebPage('index.html'),
      isQuitting: () => allowQuit || preparingQuit,
      onAbandonCapture: abandonCapture,
      onClosed: () => {
        mainWindow = null;
        if (overlayWindow && !overlayWindow.isDestroyed()) overlayWindow.close();
      },
    });
    registerShortcuts();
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
      globalShortcut.unregisterAll();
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
