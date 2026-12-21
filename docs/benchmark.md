# Attribution benchmark: Trace, Git AI and agentdiff

Run on 14 December 2026, on Linux (Ubuntu, x86_64). [Attribution and its
limits](attribution-limits.md) covers Trace's own results in more cases.

## What was measured

Each scenario makes a fresh repository with a committed `# shop` line. An
agent then writes two lines, and a person adds a line directly below them.
Then comes the Git operation, and the result is scored against the known
author of every line:

- **AI lines found**: agent lines the tool still attributes to an agent.
- **Human lines marked AI**: lines a person wrote that the tool attributes to
  an agent. This should be 0.

The `# shop` line is not scored. Every tool gets the same input: the hook
payload Claude Code sends for a `Write` (`session_id`, `transcript_path`,
`cwd`, `hook_event_name`, `tool_name`, `tool_use_id`, and `tool_input` with
`file_path` and `content`). Each tool receives it through the hook its own
setup installs. Each tool's lines are read from its own blame command.

| Tool | Version | Source checked | Records through | Lines read from |
| --- | --- | --- | --- | --- |
| Trace | 0.0.2 development source | this repository | `trace hook claude-code` | `trace blame --json` |
| Git AI | 1.7.8 (release binary, SHA256SUMS verified) | tag v1.7.8, `f0ca6c7` | `git-ai checkpoint claude --hook-input stdin` on PreToolUse and PostToolUse, plus the daemon via trace2 | `git-ai blame --json` |
| agentdiff | 0.1.30 (crates.io, checksum verified, built from the crate) | crate 0.1.30 | `capture-claude.py` on PostToolUse; Git hooks from `agentdiff init` | `agentdiff blame` |

Scripts: `make bench` runs `scripts/attribution_bench.py` for Trace;
`scripts/competitors/run.sh WORKDIR` downloads, verifies and runs the other
two with `scripts/competitors/competitor_bench.py`. Both
competitors ran in a bubblewrap sandbox with no network, a throwaway home and
/tmp, and their own process namespace. Each tool ran twice with identical
results, then once more from a fresh directory.

## Results

AI lines found / human lines marked AI:

| Scenario | Trace | Git AI | agentdiff |
| --- | --- | --- | --- |
| commit | 2 of 2 / 0 of 1 | 2 of 2 / **1 of 1** | 2 of 2 / **1 of 1** |
| amend (a person adds a line) | 2 of 2 / 0 of 2 | 2 of 2 / **2 of 2** | 2 of 2 / **1 of 2** |
| rebase | 2 of 2 / 0 of 1 | 2 of 2 / **1 of 1** | 2 of 2 / **1 of 1** |
| cherry-pick to another branch | 2 of 2 / 0 of 1 | 2 of 2 / **1 of 1** | **0 of 2** / 0 of 1 |
| `git mv` | 2 of 2 / 0 of 1 | 2 of 2 / **1 of 1** | **0 of 2** / 0 of 1 |
| whitespace-only reformat, later commit | 2 of 2 / 0 of 1 | **0 of 2** / 0 of 1 | 2 of 2 / **1 of 1** |
| lines added above, later commit | 2 of 2 / 0 of 3 | 2 of 2 / **1 of 3** | **1 of 2** / **2 of 3** |
| squash merge, local | 2 of 2 / 0 of 1 | 2 of 2 / **1 of 1** | 2 of 2 / **1 of 1** |
| squash merge by the server, teammate's clone, before CI (control) | 0 of 2 / 0 of 1 | 0 of 2 / 0 of 1 | not run |
| same, after CI (`trace notes carry`, `git-ai ci local merge`) | 2 of 2 / 0 of 1 | 2 of 2 / 0 of 1 | not run |

Totals over the eight local scenarios (16 agent lines, 11 human lines):

| | Trace | Git AI | agentdiff |
| --- | --- | --- | --- |
| Agent lines kept | 16 of 16 | 14 of 16 | 11 of 16 |
| Human lines marked AI | 0 of 11 | 8 of 11 | 7 of 11 |

