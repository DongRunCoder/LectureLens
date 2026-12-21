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
