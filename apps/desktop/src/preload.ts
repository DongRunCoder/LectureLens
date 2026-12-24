import { contextBridge, ipcRenderer } from 'electron';

window.addEventListener('online', () => ipcRenderer.send('network:changed', true));
window.addEventListener('offline', () => ipcRenderer.send('network:changed', false));
contextBridge.exposeInMainWorld('lectureLens', {
  onNetworkState: (handler: (state: unknown) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, state: unknown) => handler(state);
    ipcRenderer.on('network:state', listener);
    return () => ipcRenderer.removeListener('network:state', listener);
  },
  resolveSystemProxy: (targetUrl: string): Promise<{ proxyUrl: string }> => ipcRenderer.invoke('network:resolve-system-proxy', targetUrl),
  getCoreEndpoint: () => ipcRenderer.invoke('core:get-endpoint'),
  onCoreConnection: (handler: (endpoint: { baseUrl: string; token: string } | null) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, endpoint: { baseUrl: string; token: string } | null) => handler(endpoint);
    ipcRenderer.on('core:connection', listener);
    return () => ipcRenderer.removeListener('core:connection', listener);
  },
  toggleOverlay: () => ipcRenderer.invoke('overlay:toggle'),
  onOverlayVisibilityChange: (handler: (visible: boolean) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, visible: boolean) => handler(visible);
    ipcRenderer.on('overlay:visibility', listener);
    return () => ipcRenderer.removeListener('overlay:visibility', listener);
  },
  listProfiles: () => ipcRenderer.invoke('secrets:profiles-list'),
  saveProfile: (name: string) => ipcRenderer.invoke('secrets:save-profile', name),
  activateProfile: (name: string) => ipcRenderer.invoke('secrets:activate-profile', name),
  exportProfile: (password: string) => ipcRenderer.invoke('secrets:export-profile', password),
  importProfile: (password: string) => ipcRenderer.invoke('secrets:import-profile', password),
  loadLocalEnv: () => ipcRenderer.invoke('secrets:load-local-env'),
  getSecretStoreStatus: () => ipcRenderer.invoke('secrets:status'),
  recoverSecretStore: (confirmed: boolean) => ipcRenderer.invoke('secrets:recover', confirmed),
  saveSecrets: (payload: Record<string, string | boolean | number | undefined>) => ipcRenderer.invoke('secrets:save', payload),
  createDataBackup: () => ipcRenderer.invoke('data:backup'),
  restoreDataBackup: () => ipcRenderer.invoke('data:restore'),
  restorePreviousWorkspace: () => ipcRenderer.invoke('data:restore-previous'),
  openExternal: (url: string) => ipcRenderer.invoke('shell:open-external', url),
  listAudioSources: () => ipcRenderer.invoke('audio:list-sources'),
  selectAudioSource: (sourceId: string | null) => ipcRenderer.invoke('audio:select-source', sourceId),
  captureScreenPng: (displayId?: string | number) => ipcRenderer.invoke('screen:capture-png', displayId),
  setOverlayContentHeight: (height: number) => ipcRenderer.invoke('overlay:content-height', height),
  saveRecordingChunk: (chunk: unknown) => ipcRenderer.invoke('recording:save-chunk', chunk),
  saveRecordingCheckpoint: (chunk: unknown) => ipcRenderer.invoke('recording:checkpoint', chunk),
  getPendingRecordingPosition: (lectureId: string) => ipcRenderer.invoke('recording:pending-position', lectureId),
  quarantineRecordingDrafts: (lectureId: string) => ipcRenderer.invoke('recording:quarantine-drafts', lectureId),
  getRecordingSpoolIssues: (lectureId: string) => ipcRenderer.invoke('recording:spool-issues', lectureId),
  setRecordingActive: (active: boolean, lectureId?: string, phase?: string, selection?: { captureId?: string; audioLocalOnly?: boolean }) =>
    ipcRenderer.invoke('recording:set-active', active, lectureId, phase, selection),
  setShortcutBindings: (bindings: Record<string, string>) => ipcRenderer.invoke('shortcut:configure', bindings),
  notifyRecordingInterrupted: () => ipcRenderer.invoke('recording:interrupted'),
  onPowerState: (handler: (state: unknown) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, state: unknown) => handler(state);
    ipcRenderer.on('power:state', listener);
    return () => ipcRenderer.removeListener('power:state', listener);
  },
  getShortcutStatus: () => ipcRenderer.invoke('shortcut:status'),
  onShortcutStatus: (handler: (status: unknown) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, status: unknown) => handler(status);
    ipcRenderer.on('shortcut:status', listener);
    return () => ipcRenderer.removeListener('shortcut:status', listener);
  },
  onRecordingClose: (handler: () => Promise<boolean>) => {
    const listener = (_event: Electron.IpcRendererEvent, requestId: string) => {
      void handler().then(ready => ipcRenderer.send('recording:close-result', requestId, ready),
        () => ipcRenderer.send('recording:close-result', requestId, false));
    };
    ipcRenderer.on('recording:prepare-close', listener);
    return () => ipcRenderer.removeListener('recording:prepare-close', listener);
  },
  onShortcutAction: (handler: (action: string) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, action: string) => handler(action);
    ipcRenderer.on('shortcut:action', listener);
    return () => ipcRenderer.removeListener('shortcut:action', listener);
  },
  windowMinimize: () => ipcRenderer.invoke('window:minimize'),
  windowToggleMaximize: () => ipcRenderer.invoke('window:toggle-maximize'),
  windowClose: () => ipcRenderer.invoke('window:close'),
  getPlatformInfo: () => ipcRenderer.invoke('window:platform-info'),
  onWindowStateChange: (handler: (state: { isMaximized: boolean }) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, state: { isMaximized: boolean }) => handler(state);
    ipcRenderer.on('window:state', listener);
    return () => ipcRenderer.removeListener('window:state', listener);
  },
  onSystemThemeChange: (handler: (state: { systemTheme: 'light' | 'dark' }) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, state: { systemTheme: 'light' | 'dark' }) => handler(state);
    ipcRenderer.on('theme:system', listener);
    return () => ipcRenderer.removeListener('theme:system', listener);
  },
  getOverlayPreferences: () => ipcRenderer.invoke('overlay:get-preferences'),
  setOverlayPreferences: (prefs: { opacity?: number; fontSize?: 'sm' | 'md' | 'lg'; clickThrough?: boolean }) =>
    ipcRenderer.invoke('overlay:set-preferences', prefs),
  setOverlayMousePassthrough: (ignore: boolean) => ipcRenderer.invoke('overlay:set-passthrough', ignore),
  onOverlayPreferencesChange: (handler: (prefs: { opacity: number; fontSize: 'sm' | 'md' | 'lg'; clickThrough: boolean }) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, prefs: { opacity: number; fontSize: 'sm' | 'md' | 'lg'; clickThrough: boolean }) => handler(prefs);
    ipcRenderer.on('overlay:preferences', listener);
    return () => ipcRenderer.removeListener('overlay:preferences', listener);
  },
});
