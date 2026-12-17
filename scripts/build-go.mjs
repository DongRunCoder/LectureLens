import { mkdirSync } from 'node:fs';
import { BIN_DIR, GO_CORE_DIR, goBin, goCoreBinaryPath, run } from './lib.mjs';

mkdirSync(BIN_DIR, { recursive: true });
const out = goCoreBinaryPath();
await run(goBin(), ['build', '-trimpath', '-o', out, './cmd/server'], { cwd: GO_CORE_DIR });
console.log(`Built Go Core binary: ${out}`);
