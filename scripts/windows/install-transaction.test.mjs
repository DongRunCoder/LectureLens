import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdir, mkdtemp, readFile, readdir, realpath, rm, writeFile, copyFile } from 'node:fs/promises';
import { basename, dirname, join, resolve } from 'node:path';
import { after, before, test } from 'node:test';
import { ROOT } from '../lib.mjs';

const win = process.platform === 'win32';
const setupName = 'Install LectureLens.exe';
const compiler = win ? join(process.env.SystemRoot, 'Microsoft.NET', 'Framework64', 'v4.0.30319', 'csc.exe') : '';
const tempRoot = join(ROOT, '.tmp');
let fixture;
let setup;
let core;

function invoke(exe, args, env = process.env) {
  const result = spawnSync(exe, args, { encoding: 'utf8', env, windowsHide: true, timeout: 90_000 });
  assert.ifError(result.error);
  return result;
}

before(async () => {
  if (!win) return;
  await mkdir(tempRoot, { recursive: true });
  fixture = await mkdtemp(join(tempRoot, '.ll-installer-test-'));
  setup = join(fixture, setupName);
  core = join(fixture, 'lecture-lens-core.exe');
  const stub = join(fixture, 'TestCore.cs');
  await writeFile(stub, `using System;
using System.IO;
class TestCore {
  static int Main(string[] args) {
    if (args.Length != 3 || args[0] != "--data-dir") return 33;
    string root = args[1];
    string mode = args[2];
    if (mode != "--prepare-upgrade" && mode != "--check-workspace") return 34;
    if (!Directory.Exists(root)) return 35;
    File.AppendAllText(Path.Combine(root, "checked.txt"), mode + Environment.NewLine);
    if (File.Exists(Path.Combine(root, "incompatible"))) {
      Console.Error.WriteLine("Workspace has a newer schema.");
      return 36;
    }
    return 0;
  }
}`);
  const buildSetup = invoke(compiler, [
    '/nologo', '/target:winexe', '/define:INSTALLER_TEST', '/reference:System.Windows.Forms.dll',
    '/reference:Microsoft.CSharp.dll', `/out:${setup}`, join(ROOT, 'scripts', 'windows', 'InstallLectureLens.cs'),
  ]);
  assert.equal(buildSetup.status, 0, buildSetup.stdout + buildSetup.stderr);
  const buildCore = invoke(compiler, ['/nologo', `/out:${core}`, stub]);
  assert.equal(buildCore.status, 0, buildCore.stdout + buildCore.stderr);
});

after(async () => {
  if (!fixture) return;
  const actual = await realpath(fixture);
  assert.equal(dirname(actual).toLowerCase(), resolve(tempRoot).toLowerCase());
  assert.match(basename(actual), /^\.ll-installer-test-/);
  await rm(actual, { recursive: true, force: true });
});

async function makeCase(label) {
  const dir = join(fixture, label);
  const data = join(dir, '数据 with spaces');
  const dest = join(dir, 'programs', 'LectureLens');
  await mkdir(data, { recursive: true });
  await writeFile(join(data, 'course.txt'), 'Existing course');
  await mkdir(join(data, 'recording-pending'));
  await writeFile(join(data, 'recording-pending', 'pending.bin'), Buffer.from([1, 4, 9]));
  return { dir, data, dest };
}

async function packageWithBuild(context, build) {
  const dir = join(context.dir, `release-${build}`);
  const app = join(dir, 'app');
  await mkdir(join(app, 'resources', 'app'), { recursive: true });
  await writeFile(join(app, 'LectureLens.exe'), `app payload ${build}`);
  await writeFile(join(app, 'resources', 'app', 'package.json'), '{"version":"0.2.2"}');
  await writeFile(join(app, '.lecturelens-release'), `LectureLens Windows release 1\n0.2.2\n${build}\n`);
  await copyFile(core, join(app, 'resources', 'lecture-lens-core.exe'));
  const exe = join(dir, setupName);
  await copyFile(setup, exe);
  return exe;
}

function run(installer, context, { rollback = false, stopAt } = {}) {
  return invoke(installer, [
    '--silent', '--destination', context.dest, '--data-dir', context.data, ...(rollback ? ['--rollback'] : []),
  ], { ...process.env, LECTURE_LENS_TEST_SETUP_STOP_AT: stopAt ?? '' });
}

function success(result) {
  assert.equal(result.status, 0, result.stdout + result.stderr);
}

async function assertProgram(context, expected) {
  assert.equal(await readFile(join(context.dest, 'LectureLens.exe'), 'utf8'), `app payload ${expected}`);
}

