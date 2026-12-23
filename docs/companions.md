# Brain and Graph companions

Trace Brain and Trace Graph are two optional local programs that extend the
CLI. Brain (`trace-brain`) keeps searchable memories derived from recorded
sessions, plus notes you add yourself. Graph (`trace-graph`) indexes the
symbols and call relationships of the current checkout. Both run on your
machine, expose their own MCP servers and work without an account.

The [installer and the Homebrew formula](install.md) install both next to
`trace`. When `trace-brain` and `trace-graph` are on `PATH`, the CLI offers
them as `trace brain ...` and `trace graph ...`, refreshes them after
completed turns, combines their results in `trace context`, `trace search`,
and the MCP tools (`get_context`, `search`, `brain_check_stale`,
`brain_export_markdown`, `graph_impact`, `graph_report`), and uses `trace-graph`
to evaluate `max-unreviewed-ai-callers` in `trace policy check`. Without them,
every history command still works.

```sh
trace companions status                       # are both installed and current?
trace context --path main.go "authentication" # history + memories + code relationships
trace brain remember "Use bounded authentication requests"
trace graph def greet                          # where a symbol is defined
```

Their own repositories document the full command sets:
[trace-brain](https://github.com/UseTrace-SI/trace-brain) and
[trace-graph](https://github.com/UseTrace-SI/trace-graph).

## Division of work

CLI owns captured history. Brain derives searchable memories from sessions and
turns. Graph indexes the current checkout. Platform synchronizes CLI history
and blobs; companion databases are rebuilt locally.

An approved personal connection also publishes bounded derived context snapshots
from history imports and the code index. They include source step and index time,
exclude manual/MCP-authored notes and raw database files, and are redacted before
storage. The hosted project view displays the latest snapshot. Graph describes
the checkout when indexed, rather than historical source for every turn. Legacy
Pro/Team sync does not transfer these new snapshot rows.

## Build and use

To build the companions from source, check out the three repositories next to
one another:

```sh
cd trace-cli
make companions
export PATH="$PWD/bin:$PATH"
```

In an initialized project:

```sh
trace companions refresh
trace companions status --json
trace context --path main.go "authentication" --json
trace brain remember "Use bounded authentication requests"
trace graph context --path main.go
```

CLI resolves `--repo` and runs companion plugins in that Git root, including
when started in a nested directory or another working directory. An explicit
companion `--db` still selects a custom database. `TRACE_BRAIN_BIN` and
`TRACE_GRAPH_BIN` select a companion executable directly, for a local build or
a test stub, instead of the first `trace-brain` / `trace-graph` on `PATH`.

## Automatic refresh

With compatible executables on the daemon's `PATH`, startup catches up derived
state, and successfully processed turn/session completion events queue refresh.
This includes hook and transcript events. Notifications are nonblocking and
bursts coalesce. Brain imports history without invoking an extraction agent;
Graph scans local source. Neither refresh performs network synchronization.

Use `trace companions disable-auto` and `enable-auto` for per-project control.
`TRACE_COMPANIONS=0` disables automatic work in that daemon process; manual
refresh remains available. Restart an existing daemon after changing its
`PATH` or installing/upgrading companions.

Refresh subprocesses each have a one-minute deadline. Shutdown cancels their
process groups and waits for the worker. Failures do not fail capture. Safe
operation metadata, without memory/source content, is saved under
`.trace/companions/status.json`. Saving status does not recreate a removed
worktree.

## Storage and recovery

New integrated state uses `.trace/brain/memory.db` and `.trace/graph/graph.db`.
A pre-existing `.trace-brain/memory.db` or `.trace-graph/graph.db` takes
precedence, preserving local data. Standalone use without Trace history
retains the old default; explicit `--db` overrides the default.

Standalone state folders and all `.trace` state are excluded from future CLI
snapshots, including accidentally tracked database/WAL files. Historical
keyframes are preserved. Graph respects Git ignores and excludes Trace state,
dependency trees, and secret paths from its source inventory.

After `trace sync pull --into CHECKOUT`, CLI invokes the same refresh commands
and includes their status in the result. Missing companions or rebuild failure
leave recovered history available. Run `trace companions refresh` after fixing
the problem. Graph describes the current checkout; recovery does not rewrite
Git history or provide a historical graph for every turn.

Manual memories remain local and survive repeated imports. They are not
uploaded or copied to another checkout. Derived memories rebuilt there retain
the original session/turn IDs. Recovery uses existing Platform history/blob
sync and credentials; raw companion SQLite files are not synchronized.

## Context contract

`trace context` and read-only MCP `get_context` return `steps`, `brain`, and
`graph`. Brain results contain memory source/session/turn links. Graph results
contain the canonical repository, index timestamp, symbols, and relationships.
Memory content and source signatures pass through CLI's pattern-based redaction before being
returned to an agent.

Lookup does not create databases, refresh indexes, or run extraction. Stores
refresh independently, so context immediately after an edit may describe the
previous generation. Graph exposes `indexed_at`; `trace companions status`
reports the last completed refresh.

The optional executables implement local JSON protocol **1**:

```sh
trace-brain --db DB refresh --trace-db TRACE_DB
trace-brain --db DB context --trace-db TRACE_DB --query WORDS --limit 20
trace-graph --db DB --repo ROOT refresh
trace-graph --db DB --repo ROOT context --path FILE --query WORDS --limit 20
trace-graph --db DB --repo ROOT tests --json --base COMMIT --rev COMMIT
trace-graph --db DB --repo ROOT tests --json [--rev COMMIT] -- FILE:START-END ...
```

Unified search uses the same executables for its optional sources:
`trace-brain --db DB recall WORDS` and `trace-graph --db DB --repo ROOT query
WORDS`. A missing program or index is reported per source (`unavailable`) and
never fails history search.

Responses include `protocol: 1` and `status`. Results cap memories/symbols at 50
and relations at 50; content/signatures are truncated. CLI caps stdout at 1 MiB
and stderr at 4 KiB, validates the protocol and repository scope, and discards
invalid component data. Offline lookups have a two-second deadline. Explicit
learned memory lookups allow about one minute. Statuses distinguish
`ready`, `not_installed`, `missing_index`, `needs_refresh`, `needs_embeddings`,
`unsupported_protocol`, `invalid_response`, `failed`, `timeout`, `cancelled`,
and `output_limit`. Missing companions leave history tools usable. This local
protocol is separate from cloud sync protocol 2.

CLI scopes imported memories to the current Trace source, including when a
legacy memory database contains imports from multiple projects. Manual notes
in that local database remain available. Graph queries are repository-scoped.

To include hybrid memory in assembled context, use compatible CLI and Brain
builds and select an installed local Ollama model.

```sh
trace context 'automobile checkout' --learned-model MODEL --learned-hybrid --json
```

Trace still gathers recorded turns and code context. Brain combines keyword
and vector ranks and returns the contributing ranks and any cosine score.
`brain.learned.vector_status` can report `needs_embeddings` while keyword
matches make `brain.status` ready. `--learned-min-score` filters vector
matches. Add `--learned-include-documents` to include explicitly ingested
local documents. Ordinary context and MCP `get_context` use offline retrieval.
Learned retrieval has not yet been verified with an installed model.

`trace context --format json` and `--json` both return machine-readable
context; `--json` takes precedence over the text and prompt formats.

## More companion commands

`trace graph compare --base main --head HEAD` compares symbols in two local
commits without changing dirty working files, Git history or the persistent
graph index. It applies the current and both committed exclusion policies and
returns hashes instead of raw signatures. Missing Git objects fail without
fetching. `--detect-renames` pairs uniquely matching exact-content file
relocations with the same extension, and `--detect-edited-renames` also pairs
moved files with sufficient shared content; `trace graph compare --help`
describes the current matching rules. This is a comparison of source
structure, not type-aware behavioral analysis. `trace review --with-impact`
uses the same command; see [independent review](review.md#impact-evidence-from-trace-graph).

`trace policy check` evaluates `max-unreviewed-ai-callers` by running
`trace-graph --db DB --repo ROOT query --where file=PATH --json` and
`trace-graph --db DB --repo ROOT impact SYMBOL_ID --direction callers --json`
against the repository's regular graph database (unless `--graph-impact FILE`
is passed). It fails closed whenever `trace-graph` or its index is unavailable,
invalid or returns an error.

`trace verify` and the `require-relevant-tests` rule ask Trace Graph's `tests`
command which functions changed between two commits and which tests can reach
them. It reads both commits from Git and leaves the index alone. `trace revert`
asks the same about the lines it would change: of the checkout, which the index
answers, or of a commit. An answer may be 32 MiB and take two minutes for
commits, 20 seconds for the index. Besides the statuses above, `too_old` means a
Trace Graph without this command (before 0.0.4) and `changed_file` a file that
changed after it was indexed. In each case Trace says that the tests are not
known; it never reports them as missing or passed.

`trace brain documents sync --root /path/to/docs` ingests local text files and
bounded DOCX main-body text into Brain. It uses the existing source
exclusions, redaction and local-only publication policy. Paragraph and table
text is searchable; comments, other document stories, drawings and fields are
omitted. Invalid selected parts stop the scan before the previous memory index
changes. `--dry-run` scans without reading or writing the memory database.

`trace brain mcp` and `trace graph mcp` start the companions' own MCP servers;
see [MCP server](mcp.md#companion-servers).

## Verification

`make test-companions` builds the three real binaries into a temporary
directory, captures a turn, checks automatic refresh, combined context,
redaction, project routing, and a derived rebuild in a second checkout using a
consistent history/blob fixture. Cleanup stops the daemon before removing
temporary directories. Existing sync integration tests separately verify
client/Platform transfer.
