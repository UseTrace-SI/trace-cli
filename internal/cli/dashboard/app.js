"use strict";

const $ = id => document.getElementById(id);
const compact = matchMedia("(max-width: 800px)");
const pageSize = 50;
// The companion demo can save its own synthetic history in a single
// offline file. A live dashboard always uses the authenticated API.
const example = $("trace-example") ? JSON.parse($("trace-example").textContent) : null;
const noteReview = document.body.hasAttribute("data-notes");
let launchLine = Number(document.body.dataset.line) || 0;
let turns = [], hasOlder = false, current = null, view = "handoff";
let detailRequest, listRequest, toastTimer;

// Only the static page defines markup. Repository strings are always text.
function node(tag, className = "", text = "") {
  const el = document.createElement(tag);
  el.className = className;
  el.textContent = text;
  return el;
}

function icon(name, type = "") {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  const use = document.createElementNS(ns, "use");
  use.setAttribute("href", "#i-" + name);
  svg.setAttribute("class", "icon " + type);
  svg.setAttribute("aria-hidden", "true");
  svg.append(use);
  return svg;
}

function button(text, className, click) {
  const el = node("button", className, text);
  el.addEventListener("click", click);
  return el;
}

function count(n, label, more = false) {
  return n + (more ? "+" : "") + " " + label + (n === 1 && !more ? "" : "s");
}

function time(at, withDay = false) {
  const date = new Date(at);
  if (!Number.isFinite(date.getTime())) return node("span", "muted", "Unknown time");
  const options = {hour: "2-digit", minute: "2-digit", hourCycle: "h23"};
  if (withDay) Object.assign(options, {day: "numeric", month: "short", year: "numeric"});
  const el = node("time", "", date.toLocaleString(undefined, options));
  el.dateTime = date.toISOString();
  el.title = date.toLocaleString();
  return el;
}

function agent(name) {
  const label = name === "claude-code" ? "Claude Code" : name === "codex" ? "Codex" : name || "Unknown agent";
  const color = name === "claude-code" ? "orange" : name === "codex" ? "violet" : "";
  return [node("span", "agent-dot " + color), node("span", "agent", label)];
}

function toast(text) {
  clearTimeout(toastTimer);
  $("toast").textContent = text;
  toastTimer = setTimeout(() => $("toast").textContent = "", 3000);
}

async function read(path, signal) {
  if (example) {
    if (path === "stats") return example.stats;
    if (path.startsWith("log?")) return example.turns;
    if (path.startsWith("line")) return exampleLines(path);
    const key = new URLSearchParams(path.split("?")[1]).get("step") || "latest";
    if (!Object.hasOwn(example.briefs, key)) throw new Error("There is no saved agent turn at this step.");
    return example.briefs[key];
  }
  const response = await fetch("/api/" + path, {signal, cache: "no-store"});
  if (response.status === 403) throw new Error("Reopen the URL printed by trace dashboard.");
  if (!response.ok && path.startsWith("line")) throw new Error(lineProblem(path, response.status));
  if (response.status === 404) throw new Error("There is no saved agent turn at this step.");
  if (!response.ok) throw new Error("Trace could not read this repository. Try refreshing.");
  return response.json();
}

function errorMessage(err) {
  return err instanceof TypeError ? "Connection lost. Check that trace dashboard is still running." : err.message;
}

function setHistory(open) {
  $("history").classList.toggle("expanded", open);
  $("toggle").setAttribute("aria-expanded", String(open));
  $("toggle").querySelector("span").textContent = open ? "Hide history" : "Turn history";
}

function renderTurns() {
  const query = $("search").value.toLowerCase().trim();
  const list = $("turns");
  list.replaceChildren();
  let day = "", matches = 0;
  for (const t of turns) {
    const names = agent(t.agent);
    const haystack = [t.prompt, names[1].textContent, t.agent, "#" + t.step, t.interrupted ? "interrupted" : ""];
    if (query && !haystack.join(" ").toLowerCase().includes(query)) continue;
    const date = new Date(t.at).toLocaleDateString(undefined, {month: "short", day: "numeric", year: "numeric"});
    if (date !== day) {
      day = date;
      list.append(node("h3", "day", date));
    }
    matches++;
    const row = button("", "turn", () => selectStep(t.step));
    row.dataset.step = t.step;
    const meta = node("span", "inline");
    meta.append(...names, node("span", "step", "#" + t.step));
    if (t.interrupted) {
      const warn = icon("warning", "interrupted");
      warn.removeAttribute("aria-hidden");
      warn.setAttribute("role", "img");
      warn.setAttribute("aria-label", "Interrupted");
      meta.append(warn);
    }
    meta.append(time(t.at));
    row.append(meta, node("span", "summary", t.prompt || "No request recorded"));
    list.append(row);
  }
  markSelection();
  $("older").hidden = !hasOlder;
  $("list-status").textContent = matches ? "" : query ? "No matches in loaded turns." : "No saved agent turns yet.";
}

