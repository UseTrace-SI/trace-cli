# Trace

Trace records every turn of your coding agents in the repository they work in, so you can see why any line exists, rewind to any turn, and hand a session from one agent to another.

It is a single local program for macOS and Linux, with a [Windows preview](docs/windows.md) available as a release archive. History stays in a `.trace/` directory that Git ignores; no account is needed.

![trace blame names the agent turn behind each line after an amend, and trace why gives its prompt](docs/images/trace-demo.svg)

Trace combines turn capture and review with [Trace Brain](https://github.com/UseTrace-SI/trace-brain) for memory, [Trace Graph](https://github.com/UseTrace-SI/trace-graph) for code navigation and [Trace Skills](https://github.com/UseTrace-SI/trace-skills) for agents.

> **Project status:** 0.0.3 is the current public version and is early software. Claude Code, Codex, Factory Droid, OpenCode and Antigravity CLI passed live checks with the real agents on Linux; every other integration is a Preview. Windows is a Preview with published archives: its CLI smoke test passes in CI, but live agent capture and the full test suite on Windows are not verified. [Status](docs/status.md) lists what has and has not been verified.

## Contents

[Why Trace](#why-trace) · [Install](#install) · [Quick start](#quick-start) · [Features](#features) · [Supported agents](#supported-agents) · [Privacy and security](#privacy-and-security) · [Troubleshooting](#troubleshooting) · [Documentation](#documentation) · [Contributing](#contributing) · [License](#license)

## Why Trace

- **Line-level why and blame that survive history rewrites.** `trace why file:line` names the agent turn and prompt behind a line. The answer follows the line through amends, rebases, interactive squashes, cherry-picks, `git merge --squash` and formatter runs, and says how confident it is.
- **Rewind and fork per turn.** Every completed turn is a restorable snapshot. Rewind the working tree to any turn (with an undo), or fork a turn into a separate Git worktree.
- **Resume in a different agent.** Continue a Claude Code session in Codex, or the other way round, with a redacted handoff of the goal, the turns so far, the changed files and the open items.
- **Local context for agents over MCP.** A read-only MCP server gives agents the recorded history. Two optional local companions add memory (Trace Brain) and a code map (Trace Graph).
- **Attribution that travels with the code.** Signed Git notes carry each commit's line attribution to every clone and through a hosting service's squash merge. `trace report` shows the AI share by agent, model and path, and `trace policy check` gates pull requests in CI. In a [benchmark](docs/benchmark.md) against Git AI and agentdiff, Trace kept all 16 agent lines and marked none of 11 human lines as AI.
- **Many agents, one history.** 31 agents share one timeline: 5 verified against the real agents and 26 in Preview, plus any Agent Client Protocol agent. [What each one records](docs/agents.md#what-each-integration-records) is listed per agent.
- **Local-first and open source.** No telemetry and no uploads unless you sign in to the optional hosted dashboard. Known secret formats are redacted before text is stored. Apache-2.0.

## Install

macOS or Linux, x86-64 or ARM64, with Git installed:

```sh
curl -fsSL https://usetrace.si/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
trace version
```

The installer verifies SHA-256 checksums and installs `trace`, its alias `trc`, and the companions `trace-brain` and `trace-graph` into `$HOME/.local/bin`, without `sudo` and without editing shell profiles. Pin a version with `sh -s -- --version v0.0.3`, or choose a directory with `--install-dir PATH`.

With Homebrew:

```sh
brew tap UseTrace-SI/tap
brew install trace
```

From source (Go 1.26.0 or newer; builds the CLI only):

```sh
git clone https://github.com/UseTrace-SI/trace-cli.git
cd trace-cli
make build        # writes bin/trace
export PATH="$PWD/bin:$PATH"
```

Do not use `go install ...@latest`: it resolves to an old standalone tag, not the current release.

With Nix, from the clone (flakes enabled; builds the CLI only): `nix build`, then `./result/bin/trace version`.

**Windows (preview):** releases include Windows archives for x64 and ARM64, and the PowerShell installer is hosted at `https://usetrace.si/install.ps1`. Install with `irm https://usetrace.si/install.ps1 | iex`; set `TRACE_VERSION` to pin a release. The CLI passes a smoke test on `windows-latest` in CI, but live agent capture and the full test suite on Windows have not been verified. [Windows](docs/windows.md) has the requirements and known limitations.

**Upgrade** by running the installer again, or `brew upgrade UseTrace-SI/tap/trace`. **Uninstall** with `trace uninstall` in each repository (add `--purge` to delete its history), `trace setup --remove` for user-level hooks, then delete the installed programs. [Install](docs/install.md) covers every option, signature verification with cosign, upgrade and uninstall in detail.

## Quick start

In a Git repository:

```sh
trace init                # start recording Claude Code here (--agent codex for Codex)
# ... work with your agent as usual ...
trace log                 # one numbered step per completed turn
trace show 1              # the prompt, response, tools and diff of step 1
trace why main.go:12      # which turn wrote this line, and why
```

```text
$ trace why main.go:12
Step 1: claude-code — Add a greeting function
```

`trace init` creates `.trace/`, installs the agent's hooks, registers the MCP server in `.mcp.json`, merges two Git hooks and starts a local daemon. To record every repository without initializing each one, run `trace setup` once instead. The [quickstart](docs/quickstart.md) continues with rewind, fork and resume.

## Features

### Capture and inspect

Agent hooks report each prompt, tool call and response to a local daemon, which stores a compressed snapshot (a keyframe) per completed turn. Hooks hand over one line and return immediately, so they do not slow the agent down.

```sh
trace search "retry|backoff" --edited-path 'internal/**'
```

`trace messages --step N` prints a turn's conversation, `trace diff A B` compares two steps, and `trace status` shows the daemon and store. See [how it works](docs/how-it-works.md) and the [CLI reference](docs/cli.md).

### Explain any line

```sh
trace blame main.go
```

```text
    5 claude-code #1     51387bc2* exact      | func greet(name string) string {
```

Each line shows its origin (an agent and step, `human` or `baseline`), the commit, and a confidence: `exact`, `normalized` after reformatting, `inferred` or `uncertain`. `*` marks a commit that was rewritten. Unmatched lines are reported as uncertain and never inherit an agent. See [attribution and its limits](docs/attribution-limits.md).

### Share attribution with your team

`.trace/` stays on your machine; commit notes carry the attribution, never prompt text, next to each commit:

```sh
trace notes setup               # a plain git fetch brings in teammates' notes
trace config set notes on       # write a signed note for every commit
trace keys export >> .trace-keys   # commit this so others trust your notes
trace notes push
trace report --rev origin/main..HEAD
trace policy check --rev origin/main..HEAD   # rules in a committed .trace-policy
```

A teammate's clone answers `trace why` and `trace blame` from the notes, without `.trace/`. `trace notes carry` keeps attribution through a squash or rebase merge made by a hosting service, and the [`actions/pull-request`](actions/pull-request/README.md) GitHub Action comments the report on each pull request and runs the policy check. See [commit notes](docs/cli.md#commit-notes), [AI-share report](docs/cli.md#ai-share-report) and [policy check](docs/cli.md#policy-check).

The **0.0.4 source preview** can [generate a GitHub workflow for squash
merges](actions/notes-carry/README.md). Review the public keys, configure
the signing key and publish the source notes before merging. A teammate
can then fetch the new note and see the original turn on the squash
commit. Carried matches are labeled inferred.

### Rewind and fork

```sh
trace rewind 3 --dry-run   # preview
trace rewind 3             # restore; prints the undo command
trace rewind --undo        # put back what the rewind changed
trace fork 3 --no-launch   # a new Git worktree at step 3
```

A rewind saves a safety step first and changes working files only; your branch, commits and index stay in place. See the [safe restore workflow](docs/cli.md#safe-restore-workflow).

### Find the turn behind a line

In the **0.0.4 source preview**, open a line in the local dashboard.
Run this from a repository with saved Trace turns, using your own file
and line number.

```sh
trace dashboard --line src/parser.go:42 --port 0
```

Select a line to see the recorded request, agent and strength of the
match. Open the step to read its handoff. **Preview revert** shows what
removing that step's edit to the whole file would change, including
conflicts with later edits. The browser leaves your files alone.

For a teammate's [shared notes](#share-attribution-with-your-team), use
`trace dashboard --review` to inspect committed lines and signatures
without opening your own sessions. A connected local inspector can
search the whole redacted file in either view and jump to a matching
line. See [line history](docs/cli.md#line-history).

In VS Code, the optional [Trace Line History extension](editors/vscode/README.md)
opens the same evidence beside your code. Build it from source and choose
**Trace: Inspect Working Line** on a saved line. Use **Trace: Review Committed
Line** for a teammate's signed notes. Both views are read-only.

### Resume and hand off between agents

In the **0.0.4 source preview**, catch up before switching agents. The local
dashboard lets you filter turns, inspect work in progress and preview the
exact brief you can copy. The MCP tool `get_brief` gives an agent the same
context. Neither closes an active turn or rewrites the checkout.
You can inspect recordings made with 0.0.3 without upgrading their
database. A passing check from 0.0.3 lacks a record of its input files
and appears as unverifiable in the brief.

```sh
trace brief
trace brief --path src/parser.go --json
trace dashboard --port 0
```

See [read a handoff](docs/cli.md#read-a-handoff) for selectors and privacy.
To **restore files and start Codex** at a particular step, use

```sh
trace resume 7 --agent codex
```

Trace rewinds to the step (or forks with `--fork`), writes the handoff to `.trace/context.md` and starts the target agent with it. Agents that can be started are `claude-code`, `codex`, `cursor` and `agy`; `--no-launch` prints the handoff for any other. See [cross-agent resume](docs/cli.md#cross-agent-resume).

### Independent review

```sh
trace review --agents claude-code,codex --judge claude-code
```

Sandboxed headless reviewers (any adapter with a headless launch path, or an explicitly configured OpenAI-compatible local endpoint) read a redacted diff, optionally with the recorded intent behind each hunk, and a judge merges their findings. Output as text, Markdown or SARIF. This is a Preview: live provider reviews are not yet verified. See [independent review](docs/review.md).

### Sync and share

Optional. `trace login` and `trace enable` connect this computer to your private hosted dashboard; `trace connect --preview` shows what would be uploaded first. Without an account, `trace export` writes pull request provenance, per-session Markdown, [Agent Trace](https://agent-trace.dev) records or a portable history bundle.

```sh
trace export --format pr-markdown --rev 'origin/main...HEAD'
```

See [sync](docs/sync.md) and [pull request provenance](docs/cli.md#pull-request-provenance).

### Companions and MCP

```sh
trace context --path main.go "authentication"
```

`trace mcp` serves read-only tools, such as `search`, `search_history`, `why_line`, `get_context` and `trail_show`, to any MCP client. With Trace Brain and Trace Graph installed, context and search also include recalled memories and code relationships. See [MCP server](docs/mcp.md) and [companions](docs/companions.md).

### The TUI

```sh
trace tui
```

A terminal view of the timeline, diffs, line lookups, Brain, Graph, sync and statistics, with a `/command` bar. Bare `trace` opens it in an interactive terminal. The [terminal UI](docs/tui.md) previews local history and asks for `y` before a manual push or turning on automatic uploads for a project.

## Supported agents

**Verified** integrations passed live capture with the real agent, and a receipt of the latest run is recorded ([which versions](docs/agents.md#live-checks)):

| Integration | Verified coverage | Not yet verified |
| --- | --- | --- |
| Claude Code | Real Linux capture, file edit, completed turn and keyframe | Interruption and resume with the real agent; a repeat of the earlier macOS run, which has no kept receipt |
| Factory Droid | Real Linux capture with `droid exec`, file edit, completed turn and keyframe | Any live run on macOS; interruption, resume and subagents; project and user-wide hooks together |
| OpenCode | Real Linux capture of OpenCode 2.x with `opencode run` through the per-repository database reader (`trace init --agent opencode`), file edit, completed turn and keyframe | Any live run on macOS; interruption and resume; the user-wide observer plugin (`trace setup --agent opencode`), which records the prompt but does not close the turn |
| Antigravity CLI | Real Linux capture in an interactive session, file edit, completed turn and keyframe | Any live run on macOS; interruption and resume; print mode (`agy -p`), which exits before the hooks that end a turn |
| Codex | Real Linux rollout capture, file edit, completed turn and keyframe | Interruption and resume on Linux; a separate acceptance run in trusted-hook mode; a repeat of the earlier macOS run, which has no kept receipt |

**Preview** integrations are implemented and covered by offline tests, but not verified against the live agent in this release; expect gaps.

| Kind | Agents (name) |
| --- | --- |
| Hooks, plugins or extensions, per repository or user-wide | Cursor Agent (`cursor`), Windsurf Cascade (`windsurf`), Copilot CLI (`copilot`), Qwen Code (`qwen`), Amp (`amp`), Pi (`pi`), Oh My Pi (`omp`), Kilo (`kilo`), OpenClaude (`openclaude`), Kiro (`kiro`), OpenHands CLI (`openhands`), Cline CLI (`cline`) |
| User-wide only | Kimi Code CLI (`kimi`), Auggie (`auggie`), Poolside (`poolside`), Hermes (`hermes`), Zoo Code (`zoo`) |
| Per repository only | Grok Build (`grok`), Goose (`goose`) |
| SDK and scripting bridges | LangGraph (`langgraph`), CrewAI (`crewai`), Aider (`aider`), Codebuff (`codebuff`) |
| Headless launchers (`trace run`) | Continue (`continue`), Mistral Vibe (`vibe`), Crush (`crush`), Aider (`aider`) |
| Editors speaking the Agent Client Protocol | Any ACP agent through `trace acp -- <agent>`, for example in Zed or a JetBrains IDE |

How to enable one depends on its row: `trace init --agent NAME` records one repository and `trace setup --agent NAME` records every repository. User-wide-only agents accept only `trace setup`; per-repository-only agents and the SDK and scripting bridges accept only `trace init`; headless launchers are started with `trace run NAME` and take no `--agent` setup, except Aider, which also has a bridge. `trace agents` lists the user-level integrations with their detected and configured state. [Agent integrations](docs/agents.md) has the setup and known limits of each one.

## Privacy and security

- History lives in `.trace/` inside the repository and is excluded from Git. The daemon listens only on a Unix socket with mode `0600` (on Windows, file access is not restricted or checked by Trace; see [Windows](docs/windows.md#known-limitations)).
- Trace masks known API keys, tokens, private keys, credentialed URLs and text wrapped in `<private>` tags before storing prompts and responses. The next preview compiles each credential rule on its first possible match to reduce hook startup work. Review your history before sharing it. Unrecognized secrets can remain.
- Credential files such as `.env*`, key files and cloud credentials are never read. A `.traceignore` file excludes more paths.
- No telemetry. On its own, Trace uses the network only to check for a new release: at most once a day, when you run a command in a terminal, it fetches `https://usetrace.si/stack.json`, sending no identifiers. The automatic check never runs in CI or for `--json` output, and `TRACE_NO_UPDATE_CHECK=1` turns it off. Otherwise it uses the network only for `trace update-check`, the sign-in, sync and hosted commands you run, and the ones that share notes through your Git remote.
- `trace init` writes `.mcp.json` and, for Claude Code, `.claude/settings.local.json` into the repository. They contain paths of your machine; decide whether to commit them.

Read [privacy](docs/privacy.md) for the details. Report vulnerabilities as described in [SECURITY.md](SECURITY.md).

## Troubleshooting

```sh
trace status    # is the daemon running, what was recorded last
trace doctor    # checks the setup and prints the fix for each failed check
```

In the next preview, a session-start hook can restart the recorder after a
crash leaves a stale spool marker. During restart, `trace init` waits for
the recorder to accept events. If `trace status` still reports that the
recorder is down, run `trace daemon start` from the initialized repository.
Keep `.trace/` intact so the recorder can process pending events.

Common causes of missing history are an agent whose hooks still need to be trusted or reloaded, and a repository recorded through user-level hooks that was never initialized with `trace init` (line attribution then cannot follow Git rewrites). [Troubleshooting](docs/troubleshooting.md) lists error messages and fixes.

## Documentation

| Guide | Covers |
| --- | --- |
| [Quickstart](docs/quickstart.md) | Record, inspect, rewind, fork and resume |
| [Install](docs/install.md) | Every install method, signature verification, shell completion, upgrade, uninstall |
| [Windows](docs/windows.md) | The Windows preview: what is verified, how to build, known limitations |
| [CLI reference](docs/cli.md) | All commands, exports, commit trailers, environment variables |
| [Agent integrations](docs/agents.md) | Setup and limits of every agent |
| [Status](docs/status.md) | What is verified, Preview or Experimental |
| [Benchmark](docs/benchmark.md) | Line attribution compared with Git AI and agentdiff, with the scripts to rerun it |
| [Attribution and its limits](docs/attribution-limits.md) | How `why` and `blame` work and where they stop |
| [How it works](docs/how-it-works.md) | Daemon, keyframes, storage and restore |
| [Independent review](docs/review.md) | Multi-agent review, judge, SARIF, GitHub pull requests |
| [Companions](docs/companions.md) and [MCP server](docs/mcp.md) | Trace Brain, Trace Graph and the MCP tools |
| [Terminal UI](docs/tui.md) | Keys and slash commands |
| [Sync](docs/sync.md) | Hosted dashboard, encryption modes, recovery |
| [Sharing evidence](docs/evidence.md) | Findings, checks and decisions for the team, without the conversations (next release) |
| [Privacy](docs/privacy.md) | Redaction, exclusions, what leaves the machine |
| [Editors](docs/editors.md) | Ask about the line under the cursor in VS Code, Cursor and Zed |
| [ACP](docs/acp.md) | Recording agents in Zed and JetBrains IDEs |
| [Plugins](docs/plugins.md) | Signed plugin bundles and `trace-<name>` programs |
| [Remote jobs](docs/cloud-run.md) | The experimental `trace cloud-run` |
| [Troubleshooting](docs/troubleshooting.md) | Diagnostics and error messages |
| [Adding an agent](docs/adding-an-agent.md), [release setup](docs/release.md) | For contributors and maintainers |

[CHANGELOG.md](CHANGELOG.md) lists what each version contains.

## Contributing

Bug reports and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) explains how to build, test and submit a change; `make lint test` must pass.

## License

Trace is licensed under [Apache 2.0](LICENSE).
