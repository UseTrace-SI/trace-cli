// Line history is an on-demand view of the current working file. None of
// these responses become part of the brief copied to another agent.
let fileRequest, lineRequest, previewRequest, lineSource, chosenLine;

function lineProblem(path, status) {
  const preview = path.startsWith("line-preview?");
  if (noteReview && status === 404) return "Choose a file in this commit with a local Trace note.";
  if (status === 409) return "The file changed since you opened it. Reload it before previewing again.";
  if (status === 416) return "That line is outside this file. Enter another line number.";
  if (preview) return "This edit could not be previewed here. Inspect the turn in the terminal.";
  if (status === 404) return "This file is unavailable. Choose a current, included file with a saved edit.";
  if (status === 422) return "Line history supports UTF-8 text files up to 1 MiB.";
  return "Could not read line history. Check the repository and try again.";
}

function exampleLines(path) {
  if (path === "line-files") return noteReview ? example.review : Object.keys(example.files);
  const params = new URLSearchParams(path.split("?")[1]), name = params.get("path");
  if (!Object.hasOwn(example.files, name)) throw new Error(lineProblem(path, 404));
  const file = example.files[name];
  if (path.startsWith("lines?")) {
    if (Number(params.get("line")) > Math.max(file.total, 1)) throw new Error(lineProblem(path, 416));
    return file;
  }
  const previews = example.previews[name], step = params.get("step");
  if (!Object.hasOwn(previews, step)) throw new Error(lineProblem(path, 422));
  return previews[step];
}

function stopInspection() {
  fileRequest?.abort();
  lineRequest?.abort();
  previewRequest?.abort();
  lineSource = chosenLine = null;
  $("line-layout").hidden = true;
  for (const id of ["origin", "file-edits", "code-lines", "reversal", "line-status"]) $(id).replaceChildren();
}

function customFile(enter) {
  $("line-path").hidden = $("cancel-path").hidden = !enter;
  $("line-file").hidden = enter;
  if (enter) {
    $("line-path").value = "";
    $("line-number").value = "";
    $("line-path").focus();
  }
  $("cancel-path").hidden = !enter || $("line-file").options.length <= 1;
}

function listFiles(files, selected) {
  const select = $("line-file");
  select.replaceChildren();
  for (const path of files) select.append(new Option(path, path));
  select.append(new Option("Enter another path…", ""));
  select.value = selected;
  customFile(!selected);
}

async function inspectLines(path, step, startLine) {
  stopInspection();
  fileRequest = new AbortController();
  const {signal} = fileRequest;
  $("line-file").disabled = $("jump").disabled = true;
  $("line-number").value = "";
  $("line-file").replaceChildren();
  customFile(false);
  $("line-status").textContent = "Finding recorded files…";
  $("inspector").showModal();
  try {
    const files = await read("line-files", signal);
    if (signal.aborted) return;
    if (startLine) {
      listFiles(files, "");
      return loadSource(null, startLine, null, true);
    }
    const b = current.brief;
    const draft = b.selection === "latest" && b.checkout.changes.find(file => files.includes(file.path));
    const selected = path || draft?.path || b.turns[0]?.paths.find(name => files.includes(name)) || files[0];
    if (selected && !files.includes(selected)) files.unshift(selected);
    listFiles(files, selected || "");
    if (selected) loadSource(selected, null, step || b.turns[0]?.step);
    else $("line-status").textContent = "No recent files to show. Enter the path of a file changed in a saved turn.";
  } catch (error) {
    if (signal.aborted) return;
    listFiles(path ? [path] : [], path || "");
    if (path || startLine) loadSource(path, startLine, step);
    else $("line-status").textContent = errorMessage(error);
  } finally {
    if (!signal.aborted) $("line-file").disabled = $("jump").disabled = false;
  }
}

async function loadSource(path, number, preferredStep, focus = false) {
  lineRequest?.abort();
  previewRequest?.abort();
  lineRequest = new AbortController();
  const {signal} = lineRequest;
  $("line-layout").hidden = true;
  $("line-status").textContent = noteReview ? "Reading committed lines…" : "Reading current lines…";
  const params = new URLSearchParams(path ? {path} : {start: 1});
  if (path && number) params.set("line", number);
  try {
    const file = await read("lines?" + params, signal);
    if (signal.aborted) return;
    if (!path || !$("line-path").hidden) {
      const files = Array.from($("line-file").options, option => option.value);
      listFiles([file.path, ...files.filter(name => name && name !== file.path)], file.path);
    }
    lineSource = file;
    $("line-status").textContent = "";
    $("line-layout").hidden = false;
    renderSource(file);
    const line = file.lines.find(l => l.number === number) ||
      file.lines.find(l => l.step && l.step === preferredStep) ||
      file.lines.find(l => l.step || l.note) || file.lines[0];
    selectLine(line, focus);
    if (preferredStep && line?.step !== preferredStep) {
      const edit = file.edits.find(item => item.step === preferredStep);
      if (edit) describeOrigin(null, edit);
    }
  } catch (error) {
    if (!signal.aborted) $("line-status").textContent = errorMessage(error);
  }
}

