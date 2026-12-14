# Unified agentic search design

Status: Phases 1-3 implemented; Phase 4 (ranking and fusion measurement) remains open.

## Problem

Agents and people have to know which tool holds an answer before they can ask
for it:

- `trace search` searches recorded turns, messages and edited paths.
- `trace-brain recall` searches saved memories (and `semantic` with an explicit
  local model).
- `trace-graph query` searches symbols, with `def`, `neighbors` and `impact`
  for structure.

A question like "why does upload retry back off?" needs history, memory and
code at once today, and each source has its own flags, limits and output
shape. That costs tool calls and context, exactly what a compact unified
answer saves.

## Goals

1. One entry point, `trace search`, that queries any combination of history,
   memory and code map.
2. One compact, stable output for agents, and a readable default for people.
3. No silent network use and no new redaction surface: each source keeps its
   own privacy rules.
4. Graceful degradation: a missing companion is reported as unavailable, not
   an error.

## CLI

```sh
trace search "upload retry backoff"                    # all available sources
trace search "backoff" --source history                # one source
trace search "backoff" --source history,memory         # explicit set
trace search "backoff" --compact                      # one line per result
trace search "backoff" --json                          # stable schema below
trace search "backoff" --limit 10 --rank relevance
```

Flags:

| Flag | Meaning |
| --- | --- |
| `--source all\|history,memory,code` | Default `all`: every source whose program is available |
| `--compact` | `path:line  kind  text` lines, at most `--limit` per source group |
| `--json` | The schema below |
| `--limit N` | Per-source cap (default 20) |
| `--rank recency\|relevance` | Passed through where a source supports it |
| existing history flags | `--scope`, `--edited-path`, `--fuzzy`, `--all-repos` stay history-only |

Source mapping:

| Source | Invocation | Notes |
| --- | --- | --- |
| history | in-process `internal/historysearch` | Always available |
| memory | `trace-brain recall <query>` (JSON when it has one) | Skipped when the companion is not installed |
| code | `trace-graph query <words>` | Skipped when the companion is not installed |

`semantic` memory search is never implicit: it requires an installed model and
stays behind the existing explicit `trace-brain semantic` command.

## JSON schema

```json
{
  "query": "upload retry backoff",
  "sources": {
    "history": {"status": "ok", "results": [
      {"kind": "turn", "id": "01J...", "text": "...", "score": 0.82,
       "path": "internal/upload/retry.go", "line": 42, "at": 1765000000000}]},
    "memory":  {"status": "ok", "results": [
      {"kind": "memory", "id": "01J...", "text": "...", "score": 0.71, "at": 1764000000000}]},
    "code":    {"status": "unavailable", "reason": "trace-graph not installed", "results": []}
  }
}
```

- `status`: `ok`, `unavailable` or `error` (with `reason`); one failed source
  never fails the whole command unless every requested source failed.
- Results keep per-source `kind` and native IDs so `trace show <id>` or
  `trace-graph neighbors <id>` can drill in. A history result is a `turn`
  (its step as `id`) or, for a turn imported from another agent's chat
  history, an `imported_turn` with its session ID as `id`, opened with
  `trace messages --session <id>`; it has no step.
- Field names are append-only; `schema` is bumped on breaking changes.

## Ranking and fusion

Per-source ranking stays in the source (history: recency or relevance; memory:
its own ranking; code: best match). The unified layer merges groups in source
order (history, memory, code) and never reorders inside a group, so results are
explainable. Cross-source score normalisation is deliberately out of scope
until each source's ranking is measurable; scores are reported as given.

## Compact output

```
history  internal/upload/retry.go:42  turn 01J...  Backoff was condensed when ...
memory   01J...  decision  Upload retries use exponential backoff ...
code     internal/upload/retry.go:42  func  retryWithBackoff
```

Truncation: 200 characters per result, secrets already redacted by the source.

## MCP

Add one read-only tool:

- `search(query, source?, limit?)` returning the JSON schema above.

`search_history` stays for compatibility and is documented as an alias for
`search(source="history")`. No MCP tool touches the network; the companions are
local processes, and `semantic` is not exposed.

## Companion handling

Reuse the existing companion dispatch (`trace brain`, `trace graph`,
`trace context`): resolve the binary on `PATH`, honour `TRACE_*` overrides, and
report `unavailable` with the same message the companion commands print.
Companion output is parsed as JSON when available; otherwise its text is
trimmed to the compact rule. Timeouts are per source (default 5 s) and reported
as `error`.

## Redaction and privacy

- History results pass through the existing redactor.
- Memory and code results are whatever the companion prints; both already
  redact at write time. The unified layer truncates but never re-reads files.
- No source is queried when `--all-repos` would cross repository boundaries
  without the existing confirmation.

## Phasing

1. **Phase 1**: `--source history` refactor of the current command plus
  `--compact` and the JSON schema; tests. **Implemented.**
2. **Phase 2**: memory and code sources via companion dispatch, unavailable
   handling, timeouts; tests with stub companion binaries. **Implemented.**
3. **Phase 3**: MCP `search` tool and docs. **Implemented.**
4. **Phase 4**: measure per-source ranking and revisit cross-source fusion.
   Open.

Implementation notes:

- `trace search --json` now emits the unified schema. The MCP `search_history`
  tool keeps its existing history-only shape, so it remains the compatibility
  path.
- `TRACE_BRAIN_BIN` and `TRACE_GRAPH_BIN` override the companion executables
  resolved from `PATH`.
- Under `--all-repos`, memory and code are reported as `unavailable`: a search
  does not cross repository boundaries for companions.
- Companion sources are skipped when their database does not exist, so a
  search does not create an index as a side effect.

## Non-goals

- A hosted search service or vector database.
- Implicit semantic/embedding search (stays explicit).
- Replacing the companion-specific commands.

## Acceptance criteria for Phase 1

- `make lint test` passes.
- `trace search --json` validates against the documented schema for empty,
  single-source and multi-source results.
- Existing `trace search` flags and the `search_history` MCP tool keep working
  unchanged.

## Evaluating search

`scripts/search_eval.py --repo PATH --queries FILE` scores a labeled query set
against a repository's recorded history: each line of `FILE` is
`{"query": "...", "expect": "text of the intended prompt"}` (or
`"expect_step": N`). It runs every query with `--rank recency` and
`relevance`, each with and without `--fuzzy`, and prints recall@5 and MRR, so
the default ranking is chosen from data. `make search-eval` runs it on a small
history recorded through the real hooks, which checks the harness, not search
quality.