## Why, from each tool's source

**Git AI** follows lines through history well: rebase, cherry-pick,
`git mv`, local squash and, with its CI step, a server-side squash.

- **Human lines marked AI: the line typed directly below the agent's.** After
  a commit, Git AI fills lines nothing explains with recovery solvers
  (`src/authorship/attribution_recovery.rs`). One of them, "edge extension",
  grows an AI range into adjacent lines. A human line that is not adjacent
  stays human: in a probe with an existing line between the agent's lines
  and the person's, and with a person's line in a second file, neither was
  marked as AI. Waiting 5 seconds before the human edit
  changed nothing, so the timing-based solver is not the cause. Git AI's
  editor extensions send "known human" checkpoints
  (`presets/known_human.rs`); a person typing in an editor without one, or
  in a terminal, gets this result.
- **The reformat.** Lines a formatter changes in a later commit lose their
  attribution: the later commit is their newest author. That holds even when
  only trailing spaces were added. Lines the reformat does not touch keep
  theirs. Reformatting inside the agent's own commit kept the agent's lines,
  but it also marked the existing `# shop` line as AI.

**agentdiff** maps recorded line numbers onto the file as it is now. Its
`blame` (`src/commands/blame.rs`) takes every record for the file's path and
marks those line numbers, last write wins, without consulting Git history.

- Lines that move are misattributed. Two lines added above the agent's code
  shift its lines down, and the old numbers now point at human lines.
- Records are keyed by path, so after `git mv` none apply.
- `blame` reads only the shared `meta` store and the current branch's records
  (`src/store.rs:54`). After a cherry-pick onto another branch, it found none
  of the agent lines.
- **Off by one for files that end in a newline.** For a `Write`, the capture
  script records lines `1..content.count("\n") + 1`
  (`scripts/capture-claude.py:278`). For a file ending in a newline, that is
  one line more than was written. Here the extra line was the human line just
  below.
- Its team flow (`agentdiff push`, `consolidate`) reads and writes refs
  through the GitHub API (`src/commands/push.rs:30`), so the server-side squash
  could not be run against a local remote.
- 0.1.30 declares `rust-version = "1.85"` but does not compile with Rust 1.88
  (`String == PathBuf` in `blame.rs:28`). It was built with the current
  stable Rust.

**Entire** is not in the table. Its source says it does not compute line
authorship: "It is linkage, not authorship — Entire does not compute line
authorship" (`cmd/entire/cli/attribution.go`, commit `f8ab5d0`, 13 December
2026). Its experimental `entire blame` reports whether the commit that last
touched a line links a checkpoint, so every line of an agent commit counts,
human lines included. A line-authorship benchmark would measure something
Entire does not claim to do.

**Re-run on 21 December 2026 against Git AI 1.7.8** (tag `f0ca6c7`): identical
to 1.7.7 on every scenario — 14 of 16 agent lines, 8 of 11 human lines marked
AI, including the formatter scenario and `git mv`. The 1.7.8 release notes
claim rename-before-commit and fast-forward attribution fixes, but this
benchmark's `git mv` uses a committed rename, which 1.7.7 already followed;
the false-human-line pattern comes from edge extension, which 1.7.8 does
not change. agentdiff remains at 0.1.30 (no newer crate as of 21 December
2026), so its numbers are unchanged. Trace's own `make bench` was re-run on
the same day and still keeps 16 of 16 agent lines with 0 of 11 human lines
marked AI.

## Limits of this comparison

- One agent edit per scenario, written with `Write`. Edits with `Edit` or
  `MultiEdit`, several agents, and long histories are not covered.
- The human line sits directly below the agent's, which is where Git AI's
  edge extension applies. Shown above: it is the adjacency, not the timing.
- Git AI ran without its editor extensions, and agentdiff without GitHub.
  Both are optional parts of their setups.
- Trace's human lines are recorded by its daemon's file watcher. Trace does
  not need an editor extension for that, but its daemon must be running.
