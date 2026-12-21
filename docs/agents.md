# Agent integrations

Trace records coding agents through adapters in `internal/adapters`. This page
lists every integration, how to enable it and what is known about its limits.
[Status](status.md) summarizes what has been verified.

- [Status labels](#status-labels)
- [Ways to enable an agent](#ways-to-enable-an-agent)
- [All integrations](#all-integrations)
- [Verified agents](#verified-agents)
- [Preview agents with hooks, plugins or extensions](#preview-agents-with-hooks-plugins-or-extensions)
- [Preview SDK and scripting bridges](#preview-sdk-and-scripting-bridges)
- [Preview headless launchers](#preview-headless-launchers)
- [Agent Client Protocol editors](#agent-client-protocol-editors)

## Status labels

| Label | Meaning |
| --- | --- |
| Verified | The integration passed live capture with the real agent. [Status](status.md#agent-integrations) lists exactly what was covered and what was not |
| Preview | The integration is covered by offline tests only: recorded payloads, the golden tests that run the built binary, and the isolated runs noted on this page. Behavior with the live agent has not been verified, so expect gaps |

The labels come from each adapter's `Capabilities()` in
`internal/adapters`. An adapter becomes Verified only after live verification;
see [adding an agent](adding-an-agent.md).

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

The table is generated from the adapter registry
(`internal/adapters/registry.go`). "Launch" means `trace fork` and
`trace resume` can start the agent; "review" means `trace review` can run it
as a reviewer.

| Agent | `--agent` name | Status | One repository | Every repository | Other |
| --- | --- | --- | --- | --- | --- |
| Claude Code | `claude-code` | Verified | Yes | Yes | Launch, review |
| Codex | `codex` | Verified | Yes | Yes | Launch, review |
| Cursor Agent | `cursor` | Preview | Yes | Yes | Launch |
| Windsurf Cascade | `windsurf` | Preview | Yes | Yes | |
| Copilot CLI | `copilot` | Preview | Yes | Yes | |
| Gemini CLI | `gemini` | Preview | Yes | Yes | |
| Qwen Code | `qwen` | Preview | Yes | Yes | |
| Factory Droid | `factory` | Verified | Yes | Yes | |
| Amp | `amp` | Preview | Yes | Yes | |
| Pi | `pi` | Preview | Yes | Yes | |
| Oh My Pi | `omp` | Preview | Yes | Yes | |
| Kilo | `kilo` | Preview | Yes | Yes | |
| OpenCode | `opencode` | Verified | Yes | Yes | |
| OpenClaude | `openclaude` | Preview | Yes | Yes | |
| Kiro | `kiro` | Preview | Yes | Yes | |
| Kimi Code CLI | `kimi` | Preview | No | Yes | |
| Auggie | `auggie` | Preview | No | Yes | |
| OpenHands CLI | `openhands` | Preview | Yes, into an existing `.openhands/hooks.json` | Yes | |
| Cline CLI | `cline` | Preview | Yes | Yes | |
| Poolside | `poolside` | Preview | No | Yes | |
| Hermes | `hermes` | Preview | No | Yes | |
| Zoo Code | `zoo` | Preview | No | Yes, as a generated VS Code extension | |
| Antigravity CLI | `agy` | Verified | Yes | No | Launch |
| Grok Build | `grok` | Preview | Yes | No | |
| Goose | `goose` | Preview | Yes | No | |
| LangGraph | `langgraph` | Preview | Yes, as a Python callback | No | |
| CrewAI | `crewai` | Preview | Yes, as a Python listener | No | |
| Aider | `aider` | Preview | Yes, as a Python bridge | No | `trace run aider`, review |
| Codebuff | `codebuff` | Preview | Yes, as an SDK wrapper | No | |
| Continue | `continue` | Preview | No | No | `trace run continue`, review |
| Mistral Vibe | `vibe` | Preview | No | No | `trace run vibe`, review |
| Crush | `crush` | Preview | No | No | `trace run crush`, review |

`cursor` refers to Cursor Agent CLI and `agy` to Antigravity CLI.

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

Claude Code hooks scan and close open turns on API failure or session end,
without treating subagent lifecycle events as the parent turn's end. Refresh
existing hooks with `trace setup --agent claude-code` or
`trace agent add claude-code`.

The daemon reads newly appended assistant records from the session transcript
at turn end, and the Stop hook supplies the final assistant message when the
transcript has not caught up yet.

### Codex

`trace init --agent codex` enables Codex in one repository by reading Codex's
own session rollout files. Rollout capture distinguishes generated
AGENTS/environment messages from the actual user prompt and closes
interrupted turns before recording a resumed request. Codex `--ephemeral`
sessions do not write a rollout file and are outside this capture mode.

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
kinds not yet observed. Context and events that reach the poller first can
still overlap, and changing hook trust during a session may require a daemon
restart for transcript fallback. This per-kind preference is kept in daemon
memory for 24 hours after the session's last hook event, and is cleared by the
session's end hook or a daemon restart; transcript events after that are
recorded again. Events that arrive after a session ended, for example rollout
lines read after Codex's session-end hook, continue the same recorded session
instead of creating a second one.

## Preview agents with hooks, plugins or extensions

Payload contracts of Cursor, Gemini CLI and Copilot CLI were compared with the
vendors' public documentation on 2026-11-25; see
[status](status.md#payload-contract-checks). That is not live verification.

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
Refresh existing hooks with `trace setup --agent cursor` or
`trace agent add cursor`. Cursor's session-end callback is fire-and-forget, and
live lifecycle delivery remains unverified.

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

### Gemini CLI

`trace setup --agent gemini` installs user-level hooks in
`~/.gemini/settings.json` (or `$GEMINI_CLI_HOME/.gemini/settings.json` when
set) across repositories, without a separate `trace init`; remove them with
`trace setup --agent gemini --remove`. Existing settings are preserved.

Some versions, including 0.25.2, require `"enabled": true` inside the `"hooks"`
object; this can also activate other configured hooks, so Trace does not change
that setting. Global setup and project installation report this requirement.
According to the current public documentation, current versions need no enable
flag unless `hooksConfig.enabled` is false. Project-hook detection handles
Gemini's hook enablement settings.

The session `cwd` selects the Git worktree, including when the hook process
runs elsewhere. Where a matching Trace project hook exists, the global hook
skips that event to prevent duplicates; if Gemini does not load the project
hook because the workspace is untrusted, that event will be missed. Hooks scan
for unreported edits at turn and session end, and `read_file` reads are
recorded. Gemini's session-end hook is best effort, and live lifecycle
ordering remains unverified.

An isolated Gemini 0.25.2 API-failure turn was recorded with hooks enabled;
successful model turns remain unverified.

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
setup adds the cancellation hook to existing installations. Live turn capture,
lifecycle delivery and project/global overlap remain unverified.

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

### Antigravity CLI

`trace init --agent agy` installs project hooks. They match the current file
tools (`write_file`, `edit_file`) as well as earlier names. Print mode
(`agy -p`, 1.5.26) exits before its final `PostInvocation` and `Stop` hooks, so
a turn started there stays open; interactive sessions end turns normally. The
daemon reads newly
appended assistant records from the session transcript at turn end; prompts
recovered at turn end appear in `trace messages` for newly completed turns.
There is no user-level setup for Antigravity CLI.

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
