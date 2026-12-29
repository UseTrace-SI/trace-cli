# Agent integrations

Trace records coding agents through adapters in `internal/adapters`. This page
lists every integration, how to enable it and what is known about its limits.
[Status](status.md) summarizes what has been verified.

The Linux live check needs a signed-in CLI. Use `droid doctor --checks auth`
for Factory and `agy login --status` for Antigravity in the terminal running
`scripts/live_acceptance.py`. An explicit login error produces a blocked
receipt with `login_required`. It carries no client diagnostics. A pass
requires a successful exit, exact file bytes, a completed turn and a keyframe.

To pick up another agent's work in the **0.0.4 source preview**, start with
[`trace brief --json`](cli.md#read-a-handoff) or the read-only MCP tool
[`get_brief`](mcp.md#read-a-handoff). Check the selected turn, unfinished
requests and current checkout before editing. This works with recorded
history even when the original agent is unavailable. The dashboard offers
the same handoff for manual review. Adding an integration preserves an
explicitly disabled automatic session brief.

If you know the affected line, open [line history](cli.md#line-history)
with `trace dashboard --line src/parser.go:42`. Inspect the evidence and
open the matching step before sharing a brief with another agent. A
revert preview covers that step's edit to the selected file. For committed
code shared by a teammate, `trace dashboard --review` reads local Git
notes without opening personal conversations or starting an agent.
An inspector using the dashboard’s file search receives matching line
numbers from the redacted file. The search excludes requests and notes.
In VS Code the optional [line inspector](../editors/vscode/README.md)
offers both views. It never starts a coding agent or sends it a handoff.

Run `trace agent-help` for a guide to the commands and MCP tools in the
installed build. With the 0.0.4 source preview, you can save a copy with
`trace agent-help --write TRACE-GUIDE.md`. Choose a new file. If the path
already exists, Trace leaves it alone.

For hooks, the latency target is under 20 ms at the 95th percentile,
including process startup. `make perf` times Antigravity CLI invocations,
Cursor global reads and two session starts with a brief. It checks the JSON
returned to the agent on every invocation. See the
[local timing notes](status.md#hook-timing) before relying on this target.

At session start Trace tries to restart a stopped recorder. Hooks can leave
events in the local spool while the daemon starts. A successful hook response
alone does not confirm that a turn was recorded. Check `trace status` and
`trace log` for the recorded step.

When starting a recorder, `trace init` waits for the socket or a live
spool reader. The new recorder clears any previous spool readiness file
before publishing its PID. Pending events remain in the spool.

- [Status labels](#status-labels)
- [Ways to enable an agent](#ways-to-enable-an-agent)
- [All integrations](#all-integrations)
- [Live checks](#live-checks)
- [What each integration records](#what-each-integration-records)
- [Verified agents](#verified-agents)
- [Preview agents with hooks, plugins or extensions](#preview-agents-with-hooks-plugins-or-extensions)
- [Preview SDK and scripting bridges](#preview-sdk-and-scripting-bridges)
- [Preview headless launchers](#preview-headless-launchers)
- [Agent Client Protocol editors](#agent-client-protocol-editors)

## Status labels

| Label | Meaning |
| --- | --- |
| Verified | The latest live run with the real agent passed, and its receipt is recorded. [Live checks](#live-checks) lists the versions, and [status](status.md#agent-integrations) what was not covered |
| Preview | No live run is recorded. The integration is covered by offline tests only: recorded payloads, the golden tests that run the built binary, and the isolated runs noted on this page. Expect gaps |
| Failing | The latest live run failed |

Nobody sets these labels by hand. They follow from the acceptance records in
`internal/capability/acceptance.json`, which come from receipts of
`scripts/live_acceptance.py`. What an integration records is stated by its
adapter's `Capabilities()` and checked against its recorded payloads.
[`capabilities.json`](capabilities.json) has all of it in one file, and
`trace agent show [NAME]` prints it.

## Ways to enable an agent

| Scope | Command | What it does |
| --- | --- | --- |
| One repository | `trace init --agent NAME` | Creates `.trace/`, adds it to Git's local exclude file, merges the agent's project hooks, plugin or bridge, registers the Trace MCP server in `.mcp.json`, merges the `post-commit` and `post-rewrite` Git hooks and starts the daemon. `trace init` without `--agent` selects `claude-code` |
| One more agent in that repository | `trace agent add NAME` | Adds another adapter to an initialized repository. `--force` reinstalls its hooks. `trace agent remove NAME` removes only that adapter |
| Every repository | `trace setup --agent NAME` or `trace enable --agent NAME` | Installs user-level hooks, plugins or extensions. Trace then creates `.trace/` in a Git repository when the agent starts a session there |
| One headless prompt | `trace run NAME --prompt "..."` | Runs a single prompt of `continue`, `vibe`, `crush` or `aider` and records it |
| An ACP editor | `trace acp -- <agent command>` | Records any Agent Client Protocol agent that Zed or a JetBrains IDE launches |

`trace setup` without `--agent` installs the user-level hooks of Claude Code
and Codex. `trace enable` without arguments resumes the saved selection or
detects supported installed agents; `trace enable --all` enables every detected
agent, and each selection is saved and repeatable. `trace agents` lists the
user-level integrations with their detection, configuration and pause state.
`trace setup --remove` removes the default user-level hooks, and
`trace setup --agent NAME --remove` those of one agent.

Notes that apply to every integration:

- A repository that is recorded only through user-level hooks has no Trace Git
  hooks and no `.mcp.json` entry. Run `trace init` there when you want
  [attribution that follows Git rewrites](attribution-limits.md) or the MCP
  tools. In such a repository `trace doctor` reports
  `agent integration installed` as failed, because it looks for project
  integration files; recording still works.
- Agent trust, restart and extension activation steps still apply where the
  setup command reports them. Codex requires reviewing the installed hooks
  with `/hooks`.
- The shared JSON hook installer preserves unrelated settings and removes only
  Trace hook entries. It does not copy agent settings into Trace backup files.
- The first baseline is created asynchronously, so edits made immediately
  after a session starts may precede it.
- `trace disable --agent NAME` pauses recording for one agent across
  projects; `trace disable` pauses all recording and automatic uploads.

## All integrations

This table and the next two are generated from the manifest. "Launch" means
`trace fork` and `trace resume` can start the agent; "review" means
`trace review` can run it as a reviewer. OpenHands needs an existing
`.openhands/hooks.json` for one repository, and Zoo Code is set up as a
generated VS Code extension.

<!-- generated:list -->
| Agent | `--agent` name | Kind | Live check | One repository | Every repository | Other |
| --- | --- | --- | --- | --- | --- | --- |
| Claude Code | `claude-code` | Agent | Verified | Yes | Yes | launch, review |
| Codex | `codex` | Agent | Verified | Yes | Yes | launch, review |
| Cursor Agent | `cursor` | Agent | Preview | Yes | Yes | launch |
| Windsurf Cascade | `windsurf` | Agent | Preview | Yes | Yes |  |
| Copilot CLI | `copilot` | Agent | Preview | Yes | Yes |  |
| Qwen Code | `qwen` | Agent | Preview | Yes | Yes |  |
| Factory Droid | `factory` | Agent | Verified | Yes | Yes |  |
| Amp | `amp` | Agent | Preview | Yes | Yes |  |
| Pi | `pi` | Agent | Preview | Yes | Yes |  |
| Oh My Pi | `omp` | Agent | Preview | Yes | Yes |  |
| Kilo | `kilo` | Agent | Preview | Yes | Yes |  |
| OpenCode | `opencode` | Agent | Verified | Yes | Yes |  |
| OpenClaude | `openclaude` | Agent | Preview | Yes | Yes |  |
| Kiro | `kiro` | Agent | Preview | Yes | Yes |  |
| Kimi Code CLI | `kimi` | Agent | Preview | No | Yes |  |
| Auggie | `auggie` | Agent | Preview | No | Yes |  |
| OpenHands CLI | `openhands` | Agent | Preview | Yes | Yes |  |
| Cline CLI | `cline` | Agent | Preview | Yes | Yes |  |
| Poolside | `poolside` | Agent | Preview | No | Yes |  |
| Hermes | `hermes` | Agent | Preview | No | Yes |  |
| Zoo Code | `zoo` | Agent | Preview | No | Yes |  |
| Antigravity CLI | `agy` | Agent | Verified | Yes | No | launch |
| Grok Build | `grok` | Agent | Preview | Yes | No |  |
| Goose | `goose` | Agent | Preview | Yes | No |  |
| LangGraph | `langgraph` | Bridge in your code | Preview | Yes | No |  |
| CrewAI | `crewai` | Bridge in your code | Preview | Yes | No |  |
| Continue | `continue` | Launcher | Preview | No | No | `trace run continue`, review, import |
| Mistral Vibe | `vibe` | Launcher | Preview | No | No | `trace run vibe`, review |
| Crush | `crush` | Launcher | Preview | No | No | `trace run crush`, review |
| Aider | `aider` | Bridge in your code | Preview | Yes | No | `trace run aider`, review, import |
| Codebuff | `codebuff` | Bridge in your code | Preview | Yes | No |  |
<!-- /generated:list -->

`cursor` refers to Cursor Agent CLI and `agy` to Antigravity CLI. Trace also
records Git commits and rewrites through its own hooks, and any
[Agent Client Protocol](#agent-client-protocol-editors) agent.

## Live checks

A live check runs the installed agent in a throwaway repository and looks for
a completed turn, the file it changed and a snapshot. It does not cover
interruption, resume, subagents or handoff. "No receipt" means that nothing is
recorded for that system, not that it fails.

<!-- generated:live -->
| Agent | Linux | macOS | Windows |
| --- | --- | --- | --- |
| Claude Code | Passed 2026-12-22 with version 2.1.355, Trace 0.0.3 (published build) | No receipt | No receipt |
| Codex | Passed 2026-12-21 with version 0.178.0, Trace 0.0.3 (build before the release, `fed4c3d`) | No receipt | No receipt |
| Factory Droid | Passed 2026-12-22 with version 1.38.1, Trace 0.0.3 (published build) | No receipt | No receipt |
| OpenCode | Passed 2026-12-22 with version 2.5.1, Trace 0.0.3 (published build) | No receipt | No receipt |
| Antigravity CLI | Passed 2026-12-22 with version 1.6.1, Trace 0.0.3 (published build) | No receipt | No receipt |
<!-- /generated:live -->

## What each integration records

Yes, partial or no. Without files per tool ("partial" under tools), a turn's
files come from a scan of the working tree. A partial snapshot means that the
agent sends events through a queue or asynchronously, so a turn can be missed
or include changes of the next one; line attribution is as reliable as the
snapshots. Every recorded turn can be restored with `trace rewind` and handed
to another agent with `trace resume`.

<!-- generated:records -->
| Agent | Prompt | Tools and files | Files read | Response | Subagents | Tokens | Snapshot per turn | Main limit |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Claude Code | Yes | Yes | Yes | Yes | Partial | Yes | Yes | Files that shell commands write are credited by the time the command ran. Edits made by subagents are credited to the parent's turn. |
| Codex | Yes | Partial | Partial | Yes | Yes | Yes | Yes | Codex names the files of its patches, but not those its shell commands write: these are credited by the time the command ran. Sessions started with --ephemeral are not recorded. |
| Cursor Agent | Yes | Yes | Yes | Yes | Partial | Partial | Yes | Records local workspaces with one folder. Cursor's cloud agents do not run user hooks. |
| Windsurf Cascade | Yes | Yes | Yes | Yes | No | No | Partial | Cascade sends its response asynchronously, so a turn can close late. |
| Copilot CLI | Yes | Yes | Yes | No | No | Partial | Yes | Copilot's hooks do not include the final response. |
| Qwen Code | Yes | Yes | Yes | Yes | No | No | Yes | Events from subagents are ignored. |
| Factory Droid | Yes | Yes | Yes | Partial | Partial | Partial | Yes | The text of subagents is recorded; the main agent's final response is not. |
| Amp | Yes | Yes | No | Yes | No | No | Partial | Events wait in a queue that can lose some when it fills or Amp exits. |
| Pi | Yes | Yes | Yes | Yes | No | No | Partial | Events wait in a queue that can lose some when it fills or Pi exits. |
| Oh My Pi | Yes | Yes | Yes | Yes | No | No | Partial | Events wait in a queue that can lose some when it fills or the agent exits. |
| Kilo | Yes | Yes | Yes | Yes | No | No | Partial | Events wait in a queue that can lose some when it fills or Kilo exits. |
| OpenCode | Yes | Yes | Yes | Yes | No | Yes | Yes | Verified in one repository, where Trace reads OpenCode's database. The user-wide plugin queues events and is not verified. |
| OpenClaude | Yes | Yes | No | Yes | Partial | No | Yes | Edits made by subagents are credited to the parent's turn. |
| Kiro | Yes | Yes | Yes | Yes | No | No | Yes | Covers Kiro CLI V3 only. |
| Kimi Code CLI | Yes | Yes | Yes | Yes | Partial | No | Yes | Edits made by subagents are credited to the parent's turn. |
| Auggie | Yes | Yes | Yes | Yes | No | No | Partial | Prompt and stop hooks run asynchronously and can arrive out of order. Sessions over several Git worktrees are skipped. |
| OpenHands CLI | Yes | Yes | Yes | No | No | No | Yes | A project hooks file must already exist to enable one repository. |
| Cline CLI | Yes | Yes | Yes | Yes | No | No | Partial | Lifecycle hooks may run asynchronously. The VS Code and JetBrains extensions are not covered. |
| Poolside | Yes | Yes | Yes | No | No | No | Partial | Pool sends no event for a cancelled turn or the end of a session. |
| Hermes | Yes | Yes | Yes | Yes | No | No | Partial | Needs TRACE_HERMES_REPO, and events wait in a queue that can lose some. |
| Zoo Code | Partial | Partial | No | Yes | No | No | Partial | The prompt is the task's original text; feedback in the middle of a task joins the same turn. |
| Antigravity CLI | Yes | Yes | Yes | Yes | No | No | Yes | Print mode (agy -p) exits before its last hooks, so that turn stays open. |
| Grok Build | Yes | Yes | Yes | Yes | No | No | Yes | Needs folder trust in Grok. |
| Goose | Yes | Yes | Yes | Yes | No | No | Yes | One repository at a time; there is no user-level setup. |
| LangGraph | Yes | Partial | No | No | No | No | Partial | Records root graph runs. Events wait in a thread that is lost when the process exits early. |
| CrewAI | Yes | Partial | No | No | No | No | Partial | Records each crew run as one turn, not each agent in the crew. |
| Continue | Yes | Partial | No | No | No | No | Yes | Records only what `trace run continue` starts. |
| Mistral Vibe | Yes | Partial | No | Partial | No | No | Yes | Records only what `trace run vibe` starts; its output is kept when it is not a terminal. |
| Crush | Yes | Partial | No | No | No | No | Yes | Records only what `trace run crush` starts. |
| Aider | Yes | Partial | No | Partial | No | No | Partial | Covers Coder.run calls through the Python bridge and what `trace run aider` starts, not interactive sessions. |
| Codebuff | Yes | Partial | No | No | No | No | Partial | Covers SDK run calls through the wrapper, not interactive sessions. |
<!-- /generated:records -->

## Verified agents

### Claude Code

`trace init` (or `trace init --agent claude-code`) merges project hooks into
`.claude/settings.local.json`. Project hook installation preserves existing
hook fields, and removal merges against the current settings so later user
changes are retained.

`trace setup --agent claude-code` installs user hooks in
`~/.claude/settings.json`, or `$CLAUDE_CONFIG_DIR/settings.json` when that
absolute directory is set. Use the same profile setting when removing them.
Claude Code 2.1.312 ran identical user and project SessionStart commands once
in an isolated offline startup test, including with different matching groups;
other lifecycle events and versions remain unverified.

Trace installs hooks for prompts, tools that can change files (its edit tools,
`Bash`, `PowerShell`, `REPL` and MCP tools) including failed ones, subagents,
the end of a turn, API failures and the end of a session, and `Interrupt` with
Claude Code 2.1.335 or newer, which has it. A subagent's end does not end the
parent's turn. Releases up to 0.0.3 installed fewer hooks: refresh them with
`trace setup --agent claude-code` or `trace agent add claude-code`.

The daemon reads newly appended records from the session transcript at turn end:
messages, tokens (once for each model request) and when each tool call ran. The
Stop hook supplies the final assistant message when the transcript has not
caught up yet. The transcript also shows how a turn ended whose Stop hook never
came.

Limits: a hook names the files Claude's own edit tools change, not those a
shell command writes, so these are credited by the time the command ran. There
is no hook when Claude Code is killed, when a running tool is cancelled, or when
a turn is interrupted by a queued message; the transcript is used instead.
Edits by a subagent are credited to the parent's turn.

### Codex

`trace init --agent codex` enables Codex in one repository by reading Codex's
own session files (rollouts). Trace distinguishes generated AGENTS/environment
messages from the actual user prompt and closes interrupted turns before
recording a resumed request. From these files come the model, the tokens, the
files of each patch and when each command ran; Codex 0.174 to 0.179 list them,
older versions only name the calls. A subagent's file is recorded as part of
the parent's work, without the copy of the parent's history that Codex puts at
its start. Codex `--ephemeral` sessions do not write a session file and are
outside this capture mode.

`trace setup --agent codex` installs user-level hooks in
`$CODEX_HOME/hooks.json` when `CODEX_HOME` names an existing directory, or
`~/.codex/hooks.json` otherwise. Relative paths resolve from the current
working directory. Use the same profile for removal. Review and trust the hooks
with `/hooks` in Codex; disabled hooks or managed-only policy can prevent them
from running.

Hook events use the session's reported working directory to select the Git
worktree, and an `Interrupt` event closes the current recorded turn after
requesting a file scan. Stop hooks also request a file scan. Rerun setup after
upgrading Trace to add the interruption hook to an existing installation.

The project transcript poller also uses the `CODEX_HOME` inherited by its
daemon; restart that daemon after switching profiles. While both sources run,
the daemon favors hook events after observing that event kind for the same
session and tool name, while retaining transcript context and fallback for
kinds not yet observed. The end of a turn is always taken from both, because a
hook can be lost; the second report changes nothing. Context and events that
reach the poller first can still overlap, and changing hook trust during a
session may require a daemon restart for transcript fallback. This per-kind preference is kept in daemon
memory for 24 hours after the session's last hook event, and is cleared by the
session's end hook or a daemon restart; transcript events after that are
recorded again. Events that arrive after a session ended, for example rollout
lines read after Codex's session-end hook, continue the same recorded session
instead of creating a second one.

### Factory Droid

`trace setup --agent factory` installs user-level hooks in
`~/.factory/hooks.json`, or merges into existing hooks in
`~/.factory/settings.json` if there is no standalone file. Remove them with
`trace setup --agent factory --remove`. Project setup uses
`.factory/hooks.json`, or existing hooks in `.factory/settings.json`.

Hooks route events using `FACTORY_PROJECT_DIR` when available, and otherwise
the session working directory. They capture available subagent text, idle
notifications close cancelled turns, and open turns are closed at session end.
Matching Trace project hooks take precedence to avoid duplicate events. If a
legacy `.factory/hooks/hooks.json` exists, migrate it with Droid's hooks
manager before installing Trace. Refresh existing hooks with
`trace setup --agent factory` or `trace agent add factory`; rerunning project
setup adds the cancellation hook to existing installations. Interrupted and
resumed sessions, subagents and project/global overlap have not been checked
live.

### OpenCode

`trace setup --agent opencode` installs v1 and v2 observer plugins in
`~/.config/opencode/plugins/` (or the corresponding
`$XDG_CONFIG_HOME/opencode` or `$OPENCODE_CONFIG_DIR` path) for local Git
repositories. Restart the OpenCode server and confirm the relevant plugin
loads; remove both with `trace setup --agent opencode --remove`.

The v1 observer records non-synthetic prompt text, supported tools and session
idle; another prompt while the session is active is not recorded separately.
It skips repositories with the Trace project database poller enabled.

The v2 observer tracks admitted user inputs and starts a turn when OpenCode
reports delivery. A later delivered prompt closes the preceding turn, and
execution success, failure or interruption closes an active turn; each close
requests an edit scan. Cancelled or synthetic inputs do not start turns. The
v2 observer captures completed assistant text and reasoning, successful read
paths, and supported edit, write, shell and patch tool names; raw tool
arguments and results are not forwarded. Event delivery and hook forwarding
are asynchronous, so snapshots can lag, delivery can be lost, and bounded
in-memory tracking may omit inputs when its limits are reached. Remote
servers, session moves and live turn capture remain unverified.

`trace init --agent opencode` enables the per-repository database poller
instead; this is the path verified live. It reads both the OpenCode 1.x tables
(`session`, `message`, `part`) and the 2.x tables (`session_v2`,
`session_message`, `session_part`), where the user message carries the prompt
and an idle message ends the turn. It is separate, opens the OpenCode database read-only, retries
while the database schema is being created and tolerates updates arriving up
to one minute out of timestamp order. It may duplicate v2 events; remove that
project integration with `trace agent remove opencode` before relying on the
v2 observer.

The current public OpenCode documentation no longer describes the plugin hook
names this adapter uses, so its payload contract could not be checked against
it.

### Antigravity CLI

`trace init --agent agy` installs project hooks. They match the current file
tools (`write_file`, `edit_file`) as well as earlier names. Print mode
(`agy -p`, 1.5.26) exits before its final `PostInvocation` and `Stop` hooks, so
a turn started there stays open; interactive sessions end turns normally. The
daemon reads newly
appended assistant records from the session transcript at turn end; prompts
recovered at turn end appear in `trace messages` for newly completed turns.
There is no user-level setup for Antigravity CLI.

## Preview agents with hooks, plugins or extensions

Payload contracts of Cursor and Copilot CLI were compared with the
vendors' public documentation on 2026-11-25, and Cursor's again on 2026-12-23;
see [status](status.md#payload-contract-checks). That is not live verification.

### Cursor Agent

`trace setup --agent cursor` installs user-level hooks in
`~/.cursor/hooks.json`; remove them with `trace setup --agent cursor --remove`.
Existing hooks are preserved. Run it once to capture single-folder local
workspaces without initializing each repository.

Global hooks record local sessions with one workspace folder and ignore
multi-root workspaces, because a prompt does not identify a single owning
repository. When the matching Trace project hook is installed in that
workspace, the global hook skips that event to avoid duplicates. User-level
hooks do not run in Cursor cloud agents. Cursor may also import Claude Code
hooks; their interaction with Trace's Cursor hooks remains unverified.

Project and global hooks route single-folder workspaces from the event
payload, return Cursor's explicit allow response for read hooks, capture
available subagent summaries and request a scan when the parent turn ends.
Shell commands and MCP tools are recorded with the time they took, so files
they write are credited to the turn as inferred. Releases up to 0.0.3 did not
install the hook for MCP tools: refresh existing hooks with
`trace setup --agent cursor` or `trace agent add cursor`. Cursor's session-end
callback is fire-and-forget, and live lifecycle delivery remains unverified.
Cursor's hooks are its only source: Trace does not read a Cursor session file,
so a hook that is lost is not made up for.

### Windsurf Cascade

`trace setup --agent windsurf` installs user hooks in
`~/.codeium/windsurf/hooks.json` for the desktop IDE and
`~/.codeium/hooks.json` for the JetBrains plugin. Remove both with
`trace setup --agent windsurf --remove`. Existing hooks are preserved. Restart
the editor and confirm hooks are active.

The hook process's default working directory selects the Git worktree; a
matching Trace project hook takes precedence for that event. Hooks do not run
in restricted mode. Cascade's response hook is asynchronous, so event ordering,
overlapping turns and multi-repository routing remain unverified; test live
capture after restarting the editor. The separate Devin Local agent uses
different hooks and is not covered by this integration.

Project setup uses Cascade hooks in `.devin/hooks.json` (or an existing
`.windsurf/hooks.json`), preserving other hooks. The response hook records the
assistant summary and closes the turn.

### Copilot CLI

`trace setup --agent copilot` installs user hooks in
`$COPILOT_HOME/hooks/usetrace.json`, or `~/.copilot/hooks/usetrace.json` when
`COPILOT_HOME` is unset. Use an absolute `COPILOT_HOME` so the hook location
does not depend on the launch directory. Restart Copilot to load changes;
remove them with `trace setup --agent copilot --remove` using the same profile.

For project setup, `trace agent add copilot` installs
`.github/hooks/usetrace.json`; rerun it to add the supported hook file if an
older Trace installation used an unsupported settings path. Existing hooks are
preserved.

On session end, Trace scans for edits and closes an open turn, including after
an abort or timeout. Subagent lifecycle events do not close the parent turn.
The global hook yields to an unchanged Trace project hook for the same event,
to avoid duplicate events; if Copilot does not admit that project hook, the
event may be missed. Workspace admission, disabled hooks, sandbox restrictions,
stop-hook continuations and live turn capture remain unverified. Copilot's
hook payload does not include the final assistant response.

Copilot CLI also runs hooks from a repository's `.claude/settings.json` and
`.claude/settings.local.json`, so Trace's Claude Code hooks fire in Copilot
sessions too. Trace recognizes those calls by payload shape: GitHub documents a
`sessionId` field (camelCase payloads) or a `timestamp` field (the snake_case
payloads it sends for PascalCase event names), and Claude Code's own payloads
carry neither. Such calls are recorded as `copilot` sessions, print nothing on
stdout (Copilot treats empty output as the default behavior), and are dropped
when Trace's own Copilot hook (project or `trace setup --agent copilot`)
records the same event, or when Copilot is disabled with
`trace disable --agent copilot`. `trace disable --agent claude-code` also stops
these calls. Copilot's `StopFailure` equivalent is not recorded through this
path.

### Qwen Code

`trace setup --agent qwen` installs user-level hooks in
`~/.qwen/settings.json`, or `$QWEN_HOME/settings.json` when set; remove them
with `trace setup --agent qwen --remove` using the same environment. Use an
absolute `QWEN_HOME` or `~/` path. If Qwen loads it from a home-scoped `.env`
file, export it for Trace setup too. Existing settings are preserved. Project
setup uses hooks in `.qwen/settings.json`.

The session `cwd` selects the Git worktree, including when the hook process
runs elsewhere; hooks from identified subagents are ignored. Only events
containing `submitted_prompt` start turns, because Qwen can also send internal
continuations through the prompt hook. Stop, failure and session end request a
scan for unreported edits before closing. The global hook skips matching Trace
project hooks; if Qwen does not load those hooks because the workspace is
untrusted, the event will be missed.

Qwen 0.0.14 did not emit the required hooks in an isolated failed-API test;
use a newer hook-capable release. Live verification and lifecycle ordering on
newer versions have not been done.

### Amp

`trace setup --agent amp` installs a machine-wide plugin at
`~/.config/amp/plugins/trace.ts` (or `$XDG_CONFIG_HOME/amp/plugins/trace.ts`),
which enables capture in local workspaces without per-repository setup. Remove
it with `trace setup --agent amp --remove`. Reload plugins in Amp and check
`amp plugins list`; activation settings can prevent it from running.

`trace init --agent amp` installs a project plugin instead; Amp may require
plugin activation. Amp gives a project plugin with the same name precedence over the machine-wide
one. Both capture available assistant text and modified tool paths, and
request a scan at turn end. The plugin only records local workspaces with an
absolute path supplied by Amp; it does not record remote Orbs. Events are
queued asynchronously and can be lost when the queue fills or Amp exits;
overlapping threads can include each other's edits. Baseline timing and live
turn capture remain unverified.

### Pi and Oh My Pi

`trace setup --agent pi,omp` installs global extensions in
`~/.pi/agent/extensions/trace-global/` and
`~/.omp/agent/extensions/trace-global/` for new local Git repositories, without
per-repository setup. Restart the agent and confirm the extension loads. Remove
with `trace setup --agent pi,omp --remove`. Project setup uses TypeScript
extensions under `.pi/extensions/trace/` and `.omp/extensions/trace/`.

`PI_CODING_AGENT_DIR` selects a custom absolute agent directory; when both
agents use the same directory their installations conflict and setup protects
the existing extension. Oh My Pi's `PI_CONFIG_DIR` selects its config root. To
enable a named profile, run `OMP_PROFILE=work trace setup --agent omp` once for
that profile (and use the same environment for removal); profiles do not
inherit the default profile's extension. `OMP_PROFILE` takes precedence over
the legacy `PI_PROFILE`, and named profiles ignore `PI_CODING_AGENT_DIR`. An Oh
My Pi `--profile` argument on a later agent invocation cannot be detected
during Trace setup.

Extensions disabled by agent settings or `--no-extensions`, and sessions
without a session file, are not recorded. When a current project Trace
extension is loaded in the same working directory, the global extension skips
events to avoid duplicate recording. Older project extensions need to be
refreshed with `trace agent add pi` or `trace agent add omp`; otherwise both
may record events.

Both project and global extensions request an edit scan at turn end for custom
tools. Their subprocess delivery is asynchronous, bounded and nonblocking:
queue overflow or agent exit can lose events, and the baseline can be delayed.
The extensions forward session, prompt, successful tool and completion events
through Trace's redacting hook path.

Pi 0.65.0 and Oh My Pi 18.1.18 recorded offline test turns with offline
providers; Pi was also checked with the project extension loaded, and Oh My Pi
loaded the global extension from a named profile. Delivery under real
workloads remains unverified.

### Kilo

`trace setup --agent kilo` installs a global plugin in
`~/.config/kilo/plugin/trace-global.ts` (or
`$XDG_CONFIG_HOME/kilo/plugin/trace-global.ts`) for local Git repositories.
Restart Kilo and confirm it loads; remove it with
`trace setup --agent kilo --remove`.

Kilo loads plugins for local session directories, and Trace selects the
containing Git worktree. When the current project plugin loads for the same
worktree, it signals the global plugin to avoid duplicate events; a project
plugin loaded from another worktree does not claim the session. Refresh
existing installations with `trace setup --agent kilo` and
`trace agent add kilo`: older project plugins do not signal the global plugin
and can produce duplicates. Project plugin installation and removal preserve
user-modified plugin files. `KILO_PURE` disables external plugins.

The plugin records successful read paths and edit, write, shell and patch tool
names; raw tool arguments and outputs are not forwarded. It records available
assistant text from message and part updates when Kilo identifies the
assistant message before its text parts. It retains bounded in-memory text
until session idle and sends it through Trace's redaction path; response text
may be incomplete if events are missing or reordered. Project plugins request
a full edit scan at session idle. Events are queued asynchronously, with
bounded nonblocking delivery, and can be lost on queue overflow or exit, and a
baseline may be late. Live CLI loading, overlapping sessions and turn capture
remain unverified.

### OpenClaude

`trace setup --agent openclaude` installs global hooks. The default
configuration is `~/.openclaude/settings.json`, or the directory specified by
`OPENCLAUDE_CONFIG_DIR`. The hooks route events using the hook payload's
working directory and scan when a turn fails or ends. Subagent lifecycle
events do not close the parent turn. Refresh existing hooks with
`trace setup --agent openclaude` or `trace agent add openclaude`. Live CLI
capture remains unverified.

### Kiro

`trace setup --agent kiro` installs global hooks for Kiro CLI V3. Kiro hooks
recognize its native file and shell tools, validate session and event
identity, use the hook's workspace directory, and preserve edited hook files.
Refreshed global hooks yield to an unchanged Trace project hook for the same
event; run `trace setup --agent kiro` again to refresh older global installs.
Live lifecycle and overlap verification have not been done.

### Kimi Code CLI

`trace setup --agent kimi` installs user-level hooks in
`~/.kimi-code/config.toml` (or `$KIMI_CODE_HOME/config.toml`). Run it once.
Remove them with `trace setup --agent kimi --remove` using the same profile.
If set, `KIMI_CODE_HOME` must be an absolute path, so it selects the same
profile in every repository. Existing and edited hook entries are preserved.

The reported session working directory selects the Git worktree; events
without a usable directory are ignored. Trace records paths from Kimi's read,
write and edit tools and requests a scan when a turn stops or a session ends.
Identified subagent lifecycle events do not close the parent turn, while their
file edits can be recorded. Another hook can block a prompt or stop after
Trace records it, producing a misleading boundary.

An isolated Kimi 0.26.0 run against an unresponsive offline provider recorded
the prompt and closed its turn on session end after interruption. Successful
model turns, normal completion events and native transcript import remain
unverified.

### Auggie

`trace setup --agent auggie` installs user-level hooks in
`~/.augment/settings.json`; run it once and remove them with
`trace setup --agent auggie --remove`. Existing hooks are preserved.

Trace resolves workspace roots from the event payload, including when Auggie
starts from another directory, falling back to the session working directory
only when none are provided. Sessions spanning multiple Git worktrees are
skipped because their events cannot be attributed reliably, and events without
a usable repository are ignored. Hooks resolve relative paths against the
workspace. Reported file-change paths are captured without their contents;
when multiple workspace folders make a relative edit path ambiguous, Trace
requests a full scan, and it scans for unreported edits when a turn or session
ends. Optional response text is recorded when Auggie supplies it.

Prompt and stop hooks run asynchronously and may arrive out of order, so turn
boundaries and pre-edit snapshots are not guaranteed. Hook ordering, live turn
capture and transcript import remain unverified.

### OpenHands CLI

`trace setup --agent openhands` installs hooks in `~/.openhands/hooks.json`,
or `$OH_PERSISTENCE_DIR/hooks.json` when set. Run it once. Use an absolute
path or `~/` for `OH_PERSISTENCE_DIR`; relative paths depend on where
OpenHands starts and are rejected by Trace setup. Remove them with
`trace setup --agent openhands --remove`.

Trace records file-editor and planning-file-editor operations. Hooks route
events using the SDK's working directory and request a scan when a turn or
session ends. OpenHands loads a project `.openhands/hooks.json` instead of the
global file. In a repository with an existing project hooks file, run
`trace init --agent openhands` or `trace agent add openhands` to merge Trace's
hooks; remove them with `trace agent remove openhands`. Trace does not create
a project hooks file if none exists, because that would shadow the user's
global hooks. A different stop hook may request a retry after Trace observes a
stop, producing an early boundary. Hosted sessions, live turn capture and
transcript import are not verified.

### Cline CLI

`trace setup --agent cline` installs global hooks in `~/.cline/hooks/` (or
`$CLINE_DIR/hooks/`). Remove them with `trace setup --agent cline --remove`.
Alternatively, `trace init --agent cline` or `trace agent add cline` installs
project hooks in `.cline/hooks/`. Trace refuses to replace existing scripts at
those paths, and hook management preserves user-modified and symlinked hooks.

Global hooks require a single workspace root and skip events handled by
unchanged Trace project hooks for that repository. When task start includes
the initial task text, Trace uses it as a prompt fallback only if the session
has no recorded turn; later prompts still require the prompt hook. Relative
tool paths use the reported workspace; ambiguous multi-workspace edits and
failed mutating tools request a scan instead. Multi-file reads capture up to
256 reported paths and omit non-file URIs. Hooks capture available completion
text and request a scan for unreported changes at task end.

This targets the current CLI/SDK lifecycle; VS Code and JetBrains support and
live session verification remain unfinished. Cline CLI versions with the
reported prompt-hook issue may miss later prompts. Cline's lifecycle hooks may
run asynchronously, so ordering remains to be verified in live sessions. The
current public Cline documentation no longer describes the file-based hook
payloads this adapter uses, so its payload contract could not be checked
against it.

### Poolside

For Poolside `pool` 1.0.16 and later, `trace setup --agent poolside` installs
global hooks in `~/.config/poolside/settings.yaml`. Setup reports the version
requirement and allows up to five seconds for its version check, including
cold executable startup on macOS. It preserves existing settings and merges
ordinary two-space block-style hook lists. Remove the managed entries with
`trace setup --agent poolside --remove`. For flow-style or complex YAML, merge
the following entries into the existing `hooks` mapping instead; ensure `trace`
is on Pool's `PATH`, or use its absolute executable path:

```yaml
hooks:
  SessionStart:
    - name: trace-sessionstart
      matcher: "*"
      command: "trace hook poolside SessionStart"
  UserPromptSubmit:
    - name: trace-userpromptsubmit
      matcher: "*"
      command: "trace hook poolside UserPromptSubmit"
  PostToolUse:
    - name: trace-posttooluse
      matcher: "*"
      command: "trace hook poolside PostToolUse"
  Stop:
    - name: trace-stop
      matcher: "*"
      command: "trace hook poolside Stop"
```

Stop requests a scan for changes. Pool has no session-end hook and does not
send Stop for a cancelled turn, so cancelled turns and stop-hook continuations
have lifecycle gaps. Another stop hook can request continuation after Trace
observes a stop. Live Poolside turn capture remains unverified.

### Hermes

`trace setup --agent hermes` installs a profile-scoped observer in
`$HERMES_HOME/plugins/trace-observer` (default
`~/.hermes/plugins/trace-observer`). Enable it in the same profile with
`hermes plugins enable trace-observer --no-allow-tool-override`, and set
`TRACE_HERMES_REPO` to the absolute repository path before starting Hermes.
This explicit path prevents gateway or remote sessions from being assigned to
an unrelated repository. `trace setup --agent hermes --remove` removes the
unmodified observer files; use Hermes to disable the plugin as well.

The observer queues events on a background thread to avoid delaying Hermes.
Failed, incomplete and interrupted turns request a scan and close; successful
turns capture available response text. Run `trace setup --agent hermes` again
to upgrade an unchanged observer. The bounded queue can drop events when full,
and pending events can be lost when Hermes exits. Text fields longer than
65,536 characters are omitted. Subagent starts are excluded when identified.
Live turn capture and delivery at process exit remain unverified.

### Zoo Code

Run `trace setup --agent zoo`, then install the generated package into VS Code
and reload the window:

```sh
code --install-extension "$HOME/.trace/integrations/trace-zoo.vsix"
```

The observer uses Zoo Code's extension API for task start, completion and
abort events. When Zoo presents a completion result, Trace ends the current
turn; feedback to that completion starts a new turn. Other mid-task feedback is
grouped into the current turn because the API does not identify all submitted
prompts reliably. It only records tasks whose history item has an absolute
workspace matching a local folder open in the editor, and skips known subtasks
and tasks with missing history or workspace information. Task startup and
event delivery are asynchronous, so a baseline can be late, a bounded queue can
drop events, and events pending when the editor exits may be lost. Overlapping
tasks in one workspace may include each other's changes. Zoo Code's API may
omit events for some tabs; live editor behavior remains unverified. The
original task text from the history item is used as the prompt, including when
a task is resumed.

To remove it, run `trace setup --agent zoo --remove`, uninstall
`usetrace-si.trace-zoo` from the editor, and reload the window. Removing the
package does not itself uninstall the editor extension.

### Grok Build

`trace init --agent grok` installs project hooks. Grok project hooks require
folder trust. There is no user-level setup.

### Goose

`trace init --agent goose` installs a project plugin. Goose project hooks
capture available response text and scan for edits when a turn or session
ends. Live Goose verification has not been done, and there is no user-level
setup.

## Preview SDK and scripting bridges

Bridges need registration in your own code. Each offers what its section
describes; none has been verified against the live framework.

### LangGraph

Run `trace init --agent langgraph` (or `trace agent add langgraph` in an
initialized repository). Add `.trace/integrations` to the Python module path
and register the callback on each root graph invocation:

```python
from trace_langgraph import TraceCallbackHandler

handler = TraceCallbackHandler()
result = graph.invoke(inputs, config={"callbacks": [handler]})
```

The callback records root graph starts and completions and ignores nested
chains. It forwards events in a background thread, so a process that exits
immediately after invocation can lose queued events. Transcript import and
live framework verification remain unfinished.

### CrewAI

Run `trace init --agent crewai` (or `trace agent add crewai` in an initialized
repository). Add `.trace/integrations` to the Python module path and create a
listener before starting a crew:

```python
from trace_crewai import TraceCrewListener

trace_listener = TraceCrewListener()
result = crew.kickoff(inputs={"prompt": "Describe the work"})
```

This records each correlated crew kickoff as one execution, not each
individual agent turn. It uses CrewAI's `started_event_id` to match completion
or failure to the start; versions or events without that correlation cannot
close the execution. The bounded background queue can drop events when full or
at process exit. Live CrewAI verification has not been done.

### Aider (Python scripting)

Run `trace init --agent aider` (or `trace agent add aider` in an initialized
repository). Add `.trace/integrations` to the Python module path and wrap
explicit Aider `Coder.run(message)` calls:

```python
from trace_aider import TraceAider

traced = TraceAider(coder)
result = traced.run("Describe the work")
traced.finish()
traced.flush(timeout=5)  # Optional: wait for queued events before exiting.
```

This covers explicit Python calls only; interactive Aider CLI sessions are not
captured. The bridge accepts both positional messages and Aider's
`with_message` keyword. Successful calls record a bounded response when Aider
returns text. Prompt-bearing `/ask`, `/code`, `/architect` and `/context` calls
are captured; mode switches without a prompt and other commands are skipped.
Re-run `trace agent add aider` to upgrade an unchanged bridge. Aider describes
its Python scripting API as unsupported and subject to change. Overlapping
calls pass through unchanged, but only the first receives a turn; its snapshot
may include edits from the other calls. The background queue can drop events
when full or when the process exits. `flush()` waits up to the requested
timeout and returns whether the queue drained. Interactive sessions and live
model turns remain unverified.

### Codebuff SDK

Run `trace init --agent codebuff` (or `trace agent add codebuff` in an
initialized repository). Wrap an existing SDK client:

```js
import { traceCodebuff } from './.trace/integrations/trace_codebuff.mjs';

const traced = traceCodebuff(client);
const result = await traced.run({ agent: 'base', prompt: 'Describe the work' });
traced.finish();
await traced.flush(); // Optional: wait for queued events before exiting.
```

This covers explicit SDK `run` calls, not interactive Codebuff or Freebuff CLI
sessions. Concurrent calls through the same wrapper are passed through, but
only the first receives a turn; its snapshot may include edits from the other
calls. `flush()` waits for events queued when it is called, with a two-second
timeout per hook; it cannot recover events dropped by the bounded queue.
Without it, pending events can be lost when the process exits. SDK live
verification has not been done.

## Preview headless launchers

Run a single headless prompt with `trace run <agent> --prompt "..."` inside a
Git repository, where agent is `continue`, `vibe`, `crush` or `aider`. Trace
takes a baseline before launching `cn -p`, `vibe -p`, `crush run` or
`aider --message`, records the end of the invocation, and preserves the
agent's output and exit status. The Aider launcher passes
`--no-auto-commits --no-dirty-commits` to prevent its default automatic
commits. If recording cannot start, the agent still runs.

These launchers accept no extra agent options and do not cover interactive
sessions, native resume attribution or assistant transcript import. A failed
run is recorded as an ended execution, without a distinct failure status.
Interrupting Trace itself may leave the execution unfinished.

The same launchers are selectable as reviewers (`trace review --agent continue`,
for example). Review reuses the adapter's headless command and adds no sandbox
of its own, so that CLI's permissions apply; see
[independent review](review.md#reviewers-and-local-models).

The `trace run vibe --prompt ...` launcher records bounded, redacted CLI output
when neither output stream is a terminal or other character device.
Interactive Vibe capture is not implemented.

## Agent Client Protocol editors

Any [Agent Client Protocol](https://agentclientprotocol.com) agent run by an
editor such as Zed or a JetBrains IDE can be recorded by configuring the editor
to launch `trace acp -- <agent>` (for example `trace acp -- claude-agent-acp`).
Trace forwards every message unchanged through a byte-for-byte stdio proxy and
records sessions, prompts, responses, tool calls and file edits in initialized
repositories as agent `acp:<name>`. The full form is
`trace acp [--name NAME] [--stop-grace 5s] -- <agent command> [args...]`. This is a Preview; see [ACP](acp.md) for editor configuration
and limits.
