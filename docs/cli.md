# CLI reference

This page lists every `trace` command and explains the ones that need more
than a line. `trace --help` and `trace <command> --help` print the full flag
list of the installed version.

- Global flags: `--repo PATH` selects a repository instead of the current
  directory; `--json` requests machine-readable output where a command
  supports it.
- Step arguments are the numbers shown by `trace log`.
- The installer and the Homebrew formula also install `trc` as a second name
  for `trace`.
- Running `trace` with no arguments in an interactive terminal opens the
  [terminal UI](tui.md); elsewhere it prints help.

Contents: [commands](#commands) · [search and line lookup](#search-and-line-lookup) ·
[Agent Trace export](#agent-trace-export) ·
[Markdown session export](#markdown-session-export) ·
[pull request provenance](#pull-request-provenance) ·
[importing other tools' attribution](#importing-other-tools-attribution) ·
[commit trailers](#commit-trailers) · [safe restore workflow](#safe-restore-workflow) ·
[cross-agent resume](#cross-agent-resume) · [independent review](#independent-review) ·
[signing in and sync](#signing-in-and-sync) · [experimental commands](#experimental-commands) ·
[automation](#automation) · [environment variables](#environment-variables)

## Commands

### Set up and maintain

| Command | Purpose |
| --- | --- |
| `trace init [--agent NAME] [--if-needed]` | Set up local history, an agent adapter, the MCP entry and the Git hooks in one repository. The default agent is `claude-code`. `trace init --if-needed` does nothing when the repository is already initialized, so it is safe in scripts |
| `trace setup [--agent NAME,...] [--remove]` | Install or remove user-level integrations for selected agents (default `claude-code` and `codex`) |
| `trace enable [AGENT ...] [--agent NAME,...] [--all]` | Enable user-level integrations across projects and resume recording |
| `trace disable [AGENT ...] [--agent NAME,...]` | Pause recording and automatic uploads across projects, or for the named agents, without removing the login or history |
| `trace agents` | List user-level integrations with their detected, configured and paused state |
| `trace agent show [NAME]` | Show what Trace records for each agent, its main limit and the latest live check with the real agent, per system |
| `trace agent add NAME [--force]` | Enable one more agent adapter in an initialized repository |
| `trace agent remove NAME` | Remove one agent adapter and its installed hooks |
| `trace status` | Show daemon, session and storage status, and what the recording of the last seven days is missing. `--json` has it as `gaps_7_days` (`turns_without_prompt`, `files_changed_while_not_running`, `files_changed_without_a_tool_call`, `files_changed_by_either_of_two_sessions`, `files_not_stored`), `events_dropped` and `events_failed` |
| `trace doctor [--bundle FILE] [--fix]` | Check setup, hook executables, store size against `TRACE_MAX_STORE_BYTES`, recently dropped or failed hook events, and the same gaps as `trace status`. `--fix` rewrites missing or versioned hook executables; the bundle contains check results, not daemon log contents |
| `trace gc [--keep-days N] [--dry-run]` | Remove expired history and unused blobs. The daemon also runs it automatically with the default 30-day retention at most once a day (hourly while `.trace` exceeds `TRACE_MAX_STORE_BYTES`, default 5 GiB), never while sync is configured; `TRACE_AUTO_GC=0` turns that off |
| `trace clean [--force]` | Preview removal of unlinked local history; apply with `--force`. Baseline and commit-linked keyframes are preserved |
| `trace config get\|set commit-trailer [on\|off]` | Opt in to (or out of) `Trace-Turn:` [commit trailers](#commit-trailers); off by default |
| `trace config get\|set notes [on\|off]` | Opt in to (or out of) automatic [commit notes](#commit-notes); off by default |
| `trace config get\|set notes-intent [on\|off]` | Opt in to (or out of) each turn's one-line [intent](#turn-intent) in [commit notes](#commit-notes); off by default |
| `trace config get\|set session-brief [on\|off]` | Turn the [session brief](#session-brief) a new Claude Code, Codex or Antigravity CLI session gets on or off; on by default for repositories initialized since 0.0.3 |
| `trace config get\|set otlp-endpoint [URL\|off]` | Set or clear the repository's default OTLP/HTTP traces collector URL used by `trace export --format otlp`; off by default |
| `trace configure` | View or interactively change the repository settings |
| `trace uninstall [--purge]` | Remove the repository's integrations, MCP entry, Git hooks and `trace notes setup` config and stop the daemon; `--purge` also deletes `.trace/` |
| `trace update-check` | Check the hosted stack manifest for a newer release, yanked versions and advisories; see [Updates and upgrades](#updates-and-upgrades) |
| `trace upgrade [--version VERSION] [--dry-run] [--yes]` | Upgrade with the method Trace was installed with, or print the exact command; see [Updates and upgrades](#updates-and-upgrades) |
| `trace version` / `trace --version` | Print build version, commit and date; `trace version --json` prints the [capability manifest](#capability-manifest) |
| `trace completion bash\|zsh\|fish\|powershell` | Print a shell completion script |

The agent names accepted by `init`, `setup` and `agent add` are listed in
[agent integrations](agents.md). `trace agent remove` removes only the named
adapter; `trace uninstall` removes all integrations of the repository.

`trace init` also merges `post-commit` and `post-rewrite` blocks into the repository's Git hooks so commits, amends and rebases are linked to steps. An existing shell hook keeps its name and contents; the block is inserted after its first line and removed by `trace uninstall`. Other existing hooks are renamed with a `.pre-trace` suffix and run first; `post-rewrite` hooks still receive their input. When `core.hooksPath` points inside the working tree (tracked team hooks, or a manager such as husky), Trace leaves those files unchanged and prints the lines to add yourself (`git_hook_setup` in `--json` output).

### Inspect history

| Command | Purpose |
| --- | --- |
| `trace log` | List keyframes (steps) |
| `trace revert STEP\|TURN [--file PATH] [--worktree\|--apply --expect-plan ID\|--branch NAME] [--rev COMMIT]` | Take back what one turn changed and keep all later work; see [below](#take-back-one-turn) |
| `trace show STEP\|TURN` | Show a turn and its file diff. A turn is an ID or a `trace://turn/ID` reference, as `why`, `blame` and `verify` print it |
| `trace diff STEP STEP [--content]` | Compare two keyframes |
| `trace why FILE:LINE [--rev COMMIT] [--all] [--messages] [--with-imported]` | Find the change responsible for a line and optionally show its conversation or imported evidence |
| `trace explain FILE:LINE\|ADDRESS [--rev COMMIT] [--fetch] [--conversation] [--with-imported]` | Say why a line is there: author, request, edit, commit, callers, tests, checks and how to take it back; see [below](#why-a-line-is-there) |
| `trace blame FILE [--with-imported]` | Show the origin, commit, confidence and rewrites of every line |
| `trace search [TERMS...] [--source all\|history,memory,code] [--compact] [--scope all\|turns\|messages] [--edited-path GLOB] [--limit N]` | Search history, memories and the code map |
| `trace messages [--step N] [--session ID] [--limit N] [--offset N]` | Read recorded conversation, optionally filtered and paged |
| `trace sessions [--limit N] [--tree] --json` | List recent agent sessions and token totals, or (`--tree`) parent-child subagent hierarchies with span waterfalls and stuck-loop warnings |
| `trace turns --session ID [--limit N] --json` | List recent turns in a session with their keyframe steps |
| `trace activity [--days N]` | Summarize local turns, sessions, changed files and agent activity |
| `trace dispatch [--limit N]` | Print a chronological summary of recent local turns, without generating new text |
| `trace report [--rev COMMIT\|A..B] [--since 30d\|DATE\|all] [--path P] [--depth N] [--format text\|json\|markdown]` | Report the AI share of committed lines by agent, model and path, how long AI lines last, and acceptance; see [AI-share report](#ai-share-report) |
| `trace verify [--rev BASE..HEAD] [--github DIR] [--tests PATH --tests-commit COMMIT] [--approved] [--format text\|json\|markdown\|sarif] [--save DIR]` | Say whether a change is proven ready to review: required checks on its last commit, [tests of the changed code](#tests-of-the-changed-code), policy, approval, open findings and who wrote the lines |
| `trace policy check --rev BASE..HEAD [--approved] [--policy FILE\|--policy-rev REV] [--graph-impact FILE] [--format text\|json\|sarif]` | Check the lines a range added against the committed `.trace-policy`; exits 2 when a rule is broken; see [Policy check](#policy-check) |
| `trace stats [--ai-attribution]` | Summarize local history, optionally with per-agent code attribution |
| `trace tokens` | Analyze token usage across sessions and keyframes |
| `trace timeline` | Show the fine-grained edit timeline |
| `trace dag` | Show the causal graph of edits |
| `trace experts [--path PREFIX]` | Rank agents by recorded provenance for code scopes |
| `trace trail create\|list\|show\|update\|close\|extend\|open\|review\|findings\|finding\|eval\|evals\|gate\|stats\|stack` | Group recorded history under a goal, open a trail worktree (`open [--branch] [--dir] [--agent] [--no-launch]`), attach review findings and eval evidence, and inspect their acceptance or stacked pull requests (`show` includes findings; `review [--format text\|markdown\|sarif]`, `findings [--status]`, `findings github --github-pr…`, `finding resolve\|dismiss\|address\|resolve-github`, `eval --name NAME -- CMD`, `evals`, `gate`, `stats [--trail ID]`, `stack [--local]`) |
| `trace evidence push\|fetch\|list\|export\|import\|approve\|request-changes\|withdraw` | Share findings, check results, authorship counts and decisions about a change, without prompts, messages or code; see [sharing review evidence](evidence.md) |
| `trace comments add FILE LINE BODY...` / `trace comments list [FILE]` | Manage review comments anchored to lines |
| `trace context [QUERY] [--path FILE]` | Combine history, memory and code context; see [companions](companions.md) |
| `trace brief [--session ID\|--step N\|--path FILE] [--limit N]` | [Read a handoff](#read-a-handoff) for a saved session alongside the current checkout, open work and local checks |
| `trace tui` | Open the [terminal UI](tui.md) |
| `trace dashboard [--port N] [--line FILE:LINE] [--review]` | Open [line history](#line-history), handoffs or shared attribution on 127.0.0.1. The printed URL sets an HttpOnly, SameSite=Lax cookie for this launch. The server checks the host and renders history as text. |

### Command groups

`trace --help` lists commands by what they are for. These groups collect the
commands about one thing; the flat commands above keep working.

| Command | Purpose |
| --- | --- |
| `trace session list\|info\|current\|tokens\|intents\|resume` | List sessions, show one session's state, steps, files and tokens, or continue it. `current` shows the session of the agent that runs it (Claude Code and Codex), or else the most recent one, and says which |
| `trace session stop SESSION\|--all` | Mark a session that never ended as ended, and close its unfinished turn with what it changed. It does not stop the agent, and the session becomes active again if the agent goes on |
| `trace session attach CLAUDE_SESSION_ID [--path FILE]` | Add the redacted conversation of a Claude Code session that ran in this repository without Trace. It creates no steps, so it can be read and searched but not rewound to; `trace undo` removes it |
| `trace checkpoint list\|explain\|diff\|search\|tokens\|rewind\|resume\|push` | Work with saved steps |
| `trace recap [--day\|--week\|--month\|--90]` | Recap recent turns, sessions, changed files, tokens and what was worked on, offline |
| `trace auth login\|logout\|status` | The account commands |
| `trace agent list\|add\|remove` | The agents Trace records |
| `trace trail ready\|reopen\|resume ID` | Move a trail to review, open it again, or continue it from its latest step |
| `trace trail finding list\|show` | Read a trail's findings, and everything that was said about one |
| `trace trail finding resolve\|dismiss\|reopen TRAIL FINDING [--reason TEXT]` | Close a finding or open it again, also one that a teammate [shared](evidence.md) |
| `trace doctor bundle [FILE]` / `trace doctor logs [--tail N] [--follow]` | Save the check results for a bug report (no log contents), or show the recorder's log |
| `trace labs` | List the experimental commands |

### Restore, branch and continue

| Command | Purpose |
| --- | --- |
| `trace rewind STEP [--files GLOB] [--code-only] [--dry-run]` | Restore a snapshot, saving a safety step first; see [safe restore workflow](#safe-restore-workflow) |
| `trace rewind --undo [SAFETY_STEP] [--dry-run]` | Undo the last or selected rewind while preserving unrelated edits |
| `trace undo [--dry-run]` | Undo the last reversible operation in the local operation log |
| `trace op log [--limit N] [--json]` | List recent mutating local operations, newest first |
| `trace op show ID [--json]` | Show one logged operation and whether it can be undone |
| `trace op restore ID [--json]` | Restore the state before one logged operation |
| `trace fork STEP [--agent NAME] [--name SUFFIX] [--no-launch]` | Create a Git worktree at a step |
| `trace resume STEP\|SESSION [--agent NAME] [--fork [--name SUFFIX]] [--rewind\|--no-rewind] [--preview] [--no-launch] [--step\|--session] [--max-context-bytes N]` | Continue a recorded session in the same or another agent; see [cross-agent resume](#cross-agent-resume) |
| `trace review ...` | Review changes with independent headless agents; see [independent review](review.md) |
| `trace run [AGENT] [--list] [--prompt TEXT]` | Launch an enabled agent interactively (with an interactive picker when multiple agents are configured), list launchable agents (`--list`), or run one headless agent prompt (`--prompt`); see [headless launchers](agents.md#preview-headless-launchers) |
| `trace acp -- AGENT [ARGS...]` | Record an Agent Client Protocol agent launched by an editor; see [ACP](acp.md) |

### Export and import

| Command | Purpose |
| --- | --- |
| `trace export --format agent-trace [--rev COMMIT\|A..B] [--out FILE]` | Export line attribution as [Agent Trace](https://agent-trace.dev) JSONL (stdout without `--out`) |
| `trace export --format markdown --out DIR [--session ID]` | Write one redacted Markdown file per session: prompts, last response per turn, files touched |
| `trace export --format pr-markdown --rev RANGE [--out FILE]` | Export pull request line attribution and keyframe steps as Markdown |
| `trace export --format pr-markdown --github-pr FILE [--out FILE]` | Export attribution with the GitHub PR identity and exact revisions |
| `trace export --format pr-markdown --github-pr-url URL [--out FILE]` | Read current PR metadata with GitHub CLI and export attribution for its exact local revisions |
| `trace export --format otlp [--out FILE] [--endpoint URL] [--session ID] [--include-content]` | Export OpenTelemetry OTLP/HTTP JSON traces to a file, stdout (`--out -`), or an OTLP collector endpoint (`--endpoint`, `config set otlp-endpoint`, or `OTEL_EXPORTER_OTLP_*`) |
| `trace export --format bundle --out FILE [--include-excluded-history]` / `trace handoff [--out FILE] [--include-excluded-history]` | Write a portable history bundle. Earlier snapshots of since-excluded credential files are left out and listed unless the flag keeps them |
| `trace notes write [--rev COMMIT\|A..B] [--dry-run] [--force]` | Attach each commit's attribution as a Git note under `refs/notes/trace`; see [commit notes](#commit-notes) |
| `trace notes show [COMMIT]` | Print a commit's Trace note |
| `trace notes github [--branch NAME] [--write]` | Preview or create a signed GitHub Actions workflow for squash attribution (source preview) |
| `trace notes fetch [REMOTE]` | Fetch a remote's Trace notes (default `origin`) and merge them into yours; a local note wins on conflict |
| `trace notes push [REMOTE] [--dry-run]` | Fetch and merge the remote's notes, then push `refs/notes/trace` to it without forcing |
| `trace notes verify [--rev COMMIT\|A..B] [--strict]` | Check the signatures of commits' notes; fails on an invalid signature, and with `--strict` on unsigned notes or untrusted keys |
| `trace notes carry --from BASE..HEAD [--to COMMIT\|A..B] [--include-unverified] [--force] [--dry-run]` | Build notes for the commits a squash or rebase merge made from the pull request's notes |
| `trace keys export` | Print this install's public note signing key as a `.trace-keys` line, creating the key if needed |
| `trace notes setup [REMOTE] [--dry-run] [--remove]` | Make a plain `git fetch` bring in the remote's notes next to yours, and keep notes across amend and rebase |
| `trace import --bundle FILE` | Import a history bundle; see [recover history](sync.md#recover-history) |
| `trace import --from git-ai` | Read git-ai authorship notes (`refs/notes/ai`) read-only as attribution hints for Agent Trace export |
| `trace import --from agent-trace --path FILE` | Read [Agent Trace](https://agent-trace.dev) records another tool wrote as attribution hints for `why`, `blame` and `report` with `--with-imported` |
| `trace import --from aider [--path FILE\|DIR]` | Backfill Aider chat history (default `.aider.chat.history.md`, falling back to `.aider.input.history`) as sessions and turns |
| `trace import --from continue [--path FILE\|DIR]` | Backfill Continue session JSON (default `.continue/sessions` in the repository, then `~/.continue/sessions`) as sessions and turns |

### Companions, MCP and plugins

| Command | Purpose |
| --- | --- |
| `trace mcp [--http ADDR] [--stateless] [--json-response] [--auth-token TOKEN] [--allowed-origin ORIGIN] [--allow-remote]` | Serve read-only [MCP tools](mcp.md) over stdio (default) or Streamable HTTP at `/mcp` |
| `trace agent-help [--write FILE]` | Print a command and MCP guide for coding agents. In the 0.0.4 source preview, `--write` creates a new file and preserves any existing instructions. |
| `trace companions status\|refresh\|enable-auto\|disable-auto` | Manage the optional [Brain and Graph](companions.md) integration |
| `trace brain ...`, `trace graph ...` | Run the companion programs `trace-brain` and `trace-graph` when they are on `PATH` |
| `trace plugin install\|list\|run\|remove\|prune\|trust\|untrust` | Verify and manage signed offline [plugin bundles](plugins.md) |

### Hosted account and sync

| Command | Purpose |
| --- | --- |
| `trace login [--endpoint URL] [--device NAME] [--no-browser]` | Sign this computer in with a short code entered on the website; `--status` shows the saved login |
| `trace login --remote OWNER/REPO --mode pro\|team --endpoint HTTPS_URL [--auto-sync] [--device-auth]` | Legacy GitHub-backed sync: sign in with GitHub in a browser and optionally opt into background upload |
| `trace connect [--remote NAME] [--endpoint URL] [--no-browser] [--preview]` | Approve a private connection between this repository and your hosted dashboard |
| `trace whoami [--offline]` | Show the active login and connection status |
| `trace logout [--project] [--offline]` | Revoke this computer's login and clear saved sync credentials |
| `trace sync [--watch] [--dry-run]` | Upload local history to the configured sync server; `--dry-run` previews the upload |
| `trace sync status` | Show sync configuration and progress |
| `trace sync push [--dry-run]` | Upload local history once |
| `trace sync pull --into PATH` | Recover synced history into a fresh Git checkout |
| `trace sync enable-auto` / `trace sync disable-auto` | Turn background sync on or off for this repository |
| `trace api PATH [--method M] [--input FILE]` | Make an authenticated request to the hosted service |
| `trace cloud-run ...` | Experimental remote jobs; see [cloud-run](cloud-run.md) |

Three commands are hidden from `trace --help` because agents and hooks call
them, not people: `trace hook AGENT EVENT` (the entry point of every agent
hook), `trace daemon start|stop` (the daemon is started by `trace init` and by
any hook) and `trace worktree gc [--dry-run]` (removes eligible Trace-created
worktrees; one whose commit is on no branch or tag is kept and listed, because
removing it would lose the commit).

## Search and line lookup

`trace search` checks recorded prompts, reasoning, and messages by default. Each word must match; use `|` within a word for alternatives, as in `trace search deadlock\|panic sqlite`. `--scope turns` searches prompts and reasoning; `--scope messages` searches conversation messages. `--edited-path 'src/**'` filters turns by paths recorded in their edits and can be used without search words. Search is case-insensitive. History results come newest first; `--rank relevance` orders them by BM25 relevance instead, ranking each turn by its best match in the searched prompts, reasoning and messages. `--fuzzy` matches each word as a prefix, so `token` also finds `tokens` and `tokenizer`, and expands inflected forms so `restart` also finds `restarts` and `restarting`, `retry` finds `retries`, and `tokeniser` finds `tokenizer`. Exact search (no `--fuzzy`) stays exact: `restart` does not find `restarts`. Turns imported with `trace import --from aider|continue` are searched too, interleaved by time or relevance: they have no step, so they are listed by session (`session <id>`, kind `imported_turn` in `--json`) and opened with `trace messages --session <id>`. The MCP history tools list recorded turns only, since they page by step.

`--source` selects where to search: `all` (the default), `history`, `memory`, `code`, or a comma-separated set such as `history,memory`. History runs in process. Memory and code run the optional Brain and Graph companions (`trace-brain --db DB recall WORDS` and `trace-graph --db DB --repo ROOT query WORDS`) when they are installed and their index exists; each source has a 5-second deadline. A missing companion or index is reported as `unavailable`, not an error, and one failed source does not fail the others. `--compact` prints one line per result. `--json` prints the stable schema `{"query": ..., "sources": {"history": {"status": "ok|unavailable|error", "reason": ..., "results": [...]}}}`: only the requested sources appear, `results` is always an array, and field names are append-only. `--scope`, `--edited-path`, `--fuzzy`, `--all-repos` and `--rank` apply to history only; `--all-repos` searches history and does not query companions across repositories. `--limit` caps each source (default 20). The MCP `search_history` tool accepts the same `query`, `scope`, and `edited_path` inputs as history search, and the MCP `search` tool exposes the unified schema.

After `trace why path/to/file.go:12` or `trace search`, run `trace messages --step N` with the reported step to read that turn's recorded conversation.
`trace why path/to/file.go:12 --messages` shows the first 20 messages from the responsible turn directly; use `trace messages --step N` to read the rest.
Use `trace why --rev COMMIT path/to/file.go:12` for the line at a local Git
commit. The file path is relative to the repository. Current and committed
path exclusions apply. The JSON includes the resolved `revision`, while
`commit` still describes the line's attributed Git commit. Use `--all` for
working-tree lookups.
Use `trace messages --step N --limit 20 --offset 20` for the second page of a longer turn.

`trace activity --days 7` counts completed turns and distinct edited files over that period and lists up to ten recent sessions. It reads local history only.

`trace why` follows unchanged lines across inserts and deletes. If a very large edit leaves a line's origin ambiguous, it reports `origin uncertain after a large edit` instead of guessing at a step.

Committed lines are followed through `git blame` and the rewrites Trace recorded, so amend, rebase (including interactive squash, fixup and reordering), cherry-pick and `git merge --squash` keep the original step. `--json` reports `model` (the model the agent reported for the turn, when it reported one), `commit` (the commit that now contains the line), `origin_commit` (where it was first committed, when different), `rewrite_chain` (each rewrite's `from`, `to` and `kind`, oldest first; kinds are `amend`, `rebase`, `squash`, `cherry-pick`, `merge-squash`, `patch-id` and `inferred`) `original_path` (the file's name when the line was written, when it has been renamed since) and `confidence`: `exact`, `normalized` (matched only after ignoring formatting such as gofmt or prettier output), `inferred` (tied to the turn only by when the file changed, or matched by content to a squashed commit that named no sources) or `uncertain`. `evidence` says how the change was tied to its author, and `candidates` lists the turns that could have made a change whose author is `unknown`; see [who changed a file](attribution-limits.md#who-changed-a-file). `--all` also lists formatting-only edits passed on the way to the origin. `trace blame FILE` reports the same fields for every line, plus a count per origin; text output marks rewritten commits with `*`. Both refuse secret and excluded paths. Rewrite tracking needs the Git hooks that `trace init` installs; commits made without them are explained from recorded edits and identical patches only. [Attribution and its limits](attribution-limits.md) describes what each confidence value means in practice.

For a whole-file move that Git recognizes, `why` and `blame` keep the original
file and commit together when looking up the recorded turn. This includes
Unicode names and literal quotation marks. A predecessor excluded in the
current checkout or in the commit that owns the historical line leaves the
origin uncertain.

## Agent Trace export

`trace export --format agent-trace` writes [Agent Trace](https://agent-trace.dev) 0.1.0 records, one JSON object per line, built from the same line attribution as `trace why` and `trace blame`. Without `--rev` it writes one record for the working copy of every file with recorded edits; that record has no `vcs` entry because its line numbers refer to the working copy (`metadata["dev.usetrace"].head` names `HEAD`). `--rev SHA` writes one record for the lines that commit added or changed, and `--rev A..B` one record per non-merge commit in the range (at most 1000), with `vcs.revision` set to the commit and a record `id` derived from it, so re-exporting a commit gives the same record.

Each file groups its ranges into conversations. A line written by a recorded agent turn becomes contributor type `ai` with the conversation `url` `trace://turn/<turn-id>`; `metadata["dev.usetrace"].turns` maps that URL to the agent name and step. Lines you edited become `human`; lines present before Trace started, or whose origin cannot be established, become `unknown`. Trace does not record model names, so `model_id` is omitted. Records hold paths, line numbers and IDs only, never file contents or prompts. Secret paths and `.traceignore`d paths are never exported. The schema in the specification requires `version` to match `^[0-9]+\.[0-9]+$` while its examples show `0.1.0`; Trace writes `"0.1"`, which validates. With `--out`, the file is written with mode 0600 and `--json` prints `path` and `records`.

## Markdown session export

`trace export --format markdown --out DIR` writes `DIR/<session-id>.md` (mode 0600) for every recorded session, or only the one named by `--session`. Each file lists the agent and times, then for each turn its step, prompt (up to 4000 characters), a response summary (the turn's last recorded assistant message, up to 1500 characters) and the files its recorded edits touched with their edit kinds. A Trails section lists each trail whose step range covers a turn of the session, with its goal, status, step range and findings (severity, location, summary and status). Prompts and responses are passed through the redactor again on export; secret paths and `.traceignore`d paths are left out. No file contents, reasoning or tool inputs are written. `--json` prints the written `files`. With no recorded sessions the directory is still created and nothing is written.

## Pull request provenance

```sh
trace export --format pr-markdown --rev 'origin/main...HEAD' --out provenance.md
trace export --format pr-markdown --rev 'origin/main...HEAD' --json
trace show <step>
trace resume <step> --step --fork --agent claude-code --no-launch
```

Use `A...B` for the pull request diff from the merge base to `B`. Use `A..B` to compare the two committed snapshots directly. The report groups adjacent added lines that share an origin and lists their agent, turn ID, keyframe step when available, and attribution confidence. It uses the committed head even in a dirty checkout. Built-in secret paths and paths excluded by the current checkout's `.traceignore` are left out. The report carries attribution metadata only. It stays local until you share it. The diff is limited to 64 KiB and the report shows up to 200 ranges, with an omission count when more ranges exist.

Without `--out` or with `--out -`, Markdown goes to stdout. With `--json`, the result includes the resolved base and head commit IDs, line ranges, and the Markdown or output path. Without `--rev`, `pr-markdown` continues to summarize a single recorded session selected by `--session` or the latest session.

To inspect or restore the reported keyframe in another checkout, recover or import the Trace history there first. See [history recovery](sync.md#recover-history).

## Importing other tools' attribution

`trace import --from git-ai` reads the authorship logs that [git-ai](https://github.com/git-ai-project/git-ai) attaches as Git notes under `refs/notes/ai`, following the [Git AI Standard v3.0.0](https://github.com/git-ai-project/git-ai/blob/main/specs/git_ai_standard_v3.0.0.md) (`schema_version` `authorship/3.*`). It runs only read-only Git commands (`for-each-ref`, `ls-tree`, `cat-file`): it never writes notes, refs or commits. Each attested range becomes a local hint in `.trace/trace.db` with its contributor (`ai` for session and legacy prompt keys, `human` for human keys), the agent's tool and model, and the git-ai session key; human names and emails are not kept, and secret paths are skipped. Unsupported or malformed notes and notes without a local commit target are listed as skipped. Importing again refreshes the hints from the current local notes ref. It updates corrected ranges and metadata and removes hints whose notes disappeared. If the ref was deleted, the refresh removes its remaining hints. The command reports new or updated, unchanged, and removed ranges. Hints are not synced or exported in bundles. `trace export --format agent-trace --rev ...` uses a hint for a line of the same commit and path only when Trace itself has no origin for it (lines recorded before Trace started, or unknown), emitting git-ai's model as `model_id`; `metadata["dev.usetrace"].imported_hint_lines` counts such lines. Hint line numbers are taken to refer to the annotated commit. Such a conversation has no `url`; its `related` entry (type `git-ai.session`, URL `urn:git-ai:session:<key>`) names the git-ai session, and `metadata["dev.usetrace"].imported_conversations` maps that URN to its tool and model. `model_id` is written as `provider/model` only when the provider is given or unambiguous (`claude-*` → `anthropic`, `gpt-*`, `chatgpt-*`, `codex-*` and `o1`–`o9` models → `openai`, `gemini-*` → `google`); otherwise it is omitted. Use `trace why --with-imported FILE:LINE` or `trace blame --with-imported FILE` to inspect a note at the committed location Git blame identifies, including across file renames. `trace why --with-imported --rev COMMIT FILE:LINE` checks the selected revision first. Trace shows this evidence in a separate `imported` JSON field with the original commit, path, and line. A recorded Trace edit takes precedence. Conflicting claims yield no imported evidence. The working-tree export and MCP tools use Trace attribution. A note stores at most 20000 ranges, and at most 2000 per path.

`trace import --from agent-trace --path FILE` reads [Agent Trace](https://agent-trace.dev) records that another tool wrote, the format `trace export --format agent-trace` and Trace notes use. The specification leaves storage to each tool, so the file may hold JSON Lines, one record, or a JSON array of records (the reference implementation is documented as appending JSON Lines to `.agent-trace/traces.jsonl`); at most 64 MiB and 100000 records. In JSON Lines, a line that is not JSON (for example one cut short by an interrupted append) is reported and the other lines still import. A record is used only when its `version` is `0.x` or `1.x` and its `vcs` names a Git `revision` that is a commit in this repository, because its line numbers describe that commit; other records are listed as skipped with the reason. Each range becomes a local hint with its contributor (a range's own `contributor` overrides its conversation's), the record's `tool.name` as the tool (or, in a record Trace exported, the agent its `metadata["dev.usetrace"].turns` names), `model_id`, and the conversation `url`. Ranges whose contributor is `mixed` or `unknown` are counted and not imported, and credential, `.traceignore` and unportable paths are skipped. Importing again replaces the imported records with the file's, so an empty file removes them. Like git-ai hints they are local, never verified, and used only with `--with-imported`, after Trace notes and git-ai notes: `blame` marks such lines `agent trace` and `why` prints `Imported Agent Trace record`.

`trace import --from aider` and `trace import --from continue` backfill another agent's local chat history. They read only local files and write ordinary Trace sessions, turns and messages with `sessions.source` set to the tool, so `trace sessions`, `trace turns` and `trace messages` show them; no keyframes are created because the imported chat has no workspace snapshot to restore. Without a keyframe a turn has no step, so `trace search`, which lists turns by step, does not find imported turns. Text passes through redaction. Aider's markdown history as Aider writes it (a `# aider chat started at` header per session, `#### ` lines for your input, the model's reply as plain text including fenced code, and `> ` lines for Aider's own messages, such as token counts and confirmations, which are not imported), its input history (`# <time>` lines followed by `+` input lines; prompts only, with their times), and Continue's per-session JSON (`history` items with string or part-array content, tool calls, and context items whose `uri.type` is `file`; `thinking` and `system` messages are not imported) are parsed best effort across versions: unknown lines are counted as skipped and one malformed file does not stop a directory import. Re-importing the same store is idempotent. A file with an unrecognized format is reported by name, and an explicitly named file that cannot be parsed is an error. Continue keeps every workspace's sessions in one folder, so only sessions whose `workspaceDirectory` is this repository or a folder inside it are imported; the others, including remote workspaces, are counted, never read into the store. A session that names no workspace is imported only from a `.continue/sessions` folder inside the repository or with `--path`. Sessions take their start time from Continue's session list (`sessions.json`), or else from the file's modification time, and only files inside the repository are kept, relative to it. `--path` selects a file or directory instead of the tool's standard location.

## Commit notes

`.trace/` stays on one machine. Commit notes put each commit's line attribution next to the commit, as a Git note under `refs/notes/trace`, so it can travel with the repository. A note is one [Agent Trace](https://agent-trace.dev) record, the same one `trace export --format agent-trace --rev COMMIT` writes, for the lines the commit introduced, with `metadata["dev.usetrace"].schema` set to `trace.notes/v1`. It names contributor types, agents, models (when the agent reported one) and turn IDs. It never contains prompt, reasoning or response text, and it leaves out credential files and `.traceignore` paths. With `trace config set notes-intent on` (off by default) it also names each turn's one-line [intent](#turn-intent), so `why` and `blame` show it in a clone that has only notes.

`trace notes write` writes notes for `HEAD`, or for every non-merge commit of `--rev A..B` (at most 1000). For each commit it reports `written`, `exists` (a note is already there; `--force` replaces it), `no-agent-lines` (no note is written; pass `--include-human` to also sign attestation notes for human-only commits when using `require-signed-notes`), `too-large` (over 20000 ranges, 2000 ranges per file or 1 MiB) or, with `--dry-run`, `would-write` followed by the record. `trace notes show [COMMIT]` prints a note; it and `trace notes verify` read `refs/notes/trace` and, for a commit without a note there, the fetched copies under `refs/notes/remotes/` (verify then names the copy). Neither needs `.trace/`.

`trace config set notes on` writes `.trace/notes`; from then on the daemon writes the note of each commit that the `post-commit` hook reports, and recomputes and replaces notes for amended or rebased commits reported by `post-rewrite` (removing any stale copied note when a rewritten commit no longer has agent lines). When the repository's `.trace-policy` includes `require-signed-notes`, the daemon also signs attestation notes for human-only commits. A note that cannot be written is logged in the daemon log and never blocks capture or the commit. `trace config set notes off` stops new notes and keeps existing ones; `trace undo` restores the previous setting.

Git does not push or fetch notes by default, and Trace moves them only when you ask:

- `trace notes push [REMOTE]` (default `origin`) first fetches and merges the remote's notes, then pushes `refs/notes/trace` as a fast-forward; it never force-pushes. `--dry-run` fetches, merges and sends nothing and lets Git check the push.
- `trace notes fetch [REMOTE]` fetches the remote's notes into `refs/notes/remotes/REMOTE/trace`, then brings them into `refs/notes/trace`: it reports `created` (you had no notes), `up-to-date`, `merged` or `no-remote-notes`. Merging uses `git notes merge --strategy=ours`, so when both sides have a note for one commit (only after `--force` or writing on two machines) yours is kept; the merge makes a notes commit and needs a Git identity. Notes you have not pushed are never lost.
- `trace notes setup [REMOTE]` adds `+refs/notes/trace*:refs/notes/remotes/REMOTE/trace*` to the remote's fetch refspecs, so every plain `git fetch` updates the fetched copies of the notes and of shared evidence without touching your own, and works while the remote has none; it replaces the exact refspec that 0.0.3 added, with which `git fetch` failed until somebody had pushed notes. It also adds `refs/notes/trace` to `notes.rewriteRef`, so Git copies notes to the new commits on amend and rebase. It prints each change, skips values already set, and `--dry-run` only prints them. `trace notes setup --remove`, and `trace uninstall`, remove that refspec from every remote and the `notes.rewriteRef` value, but only if setup added it. It needs Git 2.30 or later. It never adds `+refs/notes/trace:refs/notes/trace`, which would discard unpushed local notes on every fetch.

Notes are signed. The first note an install writes creates `~/.trace/notes-signing.key` (an Ed25519 key, mode 0600; under `$TRACE_HOME` when set), and every note then carries `metadata["dev.usetrace"].signature`: `alg` (`ed25519`), `key_id` (`ed25519:` and 16 hex digits of the public key's SHA-256), `public_key` and `value`, a signature over the record without that field, with object keys sorted and no insignificant whitespace. `trace notes write --dry-run` signs only if the key already exists and creates no files. A damaged key is never replaced, since a new key would change the install's key ID: notes are not written until you move it aside. The private key is never printed, uploaded or written to a note.

A repository says whose notes it trusts in a committed `.trace-keys` file at its root: one `ed25519 BASE64-PUBLIC-KEY [comment]` line per key, `#` for comments. `trace keys export` prints this install's line. Your own key is always trusted on your machine. `why` and `blame` check every note against these keys: a note whose signature does not match is dropped (and listed by `trace notes verify`); a note that is unsigned or signed by an unlisted key is still shown but labeled, as `signature` `unsigned` or `unknown-key` and `signer` in `--json`, `unverified` instead of `trace note` in `blame`, and `(unsigned)` or `(signed by untrusted key …)` in `why`. Anyone who can push notes can also strip a signature, so only `valid` (signed by a trusted key) means the note is what its signer wrote; use `trace notes verify --strict` in CI to require it. The key ID is the same in every repository the install writes notes in, so it links those notes to one install.

`trace notes carry` keeps attribution through merges made on a hosting service. A squash or rebase merge creates commits no Trace install recorded; carry builds their notes from the notes of the pull request's commits (`--from BASE..HEAD`, or `--from HEAD` with `BASE` taken as the merge base of `HEAD` and the first target's parent). For each line a target commit (`--to`, default `HEAD`; `A..B` for a rebase merge's commits) added, it finds the same line in the pull request head by diff and takes the attribution of the pull request commit that last changed it there (`git blame BASE..HEAD`). Lines the merge changed, lines older than `BASE` and lines two notes disagree on are not carried. Each carried conversation names its source in `related` (`trace.carried-from`), and the note records `scope` `carry` and `carried.confidence` `inferred`; `blame` shows such lines as `carried`, `why` adds `carried from COMMIT (inferred)`, and `--json` gives the source as `imported.carried_from`. Only notes signed by a trusted key are used; the others are listed as skipped. `--include-unverified` uses them too, and the note is then left unsigned, so a carry never makes a range look more trusted than its source. A merge commit or fast-forward reports `reachable`: its history already holds the pull request's notes. Statuses are otherwise those of `trace notes write`, and `--dry-run` prints the record. The [`actions/notes-carry`](../actions/notes-carry/README.md) GitHub Action runs carry on pushes to the default branch. In CI, set `TRACE_NOTES_SIGNING_KEY` to a 64-hex-digit Ed25519 seed from a secret: Trace then signs with that key instead of a key file, and `trace keys export` prints its `.trace-keys` line.

In the source preview, run `trace notes github` to inspect the [GitHub
workflow](../actions/notes-carry/README.md) for `main`. Select another trusted
target with `--branch release/v2`. Add `--write` to create
`.github/workflows/trace-notes.yml` locally. The command preserves existing
files and leaves the index unchanged. With `--json` the result includes the
workflow, branch, path and a status of `preview`, `created` or `unchanged`.
After configuring the bot secret and reviewing the public keys in
`.trace-keys`, commit the workflow. Push signed source notes before merging.
Each push to the selected branch then runs the action. Its summary shows
how many ranges were skipped and how many lines were carried.

The [notes design](notes-design.md) lists what comes next.

`trace why` and `trace blame` read notes. Before answering, they refresh local hints from `refs/notes/trace` and the fetched copies under `refs/notes/remotes/` when any of them has moved since the last read (only read-only Git commands run), and use a note for a line only when Trace has no recorded origin for it, at the commit and path Git blame names. A recorded turn always takes precedence, so the machine that wrote a note answers from its own history. The evidence appears in the `imported` field with `source` `trace-notes`, the agent as `tool`, the model, and the note's turn URL as `session`; text output marks such lines `trace note` (`blame`) or `Imported Trace note` (`why`), and a note never changes `confidence`. Notes are consulted before git-ai notes, which still need `--with-imported`. A note written for a different commit (for example one Git copied during a rewrite) is skipped, because its line numbers describe that commit. Your own note for a commit is preferred to a fetched one. In a clone without `.trace/` that has fetched Trace notes (with `trace notes fetch`, or `trace notes setup` and `git fetch`), both commands answer from the notes alone, using a temporary store that is removed afterwards; nothing is written to the clone, and every line no note explains is `unknown` and `uncertain`. Without notes or `.trace/`, they ask you to run `trace init` or fetch notes.

## AI-share report

`trace report` attributes every line that the commits of `--rev` added (a commit and its history, by default `HEAD` over the last 30 days; or an `A..B` range such as `origin/main..HEAD` for a pull request, with no time limit unless `--since` is given) the way `trace blame` does: from this machine's recorded turns, then from Trace notes, and from imported git-ai notes and Agent Trace records with `--with-imported`. It works in a clone without `.trace/` that has fetched notes, so CI can run it. Merge commits are skipped, as are secret and `.traceignore` paths; at most the newest 1000 commits are read. It reports:

- **Committed lines**: AI, human and unknown lines, and the AI share, by agent, by model and by directory (`--depth` levels, `.` for root files). `ai_evidence` says how the AI lines are known: recorded turns, Trace notes signed by trusted keys, or unverified evidence (unsigned or untrusted Trace notes, git-ai notes and Agent Trace records), and how many were `inferred` (matched by content or carried across a squash merge).
- **Durability**: of the AI lines committed at least 7, 30 and 90 days ago, how many are still at the range's tip, by `git blame`. A changed or deleted line, or one in a file renamed since, counts as gone.
- **Acceptance** (needs `.trace/`): AI lines committed compared with lines recorded turns added or changed, from a week before the first commit to the last. A line rewritten in several turns counts each time, so this is a lower bound on how much agent output was kept.
- **Cost** (needs `.trace/`): `cost.linked` adds up the turns that wrote the range's lines, each once, however many commits they are in. That is the cost of the change, and the per-commit and per-line figures divide it. The other `cost` fields cover all work recorded from a week before the first commit to the last; `other_usd` is the part that wrote none of these lines. `estimated_usd` is worked out from tokens at API prices, which is not what a subscription is charged; `reported_usd` came from the agent. What is not known is counted instead of priced at zero: `unpriced_turns`, `no_usage_turns`, `remote_turns` (recorded on another machine) and `unlinked_lines`. `broader_turns` also edited other files, so part of their cost paid for other work.

`--trust-rev REV` verifies notes against `.trace-keys` as committed at `REV` (such as the pull request's base) instead of the working tree. `--format markdown` writes a pull request comment with escaped tables; `--json` (or `--format json`) adds per-commit shares. Nothing is sent anywhere and no prompt text is read.

## Policy check

`trace policy check --rev BASE..HEAD` checks the lines a range of commits added (attributed as in [`trace report`](#ai-share-report)) against the rules in `.trace-policy`, a committed file at the repository root. By default the file is read as committed at `BASE`, so a pull request cannot loosen its own gate; `--policy-rev REV` reads it at another revision and `--policy FILE` from a file. The keys notes are verified against are read from `.trace-keys` at the same commit (with `--policy FILE`, from the working tree), so a pull request cannot trust a key it adds; `--trust-rev REV` reads them elsewhere. `--rev COMMIT` checks one commit, with the policy from its parent. One rule per line, `#` starts a comment:

```
require-signed-notes              # every commit adding lines has a valid Trace note for that commit, signed by a key in .trace-keys
max-ai-share 60%                  # AI lines over all added lines
max-ai-share 20% src/payments/**  # ... under a path
forbid-agent some-agent           # no lines from this agent (case-insensitive)
forbid-model openai/* vendor/**   # no lines from matching models; a pattern without / matches the model name
require-review crypto/**          # AI lines need --approved from a verified review gate (or a Reviewed-by trailer with --trust-review-trailers)
max-unreviewed-ai-callers 10      # unreviewed AI edits cannot touch symbols with >10 transitive callers (via --graph-impact or trace-graph; fails closed if unavailable)
require-tests-on-ai-impact src/** # unreviewed AI edits to production code require some test file to change too; it does not show that a test ran
require-check unit tests          # this check passed on the last commit (the rest of the line is its name); an approval does not replace it
require-relevant-tests src/**     # for each changed function, a test that uses it passed on the last commit; an approval does not replace it
no-share internal/keys/**         # `trace evidence` tells nobody about these files
protect-agent-configs             # unreviewed AI edits cannot modify agent rules/config or policy files (.cursor/**, .claude/**, .windsurf/**, .gemini/**, .codex/**, .factory/**, .opencode/**, .kiro/**, .clinerules, .mcp.json, .trace-policy, .trace-keys)
```

The rules also cover the lines that a merge commit adds itself, such as a conflict that an agent resolved; lines from a merged branch are judged by their own commits. `require-signed-notes` asks for no note on a merge commit, because Trace writes none.

`no-share` is no condition that a change can break. It limits what [`trace evidence`](evidence.md#files-that-nobody-should-read-about) shares, and the version of the main branch counts together with the one you have checked out.

Globs match repository-relative paths segment by segment; `**` matches any number of segments (`crypto/**`, `**/*.go`), and `*.md` matches only root files. The command prints each violation with its path, lines and commit, exits 2 when any rule is broken (1 on an error such as a missing or invalid policy, 0 when it passes), and writes `--json` or SARIF 2.1.0 (`--format sarif`) for code scanning. In CI, pass `--approved` when the pull request has an approving review. The [`actions/pull-request`](../actions/pull-request/README.md) GitHub Action runs [`trace verify`](#verify-a-change), which includes these rules, on pull requests.

## Verify a change

`trace verify` answers one question: is this change proven ready to review? It joins facts that stay separate, because none of them stands in for another: each required check's result, the `.trace-policy` rules, human approval, open findings, and who wrote each changed line.

```sh
trace trail eval <trail> --name "unit tests" -- go test ./...
trace verify                      # since the branch left the main branch
trace verify --rev origin/main..HEAD --json
```

A result counts only for the exact commit it ran on. Required checks are the `require-check NAME` rules, read from the base, so a change cannot drop its own. Each has one state:

| State | Meaning |
|---|---|
| `passed` | The latest run on this commit passed |
| `failed` | The latest run on this commit failed |
| `running`, `pending` | A run on this commit has not finished |
| `skipped`, `cancelled` | It was reported on this commit but did not run to the end |
| `stale` | It ran, but only on other commits |
| `missing` | It never ran |
| `unverifiable` | A result exists that cannot be tied to the commit: files were modified, files changed during the run, or GitHub's answer could not be read |

`readiness` is `ready`, `pending`, `blocked` (a check failed, a rule is broken or a reviewer on GitHub asked for changes), or `unverified`: no check is required, so nothing was proven. When GitHub's reviews, conversations or checks could not be read, the result is `pending`, never `ready`. Checks that passed but are not required are listed and do not count. The exit status is 0 when ready, 2 when not, and 1 on an error.

Without `--github`, results come from `trace trail eval` on this machine. With it, they come from GitHub's API responses saved in a directory, as the [pull request action](../actions/pull-request/README.md) does; Trace itself makes no request. Reports hold paths, line numbers, agent and model names, turn references and results. They never hold prompts, code or review text.

Open findings keep a change `pending`. They come from the trails of this machine, from what others [shared](evidence.md), and with `--github` from the pull request's conversations. Only findings about the commits of the change count, also after Git rewrote them. Older ones in the same files are mentioned and hold nothing back. A finding that was closed without knowing the last report of it is still open. Somebody of the team who asked for changes to exactly this commit with `trace evidence request-changes` keeps it `pending` too. Check results and approvals that were shared are shown and prove nothing.

A passing check does not show that it exercised a particular line, and a signature or an attribution says nothing about tests. `--save DIR` also writes the report as `trace-verify.json`, `trace-report.md` and, when the base has a policy, `trace-policy.sarif`.

### Tests of the changed code

A check can pass without running any test of the code that changed. With test reports, `trace verify` answers for each changed function: did a test that uses it pass on this commit?

```sh
trace trail eval <trail> --name unit --report - -- go test -json ./...
trace trail eval <trail> --name unit --report junit.xml -- pytest --junitxml junit.xml
trace verify
```

```
Tests of the changed code: 1 not run, 1 passed
  not run      billing/retry.go:4 Retry: TestRetry passed on d20ca781, not on this commit
                 TestRetry (billing/retry_test.go:5) calls it; known from types
  passed       billing/charge.go:9 Charge: TestCharge passed
                 TestCharge (billing/charge_test.go:7) calls it; known from types
```

[Trace Graph](companions.md) compares the two commits, lists the changed functions and follows their callers to the tests, up to five calls away. Trace then looks for those tests in the reports. No test is run and no coverage is measured: a test that passed was run, which does not show which lines it covered.

| State (`--json`) | Meaning |
|---|---|
| `passed` | A test that uses the code passed, and none of those found failed |
| `failed` | A test that uses it failed. The change is `blocked`, whichever check ran the test |
| `not run` (`not_run`) | Tests use it, and none passed or failed on this commit. The reason says whether they were skipped, ran only on another commit or with uncommitted changes, or are in no report |
| `no test` (`no_test`) | No test was found that uses it |
| `unsure` (`possible`) | The tests found may not use it: a call through an interface that can lead elsewhere, a file that only loads the code or has a matching name, or no more than an equal name |
| `unknown` | Trace Graph does not read calls in this language |
| `nothing to run` (`no_code`) | A type without code |

The report says for each test why it was selected and how that is known, from strong to weak: types, a compiler's index (SCIP), imports, the code's text, a possible target of a dynamic call, file names, an equal name. An unrelated test that passed proves nothing here, and neither does editing a test. When a report names only a package or a file, the result stays that of the package or file.

A result counts only when its run had exactly this commit checked out, without uncommitted changes. Of several runs, a test's newest pass or failure counts. If runs with different names disagree, such as those of two systems, the failure counts. A later run that failed without leaving a report voids the passes before it, because nobody knows what failed.

| Tests | Report |
|---|---|
| Go | `--report - -- go test -json ./...`, or JUnit XML from gotestsum or go-junit-report |
| Python | `--report junit.xml -- pytest --junitxml junit.xml` |
| Jest | `--report jest.json -- jest --json --outputFile jest.json`, or jest-junit with `JEST_JUNIT_ADD_FILE_ATTRIBUTE=true` |
| Vitest | `--report vitest.json -- vitest run --reporter json --outputFile vitest.json`, or its `junit` reporter |
| Mocha | `--report mocha.json -- mocha --reporter json --reporter-option output=mocha.json` |
| Others | JUnit XML. Tests that it reports without their file, as Node's own runner does, are only matched by name and stay `not run` |

In CI, `--tests PATH --tests-commit COMMIT` reads the reports that a test job saved, so nothing runs twice; the [pull request action](../actions/pull-request/README.md#tests-of-the-changed-code) passes them on. The commit is what that job had checked out, because a report does not say. A merge of the change with its base counts for the change, as GitHub makes one for each pull request. A report is as trustworthy as the job that wrote it.

`require-relevant-tests [GLOB]` in `.trace-policy` makes this a rule: every changed function under the path must be `passed`. Files without functions, such as documents, do not count; source files that Trace Graph skipped do. Without Trace Graph or without reports the rule is not met. A changed source file in a language that Trace Graph does not support does not meet the rule either, because nothing can show its tests. Without the rule, everything but a failure is for information. The older `require-tests-on-ai-impact` only asks that some test file changed too.

## Turn intent

Each turn has a one-line intent: the first sentence of the first paragraph of its redacted prompt, with whitespace collapsed, at most 100 characters (a sentence ends at `.`, `?` or `!` followed by a space, once at least 20 characters precede it, so `Hi.` and `main.go` do not end it). It is derived from the recorded prompt when it is shown, so it needs no new data and applies to history recorded before it existed. `trace log` and `trace turns` print it in place of a prompt cut mid-word; the JSON of `log`, `turns`, `why`, `blame`, `search` (and its `--compact` lines), the MCP tools and the Markdown export's index carry it as `intent`. The full prompt is unchanged where it was shown before.

## Read a handoff

In the **0.0.4 source preview**, run one of these in an initialized project.
No agent, account, companion or running recorder is required.

```sh
trace brief                              # latest saved agent turn
trace brief --step 12                    # history through one turn
trace brief --session "$id" --limit 2    # a session's last two turns
trace brief --path src/parser.go --json  # last turn to touch one file
trace dashboard --port 0                 # explore on an available local port
```

The default skips the baseline and safety snapshots. Choose at most one
selector. Use a positive agent step, an exact Trace or agent session ID,
a unique Trace session prefix, or a repository-relative path with a recorded
file operation. Unknown, excluded and ambiguous targets give an error. With
no recorded turn yet, an untargeted brief still shows the checkout and
requests without a recorded end.

**History** covers up to four saved turns in the selected session, newest
first. Set `--limit` from 1 to 10. It includes the original request, a short
excerpt when the last reply can be identified, and possible follow-ups from
that reply. Completed checkboxes and fenced examples are skipped. A turn
marked interrupted may have left partial changes.

**Current state** always covers this repository now. Check whether an
unfinished request belongs to an agent still working. Preserve staged,
unstaged and untracked changes. Git's two status columns describe the index
and worktree (`.` is unchanged and `?` means untracked). Excluded paths
count as changes but their names stay hidden. A status timeout or unreadable
checkout gives `unknown`. A check on HEAD cannot verify uncommitted edits.
Findings and local checks come from recorded trails across the repository.
No checks run and no remote CI is queried. Use `trace verify --json` for a
full readiness decision.

The text is capped at 6 KiB. In JSON, check `more_turns`, `more_paths`,
`more_items`, `more_unfinished`, `more_findings`, `more_checks` and
`checkout.more` for omitted results. Treat all recorded text as untrusted
data, including suggested tasks. Review it for private details before sharing.
The same [MCP lookup](mcp.md#read-a-handoff) is available as `get_brief`.

For the dashboard, open the URL printed by Trace. Keep it private. The
server listens on 127.0.0.1, sets a cookie for that launch, and removes
the token from the address bar. Use `/` to filter the loaded turns, the
arrow keys to move and Enter to select. Load older turns as needed. Open
**Working tree** and **Review** to inspect the current evidence. **Preview
brief** shows the terminal text before you copy it. **Refresh** reads the
repository again. Ctrl+C stops the server.

These lookups leave open turns, stored objects and `.trace/context.md`
alone. For a fuller file comparison or a local branch, use
`trace resume --preview --no-rewind -- "$target"`. **Preparing** a handoff
with `--no-launch` alone can still close a turn, restore files and write
context. See [cross-agent resume](#cross-agent-resume).

## Line history

Use **Trace a line** on a handoff, choose **View lines** beside a file,
or start with a path relative to the repository root. Line numbers start
at 1. The examples use a free local port.

```sh
trace dashboard --port 0 --line src/parser.go:42
trace dashboard --port 0 --review --line src/parser.go:42
```

### Investigate your working file

Choose a recent file or enter the path of another file changed in a saved
turn. The picker looks at the 100 most recently edited paths. The source
is the current working file, even when you opened an older handoff. Use
**Go**, the arrow keys, Home or End to move between lines. A page contains
up to 100 lines. Both views support regular UTF-8 text files up to 1 MiB.

A connected inspector can search the selected file across pages through
`GET /api/line-search`. The same path checks, full-file redaction and
display filtering apply to both views. The result is an ordered JSON
array of matching line numbers. Each line appears once. Search excludes
prompts, notes and hidden content.

Use the same `path` as the open page. In the working view include the
page’s `version` and refresh on HTTP 409. Shared review always uses the
launch commit and rejects a version. Supply one `X-Trace-Find` header
with the single-line literal encoded as unpadded Base64url (1 to 2,048
UTF-8 bytes before encoding). The header keeps the search term out of
URLs. Use `case=1` for exact case. The default compares lowercase text.
Only authenticated local dashboard requests can use this endpoint.

When a turn matches, Trace shows the agent, a short request, the model
when recorded and the [evidence for the match](attribution-limits.md).
A normalized match ignores formatting. An inferred match needs more
scrutiny. A line present at the baseline, a change outside a turn and an
unknown origin have distinct labels. **Open step** takes you to the
handoff. The list below the line shows up to 20 recent edits to that file,
including steps whose changes may already be gone.

**Preview revert** considers the selected step's entire edit to this one
file. It can show a clean patch, a conflict, a proposed deletion or no
remaining change. Check adjacent edits even in a clean patch. Displayed
patches are redacted and can be shortened. A changed file needs a reload.
For a rename involving more than one path or an unavailable preview,
inspect the turn in the terminal. When a copyable command is available it
only previews, for example `trace revert 7 --file=src/parser.go --preview`.
Applying a plan and undoing it remain separate terminal actions.

### Review another developer's attribution

Use `--review` to read locally available Trace notes for the committed
file. This view also opens automatically in a clone with notes and no local
history database. The dashboard does not fetch anything. If the team
publishes notes on the default remote, fetch them with `trace notes fetch`
before launching. Restart the server after fetching more notes or switching
commits. Review keeps the launch commit and its notes fixed and checks
current path exclusions on each read.

The review shows the key, note commit and turn reference when present.
Trace checks the signature against the committed `.trace-keys` on the
locally known default branch, falling back to the launch commit when no
base branch is available. Check the displayed trust commit. An uncommitted
key list cannot grant trust here. A verified signature identifies the key
that signed a claim. Authorship can still be disputed. Unknown keys and
unsigned claims are labelled unverified. Invalid notes are skipped. An
uncovered line stays unknown. This view has no handoff or revert controls.

A hosting service can create new commits during a squash or rebase. Notes
on the original branch alone may leave the new lines unknown. If you have
the original branch and its notes, preview how they would map to the new
commit with `trace notes carry --from origin/feature --to HEAD --dry-run`.
Substitute the actual branch and target. Shared review labels these links
as inferred even when the new note has a verified signature.

## Session brief

The automatic session brief is separate from the on-demand lookup. Turning
it off stops delivery at session start. You can still inspect local history.
Adding another agent or running initialization again preserves this choice.
The hook skips a cached brief if a newer `.traceignore` may have excluded
paths in it. The next recorded turn refreshes the cache.

`trace init` turns the session brief on by default (repositories initialized earlier keep their setting; `trace config set session-brief off` turns it off anywhere). The brief is `.trace/brief.md`, a short summary of recent recorded history, most useful first:

- the last six finished turns: agent, step, the first sentence of the prompt and up to four changed files;
- open todos from the last turn, found as the [cross-agent resume](#cross-agent-resume) handoff finds them (unchecked items and "next steps");
- open review findings from trails;
- with [Trace Brain](companions.md) installed and indexed, up to eight recorded decisions (`trace-brain facts review`) matching words from the recently changed paths;
- the files agents changed in the last seven days.

After each turn the daemon writes it again (Brain is found on the daemon's `PATH`; restart the daemon after installing it). When a Claude Code or Codex session starts, its `SessionStart` hook replies with the brief as `hookSpecificOutput.additionalContext`, which each of them adds to the new session; an Antigravity CLI session gets it as an `injectSteps` system message instead. The hook only reads the file, never the database, and stays inside the `make perf` hook budget. A brief over 6 KiB is cut at a line, one older than 14 days is not handed over, and credential files and `.traceignore` paths are left out. Text is redacted as everywhere else, and the brief says it is background, not instructions. Turning the brief off removes `brief.md`; `trace undo` restores the previous setting.

Cursor is not supported yet: its `sessionStart` context field is reported not to reach the agent in current versions. Any agent can still be told to read `.trace/brief.md`.

## Commit trailers

Trace never changes commit messages unless you opt in. `trace config set commit-trailer on` writes `.trace/commit-trailer` and merges a `prepare-commit-msg` block into the repository's Git hook, the same way `trace init` merges `post-commit` (an existing shell hook keeps its contents; another hook is renamed `prepare-commit-msg.pre-trace`, runs first and still aborts the commit if it fails; hooks under a `core.hooksPath` inside the worktree are left alone and the block to add is printed). When a commit's staged paths were edited by recorded agent turns since `HEAD` was committed, the block adds one `Trace-Turn: <turn-id>` trailer per turn (at most 20) with `git interpret-trailers`, keeping existing trailers and comments. Commits with only your edits, merges, squash merges, amends, `-c`/`-C` reuse of a message, and commits made by cherry-pick, revert or rebase are left unchanged, and the block never fails a commit. `trace config set commit-trailer off` (or `trace uninstall`) removes the block and restores the original hook; without the marker file the block does nothing. `trace uninstall` keeps `.trace/` and therefore the `.trace/commit-trailer` marker, so a later `trace init` reinstalls the block; turn trailers off first (or use `trace uninstall --purge`) to stop that. When Git runs hooks from inside the worktree (`core.hooksPath`, husky), `config set commit-trailer on` exits 0 but prints `Manual step pending` with the block to add (`manual_hooks` in `--json`); trailers are not added until you add it. The turn ID is the same one `trace export --format agent-trace` uses in its `trace://turn/<turn-id>` conversation URLs. Agent Trace 0.1.0 defines no commit trailer or Git notes binding, so Trace adds no `Agent-Trace` trailer.

## Updates and upgrades

`trace update-check` reads `https://usetrace.si/stack.json` and prints the current and latest versions, whether an update is available, and warnings when the running version is yanked or affected by an advisory. It works in any directory: the result is cached for 24 hours in `$TRACE_HOME/update-check.json` (default `~/.trace/update-check.json`, mode 0600). With `--json` it prints `current`, `current_epoch`, `latest`, `latest_epoch`, `update_available`, `yanked` and `advisories`. `TRACE_NO_UPDATE_CHECK=1` disables it.

Interactive commands may also print one line on standard error, at most once a day, when a newer release is available or the running version is yanked or affected by an advisory. When the cache is older than 24 hours, such a command refreshes it with a 2-second timeout after it finishes; a failed attempt is not retried for 24 hours. The line is printed only by top-level commands whose standard input, output and error are all terminals, never with `--json`, never by `hook`, `mcp`, `acp`, `run`, `tui`, `dashboard`, `daemon`, plugin or nested commands, never when the `CI` variable is set (other than `0` or `false`), and never when `TRACE_NO_UPDATE_CHECK=1`. The request is a plain `GET` of the manifest; it sends no identifiers or history. Development builds (`dev`) never print it.

`trace upgrade` fetches the manifest and finds how Trace was installed from the executable's resolved path:

| Install | Detected by | `trace upgrade` |
| --- | --- | --- |
| Hosted installer | `$HOME/.local/bin`, `$TRACE_INSTALL_DIR`, or a directory with the installer's `trc -> trace` link | Downloads `https://usetrace.si/install.sh` over HTTPS and runs it with `--version vVERSION --install-dir DIR` after confirmation; the installer verifies the archive checksum and restores the previous files on failure |
| Homebrew | a path under `Cellar/trace/` | Prints `brew upgrade UseTrace-SI/tap/trace` |
| `go install` | a module checksum in the build information, `$GOBIN`, or `$GOPATH/bin` (default `~/go/bin`) | Prints `go install github.com/UseTrace-SI/trace-cli/cmd/trace@vVERSION`; pin the version, because `@latest` can select an older release line |
| Nix | a path under `/nix/store/` | Explains that the Nix profile, flake or configuration providing Trace must be updated |
| Anything else | | Prints the hosted installer command |

`--dry-run` shows the plan without downloading or changing anything. `--yes` skips the confirmation; without a terminal, or with `--json`, the installer runs only with `--yes`. `--version VERSION` selects a release (such as `0.0.2`) instead of the one in the manifest; with `TRACE_NO_UPDATE_CHECK=1` it is required, and the manifest is not read. A yanked target is refused. `trace upgrade` runs the shell installer on macOS and Linux; on Windows it prints the PowerShell command instead of running it. After an upgrade, restart running daemons: run `trace daemon stop` and then `trace daemon start` in each traced repository. With `--json`, `trace upgrade` prints the plan (`current`, `target`, `update_available`, `install_method`, `command`, `note`, `action`, `yanked`, `advisories`); `action` is `none`, `print`, `dry-run` or `upgraded`.

### Release epochs

Version numbers restarted at 0.0.1 after v1.0.0 and 1.1.0-solo.N. Trace orders versions by release epoch first and then by [semantic version](https://semver.org/spec/v2.0.0.html) precedence (a prerelease sorts below its release; build metadata is ignored). Releases before 0.0.1 are epoch 0; the 0.0.1 line is epoch 1. A binary's epoch defaults to 1 and is set at build time with `-ldflags "-X github.com/UseTrace-SI/trace-cli/internal/release.Epoch=N"`; `trace version --json` reports it as `release_epoch`. Binaries released before epochs existed compare plain semantic versions, so they do not report 0.0.1 as an update.

### Stack manifest fields

`trace update-check` and `trace upgrade` read these fields of `stack.json` and ignore all others. The manifest must be at most 64 KiB.

| Field | Type | Meaning |
| --- | --- | --- |
| `version` | string, required | The current release, a semantic version with an optional leading `v` |
| `release_epoch` | integer 0–999, optional | Epoch of `version`; missing means 0 |
| `yanked` | array of at most 256 strings, optional | Versions that must not be installed. `"0.0.2"` names a version in `release_epoch`; `"0:1.0.0"` names one in another epoch |
| `advisories` | array of at most 64 objects, optional | Security or correctness notices |

Each advisory has `id` (at most 64 letters, digits, `.`, `_`, `:` or `-`, starting with a letter or digit), `severity` (`low`, `medium`, `high` or `critical`), `summary` (1–280 characters, no control characters), an optional `url` (`https://`, without credentials) and `affected`, 1–16 ranges. A range is up to four space-separated comparators that must all hold, each an optional `>=`, `>`, `<=`, `<` or `=` followed by a version with an optional `EPOCH:` prefix, for example `">=0.0.1 <0.0.3"` or `"0:1.1.0-solo.4"`. A version without a prefix is in `release_epoch`. Invalid `version` or `release_epoch` values, or more entries than these limits, make the check fail; invalid `yanked` or `advisories` entries are skipped and counted in `ignored_entries`. The hosted release is never reported as an update when it is itself listed in `yanked`.

```json
{
  "version": "0.0.3",
  "release_epoch": 1,
  "yanked": ["0.0.1"],
  "advisories": [
    {"id": "TRACE-EXAMPLE-1", "severity": "high", "summary": "Example summary", "url": "https://usetrace.si/", "affected": [">=0.0.1 <0.0.3"]}
  ]
}
```

## Capability manifest

`trace version --json` prints a manifest for editors, scripts and companions to check what this binary supports:

| Key | Meaning |
| --- | --- |
| `version`, `commit`, `date` | Build information, as in `trace version` |
| `schema` | Manifest format, currently `1`; keys may be added without a change |
| `release_epoch` | See [Release epochs](#release-epochs) |
| `go_version`, `os`, `arch` | Go toolchain and platform of the build |
| `capabilities` | Sorted list generated from the registered commands: each command path (`why`, `daemon start`), each command's own visible flag (`why --rev`; root flags as `--json`), each supported agent (`agent:codex`), and `feature:release_epoch` and `feature:stack_advisories` |
| `plugins` | `trace-*` programs on `PATH` that run as `trace NAME` (such as `brain` and `graph`) |

Check for a capability instead of comparing versions, for example `trace version --json | jq -e '.capabilities | index("why --rev")'`.

`trace agent show --json` prints the integrations: for each agent its kind, where it can be enabled, what it records (`yes`, `partial` or `no`), its limits, and the latest live check per system (`verified`, `failed` or `no_receipt`) with the versions used. [`docs/capabilities.json`](capabilities.json) adds since which release each command and flag exists (`commands`); a version that is not in `releases` is not published yet.

## Safe restore workflow

```sh
trace log
trace show 2
trace rewind 2 --dry-run
trace rewind 2
trace rewind --undo --dry-run
trace rewind --undo
```

A real rewind saves a safety keyframe and its local restore plan before it
changes files. `trace rewind --undo` finds the latest rewind, even if its
process was interrupted. Pass the printed safety step to select a particular
rewind. Undo restores the paths affected by that rewind, preserves unrelated
edits, and stops if a file has a value outside the recorded before and after
states or the current Git ref differs. Undo creates a new safety step when it
changes files. The Git branch, commit, and staged index stay in place.

`trace rewind STEP` still restores the selected snapshot. This is also how to
use safety steps recorded by older versions, which lack the local restore plan.
Use `--dry-run` to preview either operation. A failed write reports its safety
step in text and in `--json` output. Rewind refuses to replace a file the
safety keyframe cannot capture, including ignored files and symlinks. Use
`--files` to narrow the original rewind. `fork` and `resume` launch the selected
agent unless `--no-launch` is set.

## Operation log and undo

Every covered mutating local command appends an entry to the `oplog` table in
`.trace/trace.db`. `trace op log` lists the newest entries, `trace op show ID`
describes one, and `trace undo` (or `trace op restore ID`) applies its tested
inverse. An undo is a new entry that names the entry it undid; entries are
never rewritten. The log is local to one checkout: it is not synced, not
exported in bundles, and never changes Git history. It keeps the newest 500
entries; `trace gc` also prunes it.

Reversible operations, each with a tested inverse:

| Operation | Inverse |
| --- | --- |
| `config set commit-trailer on\|off` | Set the previous value |
| `config set notes on\|off` | Set the previous value; notes already written stay |
| `config set notes-intent on\|off` | Set the previous value; notes already written keep what they carry |
| `config set session-brief on\|off` | Set the previous value (turning it on writes the brief again) |
| `trail create`, `trail update`, `trail close`, `trail extend` | Delete the created trail or restore its earlier row |
| `trail eval` | Remove the recorded eval row |
| `trail finding resolve\|dismiss` | Restore the finding and trail rows |
| `import --from aider`, `import --from continue` | Remove the sessions, turns and messages that import created |
| `sync enable-auto`, `sync disable-auto` | Restore the previous automatic-sync setting |
| `rewind`, `rewind --undo` | Undo the working-tree restore with its safety step |

Operations that are logged but not reversible: `init` (it installs hooks, a
daemon and a baseline; use `trace uninstall [--purge]`), `import --bundle` and
imports of another Trace database (they merge history and content-addressed
blobs), `import --from git-ai` and `--from agent-trace` (they refresh attribution hints), and `sync` /
`sync push` (they advance remote upload state). `trail review` is not logged
because its findings are review evidence that a later review updates; other
commands are outside the log until they are covered.

Restoring rows refuses when the row changed after the logged operation, so an
old entry cannot silently overwrite newer work. Restoring a trail that newer
findings still reference fails with the database's reference error; undo the
newer entries first. An entry that was already undone reports its undo entry.
`trace undo` skips entries that are not reversible.

## Why a line is there

`trace explain` answers what a reviewer or the next developer asks about a line.

```sh
trace explain billing/retry.go:42                 # the file as it is now
trace explain billing/retry.go:42 --rev main      # the file in a commit, branch or tag
trace explain 'https://github.com/OWNER/REPO/blob/COMMIT/billing/retry.go#L42' --fetch
```

The answer has:

- the checkout, the branch and the commit it is about, and whether the file has changes that are not committed;
- who wrote the line, in which turn and session, and how sure that is, by the [same evidence](attribution-limits.md#who-changed-a-file) as `trace why`. When several turns could have written it, it names them all and chooses none;
- what the turn was asked to do, in one line, the edit that added the line, the other files the turn changed and how often it used each tool;
- the commit, and the earlier ones when Git rewrote it;
- with [Trace Graph](companions.md), who uses the code, which tests reach it and whether they passed on this commit;
- the checks recorded with `trace trail eval` and the open findings of the file;
- how to take the change back: `trace revert` for the turn and `git revert` for the commit, and whether each would work now;
- under **Not known**, every part that is missing and the reason.

An address of a line on GitHub can come from a file, a commit or a pull request; copy it from the line number. One that names a branch means what the branch had at your last fetch, or has now with `--fetch`. On the left side of a commit's diff, the line is the one from before the commit. An address of a repository that is not a remote of this checkout is refused, unless the checkout has that commit.

Nothing is downloaded without `--fetch`. With it, Git gets a missing commit and the repository's Trace notes from the remote. No branch moves and nothing is checked out.

In a clone without `.trace/`, the author comes from [commit notes](#commit-notes), and the commit, the callers and the tests from the clone itself. The conversation is only on the computer that recorded it, and the request is in the note only where `trace config set notes-intent on` was run.

`--with-imported` also asks the records of other tools that `trace import` read, where Trace itself does not know the author. The answer then says "from a Git AI note" or "from an Agent Trace record": nobody signed those.

The conversation is not shown, only how many messages it has. `--conversation` adds the first 20, redacted. What the turn's tools were given and what they returned is never shown. If the turn was uploaded, the answer ends with its page on the dashboard. The address holds the project's name and the turn's ID, and the server checks at every visit whether the visitor may read this history.

`--json` prints one object, `schema` 1, to which keys may be added. `missing` lists what is not known, and `recovery[].state` is `ready`, `blocked`, `nothing` or `unchecked`. In both forms secrets in the code are masked and lines are cut after 500 characters.

`/explain` in the [terminal UI](tui.md), the MCP tool [`explain_line`](mcp.md) and [tasks for VS Code, Cursor and Zed](editors.md) give the same answer, and the [pull request action](../actions/pull-request/README.md) prints the command for its commit.

## Take back one turn

`trace revert` removes what one agent turn changed and keeps everything done since, by you or by another agent. `trace rewind` goes back in time; `trace revert` does not.

```sh
trace explain billing/retry.go:42                  # names the turn
trace revert 7                                     # preview: the exact patch and a plan ID
trace revert 7 --worktree                          # make the change in REPO-revert-7 and test it there
trace revert 7 --apply --expect-plan PLAN_ID       # make it here
trace revert 7 --branch undo-retry                 # commit it on a new branch, for a pull request
```

A turn is a step number, a turn ID or a `trace://turn/ID` reference. `--file PATH` takes back only that file and can be repeated. `--rev COMMIT` previews against a commit instead of the working tree.

The default preview and `--preview` read saved history without recording
new objects. Trace uses temporary files for the proposed contents and
patch, then removes them on return. Applying a plan still saves a safety
snapshot so you can undo it.

It works from the contents recorded before and after the turn, and follows the turn's lines through each later recorded state. All of the turn's lines must still be there, together, and there must be one way to take them out. Otherwise nothing is changed, the reason is printed with the later turns that touched the file, and the exit status is 2. It refuses:

- lines a later edit changed, split or partly removed, and text added where the turn deleted lines;
- repeated identical lines whose owner is unclear;
- a file the turn created that was edited later, or one it deleted that exists again;
- binary files and files over 1 MiB that changed since;
- a file two sessions edited at the same time;
- a turn without a recorded end, a file the agent reported but Trace did not capture, and contents removed by `trace gc`.

Renames made by the turn are undone with later edits kept, and a file moved after the turn is found under its new name. A preview writes only to `.trace`. `--apply` fails if the commit, the branch or an affected file changed after the preview, never touches the Git index, puts the files back if writing fails, and is undone with `trace undo`. `--branch` commits in a new worktree and prints the commands to push it; Trace pushes nothing. A new worktree does not have ignored files, such as installed packages.

Taking lines out can leave code that no longer builds, for example when later work calls a function the turn added. Run your tests on the result. With [Trace Graph](companions.md) installed, the preview, `--worktree` and `--branch` name the functions that change, who calls them and the tests that can reach them.

## Cross-agent resume

`trace resume` continues a session recorded with one agent in any agent with a launch capability, for example after a Claude Code session:

```sh
trace resume 7 --agent codex              # rewind to step 7, start Codex
trace resume 01JD3 --agent cursor --fork  # a session's latest step, in a new worktree
trace resume 7 --agent agy --preview      # show the plan and the handoff, change nothing
```

The argument is a step number or a session: a Trace session ID, a unique prefix of one, or the agent's own session ID; a session resolves to its latest step. Exact Trace or agent session IDs win over prefixes, and `_`, `%` and `\` in a session name are matched literally. A number is a step, unless it is also a session ID, an agent session ID, or (with at least 4 digits) a prefix of a session ID; then `resume` refuses it as ambiguous and `--step` or `--session` decides. Before anything touches the tree, `resume` checks that the agent has a launch capability (otherwise it fails with the list of agents that do) and, unless `--no-launch` is set, that its program is on `PATH`. Then it prepares the tree: for a step, a rewind with a safety keyframe (as `trace rewind`); for a session whose files changed after its latest step, nothing, so that later work by you or another agent is kept and listed in the handoff (`--rewind` goes back anyway); with `--fork` a new worktree beside the repository (as `trace fork`, named `REPO-fork-STEP[-SUFFIX]`), which gets the files as they are now if a session's files changed after its latest step, and leaves this worktree and its staged and unstaged changes alone; or with `--no-rewind` nothing. `--preview` writes nothing at all, not even the context file.

A session's last request can be unfinished: its agent was killed, or its last hook was lost. It has no step yet, but it is part of the handoff, with the files it changed. Unless you use `--preview` or `--fork`, `resume` ends that turn, so that what the next agent changes is not credited to it. If the first agent is still running in this worktree, stop it first. Without `--agent`, it starts the session's own agent when that agent can be launched, else `claude-code`.

The handoff is built from Trace history only and contains the source session and agent, the original goal (the session's first prompt; when that session itself continued an earlier one, the goal and the turns of all of them), up to 20 latest turn prompts, the files changed since the session started with added/removed line counts, the last result of each check recorded with `trace trail eval` and the commit it ran on, files changed after the step and who changed them, files whose content is not recorded, whether the last turn was interrupted or never finished, the names of the project's instruction files, the last response (up to 1,200 characters), open items found in it (unchecked `- [ ]` items, `TODO`/`FIXME` lines and bullets under a "Next steps"-style heading) and how to see more with `trace show`, `trace log`, `trace diff` and the MCP tools `get_turn`, `get_messages` and `search_history`. Prompts are clipped to 500 characters, the file list to 60 entries, and the whole text to `--max-context-bytes` (default 12288, from 1024 to 102400, below Linux's 128 KiB limit for one argument); a cut is marked and never splits a redaction marker. Every field (prompts, responses, open items, file paths) is redacted before it is clipped, and the whole text again afterwards, so history stored before a redaction rule existed does not leak and a clip cannot expose the start of a secret; paths matching the secret excludes are left out, also from `--json` `files` and `todos`. NUL, other control characters except newline and tab, and terminal escape sequences are removed. Line counts read the first 256 KiB of each file and are computed only for the listed files.

The handoff is written to `.trace/context.md` in the target worktree (Git-excluded, mode 0600) and passed as the agent's initial prompt argument. No project instruction file (`CLAUDE.md`, `AGENTS.md`, `.cursor/rules`, `GEMINI.md`) is written or changed:

| Agent | Command |
| --- | --- |
| `claude-code` | `claude "<handoff>"` |
| `codex` | `codex "<handoff>"` |
| `cursor` | `agent "<handoff>"` |
| `agy` | `agy --prompt-interactive "<handoff>"` |

Text output names the step, the undo command or fork path, the command (with the handoff shown as `<handoff context>`) and the context file; `--no-launch` then prints the handoff. `--json` returns `step`, `mode` (`rewind`, `fork` or `in-place`), `path`, `safety_step`, `session_id`, `source_agent`, `agent`, `command`, `context_file`, `context_bytes`, `truncated`, `goal`, `turns` (how many the handoff covers), `files`, `todos`, `changed_since`, `interrupted`, `preview` and `launched`, plus `context` with `--no-launch`, `unfinished_turn` (its `finished` says whether the agent's session file shows that it was finished after all) and `files_not_stored` when there are any. Rewinding still writes a safety keyframe even with `--no-launch`; use `--preview` for a plan without side effects.


## Independent review

`trace review` sends a redacted diff to one or more headless reviewers
(`claude-code`, `codex`, the `trace run` launchers `continue`, `vibe`, `crush`
and `aider`, or `openai-compatible` with an explicit local endpoint) and can
add a judge, recorded intent, Graph impact evidence and Brain decisions:

```sh
trace review --agents claude-code,codex --judge claude-code
trace review --rev 'origin/main...HEAD' --agent codex --no-launch
trace review --rev 'origin/main...HEAD' --agent codex --fail-on high
trace review --agent openai-compatible --openai-base-url http://127.0.0.1:11434/v1 --openai-model llama3.1
```

The OpenAI-compatible endpoint is off by default; Trace contacts no server
unless `--openai-base-url` is passed. It is a Preview. [Independent
review](review.md) documents every option, including the reviewer registry,
local endpoints, GitHub pull request input, follow-up reviews, file and
section selection, the `--fail-on` severity gate (exit 2 when a finding is at
or above the selected level; reviewer failures still exit 1), and the
Markdown, SARIF and JSON output formats.

## Trails

A trail groups recorded history under a goal and carries review findings and
eval evidence. [Trail design](trail-design.md) has the data model.

```sh
trace trail create --title "Rate limit the public API" --goal "Protect /v1"
trace trail review <trail> --rev 'origin/main...HEAD' --agent codex
trace trail eval <trail> --name build -- go test ./...
trace trail gate <trail>
trace trail stats --json
trace trail stack <trail>
```

`trail eval` runs the command locally (no model call) and appends one record
with pass/fail, exit code, duration, the redacted command and the current Git
head; it returns the command's exit status after recording. `--optional`
keeps a result out of the gate. `--report` names the test report the command
writes, a file, a directory, or `-` for its output, and keeps the names and
results of the tests for [`trace verify`](#tests-of-the-changed-code). A report
that was there before the run, or that is damaged, does not count, and a report
file is no uncommitted change. `trail gate` exits 2 while the latest required
result for an eval name is failing or was recorded at another head, and
`trail evals` prints the timeline.

A trail without required evals passes that gate, which only says that nothing
failed. `trail gate --strict` asks for proof: at least one required check, and a
pass for each on exactly the current commit. It also requires the
`require-check` rules of `.trace-policy`, read from the commit the branch
started from. `trail eval` records whether the files matched the commit, and
a strict gate refuses a pass from a modified working tree or one whose files
changed during the run. For uncommitted changes, local text output shows a
sample path when available, for example an untracked `.mcp.json` created by
`trace init`. This diagnostic stays out of the saved eval and JSON. Trace
omits paths matching its built-in credential file rules.
`trail eval --isolated` runs the command in a temporary
checkout of the commit instead; ignored files such as installed packages are
not in it. The [states](#verify-a-change) are the same as in `trace verify`.

`trail finding resolve|dismiss|reopen` changes the state of a finding and notes
the commit that is checked out, with `--reason` also why. `trail finding show`
prints the finding's whole history. When a review of later code reports a
resolved finding again, it was not fixed, so it is open again; a dismissed one
stays dismissed. [`trace evidence`](evidence.md) shares findings with the team.

`trail stats` reports finding acceptance across trails: accepted means
`addressed` or `resolved`, rejected means `dismissed`, and `open` is pending.
It groups by severity, by the scoped review rule that covered the finding's
path and by the agent that reported it; `--trail` limits it to one trail.

`trail stack` resolves the commits recorded in the trail's step range to local
branches and GitHub pull requests. It is read-only: one `gh pr list` and
`git show`/`git branch --contains`, never a branch, commit, pull request or
review change. Pull requests chain into a tree when one's base ref is another's
head ref, and the ones the trail reached are marked. Without `gh`, with
`--local`, or when no commits are recorded, it shows the local view instead.
Every command supports `--json`.

`trail watch <trail> [--interval SECONDS] [--polls N] [--local]` polls the
same stack and prints it once, then again whenever a poll changes it: a pull
request merged, closed, reopened, changed its head or base, or appeared. It
stops when a pull request in the trail merges or closes, or after `--polls`
polls (0 waits indefinitely, until interrupted). It is read-only: every poll
is the same `gh pr list` and `git` reads as `trail stack`, and it never
creates, merges or closes anything. With `--local` it polls only local
branches and commits and ends when the trail's head is no longer on a local
branch.

## Signing in and sync

Everything on this page works without an account. Signing in is optional and
enables upload to the hosted service; see the [sync guide](sync.md) for
passphrases, access control and recovery.

`trace login [--endpoint https://usetrace.si] [--device NAME] [--no-browser]` signs this computer in with a short code entered on the website. It works outside a repository. `trace enable [--agent NAME,...]` enables the supported user-level integrations across projects; without `--agent`, it resumes the saved selection or detects supported installed agents. `trace disable` pauses recording and automatic uploads across projects without removing the login or history. Agent trust/restart/extension steps remain required where reported.

`trace sync` uploads the current project immediately; normal uploads happen automatically after login and enablement. `trace sync disable-auto` and `enable-auto` control this project independently. `trace login --mode pro` and `--mode team` preserve legacy GitHub sync.

`trace connect [--remote you/project] [--endpoint https://usetrace.si] [--no-browser]`
approves a private connection to your hosted dashboard and enables background
upload. Run it from an initialized repository. Sign in and approve the displayed
device in your browser; an account alone does not authorize a CLI until approval.
Use the dashboard's Connected CLIs view to revoke it, or reconnect after expiry.
GitHub repository access is not required for this personal mode.

Sync is off until login. `trace login` opens a browser and returns to the running CLI after approval. Use `--device-auth` for remote/headless sessions. Add `--auto-sync` to upload existing and new history in the background; use `trace sync disable-auto` to turn it off.

## Experimental commands

These commands exist in the binary but are opt-in and may change. Nothing here
runs unless you call it.

| Command | What it does |
| --- | --- |
| `trace git-native enable\|disable` | Create or remove the opt-in marker `.trace/git-native` |
| `trace git-native checkpoint` | Save a checkpoint to the local Git branch `trace/checkpoints/v1` |
| `trace shadow start NAME` | Create the local branch `trace/shadow/NAME` at `HEAD` |
| `trace shadow list` / `trace shadow delete NAME` | List or delete shadow branches |
| `trace shadow restore NAME DEST` | Check a shadow branch out into a new worktree at `DEST` |
| `trace cloud-run ...` | Submit selected files and a command as a remote job; see [cloud-run](cloud-run.md) |

By default Trace creates no Git branches, notes or commits; history lives in
`.trace/`. These commands are the exception, and only when you run them.

## Automation

`--json` output is intended for scripts. Step numbers remain stable even when retention removes an older step. The global flag does not change the MCP stream or internal agent hooks.

Any executable named `trace-<name>` on `PATH` is offered as `trace <name>` and
listed in `trace --help` as `plugin: <name>`. That is how `trace brain` and
`trace graph` work. Unrelated programs that happen to use the same prefix (for
example the Linux tool `trace-cmd`) appear there too; they are not part of
Trace. See [plugins](plugins.md).

## Environment variables

| Variable | Effect |
| --- | --- |
| `TRACE_HOME` | User-level Trace directory (default `~/.trace`); must be an absolute path. Holds the redaction key, login and generated integrations |
| `TRACE_NOTES_SIGNING_KEY` | A 64-hex-digit Ed25519 seed that signs [commit notes](#commit-notes) instead of `notes-signing.key`; meant for CI secrets |
| `TRACE_LOG_LEVEL` | Daemon log level: `debug`, `info`, `warn` or `error` |
| `TRACE_MAX_FILE_BYTES` | Largest single file a capture stores (default 64 MiB). A larger file is left out of the history and named by `trace show`, `trace log` and `trace status`; raise the limit, or exclude it in `.traceignore` |
| `TRACE_MAX_CAPTURE_BYTES` | Largest total size of one capture (default 512 MiB) |
| `TRACE_MIN_FREE_BYTES` | Free disk space below which capture pauses (default 64 MiB) |
| `TRACE_MAX_STORE_BYTES` | Size budget of `.trace` reported by `trace doctor` and used by automatic cleanup (default 5 GiB) |
| `TRACE_MAX_SPOOL_BYTES` | Size limit of the event spool used while the daemon is unreachable (default 256 MiB) |
| `TRACE_AUTO_GC=0` | Turn off the daemon's automatic `gc` |
| `TRACE_AUTO_CLEANUP_WORKTREES=1` | Let the daemon remove eligible Trace-created worktrees automatically |
| `TRACE_COMPANIONS=0` | Turn off the Brain and Graph integration |
| `TRACE_BRAIN_BIN`, `TRACE_GRAPH_BIN` | Companion executable to use instead of `trace-brain` / `trace-graph` from `PATH` |
| `TRACE_NO_UPDATE_CHECK=1` | Turn off `trace update-check` |
| `TRACE_SYNC_PASSPHRASE` | Passphrase for end-to-end encrypted sync; see [sync](sync.md) |
| `TRACE_SYNC_URL`, `TRACE_GITHUB_CLIENT_ID` | Default endpoint and client ID for custom `trace login` setups; see [sync](sync.md) |
| `TRACE_CELL_ENDPOINT` | Endpoint used by `trace api --to cell` |
| `TRACE_HERMES_REPO` | Repository path for the [Hermes observer](agents.md#hermes) |
| `TRACE_MCP_AUTH_TOKEN` | Bearer token required by `trace mcp --http` (alternative to `--auth-token`; mandatory with `--allow-remote`) |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | Default collector URL for `trace export --format otlp` when `--endpoint` and `otlp-endpoint` are not set |
| `OTEL_EXPORTER_OTLP_HEADERS` | Comma-separated `key=value` headers sent with `trace export --format otlp` HTTP requests |
| `ACCESSIBLE=1` | Bare `trace` prints help instead of opening the terminal UI |
| `NO_COLOR` | Terminal UI starts in the mono theme |

Agent-specific profile variables such as `CLAUDE_CONFIG_DIR`, `CODEX_HOME`,
`COPILOT_HOME` and `GEMINI_CLI_HOME` are honored where
[agent integrations](agents.md) says so.
