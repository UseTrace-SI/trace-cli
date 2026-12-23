# Attribution and its limits

`trace why FILE:LINE` and `trace blame FILE` map a line back to the recorded
agent turn that wrote it: the step, the agent, the prompt and, when the agent
supplied it, the reasoning. [`trace explain`](cli.md#why-a-line-is-there) adds the
edit, the commit, callers and tests to the same answer. This page says what those answers are based on,
what the reported confidence means and where they stop being reliable.

## How a line is explained

Attribution is per line, not per commit. Trace records the edits of each agent
turn as line ranges and keeps the file states between turns.

- An uncommitted line is explained from the recorded edits alone.
- A committed line is followed with `git blame` to the commit that last
  changed it, and then through the rewrites Trace recorded for that commit.
- A line that changed outside every recorded agent turn reads as `human`, also
  when it sits in a commit that otherwise consists of agent-written lines.
- A line whose author the recording does not show reads as `unknown`. The turns
  that could have written it are listed as candidates.
- A line that existed before Trace was initialized reads as `baseline`.
- When recorded history shows a file returning to an exact earlier state, as a
  checkout, rebase or rewind does, the earlier state explains it.

[How it works](how-it-works.md#attribution-across-git-rewrites) describes the
stored data.

## Who changed a file

Trace sees that a file changed; only the agent can say that it did it. So each
change is tied to a turn by what the agent reported, and `evidence` in
`trace why --json`, `trace blame --json` and the MCP tool `why_line` says how:

| `evidence` | What is known | Reported as |
| --- | --- | --- |
| `tool` | A tool call of the turn named the file | the agent, `exact` |
| `command` | The file changed while a shell command of the turn, or another tool call that names no file, was running | the agent, `inferred` |
| `turn` | The file changed while the turn was running and nothing more is known: the turn has not ended yet, or its agent does not report every tool call | the agent, `inferred` |
| `outside` | The file changed outside every recorded turn | `human`, `exact` |
| `unreported` | The file changed during a turn, but none of its tool calls accounts for that | `unknown` |
| `contested` | Two agent sessions were editing the file at the same moment | `unknown` |
| `unwatched` | The file changed while Trace was not running | `unknown` |
| `unrecorded` | The file was too large or not readable at the time | `unknown` |

An `unknown` line lists the turns that were running as `candidates`, up to
five. That says that they could have made the change, not that one of them did.
`trace show` names the files that changed during a turn without being credited
to it, and `trace status` and `trace doctor` count such gaps of the last seven
days.

A change that is found late is never given to the turn that happens to be
running: after Trace was stopped, what changed meanwhile is `unwatched` unless
the agent's own session file accounts for it.

## Confidence

`trace why --json` and `trace blame` report a `confidence` for every line.

| Value | Meaning |
| --- | --- |
| `exact` | The line matches a recorded edit or a tracked commit exactly, and `evidence` is `tool` (a tool call named the file) or `outside` (no agent turn was running) |
| `normalized` | The line matches only after ignoring formatting: whitespace, indentation, quote style, semicolons, trailing commas and line wrapping, as a formatter such as gofmt or prettier changes them. A line that gained or lost any token does not match |
| `inferred` | The change is tied to the turn by its time only (`evidence` is `command` or `turn`), or the line was matched by content to a squashed commit that named no sources. For the latter, only exact matches that are part of a run of at least three lines, or long and unique, are used |
| `uncertain` | Nothing matched, or the author is not known. The line is reported without an agent and never inherits one |

`trace why --json` also reports `commit` (the commit that now contains the
line), `origin_commit` (where it was first committed, when different),
`original_path` (the file's name when the line was written, if it has been
renamed since) and `rewrite_chain`: each rewrite's `from`, `to` and `kind`,
oldest first. Kinds are `amend`, `rebase`, `squash`, `cherry-pick`,
`merge-squash`, `patch-id` and `inferred`. In `trace blame` text output, `*`
marks a rewritten commit.
`trace why --all` also lists formatting-only edits passed on the way to the
origin.

## What is followed

- Line shifts from inserts and deletes, and gaps between captures.
- Git rewrites that the repository's Trace Git hooks observed: amend, rebase
  (including interactive squash, fixup and reordering), cherry-pick and
  `git merge --squash` with Git's default commit message.
- Formatter runs, with `normalized` confidence.
- Whole-file moves, before and after they are committed, including Unicode names
  and paths Git quotes. A move that is not committed is recognized by unchanged
  content, a committed one as Git recognizes it. When a merge takes lines from two files in the same source commit,
  each line keeps its own recorded origin.
- Another checkout, after importing a history bundle or recovering synced
  history: commit records travel with bundles, database imports and sync.
  Rewrite pairs reported by `post-rewrite` travel with bundles and database
  imports only.

These cases are covered by offline tests, including recovery by bundle import
into a fresh clone.

## Measuring it

`make bench` (or `scripts/attribution_bench.py --trace PATH`) builds Trace and
replays, in temporary repositories, one recorded agent turn and a person's
edit through a plain commit, an amend, a rebase, a cherry-pick, `git mv`, a
whitespace-only reformat, a later commit that adds lines above the agent's
(so they move down) and a squash merge, the last also as a hosting
service makes it and as a teammate's clone reads it from notes before and
after `trace notes carry`. For each it prints how many agent lines `trace
blame` still attributes to the agent, how many human lines it wrongly
attributes to an agent, and the confidence reported. It needs only Python 3
and Git, and touches nothing outside its temporary directory. The scenario
without the carry is a control: it should find none of the agent lines.

## Limits

- **The Git hooks are required for rewrite tracking.** `trace init` installs
  `post-commit` and `post-rewrite`. Commits made without them, including in a
  repository that is recorded only through user-level agent hooks, are
  explained from recorded edits, identical patches and distinctive content
  only.
- **Merges rewritten by a hosting service need notes.** A squash or rebase
  merge performed on a hosting service creates commits the local hooks never
  saw. Without notes, Trace falls back to the same content-based matching.
  With notes pushed and `trace notes carry` (or the `actions/notes-carry`
  GitHub Action) run after the merge, the new commits get `inferred` notes
  from the pull request's notes. This is covered by offline tests that
  reproduce the merges with Git; it has not been run against a live hosting
  service.
- **A squash commit with a custom message names no sources.** Its lines can be
  matched by content, with `inferred` confidence, or stay `uncertain`.
- **A very large edit can leave a line's origin ambiguous.** `trace why` then
  reports `origin uncertain after a large edit` instead of guessing at a step.
- **`human` means "outside every recorded agent turn".** Trace does not watch
  people. A change made by a tool or an agent that Trace does not record also
  reads as `human`, never as another agent's.
- **Files that commands write are credited by time.** Agents report the command
  they ran, not the files it wrote. A file you save during such a command is
  credited to the turn too, as `inferred`. If the agent goes on with something
  else while the command keeps running after the turn, what it writes then reads
  as `human`.
- **Two writers within a moment cannot be told apart.** A person who saves the
  file an agent is editing within about two seconds of that edit can be taken
  for the agent.
- **A turn that was cut off can end later than its agent did.** When an agent is
  killed, its session file normally shows when it stopped. If a command was
  still running, or there is no session file, the turn lasts until the next
  prompt, `trace resume`, `trace session stop` or 24 hours without a sign of the
  agent; what changes until then is `unknown`, with that turn as a candidate.
- **Files above `TRACE_MAX_FILE_BYTES` have no content in the history.** The
  turn is recorded without them, `trace show` and `trace log` name them, and
  their lines read as `unrecorded` until Trace can store the file again.
- **Attribution quality depends on the integration.** Preview integrations may
  miss events; see [agent integrations](agents.md).
- **Excluded paths are never explained.** Both commands refuse secret paths and
  paths excluded by `.traceignore`. A moved file whose predecessor is excluded
  in the current checkout, or in the commit that owns the historical line, has
  an uncertain origin.
- **History can expire.** `trace gc` removes history older than its retention
  (30 days by default); steps linked to commits, comments or trails and the
  baseline are kept.
- **Model names are recorded only where the agent reports them.** Claude Code
  (from its transcript), Codex (from its hooks and its session file's
  `turn_context`) and Cursor (from its hooks) report the model of each turn;
  `why`, `blame --json`, `show` and the Agent Trace export then name it. Trace
  0.0.3 and older did not read it from the session files of Codex 0.174 and
  newer. Other agents leave it empty, and Trace never guesses a model.

## Where attribution is stored

Attribution and rewrite sources are stored in `.trace/` and in the commit
records that bundles and sync carry. Trace writes no Git notes, trailers or
branches for attribution unless you opt in: [commit notes](cli.md#commit-notes)
(`trace config set notes on` or `trace notes write`) and the
[`Trace-Turn` commit trailer](cli.md#commit-trailers) are both off by default.
[Privacy](privacy.md) describes what stays local and what an upload contains.
