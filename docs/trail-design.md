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

Decision (Phase 1): grow the existing user-facing Trail object instead of
adding a second one. `trace trail` already names a range of recorded history,
and the `trails` table is synced and referenced by import, GC and rewind code,
so it is not renamed. It gains optional review metadata:

- `goal`, `status` and `updated_at` columns (additive, schema v18),
- user-facing text says **Trail** for both the range and its review metadata,
- sync keeps copying the columns it knows about; the new columns stay local
  until the sync payload is extended (Phase 4).

A later rename of the rewind concept (for example to `rewind ranges`) can
remove the remaining ambiguity once sync protocol compatibility allows it.

## Data model

Implemented in schema v18 by `internal/store/migrations.go`:

```sql
ALTER TABLE trails ADD COLUMN goal TEXT NOT NULL DEFAULT '';
ALTER TABLE trails ADD COLUMN status TEXT NOT NULL DEFAULT 'open';
ALTER TABLE trails ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0;
```

Phase 2 adds findings:

```sql
CREATE TABLE trail_findings (
  trail_id TEXT NOT NULL REFERENCES trails(id),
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

## CLI

Implemented in Phase 1:

```sh
trace trail create --title "Rate limit the public API" [--goal TEXT] [--type feature]
trace trail list [--status open]
trace trail show <trail>
trace trail update <trail> [--title TEXT] [--goal TEXT] [--status open|review|done|closed]
trace trail close <trail> [--status done|closed]
trace trail extend <trail>       # move head_step to the latest recorded step
```

All commands support `--json`. Phase 2 adds `trace trail review` and finding
resolution.

## MCP tools (proposed)

- `trail_list(status?)`
- `trail_show(id)` - goal, member keyframes, open findings
- `trail_findings(id, status?)`

Read-only; no tool mutates a trail in v1.

## Phasing

1. **Phase 1 - local core (done)**: schema v18, `trail create/list/show/update/
   close/extend`, tests, docs. No review integration.
2. **Phase 2 - findings**: `trail review` attaches findings; resolve and
   dismiss commands; SARIF/markdown export includes trail metadata.
3. **Phase 3 - MCP tools** and VS Code surfacing.
4. **Phase 4 - sync**: extend the sync payload for trail metadata and findings,
   bump `sync_protocol` if needed, and coordinate with trace-platform.

## Non-goals

- A hosted forge, distributed Git hosting or agent-scale CI.
- Replacing GitHub pull requests; `trace review` keeps its PR-URL input.
- Branch management: a trail never creates or checks out branches.

## Acceptance criteria for Phase 1

- `make lint test` passes with race detector.
- A trail survives daemon restart (SQLite).
- `trace trail show --json` is stable schema-versioned output.
- No changes to rewind/fork behaviour; the `trails` range columns are
  unchanged and only the new metadata columns are added.
