# Verification status

This page states what has been verified, and how. Rows marked
*(after 0.0.1)* are part of 0.0.2 or later, and rows marked *(after 0.0.3)*
are not released yet; see the [changelog](../CHANGELOG.md). It separates checks run against real agents
from automated offline checks, so you can judge how much to rely on each part.

## Labels

| Label | Meaning |
| --- | --- |
| Verified | Checked against the real agent or service named in the row |
| Preview | Implemented and covered by offline automated tests only. Behavior against the live agent or service has not been verified |
| Experimental | Present in the CLI, but not verified end to end, or opt-in with a design that may still change |
| Not yet verified | A specific case inside an otherwise checked feature that no test or live run has covered |

## Recorder recovery

The offline startup regression holds the recorder lock with a leftover
spool marker. It checks that the recorder reports down both before and
after writing its PID, then reports ready when the spool reader starts.
The repository lock alone cannot establish readiness. The regression
and daemon tests passed under race detection on Linux x86-64.

## Hook timing

The unreleased CLI defers compilation of credential rules and command
validators. The redaction tests exercise every registered rule. In a paired
Linux x86-64 check on 26 December 2026, 60 Antigravity CLI hook invocations
per binary returned the expected JSON. Median child CPU fell from 16.25 to
6.81 ms. Elapsed p95 was 297.63 ms on that loaded shared host, above the
20 ms target. This paired diagnostic does not qualify a release.

`make perf` uses the median of three elapsed p95 measurements per hook.
The session-start fixture waits for the daemon's initial refresh, then
supplies exactly 6,144 bytes. A boundary test checks that one more byte
suppresses the entire brief.
Child CPU is a diagnostic for separating process work from wait time.
The elapsed measurements determine whether the Linux performance gate passes.
After the builds and tests finished, a separate local `make perf` run
passed. Results were 16.66 ms for Antigravity CLI invocation, 17.69 ms
for Cursor global reads and 18.25 / 17.07 ms for Antigravity CLI and
Claude Code session starts with a brief. Three of the twelve individual
p95 samples reached 20 ms or more. On a separate run of the hook checks
against the packaged Linux x86-64 executable, Claude Code session start
with the brief reached 22.99 ms and missed the target. All 1,500 packaged
hook responses matched the expected output. Timing remains a release risk.

After the recorder recovery fix on 26 December, the Linux x86-64 source
and package checks each returned the expected output for 1,500 calls.
All four elapsed timing checks missed the 20 ms target on both builds.
The table shows the median of three p95 measurements in milliseconds.

| Hook | Source | Package |
| --- | ---: | ---: |
| Antigravity CLI invocation | 38.22 | 30.40 |
| Cursor global read | 35.26 | 35.53 |
| Antigravity CLI session start with brief | 36.02 | 33.14 |
| Claude Code session start with brief | 41.73 | 35.05 |

Mean child CPU ranged from 6.67 to 7.07 ms per call. The shared host
was busy throughout both runs. Repeat on a dedicated runner before
qualifying a release. The source keyframe, rewind, log and line attribution
benchmarks and both idle recorder memory checks passed.

## Platforms

| Platform | Status |
| --- | --- |
| macOS, Intel and Apple silicon | Supported. CI runs on `macos-latest`. Claude Code and Codex were run live on macOS before receipts were kept, so no current live check is recorded for macOS |
| Linux, x86-64 and ARM64 | Supported. CI runs on `ubuntu-latest`; live agent verification was done on Linux (see the runs below) |
| Windows, x64 and ARM64 | Preview. Windows archives are published for 0.0.2. The `windows` CI job passed on the 0.0.2 source (`234cb99`): it builds and vets for Windows, runs the Windows-compatible package tests and a CLI smoke test on `windows-latest`. The full `go test ./...` suite has not run on Windows (`windows-full` was skipped; it is manual and now also nightly), and live agent capture on Windows has not been verified. See [Windows](windows.md) |

## Agent integrations

