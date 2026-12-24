import { app, type BrowserWindow, dialog, globalShortcut, ipcMain, Notification, powerMonitor, powerSaveBlocker } from 'electron';
import { RecordingShortcuts, CapturePower, shortcutBindings } from './shortcuts';
import { randomUUID } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync, renameSync } from 'node:fs';
import { isAbsolute, join, resolve } from 'node:path';
import { registerWindowIpc, updateOverlayPreferences } from './ipc/windowIpc';
import { startWorkspaceIpc, stopWorkspace, dataMaintenance, recordingActive, abandonCapture, suspendCapture, checkWakeSession } from './ipc/workspaceIpc';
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

function notifyOverlayVisibility(): void {
  if (mainWindow && !mainWindow.isDestroyed() && !mainWindow.webContents.isDestroyed()) {
    mainWindow.webContents.send('overlay:visibility', Boolean(overlayWindow?.isVisible()));
  }
}

function toggleOverlay(): { visible: boolean } {
  if (!overlayWindow || overlayWindow.isDestroyed()) {
    overlayWindow = createOverlayWindow({
      preloadPath: resolvePreloadPath(__dirname),
      devServerUrl,
      webPagePath: resolveWebPage('overlay.html'),
      onClosed: () => { overlayWindow = null; notifyOverlayVisibility(); },
    });
    overlayWindow.on('show', notifyOverlayVisibility);
    overlayWindow.on('hide', notifyOverlayVisibility);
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

const power = new CapturePower(powerSaveBlocker);

function interrupted() {
  if (Notification.isSupported()) {
    new Notification({ title: 'LectureLens', body: '录音已中断，请检查麦克风和录音状态。', silent: true }).show();
  }
}

function sendPower(state: 'suspend' | 'resume', sessionConfirmed = false) {
  const target = mainWindow?.webContents;
  if (target && !target.isDestroyed() && !target.isCrashed()) {
    target.send('power:state', { state, recordingActive, sessionConfirmed, requiresDeviceCheck: state === 'resume' && recordingActive });
  }
}

function registerPowerAndShortcuts() {
  const file = join(app.getPath('userData'), 'shortcuts.json');
  try { shortcuts.configure(JSON.parse(readFileSync(file, 'utf8'))); } catch { /* Missing or invalid preferences use defaults. */ }
  ipcMain.handle('shortcut:configure', (event, value: unknown) => {
    if (event.sender !== mainWindow?.webContents) throw new Error('请在课程窗口设置快捷键。');
    const keys = shortcutBindings(value);
    writeFileSync(file + '.tmp', JSON.stringify(keys), { flush: true });
    renameSync(file + '.tmp', file);
    shortcuts.configure(keys);
    captureChanged(shortcuts.status().active);
    return shortcuts.status();
  });
  ipcMain.handle('recording:interrupted', event => {
    if (event.sender === mainWindow?.webContents && recordingActive) {
      suspendCapture();
      interrupted();
    }
  });
  powerMonitor.on('suspend', () => {
    sendPower('suspend');
    if (power.suspend()) suspendCapture();
  });
  powerMonitor.on('resume', () => {
    power.wake();
    void checkWakeSession().catch(() => false).then(ok => sendPower('resume', ok));
  });
}

function captureChanged(active: boolean) {
  try { power.active(active); } catch { console.warn('无法设置防休眠状态。'); }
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
    registerPowerAndShortcuts();
    await startWorkspaceIpc(windowAccessors.mainWindow, windowAccessors.overlayWindow, () => preparingQuit, captureChanged);
    ipcMain.handle('overlay:toggle', () => toggleOverlay());
    registerWindowIpc(windowAccessors);
    mainWindow = createMainWindow({
      preloadPath: resolvePreloadPath(__dirname),
      devServerUrl,
      webPagePath: resolveWebPage('index.html'),
      isQuitting: () => allowQuit || preparingQuit,
      onAbandonCapture: () => {
        if (recordingActive) interrupted();
        return abandonCapture();
      },
      onClosed: () => {
        captureChanged(false);
        mainWindow = null;
        if (overlayWindow && !overlayWindow.isDestroyed()) overlayWindow.close();
      },
    });
    mainWindow.webContents.on('did-finish-load', notifyOverlayVisibility);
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
      captureChanged(false);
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