function markSelection(reveal = false) {
  const previous = $("turns").querySelector("[aria-current]");
  previous?.removeAttribute("aria-current");
  const step = current?.brief.turns[0]?.step;
  if (!step) return;
  const row = $("turns").querySelector('[data-step="' + step + '"]');
  row?.setAttribute("aria-current", "step");
  if (reveal && row) row.scrollIntoView({block: "nearest"});
}

async function loadTurns(older = false) {
  listRequest?.abort();
  listRequest = new AbortController();
  const {signal} = listRequest;
  $("older").disabled = true;
  $("list-status").textContent = "Reading history…";
  try {
    const before = older ? "&before=" + turns.at(-1).step : "";
    const [page, stats] = await Promise.all([
      read("log?turns=1&limit=" + (pageSize + 1) + before, signal),
      older ? null : read("stats", signal)
    ]);
    if (signal.aborted) return;
    if (stats) {
      $("stats").textContent = count(stats.sessions, "session") + " · " + count(stats.turns, "turn");
      $("counts").textContent = count(stats.keyframes, "snapshot") + " · " + count(stats.ops, "operation");
      $("totals").hidden = false;
    }
    turns = (older ? turns : []).concat(page.slice(0, pageSize));
    hasOlder = page.length > pageSize;
    renderTurns();
    if (!older) markSelection(true);
  } catch (err) {
    if (signal.aborted) return;
    if (!older) {
      turns = [];
      hasOlder = false;
      $("totals").hidden = true;
      renderTurns();
    }
    $("list-status").textContent = errorMessage(err);
  } finally {
    if (!signal.aborted) $("older").disabled = false;
  }
}

function navigate(step) {
  const target = step ? "step=" + step : "";
  history.pushState(null, "", example ? "#" + target : target ? "?" + target : "/");
}

function selectStep(step) {
  if (step !== current?.brief.turns[0]?.step) navigate(step);
  setHistory(false);
  view = "handoff";
  $("detail").scrollTop = 0;
  if (compact.matches || $("panel").contains(document.activeElement)) $("detail").focus();
  loadDetail();
}

async function loadDetail() {
  detailRequest?.abort();
  detailRequest = new AbortController();
  const {signal} = detailRequest;
  const step = new URLSearchParams(example ? location.hash.slice(1) : location.search).get("step");
  current = null;
  $("report").hidden = true;
  $("dialog").close();
  $("inspector").close();
  $("notice").hidden = false;
  $("notice").textContent = "Reading local history…";
  $("branch").hidden = true;
  markSelection();
  try {
    const data = await read("brief" + (step === null ? "" : "?step=" + encodeURIComponent(step)), signal);
    if (signal.aborted) return;
    current = data;
    render(data.brief);
    markSelection(true);
    $("notice").hidden = true;
    $("report").hidden = false;
    if (launchLine && step === null) {
      inspectLines(null, null, launchLine);
      launchLine = 0;
    }
  } catch (err) {
    if (signal.aborted) return;
    current = null;
    $("notice").textContent = errorMessage(err);
    if (step !== null) $("notice").append(button("Show latest", "button", () => {
      navigate();
      loadDetail();
    }));
  }
}

function section(parent, title, symbol, n, more) {
  const el = node("section");
  const heading = node("h2", "section-title");
  if (symbol) heading.append(icon(symbol));
  heading.append(title);
  if (n) heading.append(node("span", "count", n + (more ? "+" : "")));
  el.append(heading);
  parent.append(el);
  return el;
}

function label(text, tone = "") {
  return node("span", "tag " + tone, text);
}