function jumpToLine() {
  const path = $("line-path").hidden ? $("line-file").value : $("line-path").value;
  const input = $("line-number");
  if (!path) {
    $("line-status").textContent = noteReview ? "Enter a path from a Trace note." : "Enter a repository-relative path from a saved turn.";
    $("line-path").focus();
    return;
  }
  if (!input.reportValidity()) return;
  loadSource(path, Number(input.value) || 1, null, true);
}

function originName(line) {
  if (line.note) {
    if (line.note.signature !== "valid") return "Unverified";
    return line.note.contributor === "human" ? "Human" : "Agent";
  }
  if (line.step) return "Step " + line.step;
  return ({baseline: "Baseline", human: "Outside turn", unknown: "Unknown"})[line.kind];
}

function renderSource(file) {
  const rows = $("code-lines"), head = $("source-head");
  const first = file.lines[0]?.number, last = file.lines.at(-1)?.number;
  head.replaceChildren(node("strong", "", noteReview ? "Committed file" : "Working file"));
  if (first > 1 || last < file.total) {
    head.append(node("span", "muted", first + "–" + last + " of " + file.total));
    for (const [title, n] of [["Previous page", first - 1], ["Next page", last + 1]]) {
      const control = button("", "icon-button", () => loadSource(file.path, n, null, true));
      control.setAttribute("aria-label", title);
      control.title = title;
      control.disabled = n < 1 || n > file.total;
      control.append(icon("arrow", n < first ? "back" : ""));
      head.append(control);
    }
  } else {
    head.append(node("span", "muted", count(file.total, "line")));
  }
  rows.replaceChildren();
  rows.scrollTop = 0;
  if (!file.lines.length) rows.append(node("p", "empty-file", "The current file is empty."));
  for (const line of file.lines) {
    const row = button("", "code-row", () => selectLine(line));
    row.dataset.number = line.number;
    row.tabIndex = -1;
    const stamp = node("span", "stamp origin-" + line.kind, originName(line));
    if (line.step || (line.note?.signature === "valid" && line.note.contributor === "ai")) stamp.prepend(agent(line.agent)[0]);
    row.append(node("span", "line-no", line.number), node("code", "", line.text), stamp);
    row.title = originName(line) + " · " + (line.note?.signature || line.confidence) +
      (line.note?.carried_from ? " · Inferred after a merge" : "");
    rows.append(row);
  }
}

function selectLine(line, focus = false) {
  chosenLine = line;
  $("line-number").value = line?.number || "";
  const rows = $("code-lines");
  const previous = rows.querySelector('[tabindex="0"]');
  previous?.removeAttribute("aria-current");
  if (previous) previous.tabIndex = -1;
  const row = line && rows.querySelector('[data-number="' + line.number + '"]');
  if (row) {
    row.setAttribute("aria-current", "true");
    row.tabIndex = 0;
  }
  const edit = line?.step && lineSource.edits.find(item => item.step === line.step);
  describeOrigin(line, edit);
  if (row) {
    if (focus) row.focus({preventScroll: true});
    const bounds = rows.getBoundingClientRect(), rect = row.getBoundingClientRect();
    if (rect.top < bounds.top || rect.bottom > bounds.bottom) {
      rows.scrollTop += rect.top - bounds.top - Math.max(0, (rows.clientHeight - rect.height) / 2);
    }
  }
}

