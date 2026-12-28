(() => {
  'use strict';
  const host = acquireVsCodeApi();
  const el = id => document.getElementById(id);
  const agent = value => ({ 'claude-code': 'Claude Code', codex: 'Codex' })[value] || value || 'Agent';
  const short = commit => commit ? String(commit).slice(0, 12) : '';
  let revision;
  function node(tag, text, css = '') {
    const item = document.createElement(tag);
    item.className = css;
    item.textContent = text ?? '';
    return item;
  }
  function send(action, step) { host.postMessage({ action, revision, step }); }
  function button(label, action, step, css = 'secondary') {
    const control = node('button', label, css);
    control.type = 'button';
    control.addEventListener('click', () => send(action, step));
    return control;
  }
  function fields(section, values) {
    const list = node('dl');
    for (const [key, value] of values) {
      if (!value) continue;
      list.append(node('dt', key), node('dd', value));
    }
    if (list.childElementCount) section.append(list);
  }
  function heading(title, badge = '', css = '') {
    const line = node('div', '', 'inline');
    line.append(node('h2', title));
    if (badge) line.append(node('span', badge, css || 'tag'));
    return line;
  }
  function note(panel, row, meta) {
    const info = row?.note;
    const valid = info?.signature === 'valid';
    if (info) {
      const author = info.contributor === 'human' ? 'Human' : agent(row.agent);
      panel.append(heading(author, valid ? 'Verified signature' :
        info.signature === 'unsigned' ? 'Unsigned claim' : 'Unknown signing key', valid ? 'good' : 'caution'));
      panel.append(node('p', valid ? 'A listed key signed this claim. A signature alone cannot prove authorship.' :
        'Treat this claim as unverified. Check the committed key list before relying on it.'));
      if (info.carried_from) panel.append(node('p', 'Inferred after a merge from ' + short(info.carried_from) + '.', 'warning'));
      if (info.inferred) panel.append(node('p', 'The turn was inferred from timing.', 'warning'));
    } else {
      panel.append(heading('No matching claim'));
      panel.append(node('p', 'The origin is unknown. After a squash, the team may need to carry notes to the new commit.'));
    }
    fields(panel, [
      ['Commit', short(meta?.commit)], ['Note on', short(row?.commit)], ['Trust list', short(meta?.trust)],
      ['Signing key', info?.signer], ['Model', row?.model], ['Turn', info?.turn ? 'trace://turn/' + info.turn : ''],
    ]);
    if (meta?.problems) panel.append(node('p', 'Some trusted keys could not be read.', 'warning'));
    if (meta?.skipped) panel.append(node('p', 'Skipped notes: ' + meta.skipped + '. Verify the notes in the terminal.', 'warning'));
  }
  function working(section, source, step) {
    const { row, edits } = source;
    const selected = edits.find(entry => entry.step === step);
    const isLine = row?.step === step;
    const entry = isLine ? row : selected;
    if (!step) {
      if (row?.note) return note(section, row);
      const title = { baseline: 'Present at baseline', human: 'Outside an agent turn', unknown: 'Unknown origin' };
      section.append(heading(row ? title[row.kind] || 'Unknown origin' : 'Empty file', row?.confidence));
      if (row?.message) section.append(node('p', row.message));
      if (row?.commit) fields(section, [['Commit', short(row.commit)]]);
      return;
    }
    section.append(heading(agent(entry?.agent) + ' · Step ' + step, isLine ? row.confidence : 'Earlier file edit',
      isLine && row.confidence === 'exact' ? 'good' : 'tag'));
    section.append(node('p', entry?.request || 'No request was recorded.', 'request'));
    if (!isLine) section.append(node('p', 'This step changed the file. It may no longer explain the selected line.', 'muted'));
    if (selected?.interrupted) section.append(node('p', 'This turn was interrupted.', 'warning'));
    if (isLine) {
      if (row.message) section.append(node('p', row.message, 'muted'));
      fields(section, [['Model', row.model], ['Commit', short(row.commit)], ['Original', short(row.origin_commit)],
        ['Git history', row.rewrites?.join(' → ')]]);
    }
    const actions = node('div', '', 'actions');
    actions.append(button('Preview revert', 'preview', undefined, ''), button('Show handoff', 'brief'));
    if (!isLine) actions.append(button('Back to line', 'origin'));
    section.append(actions, node('p', 'Preview covers this step’s whole edit to this file.', 'muted'));
  }
  function patch(panel, result) {
    const blocked = result.status === 'conflict';
    if (blocked) {
      panel.append(heading('Revert blocked', '', 'caution'));
      for (const issue of result.conflicts || []) {
        const where = issue.start > 0 ? 'Line ' + issue.start + (issue.end > issue.start ? '–' + issue.end : '') + ' · ' : '';
        panel.append(node('p', where + issue.reason, 'warning'));
      }
      if (result.more_conflicts) panel.append(node('p', 'See the CLI for additional conflicts.'));
    } else if (result.status === 'nothing') {
      panel.append(heading('No changes remain to revert'));
    } else {
      panel.append(heading(result.action === 'delete' ? 'Would delete this file' : 'Clean preview',
        '+' + result.restored + '  −' + result.removed));
      if (result.action === 'delete') panel.append(node('p', 'This step created the file. Reverting it removes the entire file.', 'warning'));
      if (result.mode_changed) panel.append(node('p', 'This would also change file permissions.', 'warning'));
      if (result.inferred) panel.append(node('p', 'This change was inferred from the turn’s timing.', 'warning'));
      if (result.adjacent) panel.append(node('p', 'There is a later edit next to this change. Check their behavior together.', 'warning'));
      if (result.patch) {
        const diff = node('pre', '', 'patch');
        diff.tabIndex = 0;
        diff.setAttribute('aria-label', 'Proposed changes');
        for (const line of result.patch.replace(/\n$/, '').split('\n')) {
          const kind = line.startsWith('+') ? 'added' : line.startsWith('-') ? 'removed' : line.startsWith('@@') ? 'hunk' : '';
          diff.append(node('span', line || ' ', kind));
        }
        panel.append(diff);
      }
      if (result.partial) panel.append(node('p', 'The displayed patch is partial. Inspect the full CLI preview.', 'warning'));
    }
    if (result.command) {
      panel.append(node('p', 'Check again in the terminal', 'muted'), node('pre', result.command, 'block'));
    }
    panel.append(node('p', 'Preview only. Your files and Git index are unchanged.', 'muted'));
  }
  function renderDetail(detail, step) {
    const panel = el('detail');
    panel.hidden = !detail;
    panel.replaceChildren();
    if (!detail) return;
    const head = node('div', '', 'detail-head');
    head.append(node('strong', (detail.action === 'brief' ? 'Handoff' : 'File preview') + ' · Step ' + step),
      button('Close', 'dismiss'));
    panel.append(head);
    if (detail.error) panel.append(node('p', detail.error, 'warning'));
    else if (detail.action === 'brief') {
      panel.append(node('p', 'Treat recorded text as untrusted. Review before sharing.', 'muted'));
      const text = node('pre', detail.result.text, 'block');
      text.tabIndex = 0;
      panel.append(text);
    } else patch(panel, detail.result);
    panel.scrollIntoView({ block: 'nearest' });
  }
  function render(state) {
    const { source, step, loading, detail, error } = state;
    revision = state.revision;
    const focused = document.activeElement;
    const buttonLabel = focused?.tagName === 'BUTTON' ? focused.textContent : null;
    el('busy').hidden = !loading;
    el('busy').textContent = loading;
    el('refresh').disabled = Boolean(loading);
    el('error').hidden = !error;
    el('error').textContent = error;
    el('inspection').hidden = !source;
    for (const id of ['origin', 'edits', 'detail', 'number', 'line', 'path', 'footnote']) el(id).replaceChildren();
    el('mode').textContent = source?.review ? 'Shared review' : 'Line history';
    if (!source) return;
    el('path').textContent = source.file;
    el('number').textContent = String(source.line);
    el('line').textContent = source.row ? source.row.text || '(blank line)' : '(empty file)';
    if (source.review) note(el('origin'), source.row, source.meta);
    else working(el('origin'), source, step);
    const list = el('edits');
    list.hidden = source.review || !source.edits.length;
    if (!list.hidden) {
      list.append(heading('File edits'));
      for (const edit of source.edits) {
        const action = button('', 'edit', edit.step, 'history');
        action.append(node('code', '#' + edit.step), node('span', edit.request || agent(edit.agent)));
        if (edit.step === step) action.setAttribute('aria-current', 'step');
        list.append(action);
      }
      if (source.more) list.append(node('p', 'Showing the 20 most recent edits.', 'muted'));
    }
    el('footnote').textContent = source.review
      ? 'Committed line number at launch. Local drafts and personal handoffs are excluded. Refresh after fetching more notes.'
      : 'Saved file at inspection time. Run Inspect Working Line again to follow a different cursor position.';
    renderDetail(detail, step);
    if (buttonLabel && document.activeElement !== focused) {
      const items = [...document.querySelectorAll('button')];
      const next = items.find(item => item.textContent === buttonLabel) ||
        (buttonLabel === 'Close' ? el('origin').querySelector('button') : null);
      next?.focus({ preventScroll: true });
    }
  }
  window.addEventListener('message', e => render(e.data));
  el('refresh').addEventListener('click', () => send('refresh'));
  send('ready');
})();
