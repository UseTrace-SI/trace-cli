# MCP server

`trace mcp` serves a repository's Trace history to coding agents over the
[Model Context Protocol](https://modelcontextprotocol.io) on standard input and
output. Every tool is read-only: an agent can look up history, attribution and
context, but cannot rewind, write memories or change files through it.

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
machine. `trace uninstall` removes it. For an agent that does not read
`.mcp.json`, add the same command and arguments to that agent's MCP
configuration by hand. `trace` must be on the agent's `PATH`.

A repository recorded only through user-level hooks (`trace setup` or
`trace enable`) has no `.mcp.json` entry until you run `trace init` there.

## Tools

| Tool | Returns |
| --- | --- |
| `list_checkpoints` | The local checkpoints (steps) |
| `get_turn` | One turn and the files it changed |
| `get_messages` | The conversation messages of a session |
| `get_timeline` | The fine-grained edit timeline with turn and agent attribution |
| `search_history` | Matches in turn text, messages and edited paths. It accepts the same `query`, `scope` and `edited_path` inputs as `trace search`, and is the history-only alias for `search(source="history")` |
| `search` | Unified search over recorded history, saved memories and the code map. `source` selects `all` (default), `history`, `memory`, `code` or a comma-separated set, and `limit` caps each source. Every source reports `ok`, `unavailable` (with a reason) or `error`, and results keep the source's native kind and IDs |
| `why_line` | The edit responsible for a line, as `trace why` |
| `get_ai_attribution` | A per-agent summary of attribution: operations, files touched, turns and tokens |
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
