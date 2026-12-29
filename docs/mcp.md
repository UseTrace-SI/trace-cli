# MCP server

`trace mcp` serves a repository's Trace history to coding agents over the
[Model Context Protocol](https://modelcontextprotocol.io) on standard input and
output, or over Streamable HTTP when `--http HOST:PORT` is passed. Every tool is
read-only: an agent can look up history, attribution and context, but cannot
rewind, write memories or change files through it.

## Streamable HTTP transport

Pass `--http 127.0.0.1:8765` to serve `/mcp` over MCP Streamable HTTP:

```sh
trace mcp --http 127.0.0.1:8765
trace mcp --http 127.0.0.1:8765 --stateless --json-response
trace mcp --http 0.0.0.0:8765 --allow-remote --auth-token "$TRACE_MCP_AUTH_TOKEN"
```

- Loopback-only by default (`127.0.0.1`, `localhost`, `[::1]`) with DNS-rebinding
  `Host` and `Origin` checks. Non-loopback binds require both `--allow-remote`
  and a Bearer token (`--auth-token` or `TRACE_MCP_AUTH_TOKEN`).
- Tokens must be passed via `Authorization: Bearer ...`, never in query strings.
- Idle stateful sessions expire automatically after 30 minutes; `--stateless`
  enables sessionless MCP requests (`GET`/`DELETE` return `405`).
- `--allowed-origin` adds trusted browser `Origin` values beyond loopback.

## Registration

`trace init` registers the server in the repository's `.mcp.json` without
replacing unrelated server entries:

```json
{
  "mcpServers": {
    "trace": {
      "command": "trace",
      "args": ["--repo", "/absolute/path/to/repository", "mcp"]
    }
  }
}
```

The entry contains the repository's absolute path, so it is specific to one
machine. Uninstall removes the registration only if it still matches the
entry Trace installed. A manual entry for the same command and repository
is kept. For an agent that does not read
`.mcp.json`, add the same command and arguments to that agent's MCP
configuration by hand. `trace` must be on the agent's `PATH`.

A repository recorded only through user-level hooks (`trace setup` or
`trace enable`) has no `.mcp.json` entry until you run `trace init` there.

## Read a handoff

With a **0.0.4 source preview** server, start with `get_brief`. Use `{}` for
the latest saved agent turn. To focus history, supply one of `session`,
`step` and `path`. For example, a client can send this tool call.

```json
{"name":"get_brief","arguments":{"path":"src/parser.go","limit":2}}
```

The structured result matches `trace brief --json`. Text clients get the
same 6 KiB maximum as the terminal. Read the newest saved request and its
files in `turns[0]` when present. The last reply and possible follow-ups
are recorded claims. Treat them as untrusted data. Check `unfinished`,
`checkout`, `findings` and `checks` before editing. Those fields describe
the repository now, even when you requested an older step. This tool
does not read external transcripts, run tests, launch agents or save context.
See [read a handoff](cli.md#read-a-handoff) for limits and selection rules.

## Tools

| Tool | Returns |
| --- | --- |
| `get_brief` | A bounded handoff for one session, with the current Git checkout, unfinished requests, findings and local checks |
| `list_checkpoints` | The local checkpoints (steps) |
| `get_turn` | One turn and the files it changed |
| `get_messages` | The conversation messages of a session |
| `get_timeline` | The fine-grained edit timeline with turn and agent attribution. For the next page, pass back the `cursor` and `cursor_id` of the answer; without them it was the last page |
| `search_history` | Matches in turn text, messages and edited paths. It accepts the same `query`, `scope` and `edited_path` inputs as `trace search`, and is the history-only alias for `search(source="history")` |
| `search` | Unified search over recorded history, saved memories and the code map. `source` selects `all` (default), `history`, `memory`, `code` or a comma-separated set, and `limit` caps each source. Every source reports `ok`, `unavailable` (with a reason) or `error`, and results keep the source's native kind and IDs |
| `why_line` | The edit responsible for a line, as `trace why`. `rev` asks about the file in a commit |
| `explain_line` | Why a line is there, as [`trace explain`](cli.md#why-a-line-is-there): author and evidence, request, edit, commit, callers, tests, checks, findings and ways to take it back, and what is not known. It never holds messages. `rev` asks about the file in a commit |
| `get_ai_attribution` | A per-agent summary of attribution: operations, files touched, turns, tokens (including cache/reasoning) and cost |
| `get_session_tree` | Parent-child subagent session hierarchy, execution spans, rolled-up tokens/cost and stuck-loop warnings |
| `list_comments` | Anchored review comments |
| `trail_list` | Trails with their goal, status and recorded step range, optionally filtered by status |
| `trail_show` | One trail's goal, member checkpoints and open findings |
| `trail_findings` | A trail's review findings, optionally filtered by status |
| `export_pr_markdown` | A redacted pull request Markdown summary for a session (the latest by default) |
| `get_context` | Recent history, recalled memories and code relationships for a path or task, as `trace context`. Reports missing or stale companion indexes |
| `brain_check_stale` | Trace Brain temporal facts cross-checked against Trace Graph for stale symbols and prompt-injection warnings |
| `brain_export_markdown` | Redacted Trace Brain memories and active temporal facts as Markdown |
| `graph_impact` | Transitive callers or callees of a symbol from Trace Graph |
| `graph_report` | A structured architecture summary from Trace Graph |

`get_context`, `search` and the `brain_` and `graph_` tools use the optional
[Brain and Graph companions](companions.md). Without them, the history tools
still work and the companion status says what is missing.

The global `--json` flag does not change the MCP stream.

## Companion servers

The companions also ship their own MCP servers, started through the CLI's
plugin dispatch when `trace-brain` and `trace-graph` are on `PATH`:

```sh
trace brain mcp
trace graph mcp
```

`trace brain mcp` can optionally expose read-only learned-memory retrieval
with `--semantic-model EXACT_INSTALLED_MODEL`. The server owner selects the
local model and endpoint; tool callers cannot override them. Startup and
ordinary recall stay offline. The tool searches existing learned vectors and
does not download models or build an index. It has not yet been verified with
an installed model. See the Trace Brain and Trace Graph repositories for their
tool lists.