function describeOrigin(line, edit) {
  previewRequest?.abort();
  $("source").hidden = false;
  $("reversal").hidden = true;
  $("reversal").replaceChildren();
  const panel = $("origin"), step = line?.step || edit?.step;
  if (noteReview) {
    describeNote(panel, line);
    return;
  }
  const title = line ? "Line " + line.number : edit ? "File edit" : "Line origin";
  const top = node("div", "origin-head inline");
  top.append(node("h3", "", title));
  if (line) {
    const tone = line.confidence === "exact" ? "good" : line.confidence === "normalized" ? "" : "warn";
    top.append(label(line.confidence, tone));
  }
  panel.replaceChildren(top);
  if (step) {
    const author = node("div", "inline author");
    author.append(...agent(line?.agent || edit?.agent), node("span", "step", "Step " + step));
    panel.append(author);
    if (line?.model) panel.append(node("p", "model", line.model));
    panel.append(node("p", "request", line?.request || edit?.request || "No request recorded"));
    if (edit?.interrupted) panel.append(label("Interrupted", "warn"));
    if (!line) {
      panel.append(node("p", "", "This step changed the file. Its changes may have moved or been replaced."));
      $("code-lines").querySelector("[aria-current]")?.removeAttribute("aria-current");
      $("line-number").value = "";
    }
  } else if (line) {
    const names = {baseline: "Present at baseline", human: "Outside an agent turn", unknown: "Origin unknown"};
    panel.append(node("p", "request", names[line.kind]));
  } else {
    panel.append(node("p", "", "Select a saved file edit below to inspect that step."));
  }
  if (line) renderEvidence(panel, line);
  if (step) {
    const actions = node("div", "line-actions");
    const open = button("Open step " + step, "button", () => {
      $("inspector").close();
      selectStep(step);
      $("detail").focus();
    });
    open.append(icon("arrow"));
    const preview = button("Preview revert", "button primary", () => previewEdit(step));
    preview.id = "preview-revert";
    preview.prepend(icon("undo"));
    actions.append(open, preview);
    panel.append(actions, node("p", "scope", "Preview the whole edit this step made to this file."));
  }
  const edits = $("file-edits");
  edits.replaceChildren();
  if (lineSource.edits.length) edits.append(node("h3", "", "Edits to this file"));
  for (const item of lineSource.edits) {
    const row = button("", "edit-row", () => {
      if (item.step === chosenLine?.step) selectLine(chosenLine, true);
      else {
        describeOrigin(null, item);
        $("origin").querySelector("button").focus();
      }
    });
    row.dataset.step = item.step;
    if (step === item.step) row.setAttribute("aria-current", "step");
    row.append(node("span", "step", "#" + item.step), node("span", "", item.request || "No request recorded"));
    edits.append(row);
  }
  if (lineSource.more_edits) edits.append(node("p", "", "Showing the 20 latest edits."));
  if (chosenLine && !line) {
    const back = button("Back to line " + chosenLine.number, "button back-line", () => selectLine(chosenLine, true));
    panel.append(back);
  }
  $("line-detail").scrollTop = 0;
}

function renderEvidence(panel, line) {
  const text = {
    baseline: "This line was already here when recording began.",
    human: "Trace saw the edit outside every recorded turn.",
    unknown: "Trace could not match this line to a recorded author."
  }[line.kind] || (line.evidence === "tool" ? "An edit tool named this file." : "Trace linked the edit to this turn.");
  let description = line.message || text;
  if (line.evidence === "outside") description = text;
  else if (line.message) {
    description = description[0].toUpperCase() + description.slice(1);
    if (!/[.!?]$/.test(description)) description += ".";
  }
  const reason = node("p", "evidence", description);
  if (line.confidence === "normalized") reason.append(" Trace matched the line after ignoring formatting.");
  if (line.confidence === "inferred" && !line.message) reason.append(" Trace inferred the link from history.");
  panel.append(reason);
  if (line.commit) {
    const commit = node("div", "inline commit-ref");
    commit.append(icon("commit"), node("code", "", line.commit.slice(0, 10)));
    commit.title = line.commit;
    if (line.rewrites?.length) commit.append(line.rewrites.join(" → "));
    panel.append(commit);
    if (line.origin_commit) panel.append(node("p", "model", "Originally " + line.origin_commit.slice(0, 10)));
  }
}

async function previewEdit(step) {
  previewRequest?.abort();
  previewRequest = new AbortController();
  const {signal} = previewRequest, file = lineSource;
  const panel = $("reversal");
  $("source").hidden = true;
  $("preview-revert").hidden = true;
  panel.hidden = false;
  const head = node("div", "inline preview-head");
  const back = button("Back to code", "button", () => {
    previewRequest.abort();
    panel.hidden = true;
    $("source").hidden = $("preview-revert").hidden = false;
    $("preview-revert").focus();
  });
  back.prepend(icon("arrow", "back"));
  const title = node("h3", "", "Revert preview · Step " + step);
  title.id = "reversal-title";
  head.append(title, back);
  const body = node("div", "preview-body");
  body.setAttribute("role", "status");
  body.textContent = "Checking for later edits…";
  panel.replaceChildren(head, body);
  panel.focus({preventScroll: true});
  panel.scrollIntoView({block: "nearest"});
  try {
    const params = new URLSearchParams({path: file.path, step, version: file.version});
    const result = await read("line-preview?" + params, signal);
    if (!signal.aborted) renderPreview(body, result, file.path);
  } catch (error) {
    if (signal.aborted) return;
    body.replaceChildren(node("p", "", errorMessage(error)),
      button("Reload file", "button reload-file", () => loadSource(file.path, null, step, true)));
  }
}

