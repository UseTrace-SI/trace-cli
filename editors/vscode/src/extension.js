'use strict';
const vscode = require('vscode');
const { readFileSync } = require('node:fs');
const { randomBytes } = require('node:crypto');
const { join } = require('node:path');
const { Session, Problem, findTrace, locate } = require('./client');

const viewType = 'traceHistory.inspector';
const setting = 'traceHistory';
const context = (key, value) => vscode.commands.executeCommand('setContext', setting + '.' + key, value);
const message = e => e instanceof Problem ? e.message : 'Trace could not complete this request. Check your local CLI.';
const dirty = 'Save the working file first. Trace reads the version on disk.';

function page() {
  const asset = name => readFileSync(join(__dirname, '..', 'media', name), 'utf8');
  const nonce = randomBytes(20).toString('hex');
  return asset('view.html').replaceAll('@@nonce@@', nonce)
    .replace('@@style@@', () => asset('view.css')).replace('@@script@@', () => asset('view.js'));
}

class Inspector {
  constructor() {
    this.revision = 0;
    this.operation = 0;
    this.ready = false;
  }

  reset() {
    ++this.revision;
    ++this.operation;
    this.session?.close();
    this.session = null;
    this.step = null;
    this.source = null;
    this.detail = null;
    this.error = '';
    this.loading = '';
    void context('hasStep', false);
  }

  close() {
    const panel = this.panel;
    this.panel = null;
    this.ready = false;
    this.document = null;
    this.reset();
    panel?.dispose();
    void context('isOpen', false);
  }

  show() {
    if (this.panel) {
      this.panel.reveal(this.panel.viewColumn || vscode.ViewColumn.Beside, true);
      return;
    }
    const panel = this.panel = vscode.window.createWebviewPanel(viewType, 'Trace', {
      viewColumn: vscode.ViewColumn.Beside, preserveFocus: true,
    }, { enableScripts: true, enableCommandUris: false, localResourceRoots: [] });
    panel.onDidDispose(() => { if (this.panel === panel) { this.panel = null; this.close(); } });
    panel.webview.onDidReceiveMessage(request => {
      if (this.panel !== panel || !request || typeof request !== 'object') return;
      if (request.action === 'ready') { this.ready = true; this.publish(); return; }
      if (request.revision !== this.revision || !vscode.workspace.isTrusted) return;
      switch (request.action) {
        case 'refresh': return this.refresh();
        case 'edit': return this.select(request.step);
        case 'origin': return this.select(null);
        case 'preview': case 'brief': return this.read(request.action);
        case 'dismiss': this.operation++; this.detail = null; this.loading = ''; return this.publish();
      }
    });
    panel.webview.html = page();
    void context('isOpen', true);
  }

  publish() {
    if (!this.panel || !this.ready) return;
    // Deliberately omit the launcher, cookie, file version and physical path.
    void this.panel.webview.postMessage({
      revision: this.revision, source: this.source, step: this.step,
      detail: this.detail, loading: this.loading, error: this.error,
    });
  }

  invalidate(text) {
    this.reset();
    this.error = text;
    this.publish();
  }

  changed(document) {
    if (!this.panel || this.review || this.document?.uri.toString() !== document.uri.toString()) return;
    this.invalidate(document.isDirty ? dirty : 'The file changed. Refresh to inspect the saved version.');
  }

  async inspect(review) {
    const editor = vscode.window.activeTextEditor;
    if (!editor || editor.document.uri.scheme !== 'file' || editor.document.isUntitled || !vscode.workspace.isTrusted) {
      void vscode.window.showInformationMessage('Choose a saved file in a trusted local Git workspace.');
      return 'unavailable';
    }
    this.document = editor.document;
    this.line = editor.selection.active.line + 1;
    this.review = review;
    this.show();
    return this.refresh();
  }

