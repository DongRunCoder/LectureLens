import { app, BrowserWindow, desktopCapturer, globalShortcut, ipcMain, screen, session, shell } from 'electron';
import { join, resolve } from 'node:path';
import { SecretStore } from './secretStore';
import { SidecarManager, type SecretPayload } from './sidecar';

let mainWindow: BrowserWindow | null = null;
let overlayWindow: BrowserWindow | null = null;
let sidecar: SidecarManager | null = null;
let secretStore: SecretStore | null = null;
let preferredCaptureSourceId: string | null = null;
let quitting = false;

const devServerUrl = process.env.LECTURE_LENS_DEV_URL;

function resolveRepoRoot(): string {
  return resolve(__dirname, '../../..');
}

function resolveCoreBinary(): string {
  if (process.env.LECTURE_LENS_CORE_BIN) return process.env.LECTURE_LENS_CORE_BIN;
  const binName = process.platform === 'win32' ? 'lecture-lens-core.exe' : 'lecture-lens-core';
  return join(resolveRepoRoot(), '.tools', 'bin', binName);
}

function resolveWorkerDir(): string {
  return process.env.LECTURE_LENS_WORKER_DIR ?? join(resolveRepoRoot(), 'services', 'py-worker');
}

function secureWindow(win: BrowserWindow): void {
  win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  win.webContents.on('will-navigate', (event, targetUrl) => {
    if (devServerUrl && targetUrl.startsWith(devServerUrl)) return;
    if (targetUrl.startsWith('file://')) return;
    event.preventDefault();
  });
}

function createMainWindow(): BrowserWindow {
  const win = new BrowserWindow({
    width: 1180,
    height: 780,
    minWidth: 760,
    minHeight: 560,
    title: 'LectureLens',
    webPreferences: {
      preload: join(__dirname, 'preload.js'),
      contextIsolation: true,
      sandbox: true,
      nodeIntegration: false,
    },
  });
  secureWindow(win);
  if (devServerUrl) {
    void win.loadURL(devServerUrl);
  } else {
    void win.loadFile(join(resolveRepoRoot(), 'apps', 'web', 'dist', 'index.html'));
  }
  win.on('closed', () => {
    mainWindow = null;
    if (overlayWindow && !overlayWindow.isDestroyed()) overlayWindow.close();
  });
  return win;
}

function createOverlayWindow(): BrowserWindow {
  const { workArea } = screen.getPrimaryDisplay();
  const width = Math.min(760, Math.max(460, Math.round(workArea.width * 0.52)));
  const height = 152;
  const x = Math.round(workArea.x + (workArea.width - width) / 2);
  const y = Math.round(workArea.y + workArea.height - height - 24);

  const win = new BrowserWindow({
    width,
    height,
    x,
    y,
    frame: false,
    transparent: true,
    alwaysOnTop: true,
    skipTaskbar: true,
    resizable: true,
    show: false,
    webPreferences: {
      preload: join(__dirname, 'preload.js'),
      contextIsolation: true,
      sandbox: true,
      nodeIntegration: false,
    },
  });
  secureWindow(win);
  win.setAlwaysOnTop(true, 'floating');
  if (devServerUrl) {
    void win.loadURL(`${devServerUrl.replace(/\/$/, '')}/overlay.html`);
  } else {
    void win.loadFile(join(resolveRepoRoot(), 'apps', 'web', 'dist', 'overlay.html'));
  }
  win.on('closed', () => { overlayWindow = null; });
  return win;
}

function toggleOverlay(): { visible: boolean } {
  if (!overlayWindow || overlayWindow.isDestroyed()) {
    overlayWindow = createOverlayWindow();
  }
  if (overlayWindow.isVisible()) {
    overlayWindow.hide();
    return { visible: false };
  }
  overlayWindow.showInactive();
  return { visible: true };
}

function broadcastShortcut(action: string): void {
  for (const win of [mainWindow, overlayWindow]) {
    if (win && !win.isDestroyed()) {
      win.webContents.send('shortcut:action', action);
    }
  }
}

function registerShortcuts(): void {
  globalShortcut.register('CommandOrControl+Shift+L', () => {
    toggleOverlay();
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
    const dataDir = join(app.getPath('userData'), 'data');
    secretStore = new SecretStore(dataDir);
    sidecar = new SidecarManager({
      binaryPath: resolveCoreBinary(),
      dataDir,
      workerDir: resolveWorkerDir(),
    });
    await sidecar.start();
    const cachedSecrets = secretStore.load();
    if (Object.keys(cachedSecrets).length > 0) {
      await sidecar.syncSecrets(cachedSecrets);
    }

    ipcMain.handle('core:get-endpoint', () => {
      const ep = sidecar!.getEndpoint();
      return { baseUrl: ep.baseUrl, token: ep.token };
    });
    ipcMain.handle('overlay:toggle', () => toggleOverlay());
    ipcMain.handle('secrets:save', async (_event, payload: SecretPayload) => {
      const saved = secretStore!.save(payload);
      await sidecar!.syncSecrets(saved.merged);
      return { saved: true, encryptedWithOS: saved.encryptedWithOS };
    });
    ipcMain.handle('shell:open-external', async (_event, rawUrl: string) => {
      const allowed = ['https://bailian.console.aliyun.com/', 'https://platform.deepseek.com/', 'https://cloud.siliconflow.cn/'];
      if (typeof rawUrl !== 'string' || !allowed.some(prefix => rawUrl.startsWith(prefix))) {
        return { opened: false };
      }
      await shell.openExternal(rawUrl);
      return { opened: true };
    });
    ipcMain.handle('audio:list-sources', async () => {
      const sources = await desktopCapturer.getSources({ types: ['screen', 'window'], thumbnailSize: { width: 0, height: 0 } });
      return sources.slice(0, 24).map(src => ({
        id: src.id,
        name: src.name,
        kind: src.id.startsWith('screen:') ? 'screen' : 'window',
      }));
    });
    ipcMain.handle('audio:select-source', (_event, sourceId: string | null) => {
      preferredCaptureSourceId = typeof sourceId === 'string' && sourceId.trim() ? sourceId.trim() : null;
      return { selected: preferredCaptureSourceId };
    });
    ipcMain.handle('screen:capture-png', async () => {
      const sources = await desktopCapturer.getSources({
        types: ['screen'],
        thumbnailSize: { width: 1600, height: 1000 },
      });
      const primary = sources[0];
      if (!primary) return { ok: false, pngBase64: '' };
      return { ok: true, pngBase64: primary.thumbnail.toPNG().toString('base64') };
    });

    session.defaultSession.setDisplayMediaRequestHandler(async (_request, callback) => {
      try {
        const sources = await desktopCapturer.getSources({ types: ['screen', 'window'], thumbnailSize: { width: 0, height: 0 } });
        const chosen = (preferredCaptureSourceId && sources.find(s => s.id === preferredCaptureSourceId))
          ?? sources.find(s => s.id.startsWith('screen:'))
          ?? sources[0];
        if (!chosen) {
          callback({});
          return;
        }
        callback({ video: chosen, audio: 'loopback' });
      } catch {
        callback({});
      }
    });

    mainWindow = createMainWindow();
    registerShortcuts();
  }).catch(err => {
    console.error('LectureLens desktop boot failed:', err);
    app.quit();
  });

  app.on('before-quit', event => {
    if (quitting) return;
    quitting = true;
    globalShortcut.unregisterAll();
    if (sidecar) {
      event.preventDefault();
      void sidecar.stop().finally(() => app.quit());
    }
  });

  app.on('window-all-closed', () => {
    app.quit();
  });
}
