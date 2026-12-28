'use strict';
const assert = require('node:assert/strict');
const { test } = require('node:test');
const { join, delimiter, dirname } = require('node:path');
const { tmpdir } = require('node:os');
const fs = require('node:fs/promises');
const { locate, findTrace, failure, Session, Problem } = require('../src/client');

async function sandbox(t) {
  const dir = await fs.mkdtemp(join(tmpdir(), 'trace-editor-'));
  t.after(() => fs.rm(dir, { recursive: true, force: true, maxRetries: 5 }));
  return dir;
}

test('chooses the innermost Git checkout and passes a literal relative file path', async t => {
  const folder = await sandbox(t);
  const repo = join(folder, 'nested checkout');
  const file = join(repo, 'files', '#1 + notes (draft).md');
  await fs.mkdir(join(folder, '.git'));
  await fs.mkdir(dirname(file), { recursive: true });
  await fs.writeFile(file, 'A\n');
  assert.equal((await locate(folder, file, 1)).repo, folder);
  await fs.writeFile(join(repo, '.git'), 'gitdir: somewhere');
  assert.deepEqual(await locate(folder, file, 49), { repo, file: 'files/#1 + notes (draft).md', line: 49 });
  for (const line of [NaN, 0, -1, 1.3, '1', 1048577]) {
    await assert.rejects(locate(folder, file, line), /source line/);
  }
  for (const name of [folder, folder + '-other', dirname(file), join(folder, 'missing'), 'wrong.txt']) {
    await assert.rejects(locate(folder, name, 1), Problem);
  }
  await assert.rejects(locate(dirname(file), file, 1), /repository root/);
});

test('declines a symlinked subdirectory even if the file itself is regular', async t => {
  const folder = await sandbox(t);
  await fs.mkdir(join(folder, '.git'));
  await fs.mkdir(join(folder, 'files'));
  await fs.writeFile(join(folder, 'files', 'safe.txt'), 'hello');
  await fs.symlink(join(folder, 'files'), join(folder, 'linked'), 'junction');
  await assert.rejects(locate(folder, join(folder, 'linked', 'safe.txt'), 1), /Linked paths/);
});

test('PATH lookup ignores relative entries and workspace executables', async t => {
  const dir = await sandbox(t);
  const root = join(dir, 'work');
  const bin = join(dir, 'work-tools');
  const name = process.platform === 'win32' ? 'trace.exe' : 'trace';
  for (const path of [root, bin]) {
    await fs.mkdir(path);
    await fs.writeFile(join(path, name), '', { mode: 0o700 });
  }
  const search = ['', '.', root, bin].join(delimiter);
  const expected = await fs.realpath(join(bin, name));
  assert.equal(await findTrace('', [root], search), expected);
  assert.equal(await findTrace(expected, [root], ''), expected);
  await assert.rejects(findTrace('', [root], root), /absolute CLI path/);
  await assert.rejects(findTrace('trace', [root], search), /absolute CLI path/);
  await assert.rejects(findTrace(join(bin, 'missing'), [root], search), /absolute CLI path/);
  if (process.platform !== 'win32') {
    const alias = join(dir, 'alias');
    await fs.symlink(root, alias);
    await assert.rejects(findTrace('', [await fs.realpath(root)], alias), /absolute CLI path/);
    await assert.rejects(findTrace('', [alias], root), /absolute CLI path/);
  }
});

test('errors give a next action for the current view', () => {
  assert.match(failure(409, false, 'preview'), /Refresh/);
  assert.match(failure(404, true, 'lines'), /notes/);
  assert.match(failure(404, false, 'lines'), /recorded/);
  assert.match(failure(416, true, 'lines'), /committed/);
  assert.match(failure(422, false, 'lines'), /UTF-8/);
  assert.match(failure(422, false, 'preview'), /terminal/);
});

test('a failed launcher never exposes a command line or checkout path', async t => {
  const repo = await sandbox(t);
  const session = new Session({ repo, file: 'personal-file', line: 1 }, false);
  await assert.rejects(session.open(join(repo, 'absent-secret')), e =>
    e instanceof Problem && !e.message.includes(repo) && !e.message.includes('secret'));
  assert.equal(session.closed, true);
  session.close();
  await assert.rejects(session.detail('brief', 1), /ended/);
});

test('a closed session refuses to launch and has no visible state', async () => {
  const session = new Session({ repo: '/local', file: 'abc', line: 1 }, false);
  await assert.rejects(session.detail('preview', 1), /Select/);
  assert.deepEqual(Object.keys(session), []);
  session.close();
  await assert.rejects(session.open(process.execPath), /ended/);
});
