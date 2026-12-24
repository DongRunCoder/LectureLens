import { captureImages, captureSize, chooseSource } from '../display';
import { app, type BrowserWindow, desktopCapturer, dialog, ipcMain, session, shell, screen } from 'electron';
import { join, resolve } from 'node:path';
import { ProxyRefresh } from './proxy';
import { isBillingLink } from './billing';
import { registerProxyIpc, withSystemProxy, monitorProxies } from './proxyIpc';
import { holdWorkspace, runDataBackup, type DataBackupReport } from '../dataBackup';
import { CaptureGate, type CapturePhase } from '../shortcuts';
import { RecordingSpool, validSelection, type CaptureSelection, type RecordingChunk } from '../recordingSpool';
import { Profiles } from '../profiles';
import { SecretStore } from '../secretStore';
import { SidecarManager, type SecretPayload } from '../sidecar';

let stopProxies: (() => void) | undefined;
let sidecar: SidecarManager | null = null;
let secretStore: SecretStore | null = null;
let recordingSpool: RecordingSpool | null = null;
let workspaceLease: Awaited<ReturnType<typeof holdWorkspace>> | null = null;
let acquiringLease: Promise<void> | undefined;
let preferredCaptureSourceId: string | null = null;
export let recordingActive = false;
let recordingLectureId: string | undefined;
let captureSelection: CaptureSelection = {};
let capturePhase: CapturePhase | undefined;
let captureThrough = 0;
let powerPause = Promise.resolve();

let captureGate: CaptureGate | undefined;
let captureRevision = 0;
let captureRecovery = Promise.resolve();
export let dataMaintenance = false;

function resolveRepoRoot(): string {
  return resolve(__dirname, '../../../..');
}

function resolveCoreBinary(): string {
  const binName = process.platform === 'win32' ? 'lecture-lens-core.exe' : 'lecture-lens-core';
  if (app.isPackaged) return join(process.resourcesPath, binName);
  return process.env.LECTURE_LENS_CORE_BIN ?? join(resolveRepoRoot(), '.tools', 'bin', binName);
}

function resolveWorkerDir(): string {
  if (app.isPackaged) return join(process.resourcesPath, 'worker');
  return process.env.LECTURE_LENS_WORKER_DIR ?? join(resolveRepoRoot(), 'services', 'py-worker');
}

function setCaptureIntent(active: boolean, lectureId?: string, phase?: CapturePhase, selection?: CaptureSelection): void {
  if (!active || lectureId !== recordingLectureId) {
    captureSelection = {};
    captureThrough = 0;
  }
  if (selection && active) captureSelection = { ...captureSelection, ...selection };
  capturePhase = active ? phase : undefined;
  recordingActive = active;
  recordingLectureId = active ? lectureId : undefined;
  captureRevision++;
  captureGate?.intent(recordingLectureId, phase);
}

export function suspendCapture() {
  const lectureId = recordingLectureId;
  if (!lectureId || capturePhase === 'paused' || capturePhase === 'saving') return;
  setCaptureIntent(true, lectureId, 'paused');
  const revision = captureRevision;
  powerPause = (async () => {
    // Give the renderer one turn to submit the pre-suspend tail. The last
    // checkpoint remains recoverable even if Windows suspends immediately.
    await new Promise(resolve => setTimeout(resolve, 100));
    if (revision !== captureRevision || !sidecar) return;
    const ep = sidecar.getEndpoint();
    const status = await captureRequest(ep, lectureId, 'pause', AbortSignal.timeout(3000));
    if (status !== 200) throw new Error('录音暂停尚未确认。');
  })().catch(() => console.warn('本地服务未确认暂停，请在唤醒后核验。'));
}

export async function checkWakeSession() {
  await powerPause;
  const revision = captureRevision;
  if (!recordingLectureId || !sidecar) return false;
  const ep = sidecar.getEndpoint();
  if (capturePhase === 'paused') await captureRequest(ep, recordingLectureId, 'pause', AbortSignal.timeout(3000));
  const res = await fetch(ep.baseUrl + '/api/v1/live/session', {
    headers: { Authorization: 'Bearer ' + ep.token }, redirect: 'error', signal: AbortSignal.timeout(3000),
  });
  if (!res.ok) return false;
  const state = await res.json() as { active: boolean; paused: boolean; lecture_id: string; capture_id?: string };
  return revision === captureRevision && state.active && state.paused && state.lecture_id === recordingLectureId &&
    (!captureSelection.captureId || state.capture_id === captureSelection.captureId);
}