| Integration | Verified coverage | Not yet verified |
| --- | --- | --- |
| Claude Code | Real Linux capture, file edit, completed turn and keyframe | A repeat of the earlier macOS run, which has no kept receipt; interruption and resume with the real agent |
| Factory Droid | Real Linux capture with `droid exec` (Droid 1.29.0, two self-hosted models), file edit, completed turn and keyframe | Any live run on macOS; interruption, resume and subagents; project and user-wide hooks together |
| OpenCode | Real Linux capture of OpenCode 2.4.5 through the per-repository database reader, file edit, completed turn and keyframe | Any live run on macOS; interruption and resume; the user-wide observer plugin |
| Antigravity CLI | Real Linux capture of 1.5.26 in an interactive session, file edit, completed turn and keyframe | Any live run on macOS; interruption and resume; print mode (`agy -p`) |
| Codex | Real Linux rollout capture: file edit, completed turn and keyframe with codex-cli 0.178.0. A run with 0.174.0 failed on 0.0.2 and led to a parser fix. Before receipts were kept, a macOS run also covered active-turn interruption, a daemon crash and restart, resume in the same thread and exact file restoration | A repeat of the macOS run; interruption and resume on Linux; a separate acceptance run in trusted-hook mode; the published 0.0.3 build, since the last run used a build from the day before |
| All other adapters, SDK bridges, headless launchers and the ACP proxy | Preview | The same live lifecycle and delivery checks, required before an integration is labeled Verified |

