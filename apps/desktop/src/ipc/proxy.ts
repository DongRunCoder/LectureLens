import type { SecretPayload } from '../sidecar';

export function parseProxy(pac: string): string {
  for (const route of pac.split(';')) {
    const [type, addr] = route.trim().split(/\s+/);
    if (type === 'DIRECT') return '';
    const scheme = ({ PROXY: 'http', HTTPS: 'https', SOCKS5: 'socks5' } as Record<string, string>)[type];
    if (!scheme || !addr || !/^[\w.[\]:-]+:\d+$/.test(addr)) continue;
    try {
      return new URL(`${scheme}://${addr}`).href.replace(/\/$/, '');
    } catch { /* Try the next PAC alternative. */ }
  }
  return '';
}

export function proxyTargets(settings: SecretPayload): string[] {
  if (settings.proxy_mode && settings.proxy_mode !== 'follow_system') return [];
  const urls = ['https://api.deepseek.com', 'https://api.siliconflow.cn', 'https://dashscope.aliyuncs.com', 'https://dashscope-intl.aliyuncs.com',
    'https://api.deepgram.com', 'wss://api.deepgram.com', 'wss://dashscope.aliyuncs.com', 'wss://dashscope-intl.aliyuncs.com', 'https://huggingface.co', 'https://hf-mirror.com', 'https://us.aws.cdn.hf.co', 'https://cas-bridge.xethub.hf.co',
    'https://cdn-lfs.hf.co', 'https://cdn-lfs-us-1.hf.co', 'https://cdn-lfs-eu-1.hf.co', 'https://cdn-lfs.huggingface.co',
    settings.custom_llm_base_url, settings.embedding_base_url];
  if (settings.bailian_asr_workspace) {
    const region = settings.bailian_asr_region || 'cn-beijing';
    const host = settings.bailian_asr_workspace === 'default'
      ? (region === 'cn-beijing' ? 'dashscope.aliyuncs.com' : 'dashscope-intl.aliyuncs.com')
      : `${settings.bailian_asr_workspace}.${region}.maas.aliyuncs.com`;
    urls.push('https://' + host, `wss://${host}`);
  }
  return [...new Set(urls.filter((url): url is string => !!url))];
}

type Routes = Record<string, string>;
export class ProxyRefresh {
  private version = 0;
  private routes: Routes = {};
  private targets: string[] = [];

  remember(snapshot: SecretPayload) {
    this.version++;
    this.routes = { ...snapshot.system_proxies };
    this.targets = proxyTargets(snapshot);
  }

  async run(resolve: (targets: string[]) => Promise<Routes>, sync: (patch: SecretPayload) => Promise<void>) {
    if (!this.targets.length) return false;
    const version = ++this.version;
    const resolved = await resolve(this.targets);
    if (version !== this.version || !Object.keys(resolved).some(key => this.routes[key] !== resolved[key])) return false;
    const next = { ...this.routes, ...resolved };
    await sync({ system_proxies: next });
    if (version !== this.version) return false;
    this.routes = next;
    return true;
  }
}