test('protects an upgraded legacy installation and its workspace from binary rollback', { skip: !win }, async () => {
  const context = await makeCase('legacy');
  const latest = await packageWithBuild(context, 200);
  await mkdir(join(context.dest, 'resources', 'app'), { recursive: true });
  await writeFile(join(context.dest, 'LectureLens.exe'), 'legacy program');
  await writeFile(join(context.dest, 'resources', 'app', 'package.json'), '{"version":"0.2.1"}');
  await copyFile(core, join(context.dest, 'resources', 'lecture-lens-core.exe'));
  await writeFile(join(context.dest, '.lecturelens-install'), 'LectureLens Windows installation');
  success(run(latest, context));
  await assertProgram(context, 200);
  assert.notEqual((await readFile(join(context.dest, '.lecturelens-install'), 'utf8')).replace(/^\uFEFF/, ''), 'LectureLens Windows installation');
  assert.match(await readFile(join(context.data, 'checked.txt'), 'utf8'), /--prepare-upgrade/);
  assert.notEqual(run(latest, context, { rollback: true }).status, 0);
  await assertProgram(context, 200);
  assert.equal(await readFile(join(context.data, 'course.txt'), 'utf8'), 'Existing course');
  assert.deepEqual(await readFile(join(context.data, 'recording-pending', 'pending.bin')), Buffer.from([1, 4, 9]));
});

test('rejected compatibility checks leave binaries in place and compatible rollback keeps newer workspace data', { skip: !win }, async () => {
  const context = await makeCase('rollback');
  const earlier = await packageWithBuild(context, 100);
  const latest = await packageWithBuild(context, 200);
  success(run(earlier, context));
  const blocked = join(context.data, 'incompatible');
  await writeFile(blocked, '');
  assert.notEqual(run(latest, context).status, 0);
  await assertProgram(context, 100);
  await rm(blocked);
  success(run(latest, context));
  assert.notEqual(run(earlier, context).status, 0);
  await assertProgram(context, 200);
  await writeFile(join(context.data, 'after-upgrade.txt'), 'New work');
  await writeFile(blocked, '');
  assert.notEqual(run(latest, context, { rollback: true }).status, 0);
  await assertProgram(context, 200);
  await rm(blocked);
  success(run(latest, context, { rollback: true }));
  await assertProgram(context, 100);
  assert.equal(await readFile(join(context.data, 'after-upgrade.txt'), 'utf8'), 'New work');
  assert.match(await readFile(join(context.data, 'checked.txt'), 'utf8'), /--check-workspace/);
});

test('rollback to a v2 installation preserves staged recordings until the current build recovers them', { skip: !win }, async () => {
  const context = await makeCase('staged-recordings');
  const earlier = await packageWithBuild(context, 100);
  const latest = await packageWithBuild(context, 200);
  success(run(earlier, context));
  await writeFile(join(context.dest, '.lecturelens-install'), 'LectureLens Windows installation v2');
  success(run(latest, context));
  const pending = join(context.data, 'recording-pending');
  const coreStage = join(pending, 'core');
  await mkdir(coreStage);
  const committed = join(pending, 'lecture~0.0.1000.12abcdef.json');
  await writeFile(committed, 'compatible finalized queue entry');
  for (const staged of [
    join(pending, 'lecture~1.draft'),
    join(pending, 'lecture~1.draft-c14d9478-5958-4cb1-8e8e-c866a8a4038f.tmp'),
    join(coreStage, 'unfinished.wav'),
  ]) {
    await writeFile(staged, 'recording to recover');
    const result = run(latest, context, { rollback: true });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /pending recordings/i);
    await assertProgram(context, 200);
    assert.equal(await readFile(staged, 'utf8'), 'recording to recover');
    await rm(staged);
  }
  assert.equal(await readFile(join(context.dest, '.lecturelens-install'), 'utf8'), 'LectureLens Windows installation v3');
  success(run(latest, context, { rollback: true }));
  await assertProgram(context, 100);
  assert.equal(await readFile(committed, 'utf8'), 'compatible finalized queue entry');
});

async function pendingPath(context, suffix) {
  const parent = dirname(context.dest);
  const found = (await readdir(parent)).find(name => name.startsWith('.ll-') && name.endsWith(suffix));
  assert.ok(found, `Missing pending setup path ${suffix}`);
  return join(parent, found);
}