function render(b) {
  const t = b.turns[0], c = b.checkout;
  $("project").textContent = b.project;
  document.title = b.project + (example ? " · Trace demo" : " · Trace");
  $("branch").hidden = !c.branch && !c.head;
  $("branch").querySelector("span").textContent = c.branch || "Detached HEAD";
  $("title").textContent = t ? t.request || "No request recorded" : "No saved agent turn yet";
  $("meta").replaceChildren();
  if (t) $("meta").append(node("span", "step", "Step " + t.step), ...agent(b.agent), time(t.at, true));
  else $("meta").textContent = "Agent handoff";

  $("alerts").replaceChildren();
  const alert = text => {
    const warning = node("p", "alert");
    warning.append(icon("warning"), text);
    $("alerts").append(warning);
  };
  if (t?.interrupted) alert("This turn was interrupted. Check partial changes before continuing.");
  if (c.conflicts) alert(count(c.conflicts, "unresolved conflict") + " in the working tree.");
  if (b.unfinished.length) alert(count(b.unfinished.length, "request", b.more_unfinished) +
    " without a recorded end. Check whether another agent is still working.");
  const total = c.changes.length + (c.more || 0) + (c.hidden || 0);
  document.querySelector('[data-view="tree"] span').textContent = total || "";
  const reviews = b.checks.length + b.findings.length;
  document.querySelector('[data-view="review"] span').textContent = reviews ? reviews + (b.more_findings || b.more_checks ? "+" : "") : "";
  renderContext(b, total);
  show(view);
}

function show(next) {
  if (!current) return;
  view = next;
  for (const tab of $("sections").children) {
    if (tab.dataset.view === next) tab.setAttribute("aria-current", "page");
    else tab.removeAttribute("aria-current");
  }
  $("panel").replaceChildren();
  ({handoff, tree, review})[view](current.brief);
}

function handoff(b) {
  const panel = $("panel"), t = b.turns[0];
  if (!t) {
    section(panel, "Getting started", "bot").append(node("p", "", "Finish a turn with a connected agent, then refresh to see its request and files."));
  }
  if (b.goal && b.goal !== t?.request) {
    section(panel, "Session goal", "target").append(node("p", "", b.goal));
  }
  if (b.last_reply) {
    section(panel, "Last reply", "bot").append(node("p", "", b.last_reply));
  }
  if (b.unfinished.length) {
    const open = section(panel, "Unfinished requests", "time", b.unfinished.length, b.more_unfinished);
    for (const item of b.unfinished) {
      const row = node("div", "record"), meta = node("div", "inline");
      meta.append(...agent(item.agent), time(item.started_at, true));
      row.append(meta, node("p", "", item.request || "No request recorded"), node("code", "muted", item.session_id));
      open.append(row);
    }
  }
  if (!t) return;
  if (b.open_items.length) {
    const follow = section(panel, "Possible follow-ups", "list", b.open_items.length, b.more_items);
    const list = node("ul", "tasks");
    for (const item of b.open_items) list.append(node("li", "", item));
    follow.append(list);
  }
  const files = section(panel, "Files in this turn", "file", t.paths.length, t.more_paths);
  for (const path of t.paths) {
    const row = button("", "file file-link", () => inspectLines(path, t.step));
    row.setAttribute("aria-haspopup", "dialog");
    row.append(icon("file"), node("code", "", path), node("span", "group", "View lines"), icon("arrow"));
    files.append(row);
  }
  if (!t.paths.length) files.append(node("p", "muted", "No visible file operations recorded for this turn."));
  if (b.turns.length > 1) {
    const older = section(panel, "Earlier in this session", "history");
    for (const turn of b.turns.slice(1)) {
      const row = button("", "previous", () => selectStep(turn.step));
      const text = node("span", "", turn.request || "No request recorded");
      if (turn.interrupted) text.append(node("span", "flag", "Interrupted"));
      row.append(node("span", "step", "#" + turn.step), text, icon("arrow"));
      older.append(row);
    }
    if (b.more_turns) older.append(node("p", "detail", "Select an earlier turn for more history."));
  }
  const session = section(panel, "Session", "bot");
  session.append(node("code", "muted", b.session_id));
}

