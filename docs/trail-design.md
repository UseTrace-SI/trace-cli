# Trail design note

Status: Phases 1-3, the finding lifecycle, eval evidence with its gate,
acceptance statistics and the read-only stack view are implemented locally
(see Phasing). Sync (Phase 4) and the VS Code surfacing are not part of this
repository. This note scopes a Trail workflow object (a durable review unit) against
what Trace already has.

## Problem

Trace records every agent turn as a keyframe, and `trace review` produces
line-anchored findings, but there is no durable object that groups *intent*,
*history* and *findings* for one piece of work. Reviews are one-shot: results
are printed or exported, then lost. An agent or reviewer cannot answer "what is
this change trying to do, which turns produced it, and which findings are still
open?" without stitching it together by hand.

## Prior art

A Trail replaces the pull request as the unit of review: a goal
description, the agent sessions behind the change, eval results and findings,
with a status lifecycle. Trace does not need a forge integration to get the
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
  status TEXT NOT NULL,           -- open | addressed | resolved | dismissed
  PRIMARY KEY (trail_id, finding_id)
);
```

Schema v20 adds the evidence columns (additive, with defaults):

```sql
ALTER TABLE trail_findings ADD COLUMN review_head TEXT NOT NULL DEFAULT '';
ALTER TABLE trail_findings ADD COLUMN review_repository TEXT NOT NULL DEFAULT '';
ALTER TABLE trail_findings ADD COLUMN review_pull_number INTEGER NOT NULL DEFAULT 0;
ALTER TABLE trail_findings ADD COLUMN addressed_head TEXT NOT NULL DEFAULT '';
ALTER TABLE trail_findings ADD COLUMN addressed_at INTEGER NOT NULL DEFAULT 0;
```

`review_head`, `review_repository` and `review_pull_number` identify the
review that recorded (or last re-reported) the finding.
`addressed_head` and `addressed_at` record the confirming follow-up review.
They stay local history: exported bundles and database imports carry them, but
sync does not upload `trail_findings`.

Schema v21 adds append-only eval evidence:

```sql
CREATE TABLE trail_evals (
  id TEXT PRIMARY KEY,
  trail_id TEXT NOT NULL REFERENCES trails(id),
  name TEXT NOT NULL,
  status TEXT NOT NULL,           -- pass | fail
  exit_code INTEGER NOT NULL,
  duration_ms INTEGER NOT NULL,
  command TEXT NOT NULL,          -- redacted
  head TEXT NOT NULL DEFAULT '',  -- Git head the eval measured
  step INTEGER NOT NULL DEFAULT 0,-- trail head_step when it ran
  required INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL
);
```

Schema v22 attributes findings for acceptance statistics:

```sql
ALTER TABLE trail_findings ADD COLUMN rule TEXT NOT NULL DEFAULT '';
ALTER TABLE trail_findings ADD COLUMN agent TEXT NOT NULL DEFAULT '';
```

`rule` is the most specific scoped review rule that covered the finding's path
(the last matching `[trace-rules applies=GLOB]` section in the merged rules,
or `default` when none applied and `no-file` for an unlocated finding).
`agent` names the reviewers that reported it, the single reviewer that ran, or
`merged`/`unattributed` when the report cannot name one. Both are refreshed by
a re-review, like the finding's text and severity.

`trail_evals` is local history like `trail_findings`: bundles and database
imports carry it, sync does not upload it.

Schema v35 records how a finding was closed and keeps every version of it:

```sql
ALTER TABLE trail_findings ADD COLUMN closed_head TEXT NOT NULL DEFAULT '';
ALTER TABLE trail_findings ADD COLUMN reason TEXT NOT NULL DEFAULT '';
CREATE TABLE evidence (
  signer TEXT NOT NULL DEFAULT '',  -- public key; empty for this computer
  id TEXT NOT NULL,
  kind TEXT NOT NULL,               -- finding | check | authorship | decision | rewrite | withdrawal
  revision TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '', -- trail/finding
  after TEXT NOT NULL DEFAULT '',   -- the versions that this one replaces
  at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL DEFAULT 0,
  body TEXT NOT NULL,               -- the statement; with its signature when it came from outside
  source TEXT NOT NULL DEFAULT '',
  received_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (signer, id)
);
```

`closed_head` is the commit that was checked out when a person closed the
finding. Triggers on `trail_findings` write a version for each insert and
update, so the history is complete whichever code changed the row, also an older
Trace that shares the database. [Sharing review evidence](evidence.md) describes
how versions from several computers are judged; the row of a trail follows the
result. `evidence` is local history like the other two.

`finding_id` hashes the finding's path, start line and normalized title (not
its severity, reviewer wording or end line), so a later review of the same
finding updates that row and keeps its status, with two exceptions. A finding
that was `addressed` and is reported again returns to `open`. One that was
`resolved` does too when the review read a commit that whoever closed it had not
seen: it was not fixed. `dismissed` stays, and so does `resolved` for a review of
the same or an older commit, of uncommitted changes, or when an older Trace
closed it without noting the commit. `line` is the finding's start line; 0 means
it has no line.

No working-tree or branch state is stored: a trail is a view over recorded
history, never a checkout, so it cannot conflict with the rewind/fork model.

## CLI

Implemented across the phases below:

```sh
trace trail create --title "Rate limit the public API" [--goal TEXT] [--type feature]
trace trail list [--status open]
trace trail show <trail>
trace trail update <trail> [--title TEXT] [--goal TEXT] [--status open|review|done|closed]
trace trail close <trail> [--status done|closed]
trace trail extend <trail>       # move head_step to the latest recorded step
trace trail review <trail> [review flags]   # as `trace review`, findings are stored on the trail
trace trail findings <trail> [--status open|addressed|resolved|dismissed]
trace trail finding resolve|dismiss|reopen <trail> <finding-id> [--reason TEXT]
trace trail finding show <trail> <finding-id>   # with everything that was said about it
trace trail findings github <trail> --github-pr FILE|--github-pr-url URL
trace trail finding address <trail> <finding-id> --review FOLLOWUP.json
trace trail finding resolve-github <trail> <finding-id> --github-pr FILE|--github-pr-url URL [--dry-run]
trace trail eval <trail> --name build [--optional] [--report FILE] -- COMMAND [ARG...]
trace trail evals <trail>       # the append-only eval timeline
trace trail gate <trail>       # exit 2 while a required eval fails or is stale
trace trail stats [--trail ID] # finding acceptance by rule, agent and severity
trace trail stack <trail> [--local]  # read-only branch/PR view of the trail's commits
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

