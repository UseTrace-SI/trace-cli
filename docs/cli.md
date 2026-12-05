# CLI reference

`trace login [--endpoint https://usetrace.si] [--device NAME] [--no-browser]` signs this computer in with a short code entered on the website. It works outside a repository. `trace enable [--agent NAME,...]` enables the supported user-level integrations across projects; without `--agent`, it resumes the saved selection or detects supported installed agents. `trace disable` pauses recording and automatic uploads across projects without removing the login or history. Agent trust/restart/extension steps remain required where reported.

`trace sync` uploads the current project immediately; normal uploads happen automatically after login and enablement. `trace sync disable-auto` and `enable-auto` control this project independently. `trace login --mode pro` and `--mode team` preserve legacy GitHub sync.

`trace connect [--remote you/project] [--endpoint https://usetrace.si] [--no-browser]`
approves a private connection to your hosted dashboard and enables background
upload. Run it from an initialized repository. Sign in and approve the displayed
device in your browser; an account alone does not authorize a CLI until approval.
Use the dashboard's Connected CLIs view to revoke it, or reconnect after expiry.
GitHub repository access is not required for this personal mode.

For Claude Code, `trace setup --agent claude-code` installs user hooks in `~/.claude/settings.json`, or `$CLAUDE_CONFIG_DIR/settings.json` when that absolute directory is set. Use the same profile setting when removing them. Claude Code 2.1.312 ran identical user and project SessionStart commands once in an isolated offline startup test, including with different matching groups; other lifecycle events and versions remain unverified.

For OpenCode, `trace setup --agent opencode` installs preview v1 and v2 observers in `~/.config/opencode/plugins/` (or the corresponding `$XDG_CONFIG_HOME/opencode` or `$OPENCODE_CONFIG_DIR` path). Restart the OpenCode server and confirm the relevant plugin loads; remove both with `trace setup --agent opencode --remove`. The v1 observer records non-synthetic prompt text, supported tools, and session idle; another prompt while the session is active is not recorded separately. It skips repositories with the Trace project database poller enabled. The v2 observer tracks admitted user inputs and starts a turn when OpenCode reports delivery. A later delivered prompt closes the preceding turn, and execution success, failure, or interruption closes an active turn; each close requests an edit scan. Cancelled or synthetic inputs do not start turns. The v2 observer captures completed assistant text and reasoning, successful read paths, and supported edit, write, shell, and patch tool names; raw tool arguments and results are not forwarded. Event delivery and hook forwarding are asynchronous, so snapshots can lag, delivery can be lost, and bounded in-memory tracking may omit inputs when its limits are reached. Remote servers, session moves and live turn capture remain unverified. The separate read-only project database poller may produce duplicate v2 events; remove that project integration with `trace agent remove opencode` before relying on the v2 observer.

For Kilo, `trace setup --agent kilo` installs a preview global plugin in `~/.config/kilo/plugin/trace-global.ts` (or `$XDG_CONFIG_HOME/kilo/plugin/trace-global.ts`). Restart Kilo and confirm it loads; remove it with `trace setup --agent kilo --remove`. Kilo loads plugins for local session directories, and Trace selects the containing Git worktree. When the current project plugin loads for the same worktree, it signals the global plugin to avoid duplicate events; a project plugin loaded from another worktree does not claim the session. Refresh existing installations with `trace setup --agent kilo` and `trace agent add kilo`: older project plugins do not signal the global plugin and can produce duplicates. `KILO_PURE` disables external plugins. The plugin records successful read paths and edit, write, shell, and patch tool names; raw tool arguments and outputs are not forwarded. It records available assistant text from message and part updates when Kilo identifies the assistant message before its text parts. It retains bounded in-memory text until session idle and sends it through Trace’s redaction path; response text may be incomplete if events are missing or reordered. Events are queued asynchronously and can be lost on queue overflow or exit, and a baseline may be late. Live CLI loading, overlapping sessions, and turn capture remain unverified.

For Pi and Oh My Pi, `trace setup --agent pi,omp` installs preview global extensions in `~/.pi/agent/extensions/trace-global/` and `~/.omp/agent/extensions/trace-global/`. Restart the agent and confirm the extension loads. Remove with `trace setup --agent pi,omp --remove`. `PI_CODING_AGENT_DIR` selects a custom absolute agent directory; when both agents use the same directory their installations conflict and setup protects the existing extension. Oh My Pi's `PI_CONFIG_DIR` selects its config root. To enable a named profile, run `OMP_PROFILE=work trace setup --agent omp` once for that profile (and use the same environment for removal); profiles do not inherit the default profile's extension. `OMP_PROFILE` takes precedence over the legacy `PI_PROFILE`, and named profiles ignore `PI_CODING_AGENT_DIR`. An Oh My Pi `--profile` argument on a later agent invocation cannot be detected during Trace setup. Extensions disabled by agent settings or `--no-extensions`, and sessions without a session file, are not recorded. When a current project Trace extension is loaded in the same working directory, the global extension skips events to avoid duplicate recording. Older project extensions need to be refreshed with `trace agent add pi` or `trace agent add omp`; otherwise both may record events. Both project and global extensions request an edit scan at turn end for custom tools. Their subprocess delivery is asynchronous and bounded: queue overflow or agent exit can lose events, and the baseline can be delayed. Re-run `trace agent add pi` or `trace agent add omp` to update an existing project extension. Pi 0.65.0 and Oh My Pi 18.1.18 recorded offline test turns; Pi was also checked with the project extension loaded, and Oh My Pi loaded the global extension from a named profile. Delivery under real workloads remains unverified.

For Amp, `trace setup --agent amp` installs a preview machine-wide plugin at `~/.config/amp/plugins/trace.ts` (or `$XDG_CONFIG_HOME/amp/plugins/trace.ts`). Remove it with `trace setup --agent amp --remove`. Reload plugins in Amp and check `amp plugins list`; activation settings can prevent it from running. Amp gives a project plugin with the same name precedence over the machine-wide one. The plugin only records local workspaces with an absolute path supplied by Amp; it does not record remote Orbs. Events are queued asynchronously and can be lost when the queue fills or Amp exits; overlapping threads can include each other's edits. Baseline timing and live turn capture remain unverified.

For Qwen Code, `trace setup --agent qwen` installs preview user-level hooks in `~/.qwen/settings.json`, or `$QWEN_HOME/settings.json` when set; remove them with `trace setup --agent qwen --remove` using the same environment. Use an absolute `QWEN_HOME` or `~/` path. If Qwen loads it from a home-scoped `.env` file, export it for Trace setup too. Existing settings are preserved. Qwen 0.0.14 did not emit the required hooks in an isolated failed-API test; use a newer hook-capable release. The session `cwd` selects the Git worktree; hooks from identified subagents are ignored. Only events containing `submitted_prompt` start turns, because Qwen can also send internal continuations through the prompt hook. Stop, failure and session end request a scan before closing. The global hook skips matching Trace project hooks; if Qwen does not load those hooks because the workspace is untrusted, the event will be missed. Live verification on newer Qwen remains outstanding.

For Gemini CLI, `trace setup --agent gemini` installs preview user-level hooks in `~/.gemini/settings.json` (or `$GEMINI_CLI_HOME/.gemini/settings.json` when set); remove them with `trace setup --agent gemini --remove`. Existing settings are preserved. Some versions, including 0.25.2, require `"enabled": true` inside the `"hooks"` object; this can also activate other configured hooks, so Trace does not change that setting. The session `cwd` selects the Git worktree. Where a matching Trace project hook exists, the global hook skips that event to prevent duplicates; if Gemini does not load the project hook because the workspace is untrusted, that event will be missed. An isolated Gemini 0.25.2 API-failure turn was recorded with hooks enabled; successful model turns remain unverified.

