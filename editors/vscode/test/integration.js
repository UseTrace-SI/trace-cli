'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const { Session, locate, findTrace } = require('../src/client');
const [trace, author, reader, formatted] = process.argv.slice(2);
const filename = 'delivery.py';

async function check(folder, line, review, run) {
  const target = await locate(folder, path.join(folder, filename), line);
  const session = new Session(target, review);
  try {
    const source = await session.open(trace);
    assert.equal(source.line, line);
    assert.equal(source.row.number, line);
    assert(!/trace_dashboard_|127\.0\.0\.1|\?token=/.test(JSON.stringify(source)));
    await run(source, session);
  } finally {
    session.close();
  }
}

async function main() {
  assert.equal(await findTrace(trace, [author, reader]), await fs.realpath(trace));
  const file = path.join(author, filename);
  const original = await fs.readFile(file);
  await check(author, 1, false, async (source, session) => {
    assert.equal(source.row.kind, 'turn');
    assert.equal(source.row.step, 1);
    assert.equal(source.row.confidence, 'exact');
    assert.equal(source.row.agent, 'claude-code');
    assert.equal(source.row.text, 'RETRIES = 8');
    assert.equal(source.edits[0].step, 1);
    assert(!('version' in source) && !('lines' in source));
    await assert.rejects(session.detail('apply', 1), /Unsupported/);
    await assert.rejects(session.detail('brief', 999), /Select/);
    const brief = await session.detail('brief', 1);
    assert.match(brief.text, /delivery\.py/);
    const preview = await session.detail('preview', 1);
    assert.equal(preview.status, 'clean');
    assert.match(preview.patch, /\+RETRIES = 2/);
    assert.doesNotMatch(preview.patch, /-TIMEOUT/);
    assert.deepEqual(await fs.readFile(file), original);
    try {
      await fs.appendFile(file, '# A new change\n');
      await assert.rejects(session.detail('preview', 1), /Refresh/);
    } finally {
      await fs.writeFile(file, original);
    }
  });
  await check(author, 2, false, async source => assert.equal(source.row.kind, 'human'));
  await check(formatted, 1, false, async (source, session) => {
    assert.equal(source.row.confidence, 'normalized');
    const preview = await session.detail('preview', 1);
    assert.equal(preview.status, 'conflict');
    assert(preview.conflicts.length);
    assert(!preview.patch);
  });
  for (const [folder, review] of [[formatted, true], [reader, false], [reader, true]]) {
    await check(folder, 1, review, async (source, session) => {
      assert.equal(source.review, true);
      assert.equal(source.row.text, 'RETRIES  = 8');
      assert.equal(source.row.note.contributor, 'ai');
      assert.equal(source.row.note.signature, 'valid');
      if (folder === reader) assert(source.row.note.carried_from);
      assert(!source.row.request && !source.row.step && !source.edits.length);
      await assert.rejects(session.detail('brief', 1), /Select/);
      await assert.rejects(session.detail('preview', 1), /Select/);
    });
  }
  await check(reader, 2, true, async source => assert.equal(source.row.note.contributor, 'human'));
  await check(reader, 6, true, async source => assert.equal(source.row.note, undefined));
  await assert.rejects(check(reader, 99, true, () => assert.fail()), /outside the committed file/);
  assert.deepEqual(await fs.readFile(file), original);
  console.log('Trace editor client passed working, stale, shared, note-only and unknown line checks.');
}
main().catch(e => { console.error(e); process.exitCode = 1; });
