# Terminal UI Command Center

`trace tui` opens the interactive Trace terminal command center. Running bare
`trace` with no arguments in an interactive terminal launches the same view;
in a pipe, script, or when `ACCESSIBLE=1` is set, bare `trace` prints CLI help
instead.

```sh
trace tui
```

The TUI reads local history and runs the same commands as the CLI. It works
inside an uninitialized repository and suggests `/init` or `/setup` right away.

## Layout

Every view shares a persistent three-region chrome:

- **Top bar (line 1)** — `TRACE` badge, repository name, current Git branch,
  and 7 clickable workspace tabs (`1 Hub`, `2 Timeline`, `3 Trails`, `4 Brain`,
  `5 Graph`, `6 Sync`, `7 System`).
- **Live telemetry strip (line 2)** — daemon state, cloud sync / pending rows,
  live coding agents, Brain/Graph companion status, open review findings count,
  and active spinner or status toast.
- **Persistent bottom omnibar** — focused by default in `1 Hub` and instantly
  focusable from any workspace with `/`, `:`, `Ctrl+K`, or `Ctrl+P` without
  leaving your workspace or losing scroll position.

## Zero-Memorization Omnibar Grammar

The omnibar understands six input forms:

| Input | Effect |
| --- | --- |
| `/command` | Fuzzy + synonym command palette across 3 tiers: native rich actions, every auto-discovered `trace` CLI command, and dynamic Brain/Graph companion tools. Bare `/` surfaces contextual **Suggested right now** actions for your live state |
| `@path/to/file` | Fuzzy repository file picker — inspect file history, blame, Brain memories, and Graph symbols |
| `#step` | Step picker — jump directly to a Timeline keyframe (or `#N diff`, `#N rewind`, `#N resume`, `#N fork`) |
| `$symbol` | Graph symbol picker — jump straight to callers and transitive blast radius in `5 Graph` |
| `!command` | Sandboxed shell execution in the repository (64 KiB cap, 20s timeout, automatic secret redaction, `Esc`-cancelable) |
| Plain text | Parallel unified search across History + Brain + Graph; highlight any result and press `Enter` to jump directly into Timeline, Brain, or Graph |

The omnibar supports full cursor editing (`←`/`→`, `Home`/`End`, `Ctrl+A`/`Ctrl+E`,
`Ctrl+W`, `Ctrl+U`, `Backspace`/`Delete`, safe bracketed paste) and deduplicated
command history (`Ctrl+R` or `↑` on empty input).

### Guided Forms (No Dead-End `Usage:` Toasts)

Running parameterized commands without inline arguments — `/why`, `/impact`,
`/remember`, `/review`, `/resume`, `/trail create`, `/pull`, `/rewind`, or
`/fork` — opens a compact guided form modal (`Tab`/`↑`/`↓` between fields,
`←`/`→`/`Space` to cycle options or toggle switches, `Enter` to run, `Esc` to
cancel).

## 7 Workspaces

