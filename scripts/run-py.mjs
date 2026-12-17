import { PY_WORKER_DIR, run } from './lib.mjs';

const args = process.argv.slice(2);
if (!args.length) {
  console.error('Usage: node scripts/run-py.mjs <command args...>');
  process.exit(1);
}
await run('uv', ['run', ...args], { cwd: PY_WORKER_DIR });