export function abandonCapture(): Promise<void> {
  const lectureId = recordingLectureId;
  const captureId = captureSelection.captureId;
  const through = captureThrough;
  setCaptureIntent(false);
  captureRecovery = captureRecovery.then(async () => {
    if (dataMaintenance) return;
    try {
      await recordingSpool?.recoverDrafts();
    } catch (err) {
      console.error('LectureLens could not yet recover the recording checkpoint:', err);
    }
    if (!lectureId || !sidecar) return;
    try {
      const ep = sidecar.getEndpoint();
      // Promotion is durable before the asynchronous upload. Include the pending
      // tail in the stop boundary so Core can accept it even if stop wins.
      let durationMs = through;
      try {
        durationMs = Math.max(through, recordingSpool?.getPendingPosition(lectureId).endMs ?? 0);
      } catch (err) {
        console.error('Cannot inspect the pending recording. Stopping at the last checkpoint.', err);
      }
      await captureRequest(ep, lectureId, 'stop', AbortSignal.timeout(5000), { capture_id: captureId, duration_ms: durationMs });
    } catch {
      // When Core is unavailable its next startup recovers interrupted lectures.
    }
  });
  return captureRecovery;
}

async function captureRequest(endpoint: { baseUrl: string; token: string }, lectureId: string, action: 'start' | 'pause' | 'stop', signal: AbortSignal,
  stop?: { capture_id?: string; duration_ms: number }) {
  const response = await fetch(`${endpoint.baseUrl}/api/v1/lectures/${encodeURIComponent(lectureId)}/live/${action}`, {
    method: 'POST', headers: { Authorization: `Bearer ${endpoint.token}`, 'Content-Type': 'application/json' }, signal,
    body: action === 'start' ? JSON.stringify({ capture_id: captureSelection.captureId,
      audio_local_only: captureSelection.audioLocalOnly, paused: capturePhase === 'paused' }) : action === 'pause'
      ? JSON.stringify({ capture_id: captureSelection.captureId, duration_ms: captureThrough }) : JSON.stringify(stop),
    redirect: 'error',
  });
  await response.body?.cancel();
  return response.status;
}

async function chooseBackupFile(win: BrowserWindow, operation: 'backup' | 'restore' | 'restore-previous'): Promise<string | undefined> {
  const filters = [{ name: 'LectureLens 备份', extensions: ['zip'] }];
  if (operation === 'backup') {
    const result = await dialog.showSaveDialog(win, {
      title: '保存 LectureLens 备份', defaultPath: `LectureLens-${new Date().toISOString().slice(0, 10)}.zip`, filters,
    });
    return result.canceled ? undefined : result.filePath;
  }
  const result = operation === 'restore-previous'
    ? await dialog.showOpenDialog(win, { title: '选择恢复前保留的工作区目录', properties: ['openDirectory'] })
    : await dialog.showOpenDialog(win, { title: '选择 LectureLens 备份', properties: ['openFile'], filters });
  if (result.canceled || !result.filePaths[0]) return undefined;
  const confirmation = await dialog.showMessageBox(win, {
    type: 'warning', buttons: ['取消', '恢复备份'], cancelId: 0, defaultId: 0,
    message: '用选定的资料恢复工作区？',
    detail: '恢复会替换当前工作区。本机密钥将继续使用，恢复前的数据会另存到同级目录。',
  });
  return confirmation.response === 1 ? result.filePaths[0] : undefined;
}