## Finding lifecycle and GitHub threads

`open` is the initial state. A finding becomes `addressed` only through
`trace trail finding address`, which checks evidence from a later review of the
same pull request:

- the report is a completed, opaque structured review with coverage metadata
  (the same format `--since-review` accepts),
- it belongs to the pull request stored with the finding,
- its head descends from the review that recorded the finding, and its base is
  an ancestor of that head,
- the review range actually covers the finding's file, and
- the consolidated findings no longer contain the finding's stable ID.

A reworded finding has a new ID and is not matched; the evidence is about the
same identity. `addressed` is not a resolution: it is the evidence an explicit
resolution may use. `resolve` and `dismiss` remain direct, explicit status
changes, and a new review that reports an addressed finding returns it to
`open`.

`trace trail findings github` matches stored findings to GitHub pull request
review threads through `gh` (or a saved PR response plus `gh` for the threads).
It is read-only. A thread matches by path and line, preferring an unresolved
thread at the current range, then the original range of an outdated thread,
then resolved threads, then a path-only match when the finding has no line.
Two equally good threads are reported as ambiguous and never selected.

`trace trail finding resolve-github` is the only GitHub mutation. It requires
an `addressed` finding, the same pull request, and one unambiguous matching
thread; it resolves that thread with the `resolveReviewThread` GraphQL
mutation and verifies the answer. `--dry-run` reports the match without
changing anything. Every mutation prints what changed (thread ID, match kind,
outdated and previous/new resolved state), and no review, mapping or addressing
command resolves a thread on its own.