For Cursor, `trace setup --agent cursor` installs preview user-level hooks in `~/.cursor/hooks.json`; remove them with `trace setup --agent cursor --remove`. Existing hooks are preserved. Global hooks record local sessions with one workspace folder and ignore multi-root workspaces because a prompt does not identify a single owning repository. When the matching Trace project hook is installed in that workspace, the global hook skips that event to avoid duplicates. User-level hooks do not run in Cursor cloud agents. Cursor may also import Claude Code hooks; their interaction with Trace's Cursor hooks remains unverified. Live Cursor verification remains outstanding.

For Windsurf Cascade, `trace setup --agent windsurf` installs preview user hooks in `~/.codeium/windsurf/hooks.json` for the desktop IDE and `~/.codeium/hooks.json` for the JetBrains plugin. Remove both with `trace setup --agent windsurf --remove`. Existing hooks are preserved. The hook process's default working directory selects the Git worktree; a matching Trace project hook takes precedence for that event. Hooks do not run in restricted mode. Cascade's response hook is asynchronous, so event ordering, overlapping turns and multi-repository routing remain unverified; test live capture after restarting the editor. The separate Devin Local agent uses different hooks and is not covered by this integration.

For Copilot CLI, `trace setup --agent copilot` installs preview user hooks in `$COPILOT_HOME/hooks/usetrace.json`, or `~/.copilot/hooks/usetrace.json` when `COPILOT_HOME` is unset. Use an absolute `COPILOT_HOME` so the hook location does not depend on the launch directory. Restart Copilot to load changes; remove them with `trace setup --agent copilot --remove` using the same profile. For project setup, `trace agent add copilot` installs `.github/hooks/usetrace.json`; rerun it to add the supported hook file if an older Trace installation used an unsupported settings path. Existing hooks are preserved. On session end, Trace scans for edits and closes an open turn, including after an abort or timeout. The global hook yields to an unchanged Trace project hook for the same event; if Copilot does not admit that project hook, the event may be missed. Workspace admission, disabled hooks, sandbox restrictions, stop-hook continuations, and live turn capture remain unverified.

Copilot CLI also runs hooks from a repository's `.claude/settings.json` and `.claude/settings.local.json`, so Trace's Claude Code hooks fire in Copilot sessions too. Trace recognizes those calls by payload shape: GitHub documents a `sessionId` field (camelCase payloads) or a `timestamp` field (the snake_case payloads it sends for PascalCase event names), and Claude Code's own payloads carry neither. Such calls are recorded as `copilot` sessions, print nothing on stdout (Copilot treats empty output as the default behavior), and are dropped when Trace's own Copilot hook (project or `trace setup --agent copilot`) records the same event, or when Copilot is disabled with `trace disable --agent copilot`. `trace disable --agent claude-code` also stops these calls. Copilot's `StopFailure` equivalent is not recorded through this path.

For Codex, `trace setup --agent codex` installs user-level hooks in `$CODEX_HOME/hooks.json` when `CODEX_HOME` names an existing directory, or `~/.codex/hooks.json` otherwise. Relative paths resolve from the current working directory. Use the same profile for removal. Review and trust the hooks with `/hooks` in Codex; disabled hooks or managed-only policy can prevent them from running. Hook events use the session's reported working directory to select the Git worktree, and an `Interrupt` event closes the current recorded turn after requesting a file scan. The older project transcript poller also uses the `CODEX_HOME` inherited by its daemon; restart that daemon after switching profiles. While both sources run, the daemon favors hook events after observing that event kind for the same session and tool name, while retaining transcript context and fallback for kinds not yet observed. Context and events that reach the poller first can still overlap, and changing hook trust during a session may require a daemon restart for transcript fallback. This per-kind preference is kept in daemon memory for 24 hours after the session's last hook event, and is cleared by the session's end hook or a daemon restart; transcript events after that are recorded again. Events that arrive after a session ended, for example rollout lines read after Codex's session-end hook, continue the same recorded session instead of creating a second one. Rerun setup after upgrading Trace to add the interruption hook to an existing installation.

For Factory Droid, `trace setup --agent factory` installs preview user-level hooks in `~/.factory/hooks.json`, or merges into existing hooks in `~/.factory/settings.json` if there is no standalone file. Remove them with `trace setup --agent factory --remove`. The session working directory selects the Git worktree, and idle notifications close cancelled turns. Matching Trace project hooks take precedence to avoid duplicate events. If a legacy `.factory/hooks/hooks.json` exists, migrate it with Droid's hooks manager before installing Trace. Live turn capture and project/global overlap remain unverified. Rerun project setup to add the cancellation hook to existing installations.

For Cline CLI, `trace setup --agent cline` installs preview global hooks in `~/.cline/hooks/` (or `$CLINE_DIR/hooks/`). Remove them with `trace setup --agent cline --remove`. Alternatively, `trace init --agent cline` or `trace agent add cline` installs project hooks in `.cline/hooks/`. Trace refuses to replace existing scripts at those paths. Global hooks require a single workspace root and skip events handled by unchanged Trace project hooks for that repository. When task start includes the initial task text, Trace uses it as a prompt fallback only if the session has no recorded turn; later prompts still require the prompt hook. Relative tool paths use the reported workspace; ambiguous multi-workspace edits and failed mutating tools request a scan instead. Multi-file reads capture up to 256 reported paths and omit non-file URIs. This targets the current CLI/SDK lifecycle; VS Code and JetBrains support and live session verification remain unfinished. Cline CLI versions with the reported prompt-hook issue may miss later prompts. Cline's lifecycle hooks may run asynchronously, so ordering remains to be verified in live sessions.

For Kimi Code CLI, `trace setup --agent kimi` installs preview user-level hooks in `~/.kimi-code/config.toml` (or `$KIMI_CODE_HOME/config.toml`). Remove them with `trace setup --agent kimi --remove` using the same profile. If set, `KIMI_CODE_HOME` must be an absolute path, so it selects the same profile in every repository. Existing hook entries are preserved. The reported session working directory selects the Git worktree; events without a usable directory are ignored. Trace records paths from Kimi's read, write and edit tools. Identified subagent lifecycle events do not close the parent turn, while their file edits can be recorded. Another hook can block a prompt or stop after Trace records it, producing a misleading boundary. An isolated Kimi 0.26.0 run against an unresponsive offline provider recorded the prompt and closed its turn on session end after interruption. Successful model turns, normal completion events and native transcript import remain unverified.

For Auggie, `trace setup --agent auggie` installs preview user-level hooks in `~/.augment/settings.json`; remove them with `trace setup --agent auggie --remove`. Existing hooks are preserved. Trace resolves workspace roots from the event payload, falling back to the session working directory only when none are provided. Sessions spanning multiple Git worktrees and events without a usable repository are ignored. Reported file-change paths are captured without their contents; when multiple workspace folders make a relative edit path ambiguous, Trace requests a full scan. Prompt and stop hooks run asynchronously, so turn ordering and pre-edit snapshots are not guaranteed. Live agent verification and transcript import remain outstanding.

