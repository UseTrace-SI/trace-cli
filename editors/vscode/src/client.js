// Small client for the existing read-only CLI dashboard. No server address,
// cookie, arbitrary arguments or file action ever comes from the webview.
'use strict';
const { spawn } = require('node:child_process');
const fs = require('node:fs/promises');
const http = require('node:http');
const path = require('node:path');

const MAX_RESPONSE = 8 * 1024 * 1024;
const MAX_LINE = 1024 * 1024;
const STOPPED = 'This inspection has ended. Refresh to read the file again.';
const MISSING = 'Trace was not found. Set Trace History: Executable to an absolute CLI path in User Settings.';
const UNSUPPORTED = 'Use a Trace build that supports dashboard --line and --review.';
class Problem extends Error {}

function within(root, name) {
  const rel = path.relative(root, name);
  return !path.isAbsolute(rel) && rel !== '..' && !rel.startsWith('..' + path.sep);
}

// Machine settings only. Never let the workspace choose an executable or use
// Windows' current-directory search order. Call spawn without a shell.
async function findTrace(configured, folders, search = process.env.PATH || '') {
  const name = process.platform === 'win32' ? 'trace.exe' : 'trace';
  const roots = configured ? [] : await Promise.all(folders.map(dir => fs.realpath(dir).catch(() => dir)));
  const tried = configured ? [configured] : search.split(path.delimiter)
    .filter(dir => path.isAbsolute(dir)).map(dir => path.join(dir, name));
  for (const candidate of tried) {
    if (!path.isAbsolute(candidate)) continue;
    try {
      const actual = await fs.realpath(candidate);
      // Apple's system tracing command is unrelated to this CLI.
      if (process.platform === 'darwin' && actual === '/usr/bin/trace') continue;
      if (process.platform === 'win32' && !actual.toLowerCase().endsWith('.exe')) continue;
      if (!configured && (folders.some(folder => within(folder, candidate)) ||
          roots.some(folder => within(folder, actual)))) continue;
      if (!(await fs.stat(actual)).isFile()) continue;
      await fs.access(actual, fs.constants.X_OK);
      return actual;
    } catch { /* try the next PATH entry */ }
  }
  throw new Problem(MISSING);
}

async function locate(folder, filename, line) {
  if (!Number.isSafeInteger(line) || line < 1 || line > MAX_LINE) throw new Problem('Select a source line starting at 1.');
  if (!path.isAbsolute(filename) || !path.isAbsolute(folder) || !within(folder, filename)) {
    throw new Problem('Choose a file in the current workspace.');
  }
  const relative = path.relative(folder, filename);
  if (!relative || /[\r\n\0]/.test(relative)) throw new Problem('Choose a regular source file.');
  let current = folder, repo;
  const pieces = relative.split(path.sep);
  for (const [i, piece] of pieces.entries()) {
    // Include nested repositories and linked worktrees without invoking Git.
    const git = await fs.lstat(path.join(current, '.git')).catch(() => null);
    if (git && (git.isFile() || git.isDirectory())) repo = current;
    current = path.join(current, piece);
    const info = await fs.lstat(current).catch(() => null);
    if (!info || info.isSymbolicLink() || (i === pieces.length - 1 ? !info.isFile() : !info.isDirectory())) {
      throw new Problem('Choose a saved regular file inside the repository. Linked paths are unavailable.');
    }
  }
  if (!repo) throw new Problem('Open the repository root or a folder containing it in VS Code.');
  const file = path.relative(repo, filename).split(path.sep).join('/');
  if (file.includes('\\') || file.includes(':')) throw new Problem('This path cannot be used with Trace line history.');
  return { repo, file, line };
}

function failure(status, review, purpose) {
  if (status === 409) return 'The file changed. Refresh the inspection before previewing it again.';
  if (status === 416) return review ? 'This line is outside the committed file.' : 'Select a line in the saved file.';
  if (purpose === 'preview') return 'This edit needs terminal review. Trace previews only single-file text edits here.';
  if (purpose === 'brief') return 'A handoff is unavailable for this step.';
  if (status === 404) return review
    ? 'No shared history for this path. Check the committed file and local Trace notes.'
    : 'No recorded edit is available for this file. Check its history and current exclusions.';
  if (status === 422) return 'Trace reads regular UTF-8 text files up to 1 MiB.';
  return 'Trace could not read this history. Refresh to try again.';
}

