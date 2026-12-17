import { GO_CORE_DIR, goBin, run } from './lib.mjs';

const args = process.argv.slice(2);
if (!args.length) {
  console.error('Usage: node scripts/run-go.mjs <go args...>');
  process.exit(1);
}
await run(goBin(), args, { cwd: GO_CORE_DIR });
