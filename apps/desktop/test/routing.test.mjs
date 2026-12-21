import test from 'node:test';
import assert from 'node:assert/strict';
import { parseProxy } from '../dist/ipc/proxy.js';

test('PAC selects the first supported route, including explicit DIRECT', () => {
  assert.equal(parseProxy('PROXY proxy.local:8080; DIRECT'), 'http://proxy.local:8080');
  assert.equal(parseProxy('SOCKS5 127.0.0.1:7890'), 'socks5://127.0.0.1:7890');
  assert.equal(parseProxy('DIRECT; HTTPS proxy.local:443'), '');
  assert.equal(parseProxy('PROXY name:password@proxy:90'), '');
});
