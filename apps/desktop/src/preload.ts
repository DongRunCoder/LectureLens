import { contextBridge, ipcRenderer } from 'electron';

contextBridge.exposeInMainWorld('lectureLens', {
  getCoreEndpoint: () => ipcRenderer.invoke('core:get-endpoint'),
  toggleOverlay: () => ipcRenderer.invoke('overlay:toggle'),
  saveSecrets: (payload: Record<string, string | undefined>) => ipcRenderer.invoke('secrets:save', payload),
  openExternal: (url: string) => ipcRenderer.invoke('shell:open-external', url),
  listAudioSources: () => ipcRenderer.invoke('audio:list-sources'),
  selectAudioSource: (sourceId: string | null) => ipcRenderer.invoke('audio:select-source', sourceId),
  captureScreenPng: () => ipcRenderer.invoke('screen:capture-png'),
  onShortcutAction: (handler: (action: string) => void) => {
    const listener = (_event: Electron.IpcRendererEvent, action: string) => handler(action);
    ipcRenderer.on('shortcut:action', listener);
    return () => ipcRenderer.removeListener('shortcut:action', listener);
  },
});
