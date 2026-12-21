import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { createReadStream, existsSync } from 'node:fs';
import { cp, mkdir, mkdtemp, readdir, readFile, rename, rm, writeFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { basename, dirname, join, resolve } from 'node:path';
import { ROOT, PY_WORKER_DIR, buildEnv, goCoreBinaryPath } from './lib.mjs';

if (process.platform !== 'win32' || process.arch !== 'x64') {
  throw new Error('Package Windows x64 on a Windows x64 build host.');
}

const target = 'lecture-lens-windows-x64';
const output = resolve(process.argv[2] ?? join(ROOT, 'release-out'));
const require = createRequire(import.meta.url);
const electron = require('electron');
const npmPackage = JSON.parse(await readFile(join(ROOT, 'package.json'), 'utf8'));
const sourceDate = process.env.SOURCE_DATE_EPOCH;
const buildId = process.env.LECTURE_LENS_WINDOWS_BUILD_ID ?? (sourceDate ? String(Number(sourceDate) * 1000) : String(Date.now()));
if (!/^\d+\.\d+\.\d+$/.test(npmPackage.version) || !/^[1-9]\d{0,18}$/.test(buildId) || BigInt(buildId) > 9223372036854775807n) {
  throw new Error('Windows releases require a three-part version and a positive ordered build ID.');
}
await mkdir(output, { recursive: true });
const staging = await mkdtemp(join(output, '.l-'));

function build(command, args, options = {}) {
  return execFileSync(command, args, { cwd: ROOT, env: buildEnv(), windowsHide: true, stdio: 'inherit', ...options });
}

function runtimeFile(source) {
  const name = basename(source);
  return name !== '__pycache__' && !name.endsWith('.pyc') && !name.endsWith('.pdb');
}

async function stagePython(resources) {
  const venv = join(staging, 'venv');
  const current = join(PY_WORKER_DIR, '.venv');
  // Seed with already installed wheels when available. Sync the copy to the
  // locked runtime set so packaging never changes the developer's environment.
  if (existsSync(join(current, 'pyvenv.cfg'))) {
    await cp(current, venv, { recursive: true, filter: runtimeFile });
  }
  build('uv.exe', [
    'sync', '--directory', PY_WORKER_DIR, '--python', '3.12', '--locked',
    '--no-dev', '--no-install-project', '--extra', 'ocr', '--extra', 'asr', '--link-mode', 'copy',
  ], { env: buildEnv({ UV_PROJECT_ENVIRONMENT: venv }) });
  const base = build(join(venv, 'Scripts', 'python.exe'), [
    '-I', '-c', 'import struct, sys; assert struct.calcsize("P") == 8; print(sys.base_prefix)',
  ], { stdio: ['ignore', 'pipe', 'inherit'], encoding: 'utf8' }).trim();

  const python = join(resources, 'python');
  await mkdir(python);
  for (const entry of await readdir(base, { withFileTypes: true })) {
    if (entry.isFile() && /^(python\.exe|python.*\.(dll|zip)|vcruntime.*\.dll|LICENSE(?:\.txt)?)$/i.test(entry.name)) {
      await cp(join(base, entry.name), join(python, entry.name));
    }
  }
  const baseSitePackages = join(base, 'Lib', 'site-packages');
  await cp(join(base, 'Lib'), join(python, 'Lib'), {
    recursive: true,
    filter: source => source !== baseSitePackages && runtimeFile(source),
  });
  await cp(join(base, 'DLLs'), join(python, 'DLLs'), { recursive: true, filter: runtimeFile });
  await cp(join(venv, 'Lib', 'site-packages'), join(python, 'Lib', 'site-packages'), {
    recursive: true,
    // The Windows CTranslate2 wheel ships an optional GPU DLL even for CPU installs.
    filter: source => !basename(source).startsWith('_virtualenv.') && runtimeFile(source)
      && !(basename(dirname(source)) === 'ctranslate2' && /^cudnn.*\.dll$/i.test(basename(source))),
  });
  build(join(python, 'python.exe'), [
    '-I', '-B', '-c', 'import av, fastapi, lxml.etree, numpy, pptx, pymupdf, sympy, uvicorn',
  ], { cwd: python });
  build(join(python, 'python.exe'), [
    '-I', '-B', join(ROOT, 'scripts', 'windows', 'check-offline-runtime.py'), join(resources, 'worker'),
  ], { cwd: python });
}

try {
  const bundle = join(staging, target);
  const application = join(bundle, 'app');
  const resources = join(application, 'resources');
  const main = join(resources, 'app');
  await mkdir(bundle);
  await cp(dirname(electron), application, {
    recursive: true,
    filter: source => basename(source) !== 'default_app.asar',
  });
  await rename(join(application, 'electron.exe'), join(application, 'LectureLens.exe'));
  await writeFile(join(application, '.lecturelens-release'), `LectureLens Windows release 1\n${npmPackage.version}\n${buildId}\n`);
  await cp(join(ROOT, 'apps', 'desktop', 'dist'), main, { recursive: true });
  await writeFile(join(main, 'package.json'), JSON.stringify({
    name: 'lecture-lens',
    productName: 'LectureLens',
    version: npmPackage.version,
    windowsBuildId: buildId,
    main: 'main.js',
  }) + '\n');
  await cp(join(ROOT, 'apps', 'web', 'dist'), join(main, 'web'), { recursive: true });
  await cp(goCoreBinaryPath(), join(resources, 'lecture-lens-core.exe'));
  await cp(join(PY_WORKER_DIR, 'app'), join(resources, 'worker', 'app'), { recursive: true, filter: runtimeFile });
  await stagePython(resources);

  if (!process.env.SystemRoot) throw new Error('SystemRoot is required to locate the Windows Framework compiler.');
  const compiler = join(process.env.SystemRoot, 'Microsoft.NET', 'Framework64', 'v4.0.30319', 'csc.exe');
  build(compiler, [
    '/nologo', '/target:winexe', '/platform:anycpu', '/optimize+', '/reference:System.Windows.Forms.dll',
    '/reference:Microsoft.CSharp.dll', `/out:${join(bundle, 'Install LectureLens.exe')}`,
    join(ROOT, 'scripts', 'windows', 'InstallLectureLens.cs'),
  ]);
  for (const file of ['LICENSE', 'README.md', 'README.zh-CN.md']) {
    await cp(join(ROOT, file), join(bundle, file));
  }
  const zipName = `${target}.zip`;
  const archive = join(staging, zipName);
  build('tar.exe', ['-a', '-cf', archive, '-C', staging, target]);
  const hash = createHash('sha256');
  for await (const chunk of createReadStream(archive)) hash.update(chunk);
  await writeFile(join(staging, `${zipName}.sha256`), `${hash.digest('hex')}  ${zipName}\n`);
  await rename(archive, join(output, zipName));
  await rename(join(staging, `${zipName}.sha256`), join(output, `${zipName}.sha256`));
  console.log(`Windows release: ${join(output, zipName)}`);
} finally {
  if (dirname(staging) === output && basename(staging).startsWith('.l-')) {
    await rm(staging, { recursive: true, force: true });
  }
}
