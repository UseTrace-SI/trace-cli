# Trail design note

Status: Phases 1-3 are implemented locally (see Phasing). Sync (Phase 4) and
the VS Code surfacing are not part of this repository. This note scopes a
Trail-like workflow object (the review unit popularised by Entire) against what
Trace already has.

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

Findings were added in schema v19:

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

`finding_id` hashes the finding's path, start line and normalized title (not
its severity, reviewer wording or end line), so a later review of the same
finding updates that row and keeps its `open`, `resolved` or `dismissed`
status. `line` is the finding's start line; 0 means it has no line.

`trail_findings` is a local history table: it travels with exported bundles and
database imports, but sync does not upload it until the payload carries trail
metadata (Phase 4).

No working-tree or branch state is stored: a trail is a view over recorded
history, never a checkout, so it cannot conflict with the rewind/fork model.

## CLI

Implemented in Phases 1-2:

```sh
trace trail create --title "Rate limit the public API" [--goal TEXT] [--type feature]
trace trail list [--status open]
trace trail show <trail>
trace trail update <trail> [--title TEXT] [--goal TEXT] [--status open|review|done|closed]
trace trail close <trail> [--status done|closed]
trace trail extend <trail>       # move head_step to the latest recorded step
trace trail review <trail> [review flags]   # as `trace review`, findings are stored on the trail
trace trail findings <trail> [--status open|resolved|dismissed]
trace trail finding resolve|dismiss <trail> <finding-id>
```

All commands support `--json`. `trail review` accepts the flags of `trace
review` (reviewers, judge, target selection, rules, provenance, impact and so
on) and reuses its target selection, redaction and sandboxed agent runner; it
forces structured output so the consolidated findings can be stored. It never
changes `base_step` or `head_step`. A successful review moves an `open` trail
to `review` and leaves any other status alone. `--format` is `text` (the
default), `markdown` or `sarif`: the review itself is captured as JSON, and the
Markdown and SARIF renderings are produced from that report after the findings
are attached, with the trail's metadata added. `--json` prints the trail and
its attached findings and cannot be combined with `--format markdown|sarif`.

`trail show` prints the trail's metadata and all its findings (text or
`--json`).

## Exports

Trail metadata and findings reuse the existing report formats instead of a
separate export system:

- `trail review --format markdown` adds a compact Trail section (id, title,
  goal, status, step range and a findings table with severity, location,
  summary and status) to the pull request comment.
- `trail review --format sarif` puts the trail under
  `runs[].properties.traceTrail` and ties each result to its stored finding
  with `properties.trailId` and `properties.trailFinding` (`id`, `status`).
  Both are SARIF property bags, so the log still validates against the 2.1.0
  schema.
- `trail review --json` reports `trail_id`, `title`, `goal`, `status`,
  `base_step`, `head_step`, `findings_source` and `findings`.
- `trace export --format markdown` and `--format pr-markdown` add a Trails
  section listing each trail that covers a step of the exported session, with
  its findings.
- Bundle export (`trace export --format bundle`, `trace handoff`) already
  carries the `trails` and `trail_findings` tables.

Fields appear only when trail data exists, so a review or session export that
is not attached to a trail is byte-for-byte unchanged.

## MCP tools

Implemented in Phase 3:

- `trail_list(status?)`
- `trail_show(id)` - goal, member keyframes, open findings
- `trail_findings(id, status?)`

They are read-only; no tool mutates a trail.

## Phasing

1. **Phase 1 - local core (done)**: schema v18, `trail create/list/show/update/
   close/extend`, tests, docs.
2. **Phase 2 - findings (done)**: schema v19, `trail review` attaches findings;
   resolve and dismiss commands; trail metadata and findings in review text,
   Markdown, SARIF and JSON output, in `trail show`, and in Markdown session
   exports.
3. **Phase 3 - MCP tools (done here)** and VS Code surfacing (in the
   trace-vscode repository, not done).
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