  async refresh() {
    if (!this.panel || !this.document) return 'closed';
    this.reset();
    const { document, line, review, revision } = this;
    const folder = vscode.workspace.getWorkspaceFolder(document.uri);
    const fail = text => { this.invalidate(text); return 'unavailable'; };
    if (!folder || !vscode.workspace.isTrusted || folder.uri.scheme !== 'file') return fail('Open this file in a trusted local Git workspace.');
    if (document.isClosed) return fail('Reopen the source file and inspect a line again.');
    if (!review && document.isDirty) return fail(dirty);
    this.panel.title = review ? 'Trace · Shared review' : 'Trace · Line history';
    this.loading = review ? 'Reading committed history…' : 'Finding the turn…';
    this.publish();
    try {
      const configured = vscode.workspace.getConfiguration(setting).inspect('executable')?.globalValue || '';
      const roots = vscode.workspace.workspaceFolders.map(f => f.uri.fsPath);
      const [bin, target] = await Promise.all([findTrace(configured, roots), locate(folder.uri.fsPath, document.uri.fsPath, line)]);
      if (revision !== this.revision) return 'cancelled';
      this.session = new Session(target, review, () => {
        if (revision === this.revision) this.invalidate('The local session ended. Refresh to start again.');
      });
      const data = await this.session.open(bin);
      if (revision !== this.revision) return 'cancelled';
      this.review = data.review;
      this.panel.title = data.review ? 'Trace · Shared review' : 'Trace · Line history';
      this.source = data;
      this.select(null);
      return data.review ? (data.row?.note ? 'shared' : 'unknown') : data.row?.kind || 'empty';
    } catch (e) {
      return revision === this.revision ? fail(message(e)) : 'cancelled';
    }
  }

  select(step) {
    if (!this.source) return;
    if (step !== null && (this.review || !this.source.edits.some(edit => edit.step === step))) return;
    ++this.operation;
    this.step = this.review ? null : step ?? this.source.row?.step ?? null;
    this.detail = null;
    this.loading = '';
    void context('hasStep', Boolean(this.step));
    this.publish();
  }

  async read(action) {
    if (!this.source || this.review || !this.step || !this.session || !vscode.workspace.isTrusted) return 'unavailable';
    if (this.document.isDirty || this.document.isClosed) {
      this.invalidate(this.document.isDirty ? dirty : 'Reopen the file to inspect this line.');
      return 'unavailable';
    }
    const current = ++this.operation;
    this.loading = action === 'preview' ? 'Checking current edits…' : 'Reading handoff…';
    this.detail = null;
    this.publish();
    try {
      const result = await this.session.detail(action, this.step);
      if (current !== this.operation) return 'cancelled';
      this.detail = { action, result };
      return action === 'brief' ? 'brief' : result.status;
    } catch (e) {
      if (current !== this.operation) return 'cancelled';
      this.detail = { action, error: message(e) };
      return 'unavailable';
    } finally {
      if (current === this.operation) { this.loading = ''; this.publish(); }
    }
  }
}

function activate(extension) {
  const inspector = new Inspector();
  const commands = {
    inspect: () => inspector.inspect(false), review: () => inspector.inspect(true),
    refresh: () => inspector.refresh(), preview: () => inspector.read('preview'),
    brief: () => inspector.read('brief'), close: () => inspector.close(),
  };
  for (const [name, run] of Object.entries(commands)) {
    extension.subscriptions.push(vscode.commands.registerCommand(setting + '.' + name, run));
  }
  extension.subscriptions.push(
    vscode.workspace.onDidChangeTextDocument(e => { if (e.contentChanges.length) inspector.changed(e.document); }),
    vscode.workspace.onDidSaveTextDocument(doc => inspector.changed(doc)),
    vscode.workspace.onDidChangeWorkspaceFolders(() => inspector.close()),
    vscode.workspace.onDidChangeConfiguration(e => { if (e.affectsConfiguration(setting)) inspector.close(); }),
    { dispose: () => inspector.close() },
  );
}
module.exports = { activate };
