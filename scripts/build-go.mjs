import { mkdirSync, readFileSync } from 'node:fs';
import { BIN_DIR, GO_CORE_DIR, goBin, goCoreBinaryPath, run } from './lib.mjs';

mkdirSync(BIN_DIR, { recursive: true });
const out = goCoreBinaryPath();
const { version } = JSON.parse(readFileSync(new URL('../package.json', import.meta.url), 'utf8'));
if (!/^[0-9]+\.[0-9]+\.[0-9]+[\w.+-]*$/.test(version)) throw new Error('Invalid application version');
const flags = `-X github.com/dongruncoder/lecture-lens/go-core/internal/server.Version=${version}`;
await run(goBin(), ['build', '-trimpath', '-ldflags', flags, '-o', out, './cmd/server'], { cwd: GO_CORE_DIR });
console.log(`Built Go Core binary: ${out}`);
