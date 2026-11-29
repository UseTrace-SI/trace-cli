# Attribution limits

`trace why` and `trace blame` map a line back to the agent session and prompt that
produced it. They are honest about what they can and cannot promise.

## What they promise

- The commit that introduced the line, as Git currently records it.
- Whether that commit carried agent-attributed checkpoint data.
- The session, prompt and (when available) reasoning behind that commit.
- Normalized matches: a line that differs only in formatting (whitespace,
  indentation, quote style, semicolons, trailing commas, line wrapping) still
  matches, with `normalized` confidence.
- Across Git rewrites: amend, rebase (including interactive squash/fixup),
  cherry-pick and `git merge --squash` (with Git's default message) are followed
  via stored patch IDs and rewrite pairs, so a rewritten commit keeps its
  attribution.

## What they do NOT promise

- A permanent owner for every line. The attribution describes the commit that
  introduced the line, so a line hand-edited inside an AI-authored commit still
  reads as AI, and a line touched by a later human commit reads as human.
- Survival through arbitrary history rewriting. Both commands follow `git blame`,
  so a rebase, squash or manual conflict resolution reattributes the line to
  whichever commit Git now credits. Trace does its best to follow rewrites it
  observed, but unobserved or manual rewrites are not tracked.
- Line-level counts. `--long` adds agent, model, author and session columns, all
  still commit-level.
- Attribution for lines that match nothing. Such lines are reported as uncertain
  and never inherit an agent.
- A line that gained or lost any token does not match with `normalized`
  confidence; only exact token sequences do.

## Privacy and egress

Trace is local-first by design.

- All history, daemon data and the Trace database stay under `.trace/`, which
  `trace init` adds to `.git/info/exclude`.
- The daemon listens only on a Unix socket with mode `0600`.
- Network calls are limited to an explicit update check and user-initiated
  GitHub login or sync (`trace login`, `trace sync`).
- No telemetry, no remote code fetch, no grammar or parser downloads during
  indexing, no hosted model calls. Everything runs on your machine.
- Sync uploads only bounded derived context (redacted). Raw SQLite files and
  manual/MCP-authored Brain notes remain local.