for (const phase of ['Prepared', 'OldMoved']) {
  test(`an interrupted v2 rollback in ${phase} checks new drafts again before resuming its switch`, { skip: !win }, async () => {
    const context = await makeCase(`staged-recording-interruption-${phase}`);
    const earlier = await packageWithBuild(context, 100);
    const latest = await packageWithBuild(context, 200);
    success(run(earlier, context));
    await writeFile(join(context.dest, '.lecturelens-install'), 'LectureLens Windows installation v2');
    success(run(latest, context));
    assert.notEqual(run(latest, context, { rollback: true, stopAt: 'old-moved' }).status, 0);
    const journalPath = await pendingPath(context, '.journal');
    // Advance the journal with the already moved binaries to model interruption
    // after committing OldMoved but before publishing the rollback candidate.
    if (phase === 'OldMoved') {
      const journal = await readFile(journalPath, 'utf8');
      assert.match(journal, /\nPrepared\n/);
      await writeFile(journalPath, journal.replace('\nPrepared\n', '\nOldMoved\n'));
    }
    const stage = join(context.data, 'recording-pending', 'lecture~4.draft');
    await writeFile(stage, 'arrived since the installer stopped');
    const result = run(latest, context, { rollback: true });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /pending recordings/i);
    await assertProgram(context, 200);
    assert.match(await readFile(journalPath, 'utf8'), /^LectureLens setup 2\nPrepared\n/);
    assert.equal(await readFile(stage, 'utf8'), 'arrived since the installer stopped');
    await rm(stage);
    success(run(latest, context, { rollback: true }));
    await assertProgram(context, 100);
  });
}

for (const stage of ['copying', 'old-moved', 'new-moved', 'previous-moved']) {
  test(`rerunning setup recovers a forced installer exit at ${stage}`, { skip: !win }, async () => {
    const context = await makeCase(`interruption-${stage}`);
    const earlier = await packageWithBuild(context, 100);
    const latest = await packageWithBuild(context, 200);
    success(run(earlier, context));
    assert.notEqual(run(latest, context, { stopAt: stage }).status, 0);
    const journal = await readFile(await pendingPath(context, '.journal'), 'utf8');
    if (stage === 'copying') {
      assert.match(journal, /\nCopying\n/);
      assert.ok((await readdir(await pendingPath(context, '.stage'))).length > 0);
      await assertProgram(context, 100);
    } else if (stage === 'old-moved') {
      assert.match(journal, /\nPrepared\n/);
      await assert.rejects(readFile(join(context.dest, 'LectureLens.exe')), { code: 'ENOENT' });
      await writeFile(join(context.data, 'incompatible'), '');
      assert.notEqual(run(latest, context).status, 0);
      await rm(join(context.data, 'incompatible'));
    } else if (stage === 'new-moved') {
      assert.match(journal, /\nOldMoved\n/);
      await assertProgram(context, 200);
    } else {
      assert.match(journal, /\nNewMoved\n/);
      assert.equal(await readFile(join(await pendingPath(context, '.previous'), 'LectureLens.exe'), 'utf8'), 'app payload 100');
    }
    success(run(latest, context));
    await assertProgram(context, 200);
    success(run(latest, context, { rollback: true }));
    await assertProgram(context, 100);
  });
}

test('resuming an interrupted rollback does not switch back to the newer build', { skip: !win }, async () => {
  const context = await makeCase('rollback-interruption');
  const earlier = await packageWithBuild(context, 100);
  const latest = await packageWithBuild(context, 200);
  success(run(earlier, context));
  success(run(latest, context));
  await writeFile(join(context.data, 'after-upgrade.txt'), 'New work');
  assert.notEqual(run(latest, context, { rollback: true, stopAt: 'previous-moved' }).status, 0);
  assert.match(await readFile(await pendingPath(context, '.journal'), 'utf8'), /\nNewMoved\nTrue\n/);
  await assertProgram(context, 100);
  success(run(latest, context, { rollback: true }));
  await assertProgram(context, 100);
  assert.equal(await readFile(join(context.data, 'after-upgrade.txt'), 'utf8'), 'New work');
});

test('refuses to swap binaries when the workspace is contained in the destination', { skip: !win }, async () => {
  const context = await makeCase('overlap');
  const latest = await packageWithBuild(context, 200);
  context.data = join(context.dest, 'data');
  await mkdir(context.data, { recursive: true });
  await writeFile(join(context.data, 'course.txt'), 'Leave this in place');
  const result = run(latest, context);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /separate folders/);
  assert.equal(await readFile(join(context.data, 'course.txt'), 'utf8'), 'Leave this in place');
});
