import { ipcMain, session, powerMonitor, type BrowserWindow } from 'electron';
import type { SecretPayload } from '../sidecar';
import { networkInterfaces } from 'node:os';
import { parseProxy, proxyTargets, ProxyRefresh } from './proxy';

async function resolveSystemProxy(targetUrl: string): Promise<{ proxyUrl: string }> {
  const target = new URL(targetUrl);
  if (!['https:', 'wss:'].includes(target.protocol) || target.username || target.password) {
    throw new Error('代理探测仅支持 HTTPS 或 WSS 地址。');
  }
  const pac = await session.defaultSession.resolveProxy(target.origin);
  return { proxyUrl: parseProxy(pac) };
}

export function registerProxyIpc(main: () => BrowserWindow | null) {
  ipcMain.handle('network:resolve-system-proxy', (event, url: string) => {
    if (event.sender !== main()?.webContents) throw new Error('请从主窗口检测代理。');
    return resolveSystemProxy(url);
  });
}

// PAC rules are per destination. Keep the resolved addresses out of secrets.enc.
export async function withSystemProxy(settings: SecretPayload): Promise<SecretPayload> {
  const urls = proxyTargets(settings);
  if (!urls.length) return settings;
  return { ...settings, proxy_url: '', system_proxies: await resolveRoutes(urls) };
}

async function resolveRoutes(urls: string[]) {
  const routes: Record<string, string> = {};
  await Promise.all(urls.map(async url => {
    if (!url) return;
    try {
      const result = await Promise.race([
        resolveSystemProxy(url),
        new Promise<undefined>(resolve => setTimeout(resolve, 1500)),
      ]);
      if (result) {
        const target = new URL(url);
        routes[target.protocol === 'wss:' ? target.origin : target.hostname] = result.proxyUrl;
      }
    } catch { /* Go can still use the environment if PAC is unavailable. */ }
  }));
  return routes;
}

export function monitorProxies(main: () => BrowserWindow | null, refresh: ProxyRefresh,
  schedule: (op: () => Promise<void>) => void, sync: (patch: SecretPayload) => Promise<void>) {
  let timer: NodeJS.Timeout | undefined;
  const trigger = () => {
    clearTimeout(timer);
    timer = setTimeout(() => schedule(async () => {
      const changed = await refresh.run(resolveRoutes, sync);
      const win = main();
      if (changed && win && !win.isDestroyed() && !win.webContents.isCrashed()) win.webContents.send('network:state', { state: 'proxy_updated' });
    }), 800);
  };
  const event = (e: Electron.IpcMainEvent, online: boolean) => {
    if (e.sender !== main()?.webContents) return;
    e.sender.send('network:state', { state: online ? 'online' : 'offline' });
    if (online) trigger();
  };
  let last = '';
  const interfaces = setInterval(() => {
    try {
      const current = JSON.stringify(networkInterfaces());
      if (last && last !== current) trigger();
      last = current;
    } catch { /* The periodic PAC refresh also catches missed interface events. */ }
  }, 15000);
  const periodic = setInterval(trigger, 120000);
  powerMonitor.on('resume', trigger);
  ipcMain.on('network:changed', event);
  return () => {
    clearTimeout(timer);
    clearInterval(periodic);
    clearInterval(interfaces);
    ipcMain.off('network:changed', event);
    powerMonitor.off('resume', trigger);
    refresh.remember({ proxy_mode: 'direct' });
  };
}
