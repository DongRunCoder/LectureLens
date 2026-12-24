import test from 'node:test';
import assert from 'node:assert/strict';
import { parseProxy } from '../dist/ipc/proxy.js';

test('PAC selects the first supported route, including explicit DIRECT', () => {
  assert.equal(parseProxy('PROXY proxy.local:8080; DIRECT'), 'http://proxy.local:8080');
  assert.equal(parseProxy('SOCKS5 127.0.0.1:7890'), 'socks5://127.0.0.1:7890');
  assert.equal(parseProxy('DIRECT; HTTPS proxy.local:443'), '');
  assert.equal(parseProxy('PROXY name:password@proxy:90'), '');
});

test('PAC refresh discards stale work and sends only changed proxy settings', async () => {
  const { ProxyRefresh, proxyTargets } = await import('../dist/ipc/proxy.js');
  assert.ok(proxyTargets({}).includes('https://dashscope-intl.aliyuncs.com'));
  assert.deepEqual(proxyTargets({ proxy_mode: 'direct' }), []);
  assert.deepEqual(proxyTargets({ proxy_mode: 'custom' }), []);
  const sent = [];
  const refresh = new ProxyRefresh();
  refresh.remember({ proxy_mode: 'follow_system', system_proxies: { a: '', b: '' } });
  let finish;
  const old = refresh.run(() => new Promise(resolve => { finish = resolve; }), async value => sent.push(value));
  refresh.remember({ proxy_mode: 'direct' });
  finish({ a: 'http://127.0.0.1:8111' });
  await old;
  assert.deepEqual(sent, []);
  refresh.remember({ system_proxies: { a: '', b: '' } });
  for (let i = 0; i < 2; i++) await refresh.run(async () => ({ a: 'http://127.0.0.1:8111' }), async value => sent.push(value));
  assert.deepEqual(sent, [{ system_proxies: { a: 'http://127.0.0.1:8111', b: '' } }]);
});

test('desktop accepts every Core billing site including Deepgram and refuses unknown origins', async () => {
  const { isBillingLink } = await import('../dist/ipc/billing.js');
  for (const site of ['bailian.console.aliyun.com', 'platform.deepseek.com', 'cloud.siliconflow.cn', 'console.deepgram.com']) {
    assert.equal(isBillingLink('https://' + site + '/'), true);
  }
  for (const url of [null, 'https://qa.invalid/', 'http://console.deepgram.com/']) {
    assert.equal(isBillingLink(url), false);
  }
});