function renderPreview(body, result, path) {
  const summary = node("div", "inline outcome");
  body.replaceChildren(summary);
  if (result.status === "conflict") {
    summary.append(icon("warning"), "Revert blocked");
    summary.classList.add("blocked");
    for (const c of result.conflicts) {
      const lines = c.start > 0 ? c.end > c.start ? "Lines " + c.start + "–" + c.end : "Line " + c.start : "";
      const reason = c.reason[0].toUpperCase() + c.reason.slice(1) + ".";
      body.append(node("p", "", (lines ? lines + " at the end of this step. " : "") + reason));
    }
    if (result.more_conflicts) body.append(node("p", "", "More conflicts are listed in the terminal."));
  } else if (result.status === "nothing") {
    summary.append(icon("check"), "Nothing to revert");
    body.append(node("p", "", "The current file no longer contains this step’s change."));
  } else {
    summary.append(icon("check"), result.action === "delete" ? "Would delete this file" : "Clean preview");
    summary.classList.add("clean");
    const stats = node("span", "inline diff-stats");
    stats.append(node("span", "less", "−" + result.removed), node("span", "more", "+" + result.restored));
    summary.append(stats);
    body.append(node("p", "patch-path", path));
    if (result.action === "delete") body.append(node("p", "", "This step created the file. Reverting it removes the entire file."));
    if (result.mode_changed) body.append(node("p", "", "The file permissions would also change."));
    if (result.inferred) body.append(node("p", "caution", "No edit tool named this file. It changed during the turn."));
    if (result.adjacent) body.append(node("p", "caution", "A later edit sits next to this change. Check that they still work together."));
    if (result.patch) {
      const patch = node("pre", "patch");
      patch.setAttribute("aria-label", "Proposed changes");
      patch.tabIndex = 0;
      for (const text of result.patch.replace(/\n$/, "").split("\n")) {
        const type = text.startsWith("+") ? "add" : text.startsWith("-") ? "remove" : text.startsWith("@@") ? "hunk" : "";
        patch.append(node("span", type, text + "\n"));
      }
      body.append(patch);
    }
    if (result.partial) body.append(node("p", "caution", "Some changes are too large to display. Review the full preview in your terminal."));
  }
  body.append(node("p", "preview-note", "Preview only. Your files and Git index are unchanged."));
  if (result.command && !example) {
    body.append(node("p", "", "Check again in your terminal before applying."));
    const cmd = node("div", "command");
    const copy = button("", "icon-button", async () => {
      try {
        await navigator.clipboard.writeText(result.command);
        copy.replaceChildren(icon("check"));
        copy.setAttribute("aria-label", "Preview command copied");
      } catch {
        const range = document.createRange();
        range.selectNodeContents(cmd.querySelector("code"));
        document.getSelection().removeAllRanges();
        document.getSelection().addRange(range);
        body.append(node("p", "", "Command selected. Use your device’s Copy command."));
      }
    });
    copy.setAttribute("aria-label", "Copy preview command");
    copy.append(icon("copy"));
    cmd.append(node("code", "", result.command), copy);
    body.append(cmd);
  }
}

