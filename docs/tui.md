# Terminal UI

`trace tui` opens an interactive terminal view of a repository's Trace
history. Running `trace` with no arguments in an interactive terminal opens
the same view; in a pipe or script, bare `trace` prints help instead.

```sh
trace tui
```

The TUI reads local history and runs the same commands as the CLI. It works in
a repository that is not initialized yet and offers `/init` there.

## Layout

The default view is a composer stream with a context sidebar:

- the header shows the repository, daemon state, whether sync is configured
  and how many agents are live;
- the main pane starts with a quick start checklist (repository initialized,
  daemon and hooks, optional sync) and recent activity;
- the sidebar shows step and session counts, Brain and Graph status, the
  share of agent-attributed edits and live agents. `Ctrl+B` toggles it;
- the composer at the bottom accepts four kinds of input.

| Input | Effect |
| --- | --- |
| Plain words | Search recorded history, Brain memories and the Graph code map for those words. No model is called |
| `@path/to/file` (optionally followed by words) | Inspect one file; typing `@` opens a file picker |
| `/command` | Run a slash command; typing `/` or pressing `Ctrl+K` opens autocomplete |
| `!command` | Run a shell command in the repository with your own permissions and show its output |

In the composer, `Tab` on an empty line opens the tabs described below,
`Ctrl+R` recalls earlier commands, `Ctrl+L` clears the stream, `Ctrl+T`
switches the theme and `Ctrl+C` quits.

## Tabs

`/timeline`, `/brain`, `/graph`, `/sync` and `/stats` switch to the five tabs;
`/stream` returns to the composer. Inside a tab:

| Key | Action |
| --- | --- |
| `1`-`5` or `Tab` | Switch tabs (Timeline, Brain, Graph, Sync, Stats) |
| `h` / `l` | Focus the left list or the right detail pane |
| `j` / `k`, arrow keys | Move the selection or scroll the detail pane; the mouse wheel also works |
| `PgUp` / `PgDn` | Scroll detail, diff or output quickly |
| `f` | Filter the current tab |
| `/` or `Ctrl+P` | Open the command bar with autocomplete |
| `d` or `Enter` | Show the full colorized diff of the selected step (Timeline) |
| `w` | Enter `file:line` to see the responsible step and its recorded messages, as `trace why` |
| `r` | Preview a rewind as a dry run (`y` full, `c` code only) |
| `e` | Export (Timeline: pull request Markdown; Brain: Markdown; Graph: HTML report) |
| `P` | Upload local history, as `trace sync push` |
| `R` / `D` | Refresh Brain and Graph / run `trace doctor` |
| `t` | Switch theme (dark, light, mono); `Ctrl+T` in the composer |
| `?`, `Esc`, `q` | Help, back, quit |

## Slash commands

| Group | Commands |
| --- | --- |
| History | `/why <file:line>`, `/show [step]`, `/diff`, `/rewind [step]`, `/rewind-code [step]`, `/rewind-undo [safety-step]`, `/fork [step]`, `/export-pr`, `/copy`, `/filter <text>`, `/clear` |
| Brain and Graph | `/brain [query]`, `/remember <note>`, `/brain-facts`, `/brain-stale`, `/brain-export`, `/graph [query]`, `/graph-report` |
| Sync and sign-in | `/login`, `/logout`, `/whoami`, `/push`, `/pull <dir>`, `/sync`, `/sync-preview`, `/auto-sync on\|off` |
| Views | `/stream`, `/sidebar`, `/timeline`, `/stats`, `/stats-ai` |
| System | `/init`, `/enable`, `/disable`, `/agents`, `/refresh`, `/doctor`, `/theme [dark\|light\|mono]`, `/help`, `/quit` |

The rewind commands show a dry-run preview first. Brain and Graph commands
need the [companions](companions.md) installed.

## Environment

| Variable | Effect |
| --- | --- |
| `ACCESSIBLE=1` | Bare `trace` prints help instead of opening the TUI, for screen readers and plain terminals |
| `NO_COLOR` | Starts the TUI in the mono theme |
