import { ipcMain, session, type BrowserWindow } from 'electron';
import type { SecretPayload } from '../sidecar';
import { parseProxy } from './proxy';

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
  if (settings.proxy_mode && settings.proxy_mode !== 'follow_system') return settings;
  const urls = ['https://api.deepseek.com', 'https://api.siliconflow.cn', 'https://dashscope.aliyuncs.com', 'https://dashscope-intl.aliyuncs.com',
    'wss://api.deepgram.com', 'https://huggingface.co', 'https://hf-mirror.com', 'https://us.aws.cdn.hf.co', 'https://cas-bridge.xethub.hf.co',
    'https://cdn-lfs.hf.co', 'https://cdn-lfs-us-1.hf.co', 'https://cdn-lfs-eu-1.hf.co', 'https://cdn-lfs.huggingface.co',
    settings.custom_llm_base_url, settings.embedding_base_url];
  if (settings.bailian_asr_workspace) {
    const region = settings.bailian_asr_region || 'cn-beijing';
    const host = settings.bailian_asr_workspace === 'default'
      ? (region === 'cn-beijing' ? 'dashscope.aliyuncs.com' : 'dashscope-intl.aliyuncs.com')
      : `${settings.bailian_asr_workspace}.${region}.maas.aliyuncs.com`;
    urls.push(`wss://${host}`);
  }
  const routes: Record<string, string> = {};
  await Promise.all(urls.map(async url => {
    if (!url) return;
    try {
      const result = await Promise.race([
        resolveSystemProxy(url),
        new Promise<undefined>(resolve => setTimeout(resolve, 1500)),
      ]);
      if (result) routes[new URL(url).hostname] = result.proxyUrl;
    } catch { /* Go can still use the environment if PAC is unavailable. */ }
  }));
  return { ...settings, proxy_url: '', system_proxies: routes };
}