$("trace-line").onclick = () => inspectLines();
$("close-lines").onclick = () => $("inspector").close();
$("inspector").onclose = () => {
  if (!$("inspector").open) stopInspection();
};
$("jump").onclick = jumpToLine;
$("line-file").onchange = () => {
  const path = $("line-file").value;
  if (!path) {
    lineRequest?.abort();
    previewRequest?.abort();
    $("line-layout").hidden = true;
    $("line-status").textContent = noteReview ? "Enter a file path from a Trace note." : "Enter the path of a file changed in a saved turn.";
    customFile(true);
    return;
  }
  $("line-number").value = "";
  loadSource(path);
};
$("cancel-path").onclick = () => {
  const file = $("line-file");
  if (file.options.length <= 1) return;
  file.value = lineSource?.path || file.options[0].value;
  customFile(false);
  loadSource(file.value);
  file.focus();
};
for (const input of [$("line-path"), $("line-number")]) {
  input.onkeydown = event => {
    if (event.key === "Enter") {
      event.preventDefault();
      jumpToLine();
    }
  };
}
$("code-lines").onkeydown = event => {
  if (!chosenLine || !["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) return;
  event.preventDefault();
  const number = event.key === "Home" ? 1 : event.key === "End" ? lineSource.total :
    chosenLine.number + (event.key === "ArrowDown" ? 1 : -1);
  if (number < 1 || number > lineSource.total) return;
  const row = lineSource.lines.find(line => line.number === number);
  if (row) selectLine(row, true);
  else loadSource(lineSource.path, number, null, true);
};

function describeNote(panel, line) {
  const head = node("div", "origin-head inline");
  head.append(node("h3", "", line ? "Line " + line.number : "Line origin"));
  panel.replaceChildren(head);
  const note = line?.note;
  $("line-detail").scrollTop = 0;
  if (!note) {
    head.append(label("Unknown"));
    panel.append(node("p", "request", line ? "No matching attribution" : "Empty file"),
      node("p", "evidence", line ? "No single Trace note identifies the author of this line." : "There are no lines to inspect."));
    if (line && !lineSource.lines.some(row => row.note)) {
      panel.append(node("p", "evidence", "No line on this page has a matching note. After a squash or rebase, check whether the team carried the notes to the new commits."));
    }
    return;
  }
  const verified = note.signature === "valid";
  head.append(label(verified ? "Verified signature" : note.signature === "unsigned" ? "Unsigned" : "Unknown key", verified ? "good" : "warn"));
  const who = note.contributor === "human" ? "Human" : line.agent || "Agent";
  const author = node("div", "inline author");
  if (note.contributor === "ai") author.append(...agent(who));
  else author.append(who);
  panel.append(author);
  if (line.model) panel.append(node("p", "model", line.model));
  const description = verified ? "A listed key signed this attribution." :
    note.signature === "unsigned" ? "This claim has no signature." : "The signing key is absent from the trusted list.";
  panel.append(node("p", "evidence", description));
  if (note.inferred) panel.append(node("p", "caution", "The link to this turn is based on timing."));
  if (note.carried_from) panel.append(node("p", "caution", "Inferred after a merge. The note points to an earlier line in " + note.carried_from.slice(0, 12) + "."));
  function fact(title, text) {
    const row = node("div", "note-fact");
    row.append(node("span", "", title), node("code", "", text));
    panel.append(row);
  }
  if (line.commit) fact("Note on commit", line.commit.slice(0, 12));
  if (note.signer) fact("Signing key", note.signer);
  if (note.turn) fact("Turn reference", "trace://turn/" + note.turn);
}

async function startNoteReview() {
  const skip = document.querySelector(".skip");
  skip.href = "#line-file";
  skip.textContent = "Skip to file";
  $("inspector-title").textContent = "Shared attribution";
  $("line-file").setAttribute("aria-label", "Files in Trace notes");
  $("line-path").setAttribute("aria-label", "Repository-relative path in a Trace note");
  $("line-path").placeholder = "File path in a Trace note";
  $("line-status").textContent = "Reading local Trace notes…";
  $("close-lines").hidden = $("refresh").hidden = true;
  $("inspector").show();
  document.querySelector(".inspection-foot").textContent = example ?
    "Offline example from a separate local clone. The signing key is disposable." :
    "Using the commit and locally available notes at launch. Restart trace dashboard to read a new snapshot.";
  try {
    const review = await read("line-files");
    document.title = review.project + " · Shared attribution · Trace";
    $("project").textContent = review.project;
    const bar = $("review-head");
    bar.hidden = false;
    const ref = node("div", "inline commit-ref");
    ref.append(icon("commit"), node("code", "", review.commit.slice(0, 12)), "· Local Git notes");
    bar.append(ref, node("p", "", "Select a line to inspect the claim and its signature. This view uses shared notes only."));
    if (review.skipped) bar.append(node("p", "caution", count(review.skipped, "note") + " skipped. Check the notes with trace notes verify."));
    if (review.trust_problems) bar.append(node("p", "caution", "Trace could not read every key in the trusted list."));
    const trust = $("file-edits");
    trust.append(node("h3", "", "What the signature means"),
      node("p", "", "Trace checks the note against .trace-keys at " + review.trust_commit.slice(0, 12) + "."),
      node("p", "", "A verified signature identifies the key that signed the claim. It does not establish who typed the code."));
    listFiles(review.files, launchLine ? "" : review.files[0] || "");
    if (launchLine) loadSource(null, launchLine, null, true);
    else if (review.files.length) loadSource(review.files[0]);
    else $("line-status").textContent = "No visible file has attribution in the available notes.";
  } catch (error) {
    $("line-status").textContent = errorMessage(error);
  }
}

if (noteReview) startNoteReview();