For OpenHands CLI, `trace setup --agent openhands` installs preview hooks in `~/.openhands/hooks.json`, or `$OH_PERSISTENCE_DIR/hooks.json` when set. Use an absolute path or `~/` for `OH_PERSISTENCE_DIR`; relative paths depend on where OpenHands starts and are rejected by Trace setup. Remove them with `trace setup --agent openhands --remove`. Trace records file-editor and planning-file-editor operations. OpenHands loads a project `.openhands/hooks.json` instead of the global file. In a repository with an existing project hooks file, run `trace init --agent openhands` or `trace agent add openhands` to merge Trace's hooks; remove them with `trace agent remove openhands`. Trace does not create a project hooks file if none exists, because that would shadow the user's global hooks. A different stop hook may request a retry after Trace observes a stop, producing an early boundary. Hosted sessions, live turn capture and transcript import are not verified.

For Poolside `pool` 1.0.16 and later, `trace setup --agent poolside` installs preview global hooks in `~/.config/poolside/settings.yaml`. It preserves existing settings and merges ordinary two-space block-style hook lists. Remove the managed entries with `trace setup --agent poolside --remove`. For flow-style or complex YAML, merge the following entries into the existing `hooks` mapping instead; ensure `trace` is on Pool's PATH, or use its absolute executable path:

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

Pool has no session-end hook and does not send Stop for a cancelled turn. Another stop hook can request continuation after Trace observes a stop. Live Poolside turn capture remains unverified.

For Hermes Agent, `trace setup --agent hermes` installs a preview observer in `$HERMES_HOME/plugins/trace-observer` (default `~/.hermes/plugins/trace-observer`). Enable it in the same profile with `hermes plugins enable trace-observer --no-allow-tool-override`, and set `TRACE_HERMES_REPO` to the absolute repository path before starting Hermes. This explicit path prevents gateway or remote sessions from being assigned to an unrelated repository. `trace setup --agent hermes --remove` removes the unmodified observer files; use Hermes to disable the plugin as well.

The observer queues events on a background thread to avoid delaying Hermes. Failed, incomplete and interrupted turns request a scan and close; successful turns capture available response text. Run `trace setup --agent hermes` again to upgrade an unchanged observer. The bounded queue can drop events when full, and pending events can be lost when Hermes exits. Text fields longer than 65,536 characters are omitted. Subagent starts are excluded when identified. Live turn capture remains unverified.

## Continue, Vibe, Crush, and Aider headless preview

Record an [Agent Client Protocol](acp.md) agent by launching `trace acp [--name NAME] [--stop-grace 5s] -- <agent command> [args...]` from the editor in place of the agent. The proxy forwards stdio unchanged and records sessions in initialized repositories as agent `acp:<name>`.

Run a single headless prompt with `trace run <agent> --prompt "..."` inside a Git repository, where agent is `continue`, `vibe`, `crush`, or `aider`. Trace takes a baseline before launching `cn -p`, `vibe -p`, `crush run`, or `aider --message`, records the end of the invocation, and preserves the agent's output and exit status. The Aider launcher passes `--no-auto-commits --no-dirty-commits` to prevent its default automatic commits. If recording cannot start, the agent still runs. These launchers accept no extra agent options and do not cover interactive sessions, native resume attribution, or assistant transcript import. A failed run is recorded as an ended execution, without a distinct failure status. Interrupting Trace itself may leave the execution unfinished.

## Zoo Code task observer preview

Run `trace setup --agent zoo`, then install the generated package into VS Code and reload the window:

```sh
code --install-extension "$HOME/.trace/integrations/trace-zoo.vsix"
```

The observer uses Zoo Code's extension API for task start, completion, and abort events. When Zoo presents a completion result, Trace ends the current turn; feedback to that completion starts a new turn. Other mid-task feedback is grouped into the current turn because the API does not identify all submitted prompts reliably. It only records tasks whose history item has an absolute workspace matching a local folder open in the editor, and skips known subtasks and tasks with missing history or workspace information. Task startup and event delivery are asynchronous, so a baseline can be late, a bounded queue can drop events, and events pending when the editor exits may be lost. Overlapping tasks in one workspace may include each other's changes. Zoo Code's API may omit events for some tabs; live editor behavior remains unverified. The original task text from the history item is used as the prompt, including when a task is resumed.

To remove it, run `trace setup --agent zoo --remove`, uninstall `usetrace-si.trace-zoo` from the editor, and reload the window. Removing the package does not itself uninstall the editor extension.

## Codebuff SDK preview

Run `trace init --agent codebuff` (or `trace agent add codebuff` in an initialized repository). Wrap an existing SDK client:

```js
import { traceCodebuff } from './.trace/integrations/trace_codebuff.mjs';

const traced = traceCodebuff(client);
const result = await traced.run({ agent: 'base', prompt: 'Describe the work' });
traced.finish();
await traced.flush(); // Optional: wait for queued events before exiting.
```

This covers explicit SDK `run` calls, not interactive Codebuff or Freebuff CLI sessions. Concurrent calls through the same wrapper are passed through, but only the first receives a turn; its snapshot may include edits from the other calls. `flush()` waits for events queued when it is called, with a two-second timeout per hook; it cannot recover events dropped by the bounded queue. Without it, pending events can be lost when the process exits. SDK live verification remains outstanding.

## Aider preview

Run `trace init --agent aider` (or `trace agent add aider` in an initialized repository). Add `.trace/integrations` to the Python module path and wrap explicit Aider `Coder.run(message)` calls:

```python
from trace_aider import TraceAider

traced = TraceAider(coder)
result = traced.run("Describe the work")
traced.finish()
traced.flush(timeout=5)  # Optional: wait for queued events before exiting.
```

This covers explicit Python calls only; interactive Aider CLI sessions are not captured. Successful calls record a bounded response when Aider returns text. Prompt-bearing `/ask`, `/code`, `/architect` and `/context` calls are captured; mode switches without a prompt and other commands are skipped. Re-run `trace agent add aider` to upgrade an unchanged bridge. Aider describes its Python scripting API as unsupported and subject to change. Overlapping calls pass through unchanged, but only the first receives a turn; its snapshot may include edits from the other calls. The background queue can drop events when full or when the process exits. `flush()` waits up to the requested timeout and returns whether the queue drained; live Aider verification remains outstanding.

## CrewAI preview

Run `trace init --agent crewai` (or `trace agent add crewai` in an initialized repository). Add `.trace/integrations` to the Python module path and create a listener before starting a crew:

```python
from trace_crewai import TraceCrewListener

trace_listener = TraceCrewListener()
result = crew.kickoff(inputs={"prompt": "Describe the work"})
```

This records each correlated crew kickoff as one execution, not each individual agent turn. It uses CrewAI's `started_event_id` to match completion or failure to the start; versions or events without that correlation cannot close the execution. The bounded background queue can drop events when full or at process exit. Live CrewAI verification remains outstanding.

## LangGraph preview

Run `trace init --agent langgraph` (or `trace agent add langgraph` in an initialized repository). Add `.trace/integrations` to the Python module path and register the callback on each root graph invocation:

```python
from trace_langgraph import TraceCallbackHandler

handler = TraceCallbackHandler()
result = graph.invoke(inputs, config={"callbacks": [handler]})
```

The callback records root graph starts and completions and ignores nested chains. It forwards events in a background thread, so a process that exits immediately after invocation can lose queued events. Transcript import and live framework verification remain unfinished.

Run `trace --help` or `trace <command> --help` for the installed version's full flag list. The global `--repo PATH` flag selects a repository; `--json` requests machine-readable output where a command supports it. Step arguments are the numbers shown by `trace log`.

## Commands