function startupError(stderr) {
  if (/unknown flag|unknown command/i.test(stderr)) return UNSUPPORTED;
  if (/no local Trace notes/i.test(stderr)) return 'No Trace notes are available. Fetch the team’s notes in the terminal, then refresh.';
  if (/trace is not initialized/i.test(stderr)) return 'This checkout has no Trace history. Record a turn or fetch the team’s notes.';
  return 'Could not start Trace. Check the CLI version and the selected repository.';
}

class Session {
  #proc;
  #cancel = new AbortController();
  #port;
  #cookie;
  #version;
  #steps = new Set();
  #review;
  #target;
  #timer;
  #onStop;

  constructor(target, review, onStop = () => {}) {
    this.#target = target;
    this.#review = review;
    this.#onStop = onStop;
  }

  get closed() { return this.#cancel.signal.aborted; }
  get review() { return this.#review; }

  async open(bin) {
    if (this.closed || this.#proc) throw new Problem(STOPPED);
    const { file, line, repo } = this.#target;
    const args = ['dashboard', '--port', '0', '--line=' + file + ':' + line];
    if (this.#review) args.push('--review');
    try {
      this.#proc = spawn(bin, args, {
        cwd: repo, stdio: ['ignore', 'pipe', 'pipe'], shell: false, windowsHide: true,
        env: { ...process.env, TRACE_NO_UPDATE_CHECK: '1', TRACE_OFFLINE: '1' },
      });
      const child = this.#proc;
      const token = await new Promise((resolve, reject) => {
        let stdout = '', stderr = '', started = false;
        const timer = setTimeout(() => reject(new Problem('Trace did not start in time. Refresh to try again.')), 30000);
        timer.unref();
        const stop = () => {
          clearTimeout(timer);
          reject(new Problem(STOPPED));
        };
        this.#cancel.signal.addEventListener('abort', stop, { once: true });
        child.once('error', () => { clearTimeout(timer); reject(new Problem(MISSING)); });
        child.once('close', () => {
          clearTimeout(timer);
          if (!started) reject(new Problem(startupError(stderr)));
          else if (!this.closed) this.#expired();
        });
        child.stderr.on('data', bytes => { if (!started) stderr = (stderr + bytes).slice(-4096); });
        child.stdout.on('data', bytes => {
          if (started) return;
          stdout += bytes;
          if (stdout.length > 4096) { reject(new Problem(UNSUPPORTED)); return; }
          if (!stdout.includes('\n')) return;
          const match = /^dashboard listening on http:\/\/127\.0\.0\.1:(\d{1,5})\/\?token=([A-Za-z0-9_-]{43}) \(Ctrl-C to stop\)\r?\n/.exec(stdout);
          clearTimeout(timer);
          if (!match || +match[1] < 1 || +match[1] > 65535) { reject(new Problem(UNSUPPORTED)); return; }
          started = true;
          this.#port = +match[1];
          stdout = stderr = '';
          resolve(match[2]);
        });
      });
      const response = await this.#get('/?token=' + token);
      const expected = 'trace_dashboard_' + this.#port + '=' + token;
      if (response.status !== 303 || response.headers.location !== '/' ||
          response.headers['set-cookie']?.[0]?.split(';')[0] !== expected) throw new Problem(UNSUPPORTED);
      this.#cookie = expected;
      // The CLI can switch to note-only review in a clone with no recorder.
      const files = await this.#json('/api/line-files', 'lines');
      if (!Array.isArray(files)) {
        if (!files || !Array.isArray(files.files) || !/^[a-f0-9]{40,64}$/.test(files.commit)) throw new Problem(UNSUPPORTED);
        this.#review = true;
      } else if (this.#review) throw new Problem(UNSUPPORTED);
      const source = await this.#json('/api/lines?start=1', 'lines');
      if (source?.path !== file || !Array.isArray(source.lines) || !Array.isArray(source.edits) ||
          (this.#review && (source.edits.length || source.version || source.lines.some(l => l.request || l.step)))) {
        throw new Problem(UNSUPPORTED);
      }
      if (!this.#review) {
        this.#version = source.version;
        if (!/^[a-f0-9]{64}$/.test(this.#version || '')) throw new Problem(UNSUPPORTED);
        for (const entry of [...source.edits, ...source.lines]) {
          if (Number.isSafeInteger(entry.step) && entry.step > 0) this.#steps.add(entry.step);
        }
      }
      const { lines, edits, total, more_edits } = source;
      const row = lines.find(l => l.number === line);
      if (!row && total) throw new Problem(failure(416, this.#review, 'lines'));
      const meta = this.#review ? {
        commit: files.commit, trust: files.trust_commit, problems: files.trust_problems, skipped: files.skipped,
      } : null;
      return { file, line, row, total, edits, more: more_edits, meta, review: this.#review };
    } catch (err) {
      this.close();
      throw err instanceof Problem ? err : new Problem('Cannot read Trace history. Check your CLI and try again.');
    }
  }

  #expired() { this.close(); this.#onStop(); }

  #get(route) {
    if (this.closed) throw new Problem(STOPPED);
    clearTimeout(this.#timer);
    this.#timer = setTimeout(() => this.#expired(), 5 * 60 * 1000);
    this.#timer.unref();
    return new Promise((resolve, reject) => {
      const stop = () => reject(new Problem('Trace stopped responding. Refresh the inspection.'));
      const req = http.get({
        host: '127.0.0.1', port: this.#port, path: route, agent: false,
        headers: this.#cookie ? { Cookie: this.#cookie } : {}, signal: this.#cancel.signal,
      }, res => {
        const parts = [];
        let size = 0;
        res.on('error', stop);
        res.on('data', part => {
          size += part.length;
          if (size > MAX_RESPONSE) { req.destroy(); stop(); }
          else parts.push(part);
        });
        res.on('end', () => resolve({
          status: res.statusCode, headers: res.headers, body: Buffer.concat(parts).toString('utf8'),
        }));
      });
      req.on('error', stop);
      req.setTimeout(32000, () => { req.destroy(); stop(); });
    });
  }

  async #json(route, purpose) {
    const response = await this.#get(route);
    if (response.status !== 200) throw new Problem(failure(response.status, this.#review, purpose));
    try { return JSON.parse(response.body); } catch { throw new Problem(UNSUPPORTED); }
  }

  async detail(action, step) {
    if (this.closed) throw new Problem(STOPPED);
    if (this.#review || !this.#steps.has(step)) throw new Problem('Select a saved working-file edit.');
    if (action === 'brief') {
      const result = await this.#json('/api/brief?step=' + step, action);
      if (typeof result?.text !== 'string') throw new Problem(UNSUPPORTED);
      return { text: result.text };
    }
    if (action !== 'preview') throw new Problem('Unsupported line action.');
    const q = new URLSearchParams({ path: this.#target.file, version: this.#version, step: String(step) });
    const result = await this.#json('/api/line-preview?' + q, action);
    if (!['clean', 'conflict', 'nothing'].includes(result?.status)) throw new Problem(UNSUPPORTED);
    return result;
  }

  close() {
    if (this.closed) return;
    this.#cancel.abort();
    this.#cookie = this.#version = undefined;
    clearTimeout(this.#timer);
    const proc = this.#proc;
    if (!proc || proc.exitCode !== null || proc.signalCode) return;
    proc.kill();
    const timer = setTimeout(() => {
      if (proc.exitCode === null && !proc.signalCode) proc.kill('SIGKILL');
    }, 6000);
    timer.unref();
    proc.once('close', () => clearTimeout(timer));
  }
}
module.exports = { Session, Problem, findTrace, locate, failure };