function describe(code) {
  if (code === "?") return "Untracked";
  if (["DD", "AU", "UD", "UA", "DU", "AA", "UU"].includes(code)) return "Conflict";
  const names = {A: "Added", D: "Deleted", M: "Modified", T: "Type changed"};
  const parts = [];
  if (names[code[0]]) parts.push(names[code[0]] + " in index");
  if (names[code[1]]) parts.push(names[code[1]]);
  return parts.join(" · ") || code;
}

function tree(b) {
  const c = b.checkout;
  const files = section($("panel"), "Current working tree", "branch");
  if (c.state === "unknown") {
    files.append(node("p", "", "Git status is unavailable. Inspect the checkout before editing."));
    return;
  }
  files.append(node("p", "", c.branch || "Detached HEAD"), node("code", "muted", c.head || "No commits yet"));
  const changes = section($("panel"), "Uncommitted work", "file");
  if (c.state === "clean") changes.append(node("p", "", "Git reports a clean working tree."));
  for (const file of c.changes) {
    const row = node("div", "file");
    row.append(label(file.code), node("code", "", file.path), node("span", "group muted", describe(file.code)));
    changes.append(row);
  }
  if (c.more) changes.append(node("p", "detail", count(c.more, "more path") + " omitted."));
  if (c.hidden) changes.append(node("p", "detail", count(c.hidden, "excluded path") + " hidden by Trace."));
  if (b.turns[0]?.head) {
    const recorded = section($("panel"), "Commit at step " + b.turns[0].step, "commit");
    recorded.append(node("code", "muted", b.turns[0].head));
  }
}

function review(b) {
  const checks = section($("panel"), "Local checks", "check", b.checks.length, b.more_checks);
  if (!b.checks.length) checks.append(node("p", "muted", "No local check results recorded."));
  if (b.checks.length && b.checkout.state !== "clean") {
    checks.append(node("p", "", "Commit results do not cover uncommitted edits."));
  }
  for (const check of b.checks) {
    const row = node("div", "record"), meta = node("div", "inline");
    const tone = check.state === "passed" ? "good" : check.state === "failed" ? "bad" : "warn";
    meta.append(label(check.state, tone), node("strong", "", check.name), node("span", "muted", check.required ? "Required" : "Optional"));
    row.append(meta, node("p", "", check.reason), time(check.at, true), node("p", "muted", "Trail " + check.trail_id));
    checks.append(row);
  }
  const findings = section($("panel"), "Open findings", "list", b.findings.length, b.more_findings);
  if (!b.findings.length) findings.append(node("p", "muted", "No open findings on local trails."));
  for (const f of b.findings) {
    const row = node("div", "record");
    row.append(label(f.severity, ["critical", "high"].includes(f.severity) ? "bad" : "warn"), node("p", "", f.summary));
    if (f.path) row.append(node("code", "", f.path + (f.line ? ":" + f.line : "")));
    row.append(node("p", "muted", "Trail " + f.trail_id + (f.head ? " · " + f.head.slice(0, 12) : "")));
    findings.append(row);
  }
}

