# Trace

Trace keeps local keyframes of coding-agent turns so a project can be inspected, rewound, and forked.

The deployed coordinated release is `1.1.0-solo.4`. Imports validate and
stage portable bundles, merge database rows transactionally, and preserve usage,
attribution, operation ancestry, comments and trails during cloud recovery.
Capture streams file chunks, honors `.traceignore`, and checks file, batch and
free-disk budgets. Run `trace connect --preview` or `trace sync --dry-run` before
approving uploads. See [privacy](docs/privacy.md) and [release setup](docs/release.md).

| Integration | Verified coverage | Remaining live coverage |
| --- | --- | --- |
| Claude Code | Real macOS capture, file edit, completed turn and keyframe | Real interruption/resume and Linux provider lifecycle |
| Codex | Real macOS rollout capture, active-turn interruption, daemon crash/restart, same-thread resume and exact file restoration | Linux provider lifecycle and separate trusted-hook-mode acceptance |
| Other adapters and bridges | Preview | The same live lifecycle and delivery checks before certification |

Linux/macOS CI also checks concurrent worktrees, race safety, optional parsing,
sync, repeated companion integration, packaging and performance. These offline
checks do not substitute for the remaining provider-backed lifecycle coverage.

The development branch adds `trace review --agents claude-code,codex` for
independent headless reviews of unstaged changes (`--staged` selects the index).
`--no-launch` prints a redacted plan; `--json` returns per-reviewer results and
preserves successful results when another reviewer fails. Diffs are capped at
64 KiB, secret paths are excluded and file paths are interpreted literally.
Claude review disables built-in tools and inherited MCP servers; Codex uses its
read-only sandbox. A per-reviewer timeout terminates the owned process group.
`--judge NAME` adds one more sandboxed agent that consolidates the reviewers'
findings into a deduplicated, severity-ranked list with agreement counts;
`--with-provenance` adds each changed hunk's recorded prompt (redacted, capped);
`--format markdown` prints a pull request comment and `--format sarif` a SARIF
2.1.0 log checked against the official schema. Reviewers are asked for JSON
findings only with `--judge` or a non-text `--format`; answers outside the
schema stay raw text. See
[independent review](docs/cli.md#independent-review).
Offline subprocess regressions pass; live provider review acceptance is pending.

`trace why` maps current lines back through recorded file states, including
line shifts and gaps between captures, and follows committed lines through Git
rewrites: amend, rebase (including interactive squash, fixup and reordering),
cherry-pick and `git merge --squash`. `trace init` installs `post-commit` and
`post-rewrite` blocks, merged into existing hooks; attribution and rewrite
sources are stored in `.trace/` and in the commit rows that bundles and sync
carry, never as Git notes, trailers or branches. Reformatted lines (gofmt- or
prettier-style whitespace, quotes, semicolons, trailing commas and wrapping)
still match, with `normalized` confidence. `trace why --json` reports
`confidence` and the `rewrite_chain`; `trace blame FILE` summarizes every line.
Unmatched lines report an uncertain origin instead of inheriting an agent
attribution. Offline tests cover these rewrites, formatter runs and recovery by
bundle import into a fresh clone. Merges rewritten by a hosting service, and
commits made without Trace's Git hooks, are explained only from recorded edits,
identical patches and distinctive content; that path is not yet verified against
a live hosting service.

The development CLI also supports `trace cloud-run --project PROJECT_ID
--include example.js -- node example.js`, plus `cloud-run status JOB_ID` and
`cloud-run cancel JOB_ID`, `cloud-run list --project PROJECT_ID`, and
`cloud-run forget JOB_ID`. Forget removes hosted inputs/results and revokes an
active lease; download needed results first. Retry a failed submission with its
reported `--request-id UUID` and identical inputs to avoid a duplicate job.
`--dry-run` lists the selected paths and byte counts
without submitting data or reading credentials. Uploads are explicit, bounded,
exclude secret and ignored paths, and reject symlinks. Actual execution requires
a personal connection with a separate expiring dashboard execution grant and the
qualified NUC executor; history sync alone does not grant execution. Live NUC
qualification is pending. Results do not automatically change local files.

`trace plugin` manages signed local bundles with separately pinned Ed25519 public
keys, immutable versions, revocation, bounded retention and verification before
each explicit run. Installation stays offline. See [verified plugins](docs/plugins.md).

The isolated capture acceptance runner is `python3 scripts/live_acceptance.py --agent
claude-code --trace /absolute/path/to/trace --receipt /private/path/claude.json`
(or `--agent codex`). It uses existing provider authentication without changing
global hook configuration or bypassing hook trust. A failed provider turn does
not certify an integration. Repeat successful, interrupted, resumed and parallel
worktree sessions on macOS and Linux before changing a status above.

The solo workflow connects your computer to a private hosted dashboard. Install
the coordinated Trace bundle, run `trace login`, enter its code on the website,
and approve this computer. Run `trace enable` to configure supported agents.
Projects are detected automatically and history plus bounded Brain/Graph context
uploads in the background. No GitHub repository authorization is required.


Cline CLI has preview hooks: `trace setup --agent cline` enables global hooks, while `trace init --agent cline` or `trace agent add cline` installs project hooks. Existing hook scripts are preserved. Live Cline lifecycle verification remains outstanding.

Cursor has preview user-level hooks: run `trace setup --agent cursor` once to capture single-folder local workspaces without initializing each repository. Multi-root workspaces and cloud agents need separate handling; live verification remains outstanding.

Windsurf Cascade has preview user-level hooks: `trace setup --agent windsurf` installs hooks for the desktop IDE and JetBrains plugin. Restart the editor and confirm hooks are active; live verification and multi-repository behavior remain outstanding.

Copilot CLI has preview user-level hooks: `trace setup --agent copilot` enables configuration across repositories, respecting `COPILOT_HOME`. Restart Copilot and confirm hooks are active. Session-end events close open turns after a file scan. Project installs use `.github/hooks/usetrace.json`; refresh older installations with `trace agent add copilot`.

Gemini CLI has preview user-level hooks: `trace setup --agent gemini` installs hooks across repositories without a separate `trace init`. Global setup and project installation report that some Gemini versions require `hooks.enabled: true` in settings; enabling it can also activate other configured hooks. Gemini 0.25.2 recorded an isolated turn when hooks were enabled and the model API failed; successful live model turns remain unverified.

Qwen Code has preview user-level hooks: `trace setup --agent qwen` enables recording across repositories. It records submitted prompts when Qwen supplies them and closes failed turns; live verification remains outstanding.

Factory Droid has preview user-level hooks: `trace setup --agent factory` enables recording across repositories and captures cancelled turns. Live verification remains outstanding.

Claude Code project hook installation preserves existing hook fields, and removal merges against the current settings so later user changes are retained. Global setup respects `CLAUDE_CONFIG_DIR`; Codex setup respects `CODEX_HOME`. Codex stop hooks request a file scan, and the daemon favors observed hook events over corresponding legacy transcript events for the same session, with ordering limitations described in the CLI reference.

Multi-event hook callbacks are delivered to a compatible daemon as a single ordered, redacted line. Hooks retain the older individual-event format while an older daemon is running.

When the shared spool is locked, hooks publish redacted overflow files without waiting for that lock; a current daemon ingests them. Restart an older daemon after upgrading so it can process overflow files.

OpenCode has preview machine-wide plugins for v1 and v2: `trace setup --agent opencode` installs them for local Git repositories. Restart OpenCode and confirm the relevant plugin loads. The v2 observer captures available assistant text and supported tool activity; the v1 observer captures prompts and supported tool activity. The older per-repository OpenCode database poller is separate, opens the database read-only, and may duplicate v2 events if enabled. It retries while the database schema is being created and tolerates updates arriving up to one minute out of timestamp order. Live verification remains outstanding.

Kilo has a preview machine-wide plugin: `trace setup --agent kilo` installs it for local Git repositories; restart Kilo and confirm it loads. The plugin captures available assistant response parts and supported tool activity; live Kilo session behavior remains unverified.

Pi and Oh My Pi have preview machine-wide extensions: `trace setup --agent pi,omp` installs observers for new local Git repositories without per-repository setup. Restart the agents and confirm the extensions load; Pi and Oh My Pi turn capture was checked with offline providers; live workload behavior remains unverified. Set `OMP_PROFILE` when running setup to install into a named Oh My Pi profile. Pi and Oh My Pi project extensions and the Kilo project plugin use bounded, nonblocking subprocess delivery and request an edit scan at turn end.

Amp has a preview machine-wide plugin: `trace setup --agent amp` enables capture in local workspaces without per-repository setup. Amp's project plugin takes precedence when both are present; both capture available assistant text and modified tool paths, and request a scan at turn end. Live Amp verification remains outstanding.

Kimi Code CLI has preview global hook support: run `trace setup --agent kimi` once. This respects an absolute `KIMI_CODE_HOME`, preserves edited hooks, captures paths from Kimi's read, write and edit tools, and requests a scan when a turn stops or a session ends. Identified subagent lifecycle events do not close the parent turn. An offline Kimi 0.26.0 test recorded a prompt and closed its turn after interruption; successful model turns remain unverified.

Auggie has preview global hook support: run `trace setup --agent auggie` once. Trace routes using the workspace in its hook payload, including when Auggie starts from another directory. Sessions spanning multiple Git worktrees are skipped because their events cannot be attributed reliably. Asynchronous lifecycle hooks may arrive out of order, so turn boundaries and pre-edit snapshots are not guaranteed; live verification remains outstanding. Cline's preview hooks use available initial task text as a prompt fallback, capture multi-file read paths, and scan after failed mutating tools.

OpenHands CLI has preview global hook support: run `trace setup --agent openhands` once, with `OH_PERSISTENCE_DIR` set if OpenHands uses a custom persistence directory. Trace records file and planning editor operations. Existing OpenHands project hooks take precedence; merge Trace into those projects with `trace init --agent openhands` or `trace agent add openhands`. Hosted sessions and live turn capture remain unverified.

OpenClaude has preview global hooks that route events using the hook payload's working directory and scan when a turn fails or ends. Subagent lifecycle events do not close the parent turn. Refresh existing hooks with `trace setup --agent openclaude` or `trace agent add openclaude`. Live CLI capture remains unverified.

Claude Code hooks also scan and close open turns on API failure or session end, without treating subagent lifecycle events as the parent turn's end. Refresh existing hooks with `trace setup --agent claude-code` or `trace agent add claude-code`.

Gemini preview hooks scan for unreported edits at turn and session end, and project-hook detection handles Gemini's hook enablement settings. Gemini's session-end hook is best effort, and live lifecycle ordering remains unverified.

Qwen preview hooks honor `QWEN_HOME` during global setup and scan for unreported edits when a turn fails or ends, or when a session ends. Installed Qwen 0.0.14 did not emit the required hooks in an isolated test; use a hook-capable version. Live lifecycle ordering on newer versions remains unverified.

Qwen and Gemini project hooks route events using the session working directory, including when the hook process runs elsewhere.

Copilot preview global hooks use an absolute `COPILOT_HOME` when set and yield to matching Trace project hooks to avoid duplicate events. Subagent lifecycle events do not close the parent turn. If Copilot does not admit the project hooks, those events can be missed; live hook admission remains unverified.

Copilot CLI also runs hooks from a repository's `.claude/settings.json` and `.claude/settings.local.json`, so Trace's Claude Code hooks fire in Copilot sessions too. Trace recognizes those calls by payload shape: GitHub documents a `sessionId` field (camelCase payloads) or a `timestamp` field (the snake_case payloads it sends for PascalCase event names), and Claude Code's own payloads carry neither. Such calls are recorded as `copilot` sessions, print nothing on stdout (Copilot treats empty output as the default behavior), and are dropped when Trace's own Copilot hook (project or `trace setup --agent copilot`) records the same event, or when Copilot is disabled with `trace disable --agent copilot`. `trace disable --agent claude-code` also stops these calls. Copilot's `StopFailure` equivalent is not recorded through this path.

Cursor project and preview global hooks route single-folder workspaces from the event payload, return Cursor's explicit allow response for read hooks, capture available subagent summaries and request a scan when the parent turn ends. Refresh existing hooks with `trace setup --agent cursor` or `trace agent add cursor`. Cursor's session-end callback is fire-and-forget, and live lifecycle delivery remains unverified.

Payload contracts were checked against official documentation on 2026-11-25; this is not live verification and the adapters stay Preview. Cursor (cursor.com/docs/agent/hooks): event names, payload fields, `version: 1` configuration and read/prompt permission replies match. Gemini CLI (geminicli.com/docs/hooks): matches; `read_file` reads are now recorded, and current versions need no enable flag unless `hooksConfig.enabled` is false. Copilot CLI (docs.github.com hooks configuration reference): event names, camelCase payloads and `.github/hooks` / `$COPILOT_HOME/hooks` locations match; Copilot also runs hooks from a repository's `.claude/settings*.json`. OpenCode and Cline: the current public documentation no longer describes the plugin hook names or file-based hook payloads these adapters use, so they could not be checked.

The hook performance check covers global Cursor read and Gemini completion callbacks as well as the existing Antigravity path.

Hook events redact recognized secrets in text and metadata before spooling; sensitive session identifiers are hashed so events still correlate. Redaction is pattern-based. Redaction markers are keyed with a random per-install key (`~/.trace/redaction.key`), so they cannot be used to confirm a guessed secret; see [privacy](docs/privacy.md).

If processing a spooled event fails, the daemon keeps running and retries it after 0.25 and 0.5 seconds. The spool keeps only that event and the ones after it, so events already processed are not repeated. After a third failure, the event and the rest of its batch are moved with the redacted error to `.trace/quarantine/` (newest 32 frames, pruned after 24 hours) and later events continue. Failed socket events and any remaining batch events are spooled behind the backlog. The daemon refuses to start when `.trace` is a symlink or Git tracks anything under it, and its state files are never written through symlinks. Legacy resident daemons can still lose socket events on a process crash before processing or spooling; restart after upgrade to enable durable spool delivery.

Factory Droid preview hooks route events using `FACTORY_PROJECT_DIR` when available, capture available subagent text and close open turns at session end. Refresh existing hooks with `trace setup --agent factory` or `trace agent add factory`; live lifecycle delivery remains unverified.

Auggie preview hooks resolve relative paths against the workspace, scan ambiguous multi-folder edits and unreported edits when a turn or session ends, and record optional response text when Auggie supplies it. Hook ordering and live turn capture remain unverified. The Aider Python wrapper records returned response text and prompt-bearing chat-mode commands; refresh it with `trace agent add aider`.

Poolside `pool` has preview global hooks for CLI 1.0.16 and later: `trace setup --agent poolside`. Setup reports the version requirement, merges ordinary block-style hook lists, and preserves other settings; complex YAML requires the manual steps in the CLI guide. Stop requests a scan for changes. Cancelled turns and stop-hook continuations have lifecycle gaps, and live turn verification is outstanding.

Hermes has a preview profile-scoped observer: `trace setup --agent hermes` installs it, then enable `trace-observer` in Hermes and set `TRACE_HERMES_REPO` to the repository to capture. Successful response text is recorded; failed, incomplete and interrupted turns request a scan and close. Run setup again to refresh an unchanged observer. Live turn capture and delivery at process exit remain unverified.

Zoo Code has a preview VS Code observer: `trace setup --agent zoo` generates a VSIX to install in the editor. It records task execution and follow-ups to completion requests; see the CLI reference for setup and limitations.

The shared JSON hook installer preserves unrelated settings and removes only Trace hook entries. It does not copy agent settings into Trace backup files.

LangGraph, CrewAI, Aider scripting, and Codebuff SDK support is available as preview bridges. The Aider and Codebuff bridges offer an explicit flush before script exit; see the CLI reference for registration and limitations.

Any [Agent Client Protocol](https://agentclientprotocol.com) agent run by an editor such as Zed or a JetBrains IDE can be recorded by configuring the editor to launch `trace acp -- <agent>` (for example `trace acp -- claude-agent-acp`). Trace forwards every message unchanged and records sessions, prompts, responses, tool calls and file edits as agent `acp:<name>`; see [ACP](docs/acp.md) for editor configuration and limits. This is a preview.

Continue, Mistral Vibe, Crush, and Aider have preview single-prompt capture with `trace run <agent> --prompt "..."`. The Aider launcher disables its automatic commits. Interactive sessions are not yet captured by these launchers.

Run `trace setup` once to install automatic recording hooks for Claude Code and Codex in Git repositories. Their hook events use the reported session directory to select the worktree; Codex interruptions also close the current recorded turn. For other global integrations, choose an agent with `trace setup --agent NAME`; several are previews and may require a restart or other activation. Codex requires reviewing the installed hooks in `/hooks`. Start an agent in a repo and Trace creates its local history automatically. Use `trace status --json` to see the repository name and path. `trace setup --remove` removes the default global hooks. Per-repository setup is also available through `trace init` or `trace agent add`.

## Status

Rerun `trace import --from git-ai` after Git AI corrects or removes local
authorship notes. Trace refreshes the imported ranges for committed Agent Trace
exports. `trace why --with-imported` and `trace blame --with-imported` show
matching notes at the committed line location.

Personal dashboard connections use retry-safe token renewal on Platform
versions that support it. A saved replacement lets the CLI recover a rotation
after an interrupted request.

`trace sessions --json` and `trace turns --session ID --json` expose recent history
and checkpoint steps to editors. Use `trace review --structured --json` to export
line-anchored findings for the editor with one reviewer.
`trace why --rev COMMIT FILE:LINE` looks up the recorded turn for a line at a
local Git commit. The VS Code review action uses this lookup to open the
checkpoint for a committed finding.
`trace why` and `trace blame` follow whole-file moves recognized by Git,
including paths Git quotes. When a merge takes lines from two files in the
same source commit, each line keeps its own recorded origin.

This checkout adds committed pull request provenance and review ranges. Use
`trace export --format pr-markdown --rev 'origin/main...HEAD'` to see which
recorded turns and checkpoints explain the PR's added lines, or
`trace review --rev 'origin/main...HEAD'` to review the same committed diff.
Use `--github-pr FILE` with a GitHub pull request response or Actions event to
preview the exact PR from a local checkout. Trace matches the base repository to
a GitHub fetch remote and displays the base tip, merge base, and head. The same
file pins `trace export --format pr-markdown`. See [GitHub PR review](docs/cli.md#github-pull-request-review).
Use `--github-pr-url https://github.com/OWNER/REPO/pull/42` with a configured
GitHub CLI to read current PR metadata before reviewing or exporting attribution.
The verified base and head commits must already be available locally.
For a compatible Trace Platform, `trace review github-request` prepares the
inline review payload from a completed structured report for explicit preview
and approval. Use `--finding` with one or more numbered findings to keep the
rest of the local report out of the publication request.

Save a completed structured PR review as JSON to resume with
`--since-review` after the PR gains commits. Trace verifies the prior report
and compares its head to the current PR head. See [follow-up reviews](docs/cli.md#review-follow-up-commits).

For a large committed review, use `--list-files` to see changed files and
`--file` to review a selected set. If one file is still too large, use
`--list-sections` and `--section-id` to review a section at its original Git
line numbers. See [review file selection](docs/cli.md#review-selected-files).

Add `--with-impact` to include changed symbols and caller evidence from the
same commits when `trace-graph` is installed. Use `--no-launch` to preview the
evidence locally.
Under the prompt limit, Trace prioritizes changed-symbol locations and distinct
candidate Go, JavaScript, and TypeScript test files, then distributes direct
call sites across the symbols.
Supported Hono route tests show the request line and the HTTP method when Graph
can determine it. A path-only label means the request method was unresolved.
JSON previews also provide source locations for displayed impact evidence.
VS Code can open them at the exact reviewed commit.
Graph builds with file-move evidence show both locations when a reviewed symbol
moves between files, including when you select just the destination file.
Add `--decision-query TEXT` with `trace-brain` to include matching project claims
recorded by the base commit time and claim IDs for looking up captured evidence.
Use `--rules REVIEW.md` to apply a team rules file from the review base. Trace
reports the rules file's source commit so the CLI and VS Code can show which
version governed the review.
Committed JSON previews include a versioned `preview` field with changed-file
counts and the locations of evidence sections in the reviewer prompt.
See [pull request provenance](docs/cli.md#pull-request-provenance).

Install once per macOS/Linux user, then run `trace login` from any directory.
The CLI opens Trace's website and displays a short code to enter there. Approve
this computer, then run `trace enable` once. Supported installed CLI and desktop
integrations are configured across Git projects; no per-project initialization
or connection is needed. Agent trust, extension activation and restart steps
still apply, and preview integrations retain the verification limits listed above.

History uploads automatically after login and enablement. `trace sync` uploads
immediately; `trace sync status` reports progress. `trace disable` pauses new
recording and automatic uploads across projects, including existing daemons;
`trace enable` resumes them. Login and history remain saved. New snapshots after
resuming reflect the current checkout. Use `trace sync disable-auto` to keep a
particular project local, and `trace sync enable-auto` to resume its uploads.
`trace connect` remains available for an explicit project-only connection.

`trace agents` lists the supported integrations and their detection/recording
state. Choose one with `trace enable --agent codex`, use positional agent names,
or enable all detected agents with `trace enable --all`. Each selection is saved
and repeatable. `trace disable --agent codex` pauses only that agent's recording;
other agents and already captured history uploads are unaffected. Commands
support `--json`; `trace login --status --json` inspects saved login metadata
without starting browser approval. `trace login --no-browser --json` emits the
pending device-code event as JSON on stderr and the final result on stdout.

Computer login uses an account-scoped, revocable credential in the OS credential
store. `~/.trace/device.json` contains connection metadata only. An absolute `TRACE_HOME` selects a separate Trace state profile. New computers
and OS users sign in separately. First login starts paused until `trace enable`.
Local recording without a hosted account remains available through `trace enable`.

`trace context --format json` and `--json` both return machine-readable context;
`--json` takes precedence over text/prompt formats. Poolside setup allows up to
five seconds for its version check, including cold executable startup on macOS.

Codex rollout capture distinguishes generated AGENTS/environment messages from
the actual user prompt and closes interrupted turns before recording a resumed
request. Regression coverage reopens the engine and persisted rollout cursor
between the interrupted and resumed turns.

The public installation instructions use the coordinated hosted bundle; legacy standalone installers are retained for release testing. macOS credential writes use private command input rather than terminal password prompts, and connections are accepted only after the stored credential is read back unchanged.

`trace connect [--remote you/project]` supports one-time browser approval against
the hosted app. Personal connections are scoped to one project and account,
expire after 90 days, and can be revoked in the dashboard. Credentials remain in
the OS credential store. The dashboard displays synced sessions, recorded turn
context, file activity and derived memory/code snapshots. Manual notes stay local.
Platform migration 0010 and its server encryption key are required; an older
deployed app cannot accept this connection.

Optional Brain and Graph companions now refresh in the daemon after completed turns and sessions. `trace context --path main.go "authentication" --json` combines history, recalled memories and code relationships; MCP `get_context` returns the same result. `trace companions status` reports refresh status. Recovery rebuilds derived indexes from recovered history and the current checkout; manual memories remain local. Companion state is excluded from new snapshots. See [companion integration](docs/companions.md) for installation, protocol, controls and consistency limits.

With the coordinated Graph companion, `trace graph compare --base main --head HEAD`
compares symbols in two local commits without changing dirty working files, Git
history or the persistent graph index. It applies current and both committed
exclusion policies and returns hashes instead of raw signatures. Missing Git
objects fail without fetching. Add `--detect-renames` for uniquely matching
exact-content file relocations with the same extension; copies, duplicate content
and edited moves remain unpaired. This is source-structure comparison; symbol
renaming and type-aware behavioral analysis remain unimplemented.

Brain's MCP server can optionally expose read-only learned-memory retrieval with
`trace brain mcp --semantic-model EXACT_INSTALLED_MODEL`. The server owner selects
the local model and endpoint; tool callers cannot override them. Startup and
ordinary recall stay offline. The tool searches existing learned vectors and
does not download models or build an index. Live installed-model qualification
remains outstanding.

Use `trace context 'task words' --learned-model MODEL --learned-hybrid`
with a compatible Brain build to combine keyword and vector memory alongside
recorded turns and code context. See [hybrid context](docs/companions.md#context-contract).

`trace brain documents sync --root /path/to/docs` also ingests bounded DOCX
main-body text. It uses the existing source exclusions, redaction and local-only
publication policy. Paragraph/table text is searchable; comments, other document
stories, drawings and fields are omitted. Invalid selected parts stop the scan
before the previous memory index changes.

Local chunk reads now close synchronously, including partial reads and errors. Sync protocol 2 transfers large files as bounded chunks in Team and Pro modes; upgrade the companion platform alongside the CLI. See [sync upgrade notes](docs/sync.md#protocol-2-upgrade) for repository identity changes and legacy hosted history.

The CLI records Claude Code, Codex, Cursor Agent, Antigravity CLI (`agy`), OpenCode, Windsurf Cascade, Gemini CLI, Copilot CLI, Qwen Code, Factory Droid, Pi, Oh My Pi, Grok Build, Goose, Amp, Kilo, and Kiro turns, stores compressed keyframes, and supports log, show, rewind, status, why, blame, fork, resume, garbage collection, read-only MCP history tools, and [Agent Trace](https://agent-trace.dev) export of line attribution for the working tree, a commit or a commit range (`trace export --format agent-trace --rev A..B`), redacted per-session Markdown export (`trace export --format markdown --out DIR`), read-only import of git-ai attribution notes (`trace import --from git-ai`), and opt-in `Trace-Turn:` commit trailers (`trace config set commit-trailer on`; off by default, see the [CLI reference](docs/cli.md#commit-trailers)). The daemon stays resident until stopped, recovers automatically from the next agent session, and rotates its log. Rewind handles files changing into directories and back, removes empty directories created by earlier restores, preserves ignored files, refuses to replace an ignored, `.traceignore`d or non-regular file its undo step could not restore, and records the restored tree as the latest keyframe. Scoped undo recovers an interrupted rewind while preserving unrelated work and refusing overlapping edits. It captures available assistant text, tool names, and read paths from agent hooks or transcripts. Optional Tree-sitter builds classify structural edits. An opt-in [Pro/Team sync client](docs/sync.md) uploads history in Worker-sized batches, appends corrections for completed turns and sessions, and can recover it into a fresh Git checkout through the separate Trace app. `trace login --auto-sync` opts a repository into background upload of existing and new history; without it, sync stays local until `trace sync` is run manually. `trace sync disable-auto` turns background upload off. `make test-sync` checks the client. Recent additions: `trace resume <step|session> --agent NAME` continues a session in another agent (for example a Claude Code session in Codex) with a redacted, size-capped handoff of the goal, turns, changed files and open items, optionally in a fork (see [cross-agent resume](docs/cli.md#cross-agent-resume)); `trace diff <a> <b>` compares any two keyframes, `trace messages` lists the conversation per turn, `trace worktree gc` cleans up Trace-created worktrees, `trace init --if-needed` is safe for scripts/agents, ops record per-edit actor attribution, and `trace doctor` self-diagnoses setup issues. The local CLI also offers keyword search across turns and messages with edited-path filters, recent-work dispatch, local activity reports, individual agent management, a timeline TUI, and diagnostics. See [quickstart](docs/quickstart.md), [CLI reference](docs/cli.md), and [privacy](docs/privacy.md).

`trace acp -- <agent>` (preview) records Agent Client Protocol agents run by Zed, JetBrains IDEs and other ACP editors through a byte-for-byte stdio proxy; see [ACP](docs/acp.md).

Security and storage hardening: `trace dashboard` serves only to the browser that opens its printed one-launch URL and refuses requests naming any other host; it renders history as text. Redaction recognizes more provider token formats and keys its markers per install. It also masks secret-named values in escaped JSON embedded in text and tokens glued to a preceding digit or underscore. More credential files (`.npmrc`, `.netrc`, `.git-credentials`, key stores, `credentials.json`, Terraform state, kubeconfig and Docker configs) are never captured. The daemon collects history past `trace gc`'s 30-day retention once a day (sooner over `TRACE_MAX_STORE_BYTES`, never while sync is configured), the hook spool is capped with a drop counter, and `trace doctor` warns about both. See [privacy](docs/privacy.md).

## Install

macOS or Linux, with Git installed. Install the coordinated CLI, Brain and Graph release:

```sh
curl -fsSL https://usetrace.si/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
```

This installs `trace`, `trace-brain`, `trace-graph` and the `trc` alias together, with checksum verification. The default directory is `$HOME/.local/bin`; set `TRACE_INSTALL_DIR` to change it. Homebrew installs the same coordinated bundle; see [Homebrew bundle](#homebrew-bundle). Older standalone GitHub releases contain only the CLI.

To build the CLI from source, use Go 1.26.0 or newer (the module selects the reviewed Go 1.27.4 toolchain):

```sh
git clone https://github.com/UseTrace-SI/trace-cli.git
cd trace-cli
make build
export PATH="$PWD/bin:$PATH"
```

Then, in any Git repository:

```sh
trace init --agent codex
```

Choose `claude-code`, `cursor`, `agy`, `opencode`, `windsurf`, `gemini`, `copilot`, `qwen`, `factory`, `pi`, `omp`, `grok`, `goose`, `amp`, `kilo`, or `kiro` instead of `codex` to install that agent's hooks. Goose project hooks capture available response text and scan for edits when a turn or session ends; live Goose verification and global setup are still pending. Factory Droid also has preview global setup with `trace setup --agent factory`, which routes sessions from their working directory without per-repository setup. After an agent turn, run `trace log`, `trace show 1`, or `trace why path/to/file.go:12`. Preview a restore with `trace rewind 1 --dry-run`. Fallback spool frames are removed only after they are processed. A daemon crash during a drain may repeat events; a processing failure does not. Damaged or oversized entries, and events that still fail after three attempts, are quarantined and do not stop later events. See the [quickstart](docs/quickstart.md) for fork and resume.

The preview Aider Python bridge accepts both positional messages and Aider's `with_message` keyword. Interactive sessions and live model turns remain unverified.

Kilo project plugin installation and removal preserve user-modified plugin files. Live plugin loading and turn capture remain unverified.

Cline CLI project and global hook management preserves user-modified and symlinked hooks, captures available completion text, and requests a scan for unreported changes at task end. Global capture requires a single workspace root and yields only to unchanged project hooks for that repository. Live Cline lifecycle and editor support remain unverified.

OpenHands preview hooks route events using the SDK's working directory and request a scan when a turn or session ends. Live OpenHands capture remains unverified.

Newly completed turns include available hook-supplied assistant context in `trace messages`, including Antigravity prompts recovered at turn end; earlier turns are not backfilled. Sync now transfers message rows as well as turn summaries.

The preview `trace run vibe --prompt ...` launcher records bounded, redacted CLI output when neither output stream is a terminal or other character device. Interactive Vibe capture remains unimplemented.

Kiro hooks recognize its native file and shell tools, validate session and event identity, use the hook's workspace directory, and preserve edited hook files. Refreshed global hooks yield to an unchanged Trace project hook for the same event; run `trace setup --agent kiro` again to refresh older global installs. Live lifecycle and overlap verification remain outstanding.

## Homebrew bundle

```sh
brew tap usetrace-si/trace https://github.com/UseTrace-SI/trace-cli
brew install usetrace-si/trace/trace
```

This formula installs the same coordinated CLI, Brain and Graph bundle as the
hosted installer. The former `usetrace-si/tap` standalone tap is unavailable.

## Documentation

| Guide | Covers |
| --- | --- |
| [Quickstart](docs/quickstart.md) | Record, inspect, rewind, and fork |
| [CLI reference](docs/cli.md) | Commands and flags |
| [How it works](docs/how-it-works.md) | Keyframes, daemon, adapters, and restore |
| [Privacy](docs/privacy.md) | Redaction, exclusions, and local storage |
| [Optional sync](docs/sync.md) | Encryption, recovery, and server protocol |
| [Release](docs/release.md) | Maintainer checks and packaging |
| [ACP](docs/acp.md) | Recording Agent Client Protocol agents in Zed and JetBrains IDEs |
| [Adding an agent](docs/adding-an-agent.md) | Adapter capabilities, registry and golden coverage |
| [Architecture diagram](output/trace-architecture.html) | Standalone responsive runtime and data-model diagrams |

## Repository layout

| Path | Purpose |
| --- | --- |
| `cmd/trace`, `internal/` | Go CLI, daemon, and local storage |
| `internal/adapters` | Agent integrations: one adapter file per agent implementing `adapters.Adapter` and its optional capabilities, listed in `registry.go`; parsers, installers and plugin sources live in `internal/adapters/<agent>` |
| `cmd/trace/testdata/golden` | Recorded hook, install, setup, launch, review and run behaviour of every agent, checked against the built binary |
| `docs/` | CLI, sync, privacy, and release guides |
| `scripts/` | Install, end-to-end, performance, and Homebrew tooling |

To add an agent, write its package in `internal/adapters/<agent>`, one adapter file `internal/adapters/<agent>.go` and one entry in `registry.go`, then add its hook payloads and name to the golden tests; `TestGoldenAgentListsMatchRegistry` fails until the golden lists match the registry. The hook, init, agent, uninstall, setup, enable, agents, doctor, run, review, fork and resume commands, the daemon's session readers and the engine's transcript reading pick it up from the registry, so no code outside `internal/adapters` changes; only the golden test data and documentation do. [Adding an agent](docs/adding-an-agent.md) lists the steps and what still names agents outside the adapters. After an intended behaviour change, regenerate the golden results with `go test ./cmd/trace -run Golden -update-golden` and review their diff.

The Go module and project Makefile live at the repository root. Run `make lint test` for the CLI and `make test-sync` for its sync client. When the private `trace-platform` repository is checked out beside this one, `make test-sync-integration` exercises both sides of the protocol.

Trace is licensed under [Apache 2.0](LICENSE).

## Production connection health

`trace connect` requests the clean `/connect` approval URL and reports the dashboard at `/workspace`. Older servers remain supported; legacy approval links redirect to the clean page after the hosted upgrade.

The real-agent acceptance harness uses normal Codex rollout persistence and waits for Trace's initial adapter baseline before starting a turn. Codex `--ephemeral` sessions omit that file and are outside the default rollout capture mode.

`trace sync status --json` reports pending rows, last upload attempt/success, the last redacted error, connection expiry and credential-store availability. `trace doctor` flags recorded sync failures. Personal credentials are keyed by connection identity, so two accounts using the same project label cannot replace each other's local credentials. A legacy credential migrates only when its connection identity matches the checkout; otherwise reconnect explicitly. Pro and Team GitHub logins are saved for one Trace server and repository, and the saved Pro key is bound to the checkout's sync salt; after upgrading, run `trace login` again for logins saved by older versions.

Current daemons advertise durable spool delivery. Hooks append a redacted frame before returning success, and the daemon ingests it asynchronously. A processing failure keeps only the unprocessed events, is retried with backoff and is quarantined after three attempts. Delivery is at least once: after a daemon crash, events processed since the spool was last trimmed may be repeated. This protects against daemon process crashes, not storage failure or sudden machine power loss. Older resident daemons keep their legacy socket behavior until restarted. On Linux, hosted sync requires `secret-tool`, an unlocked Secret Service and its D-Bus session; local recording remains available without them.

Concurrent CLI inspection cannot invalidate an active capture transaction.
Replacement database connections retain their integrity and lock settings, and
database paths preserve special characters such as `?`, `#` and `%`.

The hosted installer supplies the coordinated CLI/Brain/Graph stack. Older standalone GitHub archives supply the CLI alone; use the hosted installer for the connected bundle. `trace update-check` reads the hosted stack manifest and reports only newer versions. Source builds require Go 1.26.0 or newer.

Production builds select the Go 1.27.4 toolchain to include the patched certificate verifier. CI pins this toolchain and runs Govulncheck. The language version remains Go 1.26.0; release builds reject a different toolchain. Existing runtime dependencies are pinned to their reviewed updates in go.mod/go.sum.

Snapshot CI pins GoReleaser 2.20.0. If its binary download fails, CI builds the
same version through the Go module proxy before running the required archive
and installation checks.
Terminal fixtures wait for the child exit after PTY closure while enforcing
the original deadline and checking its exit status and output.