## Eval evidence and the gate

`trace trail eval <trail> --name NAME -- COMMAND [ARG...]` runs a local command
and appends one evidence row: pass/fail, exit code, duration, the redacted
command, the current Git head and the trail's `head_step` at that moment.
Nothing is updated or deleted, the trail's step range never changes, and no
model is called. The command's own output is streamed; with `--json` it goes to
stderr so stdout stays one JSON record. The command's exit status is returned
after the row is recorded, so a failing eval is still evidence.

`--optional` records the row without letting it gate. `trace trail gate
<trail>` reads the latest required row for each name and fails (exit 2) while
one is failing or was recorded at a different Git head than the current one;
a trail with no required evals passes, and says that nothing was verified.
`--strict` requires proof (see `docs/cli.md`). Schema v32 adds `input_state` to
each row: `clean`, `dirty`, `changed` (files changed during the run) or empty
for rows written before it. Schema v34 adds `results`: the names and results of
the tests in the command's reports, compressed, empty without `--report`.
`trace trail evals <trail>` prints the timeline. Evals are local and deterministic: they are not uploaded, and a
stale row is never silently treated as current.

## Acceptance statistics

`trace trail stats [--trail ID] [--json]` aggregates every stored finding
across trails and groups it by severity, rule and agent. A finding is
*accepted* when it is `addressed` (a confirming follow-up review) or
`resolved`, *rejected* when it is `dismissed`, and *pending* while `open`.
Acceptance is accepted / (accepted + dismissed), so pending findings do not
count against a rule. The JSON report carries the totals, the status counts
and one group per key with its acceptance rate.

## Stack view

`trace trail stack <trail>` resolves the commits recorded in the trail's step
range to local branches and, when `gh` is available, to GitHub pull requests.
It runs one read-only `gh pr list` and read-only `git` commands (`show`,
`branch --contains`); it never creates or updates a branch, commit, pull
request or review. Pull requests whose head is one of the trail's commits (or
whose head branch contains the trail's head) are marked as part of the trail,
and the whole chain around them is shown as a tree: a pull request is the
child of another when its base ref (or base commit) is that pull request's
head. Without `gh`, with `--local`, or when the trail has no recorded commits,
it prints the local commit range instead. The pull request list is the 200 most
recent ones, so a very old pull request may need `--local` or a narrower
trail.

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
5. **Phase 5 - finding lifecycle (done)**: schema v20 evidence columns,
   `addressed` status confirmed by a follow-up review, read-only GitHub thread
   mapping, and an explicit, verified thread resolution.
6. **Phase 6 - eval evidence, statistics and stack view (done)**: schema v21
   append-only `trail_evals`, `trail eval|evals|gate`; schema v22 finding
   `rule`/`agent` attribution and `trail stats`; read-only
   `trail stack` over the recorded commits with a local fallback.

## Non-goals

- A hosted forge, distributed Git hosting or agent-scale CI.
- Replacing GitHub pull requests; `trace review` keeps its PR-URL input.
- Branch management: a trail never creates or checks out branches.
- Running evals remotely or deciding which evals a project requires: the
  command, the name and the required flag come from the invoker.
- Mutating GitHub from the stack view; only thread resolution does that, and
  only on an addressed finding.

## Acceptance criteria for Phase 1

- `make lint test` passes with race detector.
- A trail survives daemon restart (SQLite).
- `trace trail show --json` is stable schema-versioned output.
- No changes to rewind/fork behaviour; the `trails` range columns are
  unchanged and only the new metadata columns are added.
