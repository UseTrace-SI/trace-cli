# Trail design note

Status: proposal, not implemented. This note scopes a Trail-like workflow object
(the review unit popularised by Entire) against what Trace already has, so the
work can be reviewed before any code is written.

## Problem

Trace records every agent turn as a keyframe, and `trace review` produces
line-anchored findings, but there is no durable object that groups *intent*,
*history* and *findings* for one piece of work. Reviews are one-shot: results
are printed or exported, then lost. An agent or reviewer cannot answer "what is
this change trying to do, which turns produced it, and which findings are still
open?" without stitching it together by hand.

## Prior art

Entire's Trail replaces the pull request as the unit of review: a goal
description, the agent sessions behind the change, eval results and findings,
with a status lifecycle. We do not need to copy its forge integration to get the
local value.

## Existing primitives

| Primitive | Where | Reuse |
| --- | --- | --- |
| `sessions`, `turns`, `keyframes` | `internal/store` | Trail membership references keyframe IDs |
| `trails` table (`base_step`, `head_step`) | schema v10 | **Name collision**: this is a rewind step range, not a review unit |
| `trace review` findings, judge, SARIF/markdown output | `internal/cli` | Findings become trail-attached records |
| `comments` table | schema | Comment anchors can point at trail findings |
| `trace why --rev`, `blame` | `internal/cli` | Explain a finding's origin turn inside a trail |
| sync protocol (`sync_updates`, `proto/trail`) | `internal/syncclient` | Trail rows can ride existing sync once the schema is shared |
| MCP server | `internal/mcp` | New read-only tools |

## Naming

The internal `trails` table (rewind ranges) predates this proposal. Do not
rename it in this phase: it is referenced by sync, import and rewind code.
Instead:

- code and schema use `review_trails` (and `review_trail_*` link tables),
- user-facing text says **Trail**,
- `docs/tui.md` and `docs/cli.md` keep the rewind meaning of "trail" out of the
  user-facing Trail documentation.

A later rename of the rewind concept (for example to `rewind ranges`) can
remove the ambiguity once sync protocol compatibility allows it.

## Data model (proposed, schema vN)

```sql
CREATE TABLE review_trails (
  id TEXT PRIMARY KEY,            -- ULID
  title TEXT NOT NULL,
  goal TEXT NOT NULL,             -- the intent, written by the user or agent
  status TEXT NOT NULL,           -- open | review | done | closed
  base_commit TEXT,               -- optional git anchor
  created_at INTEGER NOT NULL,    -- unix ms
  updated_at INTEGER NOT NULL
);
CREATE TABLE review_trail_keyframes (
  trail_id TEXT NOT NULL REFERENCES review_trails(id),
  keyframe_id TEXT NOT NULL REFERENCES keyframes(id),
  added_at INTEGER NOT NULL,
  PRIMARY KEY (trail_id, keyframe_id)
);
CREATE TABLE review_trail_findings (
  trail_id TEXT NOT NULL REFERENCES review_trails(id),
  finding_id TEXT NOT NULL,       -- stable hash of the line-anchored finding
  severity TEXT NOT NULL,
  summary TEXT NOT NULL,
  file TEXT, line INTEGER,
  status TEXT NOT NULL,           -- open | resolved | dismissed
  PRIMARY KEY (trail_id, finding_id)
);
```

No working-tree or branch state is stored: a trail is a view over recorded
history, never a checkout, so it cannot conflict with the rewind/fork model.

## CLI (proposed)

```sh
trace trail new --title "Rate limit the public API" --goal goal.md
trace trail add <turn-id|keyframe-id>...        # default: the current session's latest keyframe
trace trail review [--agent codex]              # runs trace review, attaches findings
trace trail list [--status open] [--json]
trace trail show <trail> [--json]               # goal, keyframes, findings
trace trail finding resolve <trail> <finding-id>
trace trail close <trail> [--status done]
```

All commands support `--json`. `trace trail show` renders the same evidence
sections as the VS Code review view.

## MCP tools (proposed)

- `trail_list(status?)`
- `trail_show(id)` - goal, member keyframes, open findings
- `trail_findings(id, status?)`

Read-only; no tool mutates a trail in v1.

## Phasing

1. **Phase 1 - local core**: schema, `trail new/add/list/show/close`, tests.
   No review integration.
2. **Phase 2 - review integration**: `trail review` attaches findings; resolve
   and dismiss commands; SARIF/markdown export includes trail metadata.
3. **Phase 3 - MCP tools** and VS Code surfacing.
4. **Phase 4 - sync**: extend the sync payload for review trails, bump
   `sync_protocol` if needed, and coordinate with trace-platform.

## Non-goals

- A hosted forge, distributed Git hosting or agent-scale CI.
- Replacing GitHub pull requests; `trace review` keeps its PR-URL input.
- Branch management: a trail never creates or checks out branches.

## Acceptance criteria for Phase 1

- `make lint test` passes with race detector.
- A trail survives daemon restart (SQLite).
- `trace trail show --json` is stable schema-versioned output.
- No changes to rewind/fork behaviour, and the existing `trails` table is
  untouched.