export async function startWorkspaceIpc(
  mainWindow: () => BrowserWindow | null,
  overlayWindow: () => BrowserWindow | null,
  preparingQuit: () => boolean,
  captureChanged: (active: boolean) => void,
): Promise<void> {
  registerProxyIpc(mainWindow);
  const proxies = new ProxyRefresh();
  const dataDir = join(app.getPath('userData'), 'data');
  secretStore = new SecretStore(dataDir);
  const profiles = new Profiles(app.getPath('userData'), secretStore);
  const envFile = app.isPackaged ? '' : app.commandLine.getSwitchValue('env-file');
  secretStore.configureEnv(app.isPackaged, resolveRepoRoot(), envFile || undefined);
  sidecar = new SidecarManager({
    binaryPath: resolveCoreBinary(),
    dataDir,
    workerDir: resolveWorkerDir(),
    workerPython: app.isPackaged && process.platform === 'win32' ? join(process.resourcesPath, 'python', 'python.exe') : undefined,
    autoRestart: true,
    onReady: async (endpoint, signal) => {
      const cachedSecrets = secretStore!.load();
      const snapshot = await withSystemProxy(cachedSecrets);
      await core.syncSecrets(snapshot, endpoint, signal);
      proxies.remember(snapshot);
      let restored: string | undefined;
      for (;;) {
        const revision = captureRevision;
        const desired = recordingLectureId;
        const requestSignal = AbortSignal.any([signal, AbortSignal.timeout(5000)]);
        if (restored && restored !== desired) {
          const status = await captureRequest(endpoint, restored, 'stop', requestSignal);
          if (status >= 500) throw new Error(`Go Core could not stop the previous recording (HTTP ${status})`);
          restored = undefined;
        }
        if (desired && desired !== restored) {
          const status = await captureRequest(endpoint, desired, 'start', requestSignal);
          if (status >= 500) throw new Error(`Go Core could not resume the recording (HTTP ${status})`);
          if (status === 200) restored = desired;
          else console.error(`LectureLens could not reconnect the active recording (HTTP ${status})`);
        }
        if (revision === captureRevision) return;
      }
    },
    onConnectionChange: endpoint => {
      if (endpoint) recordingSpool?.retryPending();
      for (const win of [mainWindow(), overlayWindow()]) {
        if (win && !win.isDestroyed() && !win.webContents.isCrashed()) {
          win.webContents.send('core:connection', endpoint ? { baseUrl: endpoint.baseUrl, token: endpoint.token } : null);
        }
      }
    },
  });
  const core = sidecar;
  captureGate = new CaptureGate(async lectureId => {
    const ep = core.getEndpoint();
    const res = await fetch(`${ep.baseUrl}/api/v1/live/session`, {
      headers: { Authorization: `Bearer ${ep.token}` }, signal: AbortSignal.timeout(900), redirect: 'error',
    });
    if (!res.ok) return false;
    const state = await res.json() as { active: boolean; paused?: boolean; lecture_id?: string };
    return state.active === true && !state.paused && state.lecture_id === lectureId;
  }, captureChanged);
  const ensureWorkspaceLease = async () => {
    if (workspaceLease?.held()) return;
    acquiringLease ??= holdWorkspace(resolveCoreBinary(), dataDir).then(lease => { workspaceLease = lease; })
      .finally(() => { acquiringLease = undefined; });
    await acquiringLease;
  };
  const startWorkspace = async () => {
    await ensureWorkspaceLease();
    await core.start();
  };
  const startSpool = async () => {
    const spool = new RecordingSpool(join(dataDir, 'recording-pending'), () => core.getEndpoint());
    await spool.start();
    recordingSpool = spool;
  };
  await startWorkspace();
  await startSpool();

  for (const [channel, method] of [['recording:save-chunk', 'save'], ['recording:checkpoint', 'checkpoint']] as const) {
    ipcMain.handle(channel, async (event, chunk: RecordingChunk) => {
      if (event.sender !== mainWindow()?.webContents || event.sender.isCrashed()) throw new Error('录音请求必须来自课程窗口。');
      if (!workspaceLease?.held() && !dataMaintenance) await ensureWorkspaceLease();
      if (dataMaintenance || !recordingSpool || !workspaceLease?.held()) throw new Error('录音队列暂不可用，请等待数据维护完成或重新打开应用。');
      if (method === 'checkpoint' && chunk) void captureGate?.checkpoint(chunk.lectureId);
      if (chunk?.lectureId === recordingLectureId && captureSelection.captureId &&
          (!chunk.captureId || chunk.captureId === captureSelection.captureId)) {
        chunk = { ...chunk, captureId: captureSelection.captureId, audioLocalOnly: captureSelection.audioLocalOnly || chunk.audioLocalOnly };
      }
      const accepted = recordingSpool[method](chunk);
      if (chunk.lectureId === recordingLectureId && Number.isSafeInteger(chunk.endMs)) {
        captureThrough = Math.max(captureThrough, chunk.endMs);
      }
      return accepted;
    });
  }
  ipcMain.handle('recording:pending-position', (event, lectureId: string) => {
    if (event.sender !== mainWindow()?.webContents) throw new Error('录音请求必须来自课程窗口。');
    if (!recordingSpool) throw new Error('录音队列暂不可用。');
    return recordingSpool.getPendingPosition(lectureId);
  });
  ipcMain.handle('recording:quarantine-drafts', (event, lectureId: string) => {
    if (event.sender !== mainWindow()?.webContents || recordingLectureId === lectureId || dataMaintenance || !recordingSpool) {
      throw new Error('请在课程窗口结束录音并等待工作区就绪后隔离草稿。');
    }
    return recordingSpool.quarantineDrafts(lectureId);
  });
  ipcMain.handle('recording:spool-issues', (event, lectureId: string) => {
    if (event.sender !== mainWindow()?.webContents) throw new Error('录音请求必须来自课程窗口。');
    if (!recordingSpool) throw new Error('录音队列暂不可用。');
    return recordingSpool.getRecordingIssues(lectureId);
  });
  ipcMain.handle('recording:set-active', async (event, active: boolean, lectureId?: string, phase?: CapturePhase, selection?: CaptureSelection) => {
    if (event.sender !== mainWindow()?.webContents) throw new Error('录音请求必须来自课程窗口。');
    if (active) {
      await captureRecovery;
      if (!dataMaintenance && !workspaceLease?.held()) await ensureWorkspaceLease();
      if (event.sender.isCrashed() || dataMaintenance || !workspaceLease?.held()) throw new Error('请等待工作区就绪后再开始录音。');
    }
    if (phase !== undefined && !['starting', 'capturing', 'paused', 'saving'].includes(phase)) {
      throw new Error('未知的采集阶段。');
    }
    if (selection !== undefined && !validSelection(selection)) throw new Error('录音代次或音频偏好无效。');
    setCaptureIntent(active === true, typeof lectureId === 'string' && /^[\w-]{1,128}$/.test(lectureId) ? lectureId : undefined, phase, selection);
  });

  let secretWrites = Promise.resolve();
  stopProxies = monitorProxies(mainWindow, proxies, operation => {
    secretWrites = secretWrites.then(async () => {
      if (!dataMaintenance && !preparingQuit()) await operation();
    }).catch(() => { /* Recheck after Core reconnects. */ });
  }, patch => core.syncSecrets(patch, core.getEndpoint()));
  for (const operation of ['backup', 'restore', 'restore-previous'] as const) {
    ipcMain.handle(`data:${operation}`, async (event): Promise<DataBackupReport | null> => {
      const win = mainWindow();
      if (!win || event.sender !== win.webContents) throw new Error('请从主窗口管理备份。');
      if (recordingActive || preparingQuit() || dataMaintenance) throw new Error('请结束录音和正在进行的数据操作后重试。');
      dataMaintenance = true;
      try {
        const archive = await chooseBackupFile(win, operation);
        if (!archive) return null;
        if (recordingActive) throw new Error('请先保存并结束录音。');
        win.setEnabled(false);
        let stopped = false;
        let report: DataBackupReport | undefined;
        try {
          await secretWrites;
          await captureRecovery;
          await acquiringLease?.catch(() => undefined);
          await recordingSpool?.stop();
          recordingSpool = null;
          await core.stop();
          stopped = true;
          await workspaceLease?.stop();
          workspaceLease = null;
          report = await runDataBackup(resolveCoreBinary(), dataDir, operation === 'backup' ? 'backup' : 'restore', archive);
        } finally {
          try {
            if (stopped || !recordingSpool) await startWorkspace();
            if (!recordingSpool && workspaceLease?.held()) await startSpool();
          } catch (err) {
            console.error('LectureLens could not restart after data maintenance:', err);
            if (report) report.restartError = '本地服务未能重新连接，请退出后重新打开应用。';
          }
        }
        return report;
      } finally {
        if (!win.isDestroyed()) win.setEnabled(true);
        dataMaintenance = false;
      }
    });
  }

  ipcMain.handle('core:get-endpoint', async () => {
    const ep = await core.waitForEndpoint();
    return { baseUrl: ep.baseUrl, token: ep.token };
  });
  function requireMain(event: Electron.IpcMainInvokeEvent) {
    if (event.sender !== mainWindow()?.webContents) throw new Error('请从主窗口管理密钥。');
  }
  ipcMain.handle('secrets:status', event => {
    requireMain(event);
    return { ...secretStore!.status(), env: secretStore!.envStatus };
  });
  function queueSecrets<T>(event: Electron.IpcMainInvokeEvent, operation: () => T | Promise<T>) {
    requireMain(event);
    const write = secretWrites.then(() => {
      if (dataMaintenance || preparingQuit()) throw new Error('请等待工作区就绪再管理设置。');
      return operation();
    });
    secretWrites = write.then(() => undefined, () => undefined);
    return write;
  }
  const syncProfile = async (snapshot: SecretPayload) => {
    const next = await withSystemProxy(snapshot);
    await core.syncSecrets(next);
    proxies.remember(next);
  };
  ipcMain.handle('secrets:profiles-list', event => queueSecrets(event, () => profiles.list()));
  ipcMain.handle('secrets:save-profile', (event, name: string) =>
    queueSecrets(event, () => profiles.save(name)));
  ipcMain.handle('secrets:activate-profile', (event, name: string) =>
    queueSecrets(event, () => profiles.activate(name, syncProfile)));
  const filters = [{ name: 'LectureLens', extensions: ['llconfig'] }];
  ipcMain.handle('secrets:export-profile', (event, password: string) => queueSecrets(event, async () => {
    const choice = await dialog.showSaveDialog(mainWindow()!, {
      title: '导出加密方案', filters, defaultPath: 'LectureLens.llconfig',
    });
    if (choice.canceled || !choice.filePath) return false;
    if (!choice.filePath.toLowerCase().endsWith('.llconfig')) throw new Error('请使用 .llconfig 文件扩展名。');
    await profiles.exportFile(choice.filePath, password);
    return true;
  }));
  ipcMain.handle('secrets:import-profile', (event, password: string) => queueSecrets(event, async () => {
    const choice = await dialog.showOpenDialog(mainWindow()!, {
      title: '导入加密方案并替换当前设置', filters, properties: ['openFile'],
    });
    if (choice.canceled || !choice.filePaths[0]) return null;
    return profiles.importFile(choice.filePaths[0], password, syncProfile);
  }));
  function writeSecrets(event: Electron.IpcMainInvokeEvent, operation: () =>
    { syncPayload: SecretPayload; encryptedWithOS: boolean; backup?: string }) {
    return queueSecrets(event, async () => {
      const saved = operation();
      const snapshot = await withSystemProxy(saved.syncPayload);
      let synced = false;
      try {
        await core.syncSecrets(snapshot);
        synced = true;
      } catch {
        try {
          await core.syncSecrets(snapshot, await core.waitForEndpoint());
          synced = true;
        } catch {
          // Each Core startup reloads the current encrypted or in-memory snapshot.
        }
      }
      if (synced) proxies.remember(snapshot);
      return { saved: true, encryptedWithOS: saved.encryptedWithOS, synced, backup: saved.backup };
    });
  }
  ipcMain.handle('secrets:save', (event, payload: SecretPayload) =>
    writeSecrets(event, () => secretStore!.save(payload)));
  ipcMain.handle('secrets:load-local-env', event =>
    writeSecrets(event, () => secretStore!.loadLocalEnv()));
  ipcMain.handle('secrets:recover', (event, confirmed: boolean) =>
    writeSecrets(event, () => secretStore!.recover(confirmed)));
  ipcMain.handle('shell:open-external', async (_event, rawUrl: string) => {
    if (!isBillingLink(rawUrl)) {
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
      displayId: src.display_id || undefined,
      kind: src.id.startsWith('screen:') ? 'screen' : 'window',
    }));
  });
  ipcMain.handle('audio:select-source', (_event, sourceId: string | null) => {
    preferredCaptureSourceId = typeof sourceId === 'string' && sourceId.trim() ? sourceId.trim() : null;
    return { selected: preferredCaptureSourceId };
  });
  ipcMain.handle('screen:capture-png', async (event, displayId?: string | number) => {
    if (event.sender !== mainWindow()?.webContents && event.sender !== overlayWindow()?.webContents) throw new Error('截图请求无效。');
    const display = displayId === undefined ? screen.getDisplayNearestPoint(screen.getCursorScreenPoint())
      : screen.getAllDisplays().find(item => String(item.id) === String(displayId));
    if (!display) return { ok: false, pngBase64: '', warning: '所选显示器已断开。' };
    const sources = await desktopCapturer.getSources({ types: ['screen'], thumbnailSize: captureSize(display) });
    const source = chooseSource(sources, display.id);
    if (!source || source.thumbnail.isEmpty()) return { ok: false, pngBase64: '', warning: '无法获取所选屏幕。' };
    return { ...captureImages(source.thumbnail), displayId: String(display.id) };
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
}

export async function stopWorkspace(): Promise<void> {
  stopProxies?.();
  try {
    await captureRecovery;
    await acquiringLease?.catch(() => undefined);
    await recordingSpool?.stop();
    await sidecar?.stop();
  } finally {
    await workspaceLease?.stop();
  }
}