function renderContext(b, total) {
  const c = b.checkout, t = b.turns[0];
  const box = node("section", "box");
  box.append(node("h2", "", "Before you continue"));
  function line(symbol, tone, tab, heading, detail) {
    const row = node("div", "line"), body = node("div");
    body.append(button(heading, "", () => {
      show(tab);
      $("sections").querySelector("[aria-current]").focus();
      $("sections").scrollIntoView({block: "nearest"});
    }));
    if (detail) body.append(node("p", "", detail));
    row.append(icon(symbol, tone), body);
    box.append(row);
  }
  if (c.state === "unknown") {
    line("warning", "warn", "tree", "Git status unavailable", "Inspect the checkout before editing.");
  } else {
    if (total) {
      const detail = c.hidden ? count(c.hidden, "excluded path") + " hidden." : "Preserve these changes.";
      line("file", "warn", "tree", count(total, "uncommitted path"), detail);
    } else {
      line("check", "good", "tree", "Clean working tree");
    }
    const moved = t?.head && c.head && t.head !== c.head;
    line("commit", moved ? "warn" : "", "tree", moved ? "Different commit" : "Current commit",
      moved ? "Step " + t.step + " ran on " + t.head.slice(0, 8) + ". Now at " + c.head.slice(0, 8) + "." : c.head?.slice(0, 12) || "No commits yet");
  }
  if (b.findings.length) {
    line("warning", "warn", "review", count(b.findings.length, "open finding", b.more_findings), "Across local trails.");
  }
  if (!b.checks.length) {
    line("time", "", "review", "No local checks", "No results recorded.");
  } else {
    const passed = b.checks.filter(check => check.state === "passed").length;
    const all = passed === b.checks.length && !b.more_checks;
    const title = all ? count(passed, "check") + " passed on HEAD" : passed + " of " + count(b.checks.length, "check") + " passed";
    let detail = c.state === "clean" ? "Local results for this commit." : "Uncommitted edits are unverified.";
    if (b.more_checks) detail += " More checks omitted.";
    line(all ? "check" : "warning", all ? "good" : "warn", "review", title, detail);
  }
  const commands = node("section", "box commands");
  const title = node("h2", "section-title");
  title.append(icon("terminal"), "Inspect in terminal");
  commands.append(title);
  for (const cmd of b.inspect) {
    const row = node("div", "command");
    const copy = button("", "icon-button", async () => {
      try {
        await navigator.clipboard.writeText(cmd);
        toast("Command copied");
      } catch {
        toast("Select the command and copy it manually.");
      }
    });
    copy.title = "Copy " + cmd;
    copy.setAttribute("aria-label", copy.title);
    copy.append(icon("copy"));
    row.append(node("code", "", cmd), copy);
    commands.append(row);
  }
  $("context").replaceChildren(box, commands);
}

$("preview").onclick = () => {
  if (!current) return;
  $("brief").value = current.text;
  $("copy-state").textContent = current.brief.turns.length ? "Through step " + current.brief.turns[0].step : "Current checkout";
  $("dialog").showModal();
  $("brief").scrollTop = 0;
};
$("close").onclick = () => $("dialog").close();
$("copy").onclick = async () => {
  try {
    await navigator.clipboard.writeText($("brief").value);
    $("copy-state").textContent = "Brief copied";
  } catch {
    $("brief").focus();
    $("brief").select();
    $("copy-state").textContent = "Text selected. Use your device’s Copy command.";
  }
};
$("toggle").onclick = () => setHistory(!$("history").classList.contains("expanded"));
$("older").onclick = () => loadTurns(true);
$("search").oninput = renderTurns;
for (const tab of $("sections").children) tab.onclick = () => show(tab.dataset.view);
document.addEventListener("keydown", event => {
  if (noteReview || $("dialog").open || $("inspector").open || event.metaKey || event.ctrlKey || event.altKey) return;
  if (event.key === "/" && event.target !== $("search")) {
    event.preventDefault();
    if (compact.matches) setHistory(true);
    $("search").focus();
    $("search").select();
  }
  if (!$("history").contains(event.target)) return;
  if (event.key === "Escape" && !$("search").value && compact.matches) {
    setHistory(false);
    $("toggle").focus();
  }
  if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
  const rows = Array.from($("turns").children).filter(el => el.tagName === "BUTTON");
  const i = rows.indexOf(event.target) + (event.key === "ArrowDown" ? 1 : -1);
  event.preventDefault();
  if (i < 0) $("search").focus();
  else rows[i]?.focus();
});
async function refresh() {
  $("refresh").disabled = true;
  await Promise.all([loadTurns(), loadDetail()]);
  $("refresh").disabled = false;
}
if (example) {
  const local = document.querySelector(".local");
  local.classList.add("example");
  local.replaceChildren(icon("lock"), "Offline demo");
  local.title = "Synthetic history from a temporary repository";
  $("refresh").querySelector("span").textContent = "Reset";
  $("refresh").title = "Return to the latest example turn";
  $("refresh").setAttribute("aria-label", $("refresh").title);
  $("refresh").onclick = () => {
    $("search").value = "";
    setHistory(false);
    navigate();
    view = "handoff";
    $("totals").open = false;
    $("detail").scrollTop = 0;
    refresh();
  };
} else {
  $("refresh").onclick = refresh;
}
addEventListener("popstate", () => {
  if (noteReview) return;
  view = "handoff";
  setHistory(false);
  $("detail").scrollTop = 0;
  loadDetail();
});
if (!noteReview) refresh();
