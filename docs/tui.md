# Terminal UI

`trace tui` is Trace for people: a terminal screen that works like a coding
agent, with a transcript, one status line and a prompt. Running bare `trace` in
an interactive terminal opens the same view; in a pipe, in a script or with
`ACCESSIBLE=1`, bare `trace` prints CLI help instead.

Agents do not use this view. They have the CLI with `--json`, `trace agent-help`
and the [MCP server](mcp.md).

```sh
trace tui
```

The TUI reads local history and runs the same commands as the CLI. It works
inside an uninitialized repository and suggests `/init` right away.

## Layout

- **Home (`1 Hub`)** shows the logo, the next useful step and recent turns.
  Once you run something, it becomes a transcript of commands and results.
- **Status line** above the prompt: project and branch on the left, recording
  and account state on the right. Progress and messages appear here too.
- **Prompt**: type a question, or start with `/`, `@`, `#`, `$` or `!`.
- **Other screens** (`2 Timeline` to `7 System`) open with `Alt+1` to `Alt+7`,
  `Tab` or their command, and show their tabs at the top. Press `/`, `:`,
  `Ctrl+K` or `Ctrl+P` there for the prompt, and `` ` `` to go back home.

`Ctrl+B` shows a sidebar with counts and live agents on Home. `?` opens help.

## Account

`/account` is the one place for your connection to the Trace platform:

| You want to | Do this |
| --- | --- |
| Sign in | `/login`, or **Sign in** in `/account`. Trace shows a one-time code and opens your browser; approve it there |
| Connect one project only | `/connect` |
| Start recording after the first sign-in | **Turn on recording**. Nothing uploads before that |
| Upload now, or turn automatic upload on or off | **Sync now**, **Turn on/off automatic upload** |
| See what an upload would send | **Preview the upload** |
| Open the dashboard | **Open dashboard** |
| Sign out | `/logout`, or **Sign out**. Trace asks first, then revokes access on the server |

While waiting for approval, `enter` opens the browser again, `c` copies the
code, `u` copies the link and `Esc` cancels. Over SSH, open the link on any
device. Signing in is optional; everything else works offline.

### Review an upload

`P`, `/push`, `/sync push`, `/checkpoint push` and **Sync now** run a local
preview first. Turning automatic uploads on for a project also asks first.
Press `y` to proceed, or `n` or `Esc` to cancel. Pressing `Enter` does
nothing here. If the preview fails or you cancel it, Trace stops the action.
Trace checks the saved project, service, account connection and mode again
before sending or enabling uploads. If the destination changed, review the new
preview. Turning automatic uploads off takes effect without a preview.

Use `p` on the Sync screen or `/sync-preview` for the preview alone. Counts
cover local history, including data already sent. They can change as you work.
The scan checks up to 1 MiB per distinct file version and 20 MiB in total.
Review the paths it flags. A clean scan cannot guarantee the absence of secrets.
Source files are sent as recorded. Cancelling a manual push leaves any existing
automatic uploads enabled.

## Prompt

The prompt understands six forms of input:

| Input | Effect |
| --- | --- |
| `/command` | Fuzzy + synonym command palette across 3 tiers: native rich actions, every auto-discovered `trace` CLI command, and dynamic Brain/Graph companion tools. Bare `/` surfaces contextual **Suggested right now** actions for your live state |
| `@path/to/file` | Fuzzy repository file picker — inspect file history, blame, Brain memories, and Graph symbols |
| `#step` | Step picker — jump directly to a Timeline keyframe (or `#N diff`, `#N rewind`, `#N resume`, `#N fork`) |
| `$symbol` | Graph symbol picker — jump straight to callers and transitive blast radius in `5 Graph` |
| `!command` | Run a command in the system shell with your permissions, starting in the repository. Output has a 64 KiB cap and best-effort redaction. Press `Esc` to cancel. The timeout is 20 seconds |
| Plain text | Parallel unified search across History + Brain + Graph; highlight any result and press `Enter` to jump directly into Timeline, Brain, or Graph |

Only run shell commands you trust. They can access files outside the repository
and use the network. For example, `!trace sync push` runs the CLI directly
and skips the terminal UI's upload confirmation.

A search can still show results when a source is missing or fails. The notice
under the results names which parts of the search were incomplete. For example,
a missing Graph index leaves matches from History and Brain selectable.

The prompt supports full cursor editing (`←`/`→`, `Home`/`End`, `Ctrl+A`/`Ctrl+E`,
`Ctrl+W`, `Ctrl+U`, `Backspace`/`Delete`, safe bracketed paste) and deduplicated
command history (`Ctrl+R` or `↑` on empty input).

### Guided Forms (No Dead-End `Usage:` Toasts)

Running parameterized commands without inline arguments — `/explain`, `/why`, `/impact`,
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
   empty prompt jumps to `2 Timeline`.
2. **2 Timeline** — Sub-tabs:
   - **Steps**: Bounded keyframe list (`m` loads more), filter (`f`), split
     detail + diff + messages, full colorized diff (`d`/`Enter`, `n`/`N` hunk
     navigation), explain a line (`w`), safe rewind dry-run preview (`r`), fork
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
   `[u]` guided pull, `[a]` auto-sync toggle, `[v]` whoami, `[A]` account and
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
| `/` or `Ctrl+K` | Open the prompt from any screen |
| `h` / `l` | Focus left list or right detail pane |
| `j` / `k`, `↑` / `↓` | Move selection or scroll detail pane (mouse click & wheel supported) |
| `g` / `G` | Jump to top / bottom (strictly clamped) |
| `PgUp` / `PgDn` | Fast scroll (`n` / `N` jumps diff hunks in Full Diff) |
| `Y` or `/copy` | Copy active Hub card, step, diff, memory, symbol, finding, or output via OSC-52 |
| `t` / `Ctrl+T` | Cycle color theme (`dark`, `light`, `mono`) |
| `Esc` | Cancel an in-flight command, close the prompt or panel, or clear filter/toast. A command that changes files or history, such as a rewind, always runs to its end |
| `?` / `q` / `Ctrl+C` | Help overlay / Quit. While a command changes files or history, press it twice; the command finishes by itself |

All rewind operations preview a dry-run plan first and confirm with an explicit
`--expect-plan <plan_id>` token. All subprocess and `!shell` output is capped
and secret-redacted before rendering.

## Environment

| Variable | Effect |
| --- | --- |
| `ACCESSIBLE=1` | Bare `trace` prints help instead of opening the TUI |
| `NO_COLOR` | Starts the TUI in the `mono` theme |
| `TRACE_BRAIN_BIN` / `TRACE_GRAPH_BIN` | Override companion executables used by the TUI and CLI |