[Agent integrations](agents.md) lists every adapter with its setup, known
limits and [latest live check](agents.md#live-checks), and
[`capabilities.json`](capabilities.json) has the same facts for programs. A failed provider turn does not certify an integration. Before a status
in this table changes, successful, interrupted, resumed and parallel-worktree
sessions are repeated on macOS and Linux.

Codex regression coverage reopens the engine and the persisted rollout cursor
between an interrupted and a resumed turn.

### Live acceptance runner

The isolated capture acceptance runner drives a real installed agent against a
disposable repository:

```sh
python3 scripts/live_acceptance.py --agent claude-code \
  --trace /absolute/path/to/trace --receipt /private/path/claude.json
```

Use `--agent codex`, `factory`, `opencode` or `agy` for the other runnable
agents, `--model` to choose a Droid, OpenCode or agy model (for example a
self-hosted one), and `--timeout` to allow slower models. Droid runs with
`--auto low` and OpenCode with `--auto`. agy runs interactively in a
pseudo-terminal with `--mode auto`: the runner declines every command prompt,
never answers a folder-trust prompt and quits with `/exit` once the turn is
recorded. The runner uses existing provider
authentication without changing global hook configuration or bypassing hook
trust, so it consumes provider usage. It checks that the agent exited
successfully, that the expected file bytes were written, and that a completed
turn and a keyframe were recorded. The receipt records versions and capture
assertions, never prompts or responses. `scripts/record_acceptance.py RECEIPT`
adds its result, passed or failed, to the capability manifest, which decides
whether an integration is called Verified; the receipt itself stays private. For Codex it uses normal rollout
persistence and waits for Trace's initial adapter baseline before starting a
turn; `--ephemeral` sessions omit the rollout file and are outside this capture
mode.

### Live runs on 8 December 2026 (Linux)

All five runs passed with the same Trace build: Claude Code 2.1.339, Factory
Droid 1.29.0 with two self-hosted models, OpenCode 2.4.5 with a self-hosted
model, and Antigravity CLI 1.5.26. Two adapter changes came out of them:

- **OpenCode 2.x** renamed its tables (`session_v2`, `session_message`,
  `session_part`). The per-repository reader now reads both layouts. The
  user-wide observer plugin still records the prompt without closing the turn
  in `opencode run` and stays unverified.
- **Antigravity CLI 1.5** names its file tools `write_file` and `edit_file` and
  passes `Path`; the hooks match these now. `agy -p` exits before its final
  `PostInvocation` and `Stop` hooks, so the runner drives an interactive
  session, trusting only its fixture through session-only `--settings`.

### Live runs on 14 December 2026 (Linux)

With one unreleased build, `scripts/live_acceptance.py` passed for Claude Code
2.1.346 and codex-cli 0.174.0. `scripts/live_features.py` then ran three
headless Claude Code 2.1.346 sessions in a disposable repository:

1. The first session's edit was recorded with its model and intent. Committing
   it wrote a note naming the agent and model and holding no prompt text, and
   `why` attributed the line.
2. A second session, told not to use tools, named the edited file from its
   session context alone.
3. The control, a third session with the brief turned off, could not.

The session brief for Codex was not run live: Codex reads hooks only from
user-level configuration that must be reviewed in Codex, which a disposable
fixture does not change.

### Payload contract checks

Payload contracts were compared with the vendors' public documentation. This is
not live verification, and an adapter does not become Verified by it.

| Agent | Source | Result |
| --- | --- | --- |
| Claude Code | code.claude.com/docs/en/hooks, 2026-12-22 | Event names and fields match, including `duration_ms`, `PostToolUseFailure`, the subagent events and `Interrupt` (2.1.335 or newer). The transcript is not a documented format; its reader was checked against real files of 2.1.330 to 2.1.355 |
| Codex | learn.chatgpt.com/docs/hooks, 2026-12-22 | Event names and fields match, including `turn_id` and the patch in `tool_input.command`. The session file is not a documented format; its reader was checked against real files of 0.174.0 to 0.179.0 |
| Cursor | docs.grok.com/build/agents-window/hooks (cursor.com/docs/agent/hooks leads there), 2026-12-23 | Event names, payload fields, `version: 1` configuration and read/prompt permission replies match. The terminal UI has other event names and a separate configuration, which Trace does not install |
| Copilot CLI | docs.github.com hooks configuration reference, 2026-11-25 | Event names, camelCase payloads and the `.github/hooks` and `$COPILOT_HOME/hooks` locations match. Copilot also runs hooks from a repository's `.claude/settings*.json` |
| OpenCode, Cline | Public documentation of 2026-11-25 | It no longer describes the plugin hook names or file-based hook payloads these adapters use, so they could not be checked |

## Features

| Feature | Status | Basis |
| --- | --- | --- |
| *(unreleased, next 0.0.4)* Concurrent evidence pushes | Covered by offline tests | Two local Git clones push findings simultaneously. Check both clones receive all eight findings and a refused push leaves no unsent statements in the shared notes. |
| *(unreleased, next 0.0.4)* Read-only handoffs from 0.0.3 | Linux, released CLI with simulated hooks | Read a saved turn, search its lines and preview a revert without migrating the recording. Tests keep older passes unverifiable when their input files were never recorded. |
| *(unreleased, next 0.0.4)* `brief`, `get_brief` and the local handoff dashboard | Verified terminal summaries after real Claude Code and Codex edits on Linux | Offline comparisons covered terminal and MCP selectors, the dashboard in headless Chrome, interruption, unfinished requests, check freshness, exclusions and preservation of the checkout and prepared context. Resuming the work in another live agent remains unverified. |
| *(unreleased, next 0.0.4)* File search in the local dashboard API | Local Linux dashboard tests | Searches visible text across 100-line page boundaries. Tested a multi-line private block, stale working files, changed exclusions and searches against a pinned shared commit. |
| *(unreleased, next 0.0.4)* [Line history](cli.md#line-history) and shared attribution | Verified on Linux with Claude Code 2.1.358 and Codex 0.180.0 on a synthetic file | Each agent made one edit followed by a separate manual edit. Checked attribution, handoff, preview, formatting and signed notes in a fresh clone. A separate GitHub squash used simulated hooks, temporary branches and local note transport. That test did not publish shared notes. Headless browser and CLI tests also covered stale and conflicting edits, apply, undo and invalid signatures. |
| *(unreleased)* [VS Code line inspector](../editors/vscode/README.md) | Verified in VS Code 1.151.1 on Linux with simulated hooks | Real extension host and CLI on disposable checkouts. Checked working and shared commands, unsaved edits, clean and blocked previews, handoff, unknown attribution, refresh and close. Desktop testing on other operating systems is pending. |
| Capture of agent turns | Verified live with Claude Code (macOS and Linux), Factory Droid, OpenCode and Antigravity CLI (Linux), within the coverage above; Preview for every other agent | Live acceptance runs, plus unit, golden and end-to-end tests on Linux and macOS CI |
| Inspection (`log`, `show`, `diff`, `search`, `messages`, `status`, `doctor`) | Covered by offline tests | Unit, golden and end-to-end tests on Linux and macOS CI |
| *(after 0.0.1)* Unified search (`trace search --source`, `--compact`, JSON schema; MCP `search`) | Covered by offline tests | Unit tests with stub Brain and Graph binaries; the real companion binaries run in `make test-companions` when the sibling repositories are checked out |
| `why` and `blame` across Git rewrites and formatting | Covered by offline tests | Amend, rebase with squash, fixup and reordering, cherry-pick, `git merge --squash`, formatter runs, and recovery by bundle import into a fresh clone |
| *(after 0.0.1)* Backfill from other agents' chat stores (`trace import --from aider\|continue`) | Covered by offline tests | Aider fixtures are produced by the writer code of Aider's `aider/io.py` and prompt_toolkit's `FileHistory`, reproduced in the test data, including multi-line and empty inputs, fenced code in replies and Aider's own messages; Continue fixtures follow the `Session` and `ChatHistoryItem` types of Continue's `core/index.d.ts` and the session list its `core/util/history.ts` writes; a test confirms that a global store's sessions of other workspaces are not imported. Malformed and partial histories are covered. Not verified against files written by installed versions of either tool |
| *(after 0.0.1)* Commit notes (`trace notes write\|show\|fetch\|push\|setup\|verify`, `trace keys export`, `trace config set notes`) and the per-turn model | Covered by offline tests; a note and the model verified live with Claude Code 2.1.346 | Notes for commit, existing-note, forced, dry-run and human-only commits, the absence of prompts and excluded paths in a note, config undo, and the store migration; the per-turn model was checked against a real Claude Code transcript and Codex fixtures. Reading notes in `why` and `blame`, including a clone without `.trace/`, `notes fetch`, `push` and `setup`, and signing (two installs, an untrusted key, a `.trace-keys` entry and a forged note) are covered by offline tests against a local bare remote |
| *(after 0.0.1)* Durable operation log (`trace op log\|show\|restore`, `trace undo`) | Covered by offline tests | Append-only local `oplog` table with retention; every reversible covered command has an inverse test, and irreversible commands are documented |
| *(after 0.0.1)* `report` (AI share by agent, model and path; durability; acceptance) | Covered by offline tests | Unit tests with backdated commits for durability and recorded edits for acceptance, a CLI test, and a run on the notes smoke repositories (notes-only and recorded clones) |
| *(after 0.0.1)* `policy check` (`.trace-policy` rules, exit 2, SARIF) | Covered by offline tests | Rule parsing, glob matching, every rule against a Git repository with signed and unsigned notes and review trailers, and a CLI test that the base commit's policy and trusted keys are used |
| *(unreleased, next 0.0.4)* `verify`, `trail gate --strict`, `require-check` and turn references | Covered by offline tests; not yet run on GitHub | A pull request with lines from two agents and a person, whose required test passed only on the previous commit: stale, failed, passed on a rerun, and stale again after a push; missing, skipped, cancelled and unreadable results; modified working trees including a local untracked .mcp.json diagnostic; approvals that are old, dismissed or from someone without a role; the action's script against a `file://` remote with a stand-in `gh`. The turn ID is checked through amend, rebase, squash, cherry-pick, merge and rename, and in a fresh clone after a squash merge |
| *(unreleased, next 0.0.4)* Tests of the changed code (`verify`, `trail eval --report`, `require-relevant-tests`, callers and tests in `revert`) | Covered by offline tests; run by hand with the real Trace Graph; not yet run on GitHub | Reports written by the real runners: `go test -json` and gotestsum, go-junit-report 2.1.0, pytest (both JUnit families), Jest, jest-junit, Vitest (JSON and JUnit), Node and Mocha, with failures, skipped tests, builds that fail and files that do not load. A real answer of Trace Graph for Go, Python and TypeScript. A change whose test passed on the commit before while an unrelated one passed on it, then failed, was skipped and passed; reports of a merge, of other commits, of two systems that disagree, damaged and missing ones; the action's script with saved reports. A fuzz test reads damaged reports. An offline regression covers a Go test with no known package and an unrelated unnamed JUnit suite |
| *(unreleased, next 0.0.4)* `explain`, its MCP tool `explain_line`, `/explain` and the [editor tasks](editors.md) | Covered by offline tests; run by hand with the real Trace Graph. Fetching from GitHub itself and the tasks inside VS Code, Cursor and Zed have not been run | Two developers with a shared Git remote: a recorded line, the same line in a clone with and without notes, uncommitted, renamed, a person's and disputed lines, with private text planted in prompts, replies, commands and findings; every form of a GitHub address, including branches with slashes, diffs, pull requests and copies of the repository; whether `git revert` would work, compared with Git; an index, results or a Trace Graph that cannot be read; the dashboard address, named only for an uploaded turn; the commands of the editor page with the variables filled in. The dashboard's page for one turn is in trace-platform and not deployed yet: until then the address opens the project |
| *(unreleased, next 0.0.4)* [`evidence`](evidence.md), `no-share`, `trail finding reopen` and the reason and commit of a closed finding | Covered by offline tests and a run by hand with the real binary and a bare Git repository as the server; not yet run against GitHub | Two and three clones with their own keys: findings and test states arrive, sharing twice adds nothing, how `--without-text` and `--again` affect new, reused and forwarded signatures, pushes at the same moment, a failed push, an answer from a computer that was offline, amended and rebased commits, private text planted in prompts, replies, commands, test output and trail titles, `no-share` rules that a change adds or drops, keys taken off the list, damaged, forged, expired and newer statements, taking back, a history bundle, and 24 random histories of three computers whose statements arrive in any order and must lead to one state |
| *(unreleased, next 0.0.4)* Cost of a range from linked turns | Covered by offline tests | A ledger with a linked, an unrelated, an unpriced, an older and a later turn; a turn in two commits; turns from another machine; lines without a turn |
| *(unreleased, next 0.0.4)* `revert` | Covered by offline tests | Preview preserves recorded object counts and timestamps. Applying the plan reproduces its patch and keeps later edits. Checked staged and untracked files, file hashes, permissions, index and HEAD, overlaps, repeated lines, created, deleted, renamed, moved and binary files, incomplete captures, removed contents, stale previews, rewritten Git history, a failed write and 4,000 random edits with a known answer. |
| *(unreleased, next 0.0.4)* Capture when things go wrong, and handoff between agents | Covered by offline tests with imitated agents; not yet run with live ones | `TestHandoffMatrix`: Claude Code, Codex and Cursor in all nine combinations, 20 random histories each in every test run (`TRACE_MATRIX_RUNS` and `TRACE_MATRIX_SEED` choose others). The agents are imitated from their documented hooks and real session files; Trace's reader, engine, watcher logic, Git and `trace resume` are the real ones. 29 kinds of trouble: lost and repeated hooks, a cancelled turn, a killed agent, a session file cut off in the middle of a line, Trace stopped or restarted at any moment or behind with its work, subagents, two agents at once, a person saving, staging, stashing or committing during a turn, a held index lock, renames, deletions, files that are too large or unreadable for a while, and a watcher that misses changes. Each run checks the author and evidence of every line, the turns and tokens, the file hashes of each step, that a preview changes nothing, that staged and untracked work survives, and what the handoff says |
| *(unreleased, next 0.0.4)* `resume --preview`, `--fork` and resume over later work | Covered by offline tests; not yet run with a live agent | A prompt after an interruption, repeated events, a session ended mid-turn, and a session continued with staged, unstaged and untracked files |
| *(unreleased, next 0.0.4)* Terminal UI: safe commands, selection, control sequences in recorded text | Covered by offline tests; not yet used on macOS or Windows | Local preview and confirmation for history pushes and enabling automatic uploads, including stale destination rejection. Incomplete search results with and without usable matches. A rewind during which other commands, `Esc` and quitting are tried; previews and results that arrive late; steps outside of the loaded list; escape sequences, emoji, tabs and very long lines in prompts, diffs and output, at many window sizes |
| *(after 0.0.1)* `actions/pull-request` GitHub Action (report comment, policy check, SARIF) | Covered by offline tests; not yet verified on GitHub | The action's script ran against a shallow `file://` clone with a stand-in `gh`: comment creation and update, approval through reviews, `fail-on-policy`, and a base without a policy. The sibling `actions/notes-carry` script (`carry.sh`) was run for real on 21 December 2026 against UseTrace-SI/trace-demo (PR #1, squash-merged by GitHub); see the row below |
| *(after 0.0.1)* Session brief (`trace config set session-brief`) | Verified live with Claude Code 2.1.346 on Linux; Codex covered by offline tests; Antigravity CLI (agy) receives the brief as an `injectSteps` system message on SessionStart, covered by offline tests and `make perf` | The brief from a store with turns, todos, findings, secrets and credential paths; the `SessionStart` replies for Claude Code, Codex and Antigravity CLI as their hook documentation describes them; a real-binary run where the daemon refreshes the brief after a turn, Trace Brain supplies a recorded decision and each agent's hook returns it; and the brief in `make perf`. Cursor is not supported |
| *(after 0.0.1)* Turn intent (`intent` in `log`, `turns`, `why`, `blame`, `search`, MCP, Markdown export; `trace config set notes-intent`) | Covered by offline tests | The intent rule over prompts with paragraphs, file names, control characters and long text; each view from one recorded turn, including a search result whose prompt is cut short; intents written to notes only when enabled, redacted, read back from an untrusted note as one bounded line, and kept by `notes carry` |
| *(after 0.0.1)* `import --from agent-trace` | Covered by offline tests; not yet verified against another tool's output | JSON Lines, single and array input; version, VCS and revision checks with reasons; range-level contributor overrides; mixed and unknown ranges; credential and unportable paths; replacement on re-import; `blame` and `why` with and without `--with-imported`. The fixtures follow the 0.1.0 specification; no other tool's real records were available |
| `why` and `blame` after a hosting service rewrites a merge | Verified live on GitHub on 21 December 2026 (UseTrace-SI/trace-demo, PR #1): agent turn recorded, notes signed and pushed before merge, PR squash-merged by GitHub, `actions/notes-carry/carry.sh` run against the real push range, and a fresh clone's `trace blame` attributes both squash-merged lines to `ai` with signature `valid` and `carried_from` the PR head | With pushed notes, `trace notes carry` and the `actions/notes-carry` Action give squash and rebase merge commits `inferred` notes; tests reproduce the merges with Git. Without notes, such merges and commits made without Trace's Git hooks are explained only from recorded edits, identical patches and distinctive content |
| `rewind`, `rewind --undo`, `fork` | Covered by offline tests | Unit and end-to-end tests |
| *(unreleased, next 0.0.4)* `notes github` and automated squash attribution | GitHub squash replayed locally on Linux | The action used the GitHub push metadata and live API on a synthetic squash. A new clone verified an AI line and a human line with the disposable public key. Four lines stayed unknown. A retry left the notes unchanged. The hosted job could not start. Strict signing was tested offline. |
| `resume` into another agent | Preview | Launch commands are tested with stub programs, and the handoff's content by the matrix above; a handoff into a live agent is not part of the live checks above |
| `review` | Preview | Offline subprocess regression tests pass. *After 0.0.1:* the tests also cover the reviewer registry over adapters with headless launch paths, the strict structured-answer check, and the OpenAI-compatible endpoint against a local `httptest` server (success, malformed answer and timeout, with no endpoint by default), hierarchical `--rules` sources read from the base commit, the `--fail-on` severity gate and its exit status through `trail review`. Reviews run by live providers have not been verified |
| *(after 0.0.1)* Trails (`trail create`, `list`, `show`, `update`, `close`, `extend`, `review`, `findings`, `finding resolve\|dismiss\|address\|resolve-github`, `findings github`, `eval`, `evals`, `gate`, `stats`, `stack`) | Covered by offline tests | Unit tests, with review subprocess stubs for `trail review` and a stubbed `gh` for GitHub thread mapping/resolution and the read-only stack view; evals run local commands and gate on the recorded head, stats groups stored finding attribution, and trail metadata, findings and eval evidence appear in text, Markdown, SARIF and JSON reports and in Markdown session exports, but are not synced yet. The stack view was not verified against a live GitHub pull request |
| *(after 0.0.3)* `session list\|info\|current\|tokens\|stop\|attach`, `checkpoint`, `auth`, `recap`, `doctor bundle\|logs`, `trail ready\|reopen\|resume`, `labs` | Covered by offline tests | CLI tests against recorded sessions. Attaching a real session end to end has not been verified. `session current` recognizes the calling session from the variables Claude Code and Codex set, tested with a set variable |
| `acp` | Preview | Offline protocol tests; see [ACP](acp.md) |
| Brain and Graph companions, `context`, MCP tools | Covered by offline tests | `make test-companions` builds and runs the three real binaries when the sibling repositories are checked out; CI repeats the Go companion regressions 100 times |
| Learned (embedding) memory retrieval | Not yet verified with an installed local model | Offline tests only |
| Personal sync client (`login`, `connect`, `sync`) | Covered by client tests | `make test-sync`; the hosted service is a separate private project with its own release checks |
| Signed plugin bundles (`plugin`) | Covered by offline tests | See [plugins](plugins.md) |
| `cloud-run` | Experimental | Running a job on the remote executor has not been verified end to end; see [cloud-run](cloud-run.md) |
| `git-native`, `shadow` | Experimental | Opt-in commands; see the [CLI reference](cli.md#experimental-commands) |
| Tree-sitter structural edits | Optional build | Only in builds with the `treesitter` tag; the default binary is pure Go |

## Automated checks

CI runs on Linux and macOS for pushes to `main`, tags and every pull request
(`.github/workflows/ci.yml`):

- `govulncheck`, `go vet`, Staticcheck and the race-enabled test suite
  (`make lint test`);
- the publication validation tests in `scripts/`;
- the companion integration regressions, repeated 100 times;
- the Tree-sitter build (`make test-structure`), the sync client
  (`make test-sync`) and the end-to-end script (`make build e2e`);
- a GoReleaser snapshot with archive checks, the installer snapshot test and,
  on macOS, a fresh Homebrew installation;
- the hook performance gate (`make perf`), strict on Linux and advisory on the
  hosted macOS runner. It covers global Cursor read, Antigravity session start
  with the brief, and the Claude session-start brief.

The same workflow cross-compiles (`go build ./...` and `go vet ./...`) for
`windows/amd64`, `windows/arm64`, `darwin/amd64`, `darwin/arm64` and
`linux/arm64`, and has a `windows` job on `windows-latest`. That job passed on
the 0.0.2 source (`234cb99`): it runs the Windows-compatible package tests
(72 packages) and a command-line smoke test (`trace version`, `--help`,
`init`, `status` and `daemon stop` in a fresh repository). The full
`go test ./...` suite on Windows has not run: `windows-full` was skipped in
that run, is started by hand with `windows_full_tests`, and now also runs
nightly. Windows remains a Preview because live agent capture and the full
suite are unverified.

A second workflow (`.github/workflows/packaging.yml`) checks the PowerShell
installer with PSScriptAnalyzer and a fixture release on Linux and Windows,
runs the Scoop manifest generator's tests on Windows, and evaluates and builds
the Nix flake.

These checks also cover concurrent worktrees, race safety, optional parsing,
sync, repeated companion integration, packaging and performance. They are
offline checks: they do not substitute for the live coverage listed as not yet
verified above.

Storage checks worth knowing about: concurrent CLI inspection cannot
invalidate an active capture transaction, replacement database connections
retain their integrity and lock settings, and database paths preserve special
characters such as `?`, `#` and `%` (on Windows, without `?`, which is not
allowed in file names there).