| Command | Purpose |
| --- | --- |
| `trace version` | Print build version, commit, and date |
| `trace setup [--agent NAME] [--remove]` | Enable or remove selected user-level agent integrations |
| `trace init [--agent NAME]` | Set up local history and an agent adapter |
| `trace uninstall [--purge]` | Remove integrations, optionally deleting history |
| `trace log` | List keyframes |
| `trace show STEP` | Show a turn and file diff |
| `trace rewind STEP [--files GLOB] [--dry-run]` | Restore a snapshot with an undo step |
| `trace rewind --undo [SAFETY_STEP] [--dry-run]` | Undo the last or selected rewind while preserving unrelated edits |
| `trace why FILE:LINE [--rev COMMIT] [--all] [--messages] [--with-imported]` | Find the change responsible for a line and optionally show its conversation or imported evidence |
| `trace blame FILE [--with-imported]` | Show the origin, commit, confidence and rewrites of every line |
| `trace fork STEP [--agent NAME] [--name SUFFIX] [--no-launch]` | Create a worktree at a step |
| `trace resume STEP\|SESSION [--agent NAME] [--fork [--name SUFFIX]] [--no-rewind] [--no-launch] [--step\|--session] [--max-context-bytes N]` | Continue a recorded session in the same or another agent; see [Cross-agent resume](#cross-agent-resume) |
| `trace review [--agent NAME\|--agents A,B] [--judge NAME] [--with-provenance] [--with-impact] [--decision-query TEXT] [--format text\|markdown\|sarif] [--staged\|--rev RANGE] [--no-launch] [--timeout D]` | Review unstaged, staged, or committed changes with independent headless agents and an optional judge |
| `trace status` | Show daemon, session, and storage status |
| `trace activity [--days N]` | Summarize local turns, sessions, changed files, and agent activity |
| `trace search [TERMS...] [--scope all\|turns\|messages] [--edited-path GLOB] [--limit N]` | Search completed turns by text and edited path |
| `trace messages [--step N] [--session ID] [--limit N] [--offset N]` | Read recorded conversation, optionally filtered and paged |
| `trace diff STEP STEP [--content]` | Compare two keyframes |
| `trace dispatch [--limit N]` | Print a chronological summary of recent local turns |
| `trace agent add NAME` | Enable one agent adapter in an initialized repository |
| `trace agent remove NAME` | Remove one agent adapter and its installed hooks |
| `trace agent-help` | Print commands available to coding agents |
| `trace doctor [--bundle FILE]` | Check setup, store size against `TRACE_MAX_STORE_BYTES` and recently dropped hook events; bundle contains check results, not daemon log contents |
| `trace clean [--force]` | Preview removal of unlinked local history; apply with `--force` |
| `trace tui` | Open the local timeline viewer |
| `trace dashboard [--port N]` | Serve a read-only web view on 127.0.0.1; open the printed URL, whose one-launch token is required for history and is set as an HttpOnly, SameSite=Lax cookie. Requests naming any other host are refused |
| `trace worktree gc` | Remove eligible Trace-created worktrees |
| `trace gc [--keep-days N] [--dry-run]` | Remove expired history and unused blobs. The daemon also runs it automatically with the default 30-day retention at most once a day (hourly while `.trace` exceeds `TRACE_MAX_STORE_BYTES`, default 5 GiB), never while sync is configured; `TRACE_AUTO_GC=0` turns that off |
| `trace update-check` | Check for a release, at most once per day |
| `trace config get\|set commit-trailer [on\|off]` | Opt in to (or out of) `Trace-Turn:` commit trailers; off by default |
| `trace export --format agent-trace [--rev COMMIT\|A..B] [--out FILE]` | Export line attribution as [Agent Trace](https://agent-trace.dev) JSONL (stdout without `--out`) |
| `trace export --format markdown --out DIR [--session ID]` | Write one redacted Markdown file per session: prompts, last response per turn, files touched |
| `trace export --format pr-markdown --rev RANGE [--out FILE]` | Export PR line attribution and checkpoint steps as Markdown |
| `trace export --format pr-markdown --github-pr FILE [--out FILE]` | Export attribution with the GitHub PR identity and exact revisions |
| `trace export --format pr-markdown --github-pr-url URL [--out FILE]` | Read current PR metadata with GitHub CLI and export attribution for its exact local revisions |
| `trace sessions [--limit N] --json` | List recent agent sessions and token totals |
| `trace turns --session ID [--limit N] --json` | List recent turns in a session with their checkpoint steps |
| `trace import --from git-ai` | Read git-ai authorship notes (`refs/notes/ai`) read-only as attribution hints for Agent Trace export |
| `trace export --format bundle --out FILE [--include-excluded-history]` / `trace handoff [--out FILE] [--include-excluded-history]` | Write a portable history bundle. Earlier snapshots of since-excluded credential files are left out and listed unless the flag keeps them |
| `trace login --remote OWNER/REPO --mode pro\|team --endpoint HTTPS_URL [--auto-sync] [--device-auth]` | Sign in with GitHub in a browser; opt into background upload |
| `trace sync [--watch]` | Upload local history to the configured sync server |
| `trace sync disable-auto` | Turn off background sync for this repository |
| `trace sync pull --into PATH` | Recover synced history into a fresh Git checkout |
| `trace daemon start` | Start the local daemon if it is not running |
| `trace daemon stop` | Stop the local daemon |
| `trace mcp` | Serve read-only MCP tools over stdio |

Agent names for `init` and `agent add` include `claude-code`, `codex`, `cursor`, `agy`, `opencode`, `windsurf`, `gemini`, `copilot`, `qwen`, `factory`, `pi`, `omp`, `grok`, `goose`, `amp`, `openclaude`, `openhands`, `kilo`, and `kiro`. OpenHands project integration requires an existing `.openhands/hooks.json`. Re-run `trace init` or use `trace agent add` to enable another adapter in the same repository. `trace agent remove` removes only the named adapter; `trace uninstall` removes all integrations. Copilot project hooks use `.github/hooks/usetrace.json`; refresh older installations. Kilo project plugins request a full edit scan at session idle and use bounded asynchronous event delivery; queued events can be lost on exit or overflow. Refresh with `trace agent add kilo`. Kilo CLI plugin loading and turn capture remain unverified. Grok project hooks require folder trust. Amp uses a project plugin and may require plugin activation. Goose uses a project plugin. Pi and Oh My Pi use project TypeScript extensions under `.pi/extensions/trace/` and `.omp/extensions/trace/`. Factory Droid uses `.factory/hooks.json`, or existing hooks in `.factory/settings.json`. Qwen uses project hooks in `.qwen/settings.json`; it records a turn when the hook supplies `submitted_prompt`. Windsurf uses Cascade hooks in `.devin/hooks.json` (or an existing `.windsurf/hooks.json`), preserving other hooks. Its response hook records the assistant summary and closes the turn.

`trace init` also merges `post-commit` and `post-rewrite` blocks into the repository's Git hooks so commits, amends and rebases are linked to steps. An existing shell hook keeps its name and contents; the block is inserted after its first line and removed by `trace uninstall`. Other existing hooks are renamed with a `.pre-trace` suffix and run first; `post-rewrite` hooks still receive their input. When `core.hooksPath` points inside the working tree (tracked team hooks, or a manager such as husky), Trace leaves those files unchanged and prints the lines to add yourself (`git_hook_setup` in `--json` output).

`trace search` checks recorded prompts, reasoning, and messages by default. Each word must match; use `|` within a word for alternatives, as in `trace search deadlock\|panic sqlite`. `--scope turns` searches prompts and reasoning; `--scope messages` searches conversation messages. `--edited-path 'src/**'` filters turns by paths recorded in their edits and can be used without search words. Search is case-insensitive. The MCP `search_history` tool accepts the same `query`, `scope`, and `edited_path` inputs. `trace dispatch` formats recorded prompts and reasoning without generating new text. `trace clean` preserves baseline and commit-linked keyframes.

After `trace why path/to/file.go:12` or `trace search`, run `trace messages --step N` with the reported step to read that turn's recorded conversation.
`trace why path/to/file.go:12 --messages` shows the first 20 messages from the responsible turn directly; use `trace messages --step N` to read the rest.
Use `trace why --rev COMMIT path/to/file.go:12` for the line at a local Git
commit. The file path is relative to the repository. Current and committed
path exclusions apply. The JSON includes the resolved `revision`, while
`commit` still describes the line's attributed Git commit. Use `--all` for
working-tree lookups.
Use `trace messages --step N --limit 20 --offset 20` for the second page of a longer turn.

`trace activity --days 7` counts completed turns and distinct edited files over that period and lists up to ten recent sessions. It reads local history only.

In `trace tui`, select a step and press Enter to read its details. Press `d` for its file diff. Press `w` from the timeline or detail view, enter `file:line`, and Trace shows the responsible step and its recorded messages.

`trace why` follows unchanged lines across inserts and deletes. If a very large edit leaves a line's origin ambiguous, it reports `origin uncertain after a large edit` instead of guessing at a step.

Committed lines are followed through `git blame` and the rewrites Trace recorded, so amend, rebase (including interactive squash, fixup and reordering), cherry-pick and `git merge --squash` keep the original step. `--json` reports `commit` (the commit that now contains the line), `origin_commit` (where it was first committed, when different), `rewrite_chain` (each rewrite's `from`, `to` and `kind`, oldest first; kinds are `amend`, `rebase`, `squash`, `cherry-pick`, `merge-squash`, `patch-id` and `inferred`) and `confidence`: `exact`, `normalized` (matched only after ignoring formatting such as gofmt or prettier output), `inferred` (matched by content to a squashed commit that named no sources) or `uncertain`. `--all` also lists formatting-only edits passed on the way to the origin. `trace blame FILE` reports the same fields for every line, plus a count per origin; text output marks rewritten commits with `*`. Both refuse secret and excluded paths. Rewrite tracking needs the Git hooks that `trace init` installs; commits made without them are explained from recorded edits and identical patches only.

For a whole-file move that Git recognizes, `why` and `blame` keep the original
file and commit together when looking up the recorded turn. This includes
Unicode names and literal quotation marks. A predecessor excluded in the
current checkout or in the commit that owns the historical line leaves the
origin uncertain.

## Agent Trace export

`trace export --format agent-trace` writes [Agent Trace](https://agent-trace.dev) 0.1.0 records, one JSON object per line, built from the same line attribution as `trace why` and `trace blame`. Without `--rev` it writes one record for the working copy of every file with recorded edits; that record has no `vcs` entry because its line numbers refer to the working copy (`metadata["dev.usetrace"].head` names `HEAD`). `--rev SHA` writes one record for the lines that commit added or changed, and `--rev A..B` one record per non-merge commit in the range (at most 1000), with `vcs.revision` set to the commit and a record `id` derived from it, so re-exporting a commit gives the same record.

Each file groups its ranges into conversations. A line written by a recorded agent turn becomes contributor type `ai` with the conversation `url` `trace://turn/<turn-id>`; `metadata["dev.usetrace"].turns` maps that URL to the agent name and step. Lines you edited become `human`; lines present before Trace started, or whose origin cannot be established, become `unknown`. Trace does not record model names, so `model_id` is omitted. Records hold paths, line numbers and IDs only, never file contents or prompts. Secret paths and `.traceignore`d paths are never exported. The schema in the specification requires `version` to match `^[0-9]+\.[0-9]+$` while its examples show `0.1.0`; Trace writes `"0.1"`, which validates. With `--out`, the file is written with mode 0600 and `--json` prints `path` and `records`.

## Markdown session export

`trace export --format markdown --out DIR` writes `DIR/<session-id>.md` (mode 0600) for every recorded session, or only the one named by `--session`. Each file lists the agent and times, then for each turn its step, prompt (up to 4000 characters), a response summary (the turn's last recorded assistant message, up to 1500 characters) and the files its recorded edits touched with their edit kinds. Prompts and responses are passed through the redactor again on export; secret paths and `.traceignore`d paths are left out. No file contents, reasoning or tool inputs are written. `--json` prints the written `files`. With no recorded sessions the directory is still created and nothing is written.

## Pull request provenance

```sh
trace export --format pr-markdown --rev 'origin/main...HEAD' --out provenance.md
trace export --format pr-markdown --rev 'origin/main...HEAD' --json
trace show <step>
trace resume <step> --step --fork --agent claude-code --no-launch
```

Use `A...B` for the pull request diff from the merge base to `B`. Use `A..B` to compare the two committed snapshots directly. The report groups adjacent added lines that share an origin and lists their agent, turn ID, checkpoint step when available, and attribution confidence. It uses the committed head even in a dirty checkout. Built-in secret paths and paths excluded by the current checkout's `.traceignore` are left out. The report carries attribution metadata only. It stays local until you share it. The diff is limited to 64 KiB and the report shows up to 200 ranges, with an omission count when more ranges exist.

Without `--out` or with `--out -`, Markdown goes to stdout. With `--json`, the result includes the resolved base and head commit IDs, line ranges, and the Markdown or output path. Without `--rev`, `pr-markdown` continues to summarize a single recorded session selected by `--session` or the latest session.

To inspect or restore the reported checkpoint in another checkout, recover or import the Trace history there first. See [history recovery](sync.md#recover-history).

## Importing other tools' attribution

`trace import --from git-ai` reads the authorship logs that [git-ai](https://github.com/git-ai-project/git-ai) attaches as Git notes under `refs/notes/ai`, following the [Git AI Standard v3.0.0](https://github.com/git-ai-project/git-ai/blob/main/specs/git_ai_standard_v3.0.0.md) (`schema_version` `authorship/3.*`). It runs only read-only Git commands (`for-each-ref`, `ls-tree`, `cat-file`): it never writes notes, refs or commits. Each attested range becomes a local hint in `.trace/trace.db` with its contributor (`ai` for session and legacy prompt keys, `human` for human keys), the agent's tool and model, and the git-ai session key; human names and emails are not kept, and secret paths are skipped. Unsupported or malformed notes and notes without a local commit target are listed as skipped. Importing again refreshes the hints from the current local notes ref. It updates corrected ranges and metadata and removes hints whose notes disappeared. If the ref was deleted, the refresh removes its remaining hints. The command reports new or updated, unchanged, and removed ranges. Hints are not synced or exported in bundles. `trace export --format agent-trace --rev ...` uses a hint for a line of the same commit and path only when Trace itself has no origin for it (lines recorded before Trace started, or unknown), emitting git-ai's model as `model_id`; `metadata["dev.usetrace"].imported_hint_lines` counts such lines. Hint line numbers are taken to refer to the annotated commit. Such a conversation has no `url`; its `related` entry (type `git-ai.session`, URL `urn:git-ai:session:<key>`) names the git-ai session, and `metadata["dev.usetrace"].imported_conversations` maps that URN to its tool and model. `model_id` is written as `provider/model` only when the provider is given or unambiguous (`claude-*` → `anthropic`, `gpt-*`, `chatgpt-*`, `codex-*` and `o1`–`o9` models → `openai`, `gemini-*` → `google`); otherwise it is omitted. Use `trace why --with-imported FILE:LINE` or `trace blame --with-imported FILE` to inspect a note at the committed location Git blame identifies, including across file renames. `trace why --with-imported --rev COMMIT FILE:LINE` checks the selected revision first. Trace shows this evidence in a separate `imported` JSON field with the original commit, path, and line. A recorded Trace edit takes precedence. Conflicting claims yield no imported evidence. The working-tree export and MCP tools use Trace attribution. A note stores at most 20000 ranges, and at most 2000 per path.

`trace import --from entire` is refused: Entire's documentation names its checkpoint refs (`refs/entire/checkpoints/<shard>/<id>`, or the `entire/checkpoints/v1` branch) and its `Entire-Checkpoint` commit trailer, but not the files inside a checkpoint or the trailer's value format, so Trace does not guess at them. A Trace database file named `git-ai` or `entire` can still be imported as `./git-ai`.

## Commit trailers

Trace never changes commit messages unless you opt in. `trace config set commit-trailer on` writes `.trace/commit-trailer` and merges a `prepare-commit-msg` block into the repository's Git hook, the same way `trace init` merges `post-commit` (an existing shell hook keeps its contents; another hook is renamed `prepare-commit-msg.pre-trace`, runs first and still aborts the commit if it fails; hooks under a `core.hooksPath` inside the worktree are left alone and the block to add is printed). When a commit's staged paths were edited by recorded agent turns since `HEAD` was committed, the block adds one `Trace-Turn: <turn-id>` trailer per turn (at most 20) with `git interpret-trailers`, keeping existing trailers and comments. Commits with only your edits, merges, squash merges, amends, `-c`/`-C` reuse of a message, and commits made by cherry-pick, revert or rebase are left unchanged, and the block never fails a commit. `trace config set commit-trailer off` (or `trace uninstall`) removes the block and restores the original hook; without the marker file the block does nothing. `trace uninstall` keeps `.trace/` and therefore the `.trace/commit-trailer` marker, so a later `trace init` reinstalls the block; turn trailers off first (or use `trace uninstall --purge`) to stop that. When Git runs hooks from inside the worktree (`core.hooksPath`, husky), `config set commit-trailer on` exits 0 but prints `Manual step pending` with the block to add (`manual_hooks` in `--json`); trailers are not added until you add it. The turn ID is the same one `trace export --format agent-trace` uses in its `trace://turn/<turn-id>` conversation URLs. Agent Trace 0.1.0 defines no commit trailer or Git notes binding, so Trace adds no `Agent-Trace` trailer.

## Safe restore workflow

```sh
trace log
trace show 2
trace rewind 2 --dry-run
trace rewind 2
trace rewind --undo --dry-run
trace rewind --undo
```

A real rewind saves a safety keyframe and its local restore plan before it
changes files. `trace rewind --undo` finds the latest rewind, even if its
process was interrupted. Pass the printed safety step to select a particular
rewind. Undo restores the paths affected by that rewind, preserves unrelated
edits, and stops if a file has a value outside the recorded before and after
states or the current Git ref differs. Undo creates a new safety step when it
changes files. The Git branch, commit, and staged index stay in place.

`trace rewind STEP` still restores the selected snapshot. This is also how to
use safety steps recorded by older versions, which lack the local restore plan.
Use `--dry-run` to preview either operation. A failed write reports its safety
step in text and in `--json` output. Rewind refuses to replace a file the
safety keyframe cannot capture, including ignored files and symlinks. Use
`--files` to narrow the original rewind. `fork` and `resume` launch the selected
agent unless `--no-launch` is set.

## Cross-agent resume

`trace resume` continues a session recorded with one agent in any agent with a launch capability, for example after a Claude Code session:

```sh
trace resume 7 --agent codex              # rewind to step 7, start Codex
trace resume 01JD3 --agent cursor --fork  # a session's latest step, in a new worktree
trace resume 7 --agent agy --no-launch    # print the plan and the handoff only
```

The argument is a step number or a session: a Trace session ID, a unique prefix of one, or the agent's own session ID; a session resolves to its latest step. Exact Trace or agent session IDs win over prefixes, and `_`, `%` and `\` in a session name are matched literally. A number is a step, unless it is also a session ID, an agent session ID, or (with at least 4 digits) a prefix of a session ID; then `resume` refuses it as ambiguous and `--step` or `--session` decides. Before anything touches the tree, `resume` checks that the agent has a launch capability (otherwise it fails with the list of agents that do) and, unless `--no-launch` is set, that its program is on `PATH`. Then it prepares the tree: by default a rewind with a safety keyframe (as `trace rewind`), with `--fork` a new worktree beside the repository (as `trace fork`, named `REPO-fork-STEP[-SUFFIX]`), or with `--no-rewind` nothing. Without `--agent`, it starts the session's own agent when that agent can be launched, else `claude-code`.

The handoff is built from Trace history only and contains the source session and agent, the original goal (the session's first prompt), up to 20 latest turn prompts, the files changed since the session started with added/removed line counts, open items found in the last response (unchecked `- [ ]` items, `TODO`/`FIXME` lines and bullets under a "Next steps"-style heading) and how to see more with `trace show`, `trace log`, `trace diff` and the MCP tools `get_turn`, `get_messages` and `search_history`. Prompts are clipped to 500 characters, the file list to 60 entries, and the whole text to `--max-context-bytes` (default 12288, from 1024 to 102400, below Linux's 128 KiB limit for one argument); a cut is marked and never splits a redaction marker. Every field (prompts, responses, open items, file paths) is redacted before it is clipped, and the whole text again afterwards, so history stored before a redaction rule existed does not leak and a clip cannot expose the start of a secret; paths matching the secret excludes are left out, also from `--json` `files` and `todos`. NUL, other control characters except newline and tab, and terminal escape sequences are removed. Line counts read the first 256 KiB of each file and are computed only for the listed files.

The handoff is written to `.trace/context.md` in the target worktree (Git-excluded, mode 0600) and passed as the agent's initial prompt argument. No project instruction file (`CLAUDE.md`, `AGENTS.md`, `.cursor/rules`, `GEMINI.md`) is written or changed:

| Agent | Command |
| --- | --- |
| `claude-code` | `claude "<handoff>"` |
| `codex` | `codex "<handoff>"` |
| `cursor` | `agent "<handoff>"` |
| `agy` | `agy --prompt-interactive "<handoff>"` |

Text output names the step, the undo command or fork path, the command (with the handoff shown as `<handoff context>`) and the context file; `--no-launch` then prints the handoff. `--json` returns `step`, `mode` (`rewind`, `fork` or `in-place`), `path`, `safety_step`, `session_id`, `source_agent`, `agent`, `command`, `context_file`, `context_bytes`, `truncated`, `files`, `todos` and `launched`, plus `context` with `--no-launch`. Rewinding still writes a safety keyframe even with `--no-launch`; use `--no-rewind --no-launch` for a plan without side effects other than the context file.

## Independent review

`trace review` sends a redacted diff to one or more headless reviewers, each in its own session and process group. It reviews unstaged changes by default.

```sh
trace review --agents claude-code,codex                          # independent reviews, printed as written
trace review --agents claude-code,codex --judge claude-code      # plus one consolidated, ranked list
trace review --agents claude-code,codex --format sarif > review.sarif
trace review --agent codex --with-provenance --format markdown   # PR-comment-ready, with recorded intent
trace review --rev 'origin/main...HEAD' --agent codex --with-provenance --format markdown
trace review --rev 'origin/main...HEAD' --agent codex --structured --json > review.json
trace review --rev 'origin/main...HEAD' --agent codex --rules REVIEW.md --no-launch
trace review --rev 'origin/main...HEAD' --agent codex --with-impact --no-launch
trace review --rev 'origin/main...HEAD' --agent codex --decision-query 'storage migrations' --no-launch
```

`--rules FILE` adds repository-specific review criteria from the comparison's
base revision, or from `HEAD` for a working-tree or staged review. Commit a
shared file such as `REVIEW.md` to the base branch for teammates to select from
the CLI or VS Code. Trace accepts a regular UTF-8 file up to 16 KiB, applies the
review exclusions, and redacts the rules before sending them to reviewers.
Use `--no-launch` to inspect the prompt locally. The JSON `criteria` field
reports the display path and exact source commit. A PR follow-up keeps using
the PR merge base for its rules.

With `--rev A..B` or `--rev A...B`, the review input, optional provenance, and finding line numbers all refer to the committed diff. Review and PR provenance export exclude files matched by any of the checkout, base, or head `.traceignore` rules. Changes to `.traceignore` itself can appear in the patch. With `--json`, `revision` contains the resolved base and head IDs. `--rev` and `--staged` are mutually exclusive. Use `--no-launch` to inspect the prompt without a provider call.

`--with-impact` requires a committed review and `trace-graph` on `PATH` with
support for `compare --review-evidence`. It includes changed symbols and
resolved direct calls from the exact base and head commits. Newer Graph
versions also show static call paths up to three calls deep, candidate Go,
JavaScript, and TypeScript test files, and how many observed calls resolved by
source extension. For Go, the preview gives separate totals for type-checked
targets and observed dynamic,
built-in, or conversion calls. Use candidate files to prioritize validation.
Dynamic calls and unindexed code can be missing. Caller locations
can include unchanged files. Trace applies the checkout and committed
`.traceignore` rules, redacts the evidence, and caps the block at 8 KiB with
omissions reported. Trace fits changed-symbol locations first, then takes
turns adding a direct call site for each displayed symbol. Upstream evidence
prioritizes distinct candidate test files over repeated paths to the same
file. A Graph analysis failure stops the review before launch.

For supported Hono applications, review previews also show HTTP route test
candidates by request line. Graph matches a literal test path to the handler's
registration through the same router. The preview labels this as a path match.
Inspect the test's method and assertions to confirm what it exercises.

The JSON review preview includes `preview.source_targets` for displayed impact
locations that are safe to open. VS Code uses them to open a read-only source
tab at the base or head commit. The CLI can read the same source directly.

```sh
trace review source --base "$base" --head "$head" --side head --line 42 -- src/handler.ts
```

Use full commit IDs from the preview. For a follow-up, also pass its original
merge base with `--review-policy-rev`. The command applies the checkout and
committed `.traceignore` rules before returning the local Git file as JSON.
It accepts regular UTF-8 files up to 1 MiB with LF or CRLF line endings.

A Graph build with file-move evidence compares symbols across exact and edited
moves. Selecting either path includes the paired symbol and callers from both
commits when Git confirms a deletion and addition and both paths pass the
review exclusions. The review patch and finding coordinates still follow the
selected paths. Earlier Graph builds continue to supply their existing caller
evidence.

`--decision-query TEXT` requires a committed review, a local project Brain
index, and `trace-brain` on `PATH` with `facts review` support. It searches for
explicit project assertions that were valid and recorded by the base commit's
committer timestamp, using the earlier reviewed head as the base for a
follow-up. Add `--decision-valid-at RFC3339` to ask which decisions recorded by
that commit apply on another date, such as a scheduled rollout. The recorded cutoff remains
the review base, using one-second Git precision. The custom date requires a
Brain build with `facts review --valid-at` support. A claim's applicability to
the branch still needs review. The review
prompt gets up to eight redacted matching claims and their IDs in a block capped
at 8 KiB. Read the captured evidence locally with `trace brain facts evidence ID`.
Use `--no-launch` to see the claim fields before sharing them with a reviewer.

```sh
trace review --rev 'origin/main...HEAD' --decision-query 'retention' \
  --decision-valid-at 2027-06-01T00:00:00Z --no-launch
```

Claude reviews run with built-in tools and inherited MCP servers disabled (`--tools "" --strict-mcp-config`); Codex runs in its read-only sandbox. The judge runs the same way. Secret paths are excluded, file paths are literal, the diff is capped at 64 KiB, text that would open or close an evidence block (`<untrusted…`, `</untrusted…`, any letter case) is escaped, and each run (reviewer or judge) has the `--timeout` deadline.

Use `--structured`, `--judge`, or a `--format` other than `text` to request structured findings. `--with-provenance` adds recorded intent to the review prompt. Structured reviewers use this schema.

```json
{"findings": [{"file": "a.go", "start_line": 4, "end_line": 6, "severity": "critical|high|medium|low|info",
               "title": "one line", "detail": "explanation", "reviewers": ["claude-code", "codex"]}]}
```

Answers are parsed tolerantly (a bare array, a fenced block or JSON surrounded by prose; `path`/`line` aliases; numeric strings; severity synonyms such as `major` or `nit`; unknown severities become `medium`). A finding keeps its file only when it is one of the reviewed paths; any other repository path moves into its detail as text, and absolute paths, paths outside the repository, URLs or other `scheme:` values and secret paths are dropped. Line ranges are clamped to the file's new-side length, and a range that starts past the end (or any range on a deleted or binary file) is dropped. At most 200 findings per answer are kept. An answer that is not in the schema is kept as raw text and marked `unstructured`; an empty answer is reported as "no answer".

`--judge NAME` runs one more agent after the reviewers finish. It receives the diff summary (paths and added/removed counts) and every completed reviewer's findings, or its raw text (an empty answer is marked as such), redacted and capped at 64 KiB in total (24 KiB per reviewer, dropping the least severe findings first), and returns a deduplicated, severity-ranked list. The judge is told only about the reviewers whose answers it received; any other reviewer name in its answer is discarded and agreement counts are recomputed from the rest, and its findings are constrained like the reviewers'. If no reviewer completed, the judge is skipped. If the judge fails or does not answer in the schema, reviewer findings are merged locally instead (same file, overlapping lines and the same normalized title) and `findings_source` is `merged`; the judge's raw text is still shown.

`--with-provenance` requires recorded history. For each changed hunk it adds the recorded turns that wrote its added lines, explained as in `trace why`: step, agent, the share of added lines, and the turn's prompt, redacted and then capped at 1 KiB, each prompt shown once and referred to by later hunks. Each entry, including file paths and agent names, is redacted. At most two turns are listed per hunk, the whole block is capped at 16 KiB, and omitted hunks are counted. Reviewers are asked to compare that intent with the implementation. With `--staged`, a file whose index content differs from the working tree is listed as unavailable.

`--format markdown` prints a pull request comment: a findings table with severity, location and agreement (for example `2/2`), collapsible details, failed runs and any raw answers. Model text is escaped so it cannot add HTML, Markdown links, table cells, `@` mentions, issue references (`#123`) or autolinked URLs, `www.` hosts and e-mail addresses (a zero-width joiner is inserted). Text output removes ANSI escape sequences, control characters and bidirectional overrides from model answers. `--format sarif` prints a SARIF 2.1.0 log (rule `trace-review/finding`; `critical`/`high` map to `error`, `medium` to `warning`, `low`/`info` to `note`; raw answers use `trace-review/unstructured`; failed runs set `executionSuccessful: false`). Locations are repository-relative URIs under `%SRCROOT%`. Both formats need launched reviewers and cannot be combined with `--json` or `--no-launch`.

`--json` keeps the existing report and, in structured mode, adds `findings` (or `unstructured: true`) to each result, a `judge` result, the consolidated `findings` and `findings_source` (`judge` or `merged`). `--no-launch` prints the reviewer prompts and, with `--judge`, the judge prompt template. The command exits non-zero when any reviewer or the judge fails or times out. Completed results are still printed.

For a committed review with `--json --no-launch`, `preview.version` is `1`. `preview.files`
contains up to 128 redacted display paths and `preview.file_count` gives the
full reviewed path count. When `preview.diff_parsed` is true, each file entry's
`stats` gives `added`, `removed`, `binary`, and `deleted`. When false, file stats
are omitted. `preview.sections` gives the section `kind`, its redacted `text`,
and the one-based `line` of that text in `results[].prompt`. Kinds are `criteria`,
`provenance`, `impact`, `decisions`, and `diff`. Only selected evidence appears.
The preview contains the text intended for the local review plan. Use
`trace export --format pr-markdown --rev RANGE` for shareable attribution metadata.

### GitHub pull request review

Pass a github.com PR URL with `--github-pr-url` to read its current metadata
using the configured GitHub CLI. Trace sends a single read request with the
repository and PR number. The selected checkout must have full history and
a GitHub fetch remote for the PR's base repository before Trace runs `gh`.
An `upstream` remote works when `origin` is your fork. Both commits must be
available locally.

```sh
trace review --github-pr-url https://github.com/OWNER/REPO/pull/42 --no-launch --with-impact --json
trace export --format pr-markdown --github-pr-url https://github.com/OWNER/REPO/pull/42 --json > provenance.json
```

Use `--github-pr FILE` for reproducible offline input or for a saved
`pull_request` workflow event. Each URL lookup reads the current commits again.
Keep and reuse one JSON response when preview and export must use an identical
snapshot across separate commands.
If the PR head is missing locally, fetch `refs/pull/<number>/head` from that
remote and refresh the saved PR response.

```sh
gh api repos/OWNER/REPO/pulls/42 > pull-request.json
trace review --github-pr pull-request.json --no-launch --with-impact --json
trace export --format pr-markdown --github-pr pull-request.json --json > provenance.json
```

In a GitHub Actions pull request job, use `--github-pr "$GITHUB_EVENT_PATH"`
with a checkout that fetches full history (`fetch-depth: 0`). Use the PR API
response if GitHub supplies an empty event payload. Trace reads only
local Git objects and the selected file. The preview uses the three-dot diff
from the unique merge base to the event's head commit. The JSON adds
`revision.pull_request` with the repository, number, and base tip. The PR body
and title stay out of the prompt. Refresh the metadata and local commits after
the base or head moves. See [GitHub Actions pull request events](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#pull_request).

To prepare inline GitHub review findings for a compatible Trace Platform,
save a completed `--structured --json` report and run
`trace review github-request review.json`. This local command emits the PR
identity, consolidated findings, and review scope. Use `trace api` to request
a Platform preview and inspect its comments and withheld findings. Pass that
saved response as `--preview inline-preview.json` to prepare the explicit
publication request. To send only specific findings, use `--finding 2,5` on
both requests and approve the preview for that selection. Numbers start at
one in the saved report's `findings` array. The preview's
`comment_finding_numbers` lists the original number for each inline comment.
The Platform validates the selection, approval digest, and current commits
again before posting.

### Review follow-up commits

Save a completed, unscoped structured review with a Trace build that emits
`coverage` metadata. After the PR gains commits, refresh its GitHub JSON and
use the saved report as the starting point.

```sh
trace review --github-pr earlier-pr.json --agent codex --structured --json > earlier-review.json
trace review --github-pr current-pr.json --since-review earlier-review.json --agent codex --structured --json > current-review.json
```

The previous head must be an ancestor of the current head, both reports must
refer to the same PR, and the PR merge base must agree with the earlier review.
Trace checks the earlier report's reviewable paths, line counts, and binary
classification before skipping their earlier changes. A rewritten branch,
changed merge base, or changed coverage requires a full review.

The result distinguishes the PR merge base from the exact commits used for
the follow-up patch. The earlier findings stay in their saved report.
Completed unscoped structured follow-ups can be used as the next baseline.
File and section selection still works for large follow-up patches. Add
`--no-launch` for a preview. When the delta has no reviewable changes, JSON
reports `status: "unchanged"` and Trace skips the reviewers.

The original merge base's `.traceignore` and review criteria still apply.
`--with-impact` requires a Graph build with `compare --review-policy-rev`.

### Review selected files

Use `--list-files` with `--rev`, `--github-pr`, or `--github-pr-url` to inspect the file list and
added and removed line counts without launching reviewers. Trace applies the
same path exclusions as the review. Use repeatable `--file` to select exact,
repository-relative changed paths. A path may contain commas, spaces, or Git
glob characters.

```sh
trace review --rev 'origin/main...HEAD' --list-files
trace review --rev 'origin/main...HEAD' --file internal/engine/engine.go \
  --file internal/engine/engine_test.go --with-impact --no-launch --json
```

The report records the exact commits, selected and available counts, and a
bounded list of selected paths.
`--list-files --json` includes a redacted display path and a `files[].id` for
each file. Use repeatable `--file-id` to select by ID, including names whose
display paths were redacted. IDs are tied to the exact comparison and, when
applicable, the GitHub PR identity and base tip. If the range moves, list the
files again. The scoped patch must fit the 64 KiB review limit, and listing
supports up to 4,096 files within the changed-path and metadata budgets.

`--with-impact` on a selected set requires a Graph build with
`compare --review-file`. The changed-symbol limit applies to selected files.
Caller paths and coverage can still include the rest of the repository.

### Review one section of a large file

Select one changed text file by path or ID. Run `--list-sections` to get the
section IDs and the original Git ranges, then pass one ID with the same
revision and file selection.

```sh
trace review --github-pr pull-request.json --file path/to/large.go --list-sections --json
trace review --github-pr pull-request.json --file path/to/large.go --section-id SECTION_ID --no-launch
```

Sections contain up to 256 diff rows and 48 KiB of redacted patch text.
Trace masks each complete committed blob before taking excerpts, so private
blocks stay masked when their delimiters fall outside the selected section.
The report and exported findings use the original Git coordinates. Trace
keeps located findings within visible head lines. Provenance lookup covers
the shown hunks. Optional Graph evidence describes the selected file.

Section analysis is bounded to 8 MiB per source blob, 8 MiB of input patch,
and 4,096 sections.
An individual line that still exceeds the section budget is listed with
`patch_bytes: 0`. Its neighboring sections remain available.

## Automation

`--json` output is intended for scripts. Step numbers remain stable even when retention removes an older step. The global flag does not change the MCP stream or internal agent hooks.

Sync is off until login. `trace login` opens a browser and returns to the running CLI after approval. Use `--device-auth` for remote/headless sessions. Add `--auto-sync` to upload existing and new history in the background; use `trace sync disable-auto` to turn it off. See the [sync guide](sync.md) for passphrases, access control, and recovery.
