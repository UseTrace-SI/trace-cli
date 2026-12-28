'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const vscode = require('vscode');

const run = name => vscode.commands.executeCommand('traceHistory.' + name);
async function select(index, row) {
  const folder = vscode.workspace.workspaceFolders[index];
  const file = vscode.Uri.joinPath(folder.uri, 'delivery.py');
  const doc = await vscode.workspace.openTextDocument(file);
  const editor = await vscode.window.showTextDocument(doc, { viewColumn: vscode.ViewColumn.One, preview: false });
  const position = new vscode.Position(row - 1, 0);
  editor.selection = new vscode.Selection(position, position);
  return editor;
}

exports.run = async () => {
  assert.equal(vscode.workspace.isTrusted, true);
  const editor = await select(0, 1);
  const file = editor.document.uri.fsPath;
  const before = await fs.readFile(file);
  try {
    assert.equal(await run('inspect'), 'turn');
    assert.equal(await run('preview'), 'clean');
    assert.equal(await run('brief'), 'brief');
    assert.equal(await run('refresh'), 'turn');
    assert(await editor.edit(builder => builder.insert(new vscode.Position(0, 0), '# unsaved ')));
    assert(editor.document.isDirty);
    assert.equal(await run('preview'), 'unavailable');
    assert.equal(await run('inspect'), 'unavailable');
    await vscode.commands.executeCommand('workbench.action.files.revert');
    await select(0, 2);
    assert.equal(await run('inspect'), 'human');
    assert.equal(await run('brief'), 'unavailable');
    await select(2, 1);
    assert.equal(await run('inspect'), 'turn');
    assert.equal(await run('preview'), 'conflict');
    await select(1, 1);
    assert.equal(await run('review'), 'shared');
    assert.equal(await run('preview'), 'unavailable');
    assert.equal(await run('brief'), 'unavailable');
    assert.equal(await run('inspect'), 'shared');
    await select(1, 6);
    assert.equal(await run('review'), 'unknown');
    assert.deepEqual(await fs.readFile(file), before);
    console.log('VS Code ' + vscode.version + ' passed working line, preview, handoff, unsaved, shared and unknown checks.');
  } finally {
    await run('close');
  }
  assert.equal(await run('refresh'), 'closed');
};
