// Keep these destinations aligned with the service cards in provider_probe.go.
const billingSites = [
  'https://bailian.console.aliyun.com/',
  'https://platform.deepseek.com/',
  'https://cloud.siliconflow.cn/',
  'https://console.deepgram.com/',
];

export function isBillingLink(url: unknown): url is string {
  return typeof url === 'string' && billingSites.some(site => url.startsWith(site));
}