Press `1`–`7` (or `Alt+1`–`Alt+7` while typing, or click any tab on line 1) to
switch workspaces. Press `` ` `` to toggle between `1 Hub` and your last
workspace. Press `[` / `]` (or click sub-tab labels) to switch sub-tabs.

1. **1 Hub** — Activity stream, Welcome & Quick-Launch strip (`[a]` quick-launch
   agent via `trace run`), selectable unified search results, live agent
   monitor, and toggleable Context sidebar (`Ctrl+B`). Pressing `Tab` on an
   empty omnibar jumps to `2 Timeline`.
2. **2 Timeline** — Sub-tabs:
   - **Steps**: Bounded keyframe list (`m` loads more), filter (`f`), split
     detail + diff + messages, full colorized diff (`d`/`Enter`, `n`/`N` hunk
     navigation), line blame (`w`), safe rewind dry-run preview (`r`), fork
     (`F`), resume (`u`), and PR Markdown export (`e`).
   - **Sessions & Tree**: Interactive parent/child subagent hierarchy with
     token/cost rollups, span waterfall, stuck-loop warnings, and `[u]` resume.
   - **Oplog & Undo**: Recent reversible local operations with `[u]`
     `undo --dry-run` preview & confirm and `[R]` `op restore` confirmation.
3. **3 Trails** — Sub-tabs:
   - **Trails**: Active/closed trails, `[n]` new trail form, `[R]` guided
     multi-agent `/review` form, `[g]` `trail gate`, `[s]` `trail stack`,
     `[p]` `policy check`, `[c]` `comments list`.
   - **Findings**: One-key triage (`[r]` resolve, `[d]` dismiss, `[a]` address).
   - **Evals & Stack**: Recorded eval runs, gate checks, stack, and policy rules.
4. **4 Brain** — Sub-tabs:
   - **Memories**: Searchable memories (`f`), guided `/remember` form (`n`),
     Markdown export (`e`), refresh (`R`).
   - **Facts & Drift**: `[l]` `facts list` and `[c]` `facts check-stale` against
     Graph.
   - **Consolidation**: `[v]` review, `[a]` apply, `[x]` reject, `[u]` undo.
   - **Patterns**: `[p]` learned patterns and `[e]` Markdown export.
5. **5 Graph** — Sub-tabs:
   - **Symbols**: Searchable symbol index (`f`); press `Enter` on any symbol to
     open its Impact Tree.
   - **Impact Tree**: Toggle direction (`d`: `callers`/`callees`/`both`), adjust
     depth (`+`/`-`), run `impact` (`i`), `neighbors` (`n`), or `def` (`f`).
   - **Diff Changes**: `[c]` diff symbol changes and blast radius.
   - **Audits**: Run `dead-code`, `boundaries`, `complexity`, `cochange`,
     `refresh`, or HTML/Markdown `report`.
6. **6 Sync** — Cloud connection status, `[P]` push, `[p]` dry-run preview,
   `[u]` guided pull, `[a]` auto-sync toggle, `[v]` whoami, `[L]` interactive
   login, `[X]` logout, Git Notes (`[w]` write, `[N]` push, `[V]` verify),
   daemon start/stop (`[S]`), and `[W]` web dashboard.
7. **7 System** — Sub-tabs:
   - **Agents & Config**: Interactive list of detected coding agents (`Space`
     enable/pause, `Enter` launch via `trace run`) and repository switches
     (`commit-trailer`, `notes`, `notes-intent`, `session-brief` toggled with
     `Space`, plus `otlp-endpoint` edited via guided form).
   - **Attribution & Tokens**: AI code attribution breakdown, live agents,
     `[T]` `trace tokens`, and `[A]` `trace report`.
   - **Health & GC**: Live diagnostics, `[D]` `doctor`, `[F]` `doctor --fix`,
     `[G]` `gc --dry-run` preview & confirm, and `[U]` `update-check`.

## Global Shortcuts & Safety

| Key | Action |
| --- | --- |
| `1`–`7` / `` ` `` | Switch workspace / toggle Hub ↔ last workspace |
| `[` / `]` | Switch sub-tab within active workspace |
| `/` or `Ctrl+K` | Focus the omnibar from any workspace |
| `h` / `l` | Focus left list or right detail pane |
| `j` / `k`, `↑` / `↓` | Move selection or scroll detail pane (mouse click & wheel supported) |
| `g` / `G` | Jump to top / bottom (strictly clamped) |
| `PgUp` / `PgDn` | Fast scroll (`n` / `N` jumps diff hunks in Full Diff) |
| `Y` or `/copy` | Copy active Hub card, step, diff, memory, symbol, finding, or output via OSC-52 |
| `t` / `Ctrl+T` | Cycle color theme (`dark`, `light`, `mono`) |
| `Esc` | Cancel an in-flight command, close omnibar/overlay, or clear filter/toast |
| `?` / `q` / `Ctrl+C` | Help overlay / Quit |

All rewind operations preview a dry-run plan first and confirm with an explicit
`--expect-plan <plan_id>` token. All subprocess and `!shell` output is capped
and secret-redacted before rendering.

## Environment

| Variable | Effect |
| --- | --- |
| `ACCESSIBLE=1` | Bare `trace` prints help instead of opening the TUI |
| `NO_COLOR` | Starts the TUI in the `mono` theme |
| `TRACE_BRAIN_BIN` / `TRACE_GRAPH_BIN` | Override companion executables used by the TUI and CLI |
