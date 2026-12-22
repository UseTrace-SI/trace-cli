# Troubleshooting

Start with the two built-in diagnostics, run inside the repository:

```sh
trace status    # repository, daemon, active sessions, latest step, pending events, size
trace doctor    # one check per line, with the command that fixes a failed check
```

`trace doctor` exits with status 1 and prints `doctor found issues` when a
check fails. `trace doctor --bundle doctor.json` writes the check results to a
file (mode 0600) that you can attach to a bug report; it contains check
results, not prompts, source or daemon log contents. The daemon's log is
`.trace/daemon.log`; set `TRACE_LOG_LEVEL=debug` before starting the daemon
for more detail.

- [What `trace doctor` checks](#what-trace-doctor-checks)
- [Installation](#installation)
- [Setup errors](#setup-errors)
- [Nothing is recorded](#nothing-is-recorded)
- [Inspecting and explaining](#inspecting-and-explaining)
- [Rewind, fork and resume](#rewind-fork-and-resume)
- [Review](#review)
- [Companions and MCP](#companions-and-mcp)
- [Sign-in and sync](#sign-in-and-sync)
- [Getting help](#getting-help)

## What `trace doctor` checks

| Check | When it fails |
| --- | --- |
| `git repository` | The directory is not inside a Git repository |
| `trace directory`, `trace database` | The repository is not initialized: run `trace init` |
| `.trace in git exclude` | `.trace/` is not in `.git/info/exclude`: run `trace init` again |
| `daemon running` | Run `trace daemon start`; any agent hook also starts it |
| `agent integration installed` | No project integration files were found: run `trace init --agent NAME`. This check also fails in a repository that is recorded only through user-level hooks (`trace setup`, `trace enable`), where recording still works |
| `file watcher` | `watcher stopped; check daemon.log (often EMFILE)`: the process ran out of file descriptors. Raise the open-file limit (`ulimit -n`) and restart the daemon |
| `.trace size` | The store exceeds `TRACE_MAX_STORE_BYTES` (default 5 GiB): run `trace gc` |
| `redaction key` | `~/.trace/redaction.key` cannot be created or read; redaction markers then stop matching between processes |
| `event spool` | Hook events are waiting or were dropped because the daemon was not draining them: check that the daemon is running |
| `sync health` | The last upload failed: inspect it with `trace sync status` |

## Installation

| Message | Cause and fix |
| --- | --- |
| `trace: command not found` | The install directory is not on `PATH`. Add `export PATH="$HOME/.local/bin:$PATH"` to your shell profile |
| `Trace installer: unsupported operating system` or `unsupported architecture` | `install.sh` supports macOS and Linux on x86-64 and ARM64 only. For Windows see [Windows](windows.md) |
| `Trace installer: required command not found: NAME` | Install the named tool (`curl`, `tar`, `awk`, ...) |
| `Trace installer: install shasum or sha256sum to verify the download` | One of the two is needed for checksum verification |
| `Trace installer: checksum mismatch; your existing installation was not changed` | The download was corrupted or altered. Retry; if it repeats, do not install and report it |
| `Trace installer: release download failed; your existing installation was not changed` | The requested version or platform archive is not available, or the network failed |
| `go install ...@latest` installed an old version | `@latest` resolves to an old `v1.0.0` tag. Use the installer or build from a clone; see [install](install.md#build-from-source) |
| Unknown commands such as `cmd` in `trace --help`, marked `plugin:` | Programs named `trace-<name>` on `PATH` are listed as plugins. They are not part of Trace; see [plugins](plugins.md#programs-on-path) |

## Setup errors

| Message | Cause and fix |
| --- | --- |
| `not inside a git repository` | Run the command inside a Git repository, or pass `--repo PATH` |
| `trace is not initialized` | Run `trace init` in the repository first |
| `unsupported agent "NAME"` | Either the name is not an adapter, or `trace init --agent NAME` was used for an agent that has no per-repository integration. For user-wide-only agents (`kimi`, `auggie`, `poolside`, `hermes`, `zoo`) use `trace setup --agent NAME`; for headless launchers (`continue`, `vibe`, `crush`) use `trace run NAME`. [Agent integrations](agents.md#all-integrations) lists the valid names and what each one supports |
| `global setup is not available for agent "NAME"` | That agent has no user-level integration. Use `trace init --agent NAME` in the repository, or `trace run NAME` for the headless launchers `continue`, `vibe` and `crush` |
| `no supported installed agents detected; run trace agents --json or select one with --agent NAME` | `trace enable` found no agent program; name one explicitly |
| `refusing to use .trace: Git tracks files under it; Trace state must stay local` | `.trace/` was committed. Remove it from the index with `git rm -r --cached .trace` and commit |
| `.trace is not a real directory` | `.trace` is a symlink or a file. Trace does not follow it; replace it with a directory |
| `TRACE_HOME must be an absolute directory` | Set `TRACE_HOME` to an absolute path or unset it |
| Git hooks were not installed and `trace init` printed lines to add | `core.hooksPath` points inside the working tree (for example husky). Add the printed lines to your own hooks |

## Nothing is recorded

Work through these in order:

1. `trace status` should show the daemon running; if not, `trace daemon start`.
2. `trace agents` shows whether a user-level integration is `configured` and
   whether it is `paused`. `trace enable` resumes paused recording.
3. Check the agent's own requirements in [agent integrations](agents.md):
   Codex hooks must be trusted with `/hooks`; several agents need a restart,
   an enabled plugin or a trusted workspace; Codex `--ephemeral` sessions are
   not recorded by the rollout reader.
4. A turn is recorded when it completes. `trace log` shows it after the agent
   finishes responding.
5. An agent that is only a Preview may not deliver every event; that is a
   known limit, not a local misconfiguration.
6. `trace status` and `trace doctor` say what is missing: events that were
   dropped or could not be recorded, files changed while Trace was not running,
   and files too large to store.
7. Look for errors in `.trace/daemon.log`. `capture paused: insufficient disk
   space` means free space fell below `TRACE_MIN_FREE_BYTES`.

After upgrading Trace, restart the daemon (`trace daemon stop`, then
`trace daemon start`) so it runs the new version.

## Inspecting and explaining

| Message | Cause and fix |
| --- | --- |
| `finding step: sql: no rows in result set` | The step number does not exist; list steps with `trace log` |
| `expected file:line` | `trace why` needs a line, as in `trace why main.go:12` |
| `reading file: ... no such file or directory` | The path is relative to the repository root and must exist in the working tree. Use `--rev COMMIT` for a file at a commit |
| `origin uncertain after a large edit` | A very large edit made the line's origin ambiguous; Trace does not guess |
| A line reads `human`, `baseline`, `unknown` or `uncertain` | See [attribution and its limits](attribution-limits.md). Rewrite tracking needs the Git hooks `trace init` installs |
| `(larger than TRACE_MAX_FILE_BYTES)`, `(not readable)` | Trace has no copy of that file, so it cannot be shown, explained or restored. Raise the limit and restart the daemon, or exclude the file in `.traceignore` |
| `(prompt not recorded)` | The agent's prompt hook did not reach Trace and its session file does not have the prompt either. The turn's edits are recorded |
| A step is tagged `interrupted` | The turn was cancelled, failed, or its agent was stopped before it finished. Its changes are recorded |
| `Not recorded in the last 7 days: ...` in `trace status` | What the recording is missing. Lines changed at those moments read as `unknown`; nothing needs to be done |
| Older steps are missing | `trace gc` and the daemon's automatic cleanup remove history older than 30 days when sync is not configured; `TRACE_AUTO_GC=0` turns the automatic cleanup off |

## Rewind, fork and resume

| Message | Cause and fix |
| --- | --- |
| Rewind refuses to replace a file | The safety step could not capture it (an ignored or `.traceignore`d file, a symlink or another non-regular file). Move it aside or narrow the rewind with `--files` |
| `trace rewind --undo` stops | A file has contents outside the recorded before and after states, or the current Git ref differs. Nothing is overwritten; resolve by hand or rewind to the safety step explicitly |
| `agent "NAME" cannot be launched; agents with a launch capability: agy, claude-code, codex, cursor` | `fork` and `resume` can start only those agents. Use `--no-launch` to prepare the tree and handoff for any other agent |
| `NAME is not installed or not on PATH` | Install the agent's program or use `--no-launch` |
| `launching claude-code: exec: "claude": executable file not found in $PATH` | `trace fork` created the worktree but could not start the agent. Open the printed worktree yourself, or pass `--agent` or `--no-launch` |

## Review

| Message | Cause and fix |
| --- | --- |
| `no reviewable changes (use --staged for staged changes)` | There are no unstaged changes. Use `--staged` or `--rev RANGE` |
| A reviewer fails or times out | Each reviewer needs its own CLI installed and signed in. Raise `--timeout` (up to 10 minutes) and check the plan with `--no-launch`; see [review](review.md) |

## Companions and MCP

| Symptom | Cause and fix |
| --- | --- |
| `trace companions status` reports `not_installed` | `trace-brain` or `trace-graph` is not on the `PATH` of the daemon. Install the bundle and restart the daemon |
| Status `missing_index` or `needs_refresh` | Run `trace companions refresh` |
| `unknown command "brain"` or `"graph"` | The companion program is not on `PATH`; a source build contains the CLI only |
| The agent does not see Trace's MCP tools | `.mcp.json` is written by `trace init`, not by user-level setup; it contains an absolute repository path, so it must be regenerated with `trace init` after moving the repository. `trace` must be on the agent's `PATH` |

## Sign-in and sync

| Message | Cause and fix |
| --- | --- |
| `sync is off; run trace login` or `reading sync login; run trace login first` | Sync is optional and off until you sign in |
| `Not logged in. Run trace login to connect this computer.` | Shown by `trace whoami`; local recording does not need a login |
| `run trace login again` | The saved login was replaced or was saved by an older version; sign in again in this checkout |
| Sync fails on Linux with a credential-store error | Hosted sync needs `secret-tool`, an unlocked Secret Service and its D-Bus session, also for the background daemon |
| A connection stopped uploading | Personal connections expire after 90 days and can be revoked in the dashboard; run `trace connect` again. `trace sync status --json` shows the last error |
| `update checks are disabled` | `TRACE_NO_UPDATE_CHECK=1` is set |

## Getting help

- Bugs and questions: open an issue at
  <https://github.com/UseTrace-SI/trace-cli/issues> and attach the output of
  `trace version` and `trace doctor --bundle doctor.json`. Review the bundle
  before sharing it.
- Security problems: follow the [security policy](../SECURITY.md); do not open
  a public issue.
