# Attribution and its limits

`trace why FILE:LINE` and `trace blame FILE` map a line back to the recorded
agent turn that wrote it: the step, the agent, the prompt and, when the agent
supplied it, the reasoning. This page says what those answers are based on,
what the reported confidence means and where they stop being reliable.

## How a line is explained

Attribution is per line, not per commit. Trace records the edits of each agent
turn as line ranges and keeps the file states between turns.

- An uncommitted line is explained from the recorded edits alone.
- A committed line is followed with `git blame` to the commit that last
  changed it, and then through the rewrites Trace recorded for that commit.
- A line you typed yourself reads as `human` ("edited by you"), also when it
  sits in a commit that otherwise consists of agent-written lines.
- A line that existed before Trace was initialized reads as `baseline`.
- When recorded history shows a file returning to an exact earlier state, as a
  checkout, rebase or rewind does, the earlier state explains it.

[How it works](how-it-works.md#attribution-across-git-rewrites) describes the
stored data.

## Confidence

`trace why --json` and `trace blame` report a `confidence` for every line.

| Value | Meaning |
| --- | --- |
| `exact` | The line matches a recorded edit or a tracked commit exactly |
| `normalized` | The line matches only after ignoring formatting: whitespace, indentation, quote style, semicolons, trailing commas and line wrapping, as a formatter such as gofmt or prettier changes them. A line that gained or lost any token does not match |
| `inferred` | The line was matched by content to a squashed commit that named no sources. Only exact matches that are part of a run of at least three lines, or long and unique, are used |
| `uncertain` | Nothing matched. The line is reported without an agent and never inherits one |

`trace why --json` also reports `commit` (the commit that now contains the
line), `origin_commit` (where it was first committed, when different) and
`rewrite_chain`: each rewrite's `from`, `to` and `kind`, oldest first. Kinds
are `amend`, `rebase`, `squash`, `cherry-pick`, `merge-squash`, `patch-id` and
`inferred`. In `trace blame` text output, `*` marks a rewritten commit.
`trace why --all` also lists formatting-only edits passed on the way to the
origin.

## What is followed

- Line shifts from inserts and deletes, and gaps between captures.
- Git rewrites that the repository's Trace Git hooks observed: amend, rebase
  (including interactive squash, fixup and reordering), cherry-pick and
  `git merge --squash` with Git's default commit message.
- Formatter runs, with `normalized` confidence.
- Whole-file moves that Git recognizes, including Unicode names and paths Git
  quotes. When a merge takes lines from two files in the same source commit,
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
- **Edits outside recorded turns are not agent edits.** A change made by a
  tool Trace does not record is never attributed to an agent.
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
  (from its transcript) and Codex (from its rollout's `turn_context`; checked
  with offline fixtures only, like the rest of the Codex Preview) report the
  model of each turn; `why`, `blame --json`, `show` and the Agent Trace
  export then name it. Other agents leave it empty, and Trace never guesses a
  model.

## Where attribution is stored

Attribution and rewrite sources are stored in `.trace/` and in the commit
records that bundles and sync carry. Trace writes no Git notes, trailers or
branches for attribution unless you opt in: [commit notes](cli.md#commit-notes)
(`trace config set notes on` or `trace notes write`) and the
[`Trace-Turn` commit trailer](cli.md#commit-trailers) are both off by default.
[Privacy](privacy.md) describes what stays local and what an upload contains.
