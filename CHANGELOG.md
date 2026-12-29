# Changelog

All notable changes to the Trace CLI are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and the project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
While the version is below 1.0.0, minor and patch releases may change behavior,
flags and file formats.

## [Unreleased] - next: 0.0.4

### Added

- **Find lines across a file.** The local dashboard can return matching
  line numbers for an inspector without fetching every attribution page.
  It searches the same redacted text that appears in line history.

- **Keep attribution on GitHub squash merges.** `trace notes github`
  previews the workflow. `--write` creates it locally. The action checks the
  target commit and bot signature, reports missing source notes, retries
  delayed pull request lookups and skips publication on reruns.
- Live checks recognize explicit Factory and Antigravity login failures
  and compare file contents byte for byte.

- **Inspect a line in VS Code.** The optional [Trace Line History
  extension](editors/vscode/README.md) shows the saved line, its recorded
  turn, a handoff and a file revert preview. A separate committed view
  reads shared notes and their signatures. Available from source.

- **Trace a line in the local dashboard.** Start at `trace dashboard --line
  FILE:LINE`, read the evidence, open the matching handoff and preview
  removing a step's edit to the selected file. Changes still require the CLI.
- **Review shared attribution.** `trace dashboard --review` shows committed
  source and local Trace note signatures without opening personal history.
  Clones with only Trace notes open this view automatically.
- **Read a handoff before switching agents.** `trace brief` and the MCP tool
  `get_brief` show a session's goal, recent turns, files and possible
  follow-ups alongside today's checkout, unfinished requests, open findings
  and local check results. Select a step, session or path. The local
  `trace dashboard` filters turn history and previews the text before copying.
  Read-only handoffs also work with 0.0.3 recordings. Passing checks
  without a record of their input files remain unverifiable.
- **`trace agent show`.** What Trace records for each of the 31 agents, its
  main limit, and the latest live check with the real agent on each system.
  The same facts are in `docs/capabilities.json`, with the release each command
  and flag first appeared in. An agent is called verified only when a receipt
  of a passing live run is recorded; a failed or missing run says so.
- **Command groups.** `trace session list|info|current|tokens|stop|attach`,
  `trace checkpoint list|explain|diff|search|tokens|rewind|resume|push`,
  `trace auth login|logout|status`, `trace agent list`, `trace recap`,
  `trace doctor bundle|logs`, `trace trail ready|reopen|resume`,
  `trace trail finding list|show` and `trace labs`. The flat commands keep
  working, and the TUI offers the new ones too. `trace session attach` adds a
  Claude Code session that ran without Trace, redacted and undoable.
- **`trace verify`** says whether a change is proven ready to review. It joins
  required checks, `.trace-policy` rules, approval, open findings and who wrote
  each changed line. A result counts only for the exact commit it ran on, so an
  old, skipped, missing or unrelated pass is never shown as verified.
- **`require-check NAME`** in `.trace-policy` names a check that must pass on
  the last commit. It is read from the base, so a change cannot drop it.
- **`trace trail gate --strict`** passes only with proof, and `trace trail eval`
  records whether the files matched the commit. `--isolated` runs a check in a
  temporary checkout.
- **Tests of the changed code.** `trace verify` lists each function a change
  touched and says whether a test that uses it passed on exactly this commit,
  which test that is and why it was selected. `trace trail eval --report` records
  the results of `go test -json`, JUnit XML, Jest, Vitest and Mocha; in CI,
  `trace verify --tests` and the action's `test-reports` read the reports a job
  already wrote. An unrelated pass, a skipped test or an edited test file proves
  nothing. See [tests of the changed code](docs/cli.md#tests-of-the-changed-code).
- **`require-relevant-tests [GLOB]`** in `.trace-policy` asks for such a pass for
  every changed function. `require-tests-on-ai-impact`, which only looks for a
  changed test file, still works as before.
- **One reference for a turn everywhere.** `why`, `blame`, `show`, `verify` and
  pull request reports name the turn as `trace://turn/ID` (`turn_id` in JSON).
  Unlike a step number it is the same in every clone. `trace show`, `anchor` and
  `checkpoint explain|tokens` accept it.
- **`trace revert TURN`** takes back what one agent turn changed and keeps all
  later work, yours and other agents'. It previews the exact patch, can make the
  change in a separate worktree or on a new branch, refuses when later edits
  overlap, and will not apply a preview that is out of date. It names the
  functions that change, who calls them and the tests that can reach them.
- **`trace explain FILE:LINE`** says why a line is there: who wrote it and how
  sure that is, what the turn was asked to do, the edit, the commit, who uses the
  code, which tests reach it and whether they passed, open findings, and whether
  `trace revert` or `git revert` can take it back. It also takes the address of a
  line on GitHub, works in a clone with only the repository's notes, and lists
  what is not known. The conversation stays out unless you ask for it; when the
  turn was uploaded, the answer has its page on the dashboard. The MCP tool
  `explain_line`, `/explain` in the TUI, the pull request comment and
  [tasks for VS Code, Cursor and Zed](docs/editors.md) lead to the same answer.
- **`trace evidence`** shares what a team needs from a review and nothing else:
  findings and what became of them, how checks ended, how many lines came from
  which agent, and decisions with their reasons. Signed statements travel as Git
  notes in the repository's own remote, or in a file. Prompts, messages, code and
  commands stay on your computer, `--dry-run --json` shows the statements first,
  and `no-share GLOB` in `.trace-policy` keeps files out. Help explains why
  reused and forwarded statements may retain text with `--without-text`.
  A closing from a computer that was offline cannot hide a newer report.
  `trace verify` counts the open
  findings that teammates shared. See [sharing review evidence](docs/evidence.md).
- **`trace trail finding reopen`**, and `--reason` for `resolve` and `dismiss`.
  `trace trail finding show` prints a finding's whole history with the commit at
  which it was closed.
- The terminal UI no longer shows "0 rows pending" when it cannot read how far the
  upload got. It says so.
- The MCP tool `why_line` reads commit notes, like `trace why`, and takes a
  commit as `rev`.
- **`trace resume --preview`** shows the plan and the handoff and changes nothing.
- **How a line's author is known.** `trace why`, `blame`, `verify`, commit notes
  and the MCP tools now carry the evidence: a tool call named the file, or the
  file only changed while a command or the turn was running (`inferred`). When
  the recording does not show who made a change, the line says `unknown` and
  lists the turns that could have. See [attribution and its
  limits](docs/attribution-limits.md#who-changed-a-file).
- **What the recording is missing.** `trace status` and `trace doctor` count
  lost prompts, files that changed while Trace was not running, files too large
  to store, and events that were dropped or failed. `trace show` names the files
  that changed during a turn without being credited to it.
- **`original_path`** in `why` and `blame` names a renamed file's earlier name.
- **`trace --help` is grouped** by what a command is for, and every command has
  a description.

### Changed

- A session hook can recognize an active recorder by the startup lock
  without opening an extra socket connection. Cloud validation patterns
  compile when the corresponding command first uses them.
- Hooks do less work at startup. Credential patterns compile on the first
  possible match and command-specific validators compile on first use.
- For a file restored to an exact earlier state, `trace why` can stop
  reading history at the first occurrence of that state. Historical queries
  keep their cutoff. Rewind reuses copy buffers and verified small blobs
  across consecutive writes by the same worker.
- `make perf` reports all four hook timings and mean child CPU time even
  when another timing exceeds its limit. The elapsed-time limits still apply.
- The terminal UI previews history locally before a manual push or turning on
  background uploads for a project. Press `y` to confirm. The preview flags
  every path that shares a file version containing a possible credential.
  A changed destination requires a new confirmation.
- Home search identifies unavailable or failed sources and keeps results from
  other sources selectable.
- `trace trail eval` can now show a sample uncommitted path in its local text
  output and suggests `--isolated` to check the commit.
- **The cost in `trace report` is the cost of the change.** It used to add up
  every turn from a week before the first commit, including other work.
  `usd_per_commit` and `usd_per_ai_line` now divide the cost of the turns that
  wrote the lines. The old total stays in `total_usd` and is labelled as the
  period's. Unpriced turns are counted, and estimates are called estimates.
- **The pull request action reports readiness.** It reads existing check runs,
  statuses, reviews and conversations, and writes the job summary too, which
  works for forks. It needs `checks: read`, `statuses: read` and, to tell reruns
  apart, `actions: read`. It also works before a repository has Trace notes.
- **`trace resume SESSION` keeps work done after the session's last step** and
  tells the next agent about it. It used to rewind over it; `--rewind` still does.
  Naming a step rewinds to it as before. `--fork` copies the files as they are.
- **The handoff says more.** It includes recorded checks, the last response, a
  last request that never finished, who changed files since, files that are not
  recorded, and which instruction files the project has. When the session itself
  continued an earlier one, it keeps the original goal and all turns.
- **A person's change during a turn is no longer the agent's.** Every file that
  changed while a turn ran used to be credited to it. Now a change needs a tool
  call that names the file or a command that was running.
- **More Claude Code and Cursor hooks**, for failed commands, MCP tools,
  subagents and interruptions. Run `trace init` or `trace setup` again to
  install them; until then those events are found in Claude Code's transcript or,
  for Cursor, missing.
- **A resolved finding opens again** when `trace trail review` of a later commit
  still reports it. It used to stay resolved, which hid a fix that did not work. A
  dismissed finding stays dismissed.
- **Policy rules also cover the lines that a merge commit adds itself**, such as
  a conflict resolved by an agent. Lines that come from a merged branch are still
  judged by their own commits. `require-signed-notes` asks for no note on a merge
  commit, because Trace writes none.
- **`require-relevant-tests` is not met by code Trace Graph cannot read.** A
  changed source file in an unsupported language used to pass.
- **`trace verify` stays `pending` when GitHub's reviews, conversations or checks
  could not be read.** It could say `ready` before.
- **`trace worktree gc` keeps a worktree whose commit is on no branch or tag** and
  lists it, because removing it could lose that commit.
- **`trace notes setup` fetches into `refs/notes/remotes/REMOTE/`** and merges from
  there, so a plain `git fetch` no longer overwrites notes that you have not
  pushed. Run it again to replace the old setting.
- **Costs use the Claude prices published on 23 December 2026**, and a model that
  Trace has no price for is unpriced instead of getting a similar model's price.
- One file that is too large or not readable no longer stops the recording of a
  turn. The turn is recorded without it, and says so.
- `trace trail gate` says so when nothing was verified. Its result is unchanged.
- `trace sessions` prints start times as dates instead of milliseconds. `--json`
  is unchanged.

### Fixed

- The session-start performance check now waits for the daemon's initial
  refresh and supplies a brief of exactly 6,144 bytes. Previously the
  refresh could replace the fixture, which also exceeded the hook's limit.

- A file saved during attribution could show the origin of a different
  line on disk. Git now checks the supplied text for supported files.
- Revert patches for files in a new directory no longer include the
  temporary restore bookkeeping file.
- `trace agent-help --write FILE` creates a new file and refuses to replace
  existing project instructions.
- Simultaneous evidence and notes pushes retry after Git rejects a stale
  reference with `incorrect old value provided`. Trace fetches and merges
  the other writer's changes before trying again.
- Resume previews, rewind dry runs and selective revert previews leave
  unsaved drafts out of the repository's object store. The local dashboard
  and MCP server open both history and recorded objects read-only.
- Adding another integration keeps the automatic session brief off when
  disabled. The cache respects updated path exclusions. Follow-ups skip
  completed boxes, code fences, labelled thinking and tool output.
- `init --if-needed` checks for the recorder and missing integrations.
  Initialization keeps manual MCP registrations. Uninstall preserves
  entries edited after installation.
- A stale spool marker no longer prevents the recorder from restarting.
  During startup, `trace init` waits for fresh readiness even if the new
  process already holds the lock or has published its PID.
  When the socket probe fails, `trace status` also checks for an active
  recorder that accepts events through the durable spool.
- A Go test whose package is unknown can no longer inherit the result of an
  unrelated JUnit test with the same name and an empty suite or class.
- **A file of more than 4 MiB written by an agent was not credited to it.** The
  agent sends the content with the event, and the event was dropped. Trace now
  shortens long texts in such an event and keeps its session, tool and path. Of
  a prompt that large, the first 256 KiB are recorded, up to the end of a line.
- **A used-up GitHub request limit** during sync is named, with the time to wait,
  instead of being reported as missing access to the repository.
- **Function changes in builds with Tree-sitter.** Of several functions with one
  name, such as `init` in Go or a Python property's getter and setter, only the
  last was compared. Renaming a Go receiver variable was recorded as another
  method, and equal functions could be paired differently each time.
- **Events queued while Trace was busy could be read in the wrong order**, mostly
  on Windows, whose clock moves in steps, or after the clock was set back.
- **A file written within milliseconds of a prompt** could be recorded as a
  person's change, because Linux dates files by a clock that is slightly behind.
- **Test results kept the local path of a test file** when the repository was
  opened through a symbolic link, so the file was not recognized as its own.
- **Codex sessions on Windows were recorded late or not at all** while Codex had
  the session file open, because Windows lists such a file with an old size.
- **Every command waited five seconds in a terminal that does not answer
  questions about its colors**, such as one made by a script. Trace no longer
  asks.
- **The terminal UI killed running commands.** Any other command key, Esc,
  quitting and a limit of 30 seconds ended a rewind in the middle, with some
  files restored and others not. A command that changes files or history now
  runs to its end, and reviews, uploads and refreshes have up to 30 minutes.
- **A cancelled rewind preview could come back** while you typed, and the next
  `y` applied it. A result that arrives late no longer replaces a form either.
- **Recorded text could control the terminal.** A prompt, diff or file name with
  escape sequences could write to the clipboard or clear the screen. They are
  removed in the terminal UI and wherever `trace` prints to a terminal.
- **The terminal UI acted on another step than the one it showed**: after a
  jump to an older step, when a new step was recorded, and after a filter.
  `#12` could open step 129, and `@main.go` another file of that name.
- **The terminal UI crashed on some emoji**, froze on very long lines, lost its
  header to diffs with tabs, and selected the wrong row with the mouse in
  System. Opening a code search result always failed.
- **File names in the session brief** are cleaned and redacted like its other
  text. One with line breaks could add instructions for the next agent.
- **Errors that say what to do.** A step that does not exist, a directory
  outside a Git repository and a repository without Trace were reported as
  `sql: no rows in result set`, `exit status 128` and a failed `stat`. When Git
  refuses a repository, such as one of another owner, its reason is shown.
- **An interrupted prompt no longer swallows the next one.** After you stopped an
  agent such as Claude Code mid-turn, the next prompt was not recorded and its
  edits were credited to the first. The unfinished turn is now saved as
  `interrupted`. A session that ends mid-turn is closed the same way, so later
  edits by you are no longer credited to it. `trace status` lists open turns.
- **Tokens and cost of Claude Code turns were 2.1 to 2.5 times too high.** Claude
  Code repeats a model request's usage in each record of its reply, and Trace
  added up all of them. Each request now counts once. Turns recorded by 0.0.3 and
  older keep the old numbers.
- **Codex turns have a model, tokens and a cost again.** Codex 0.174 changed the
  record that names the model, so it was never read, and tokens were lost when
  the daemon read a turn in several parts. Subagents no longer replay the
  parent's history, and a follow-up message joins the running turn.
- **Lost hooks and killed agents.** A turn whose prompt or stop hook never came,
  or whose agent was killed, is now closed at the right time and keeps its
  prompt, tokens and edits. Before, it stayed open and took the next edits.
- **Changes made while Trace was not running** are recorded as such instead of
  being credited to the next turn. Changes found by a restarted daemon are
  recorded once.
- `trace session stop` no longer credits later edits to the session it ends.
- `trace why` and `trace blame` follow a file that was renamed without a commit.
- **`trace notes fetch` and `push` with a translated Git.** When the remote had no
  notes yet, they failed on systems whose Git speaks another language than
  English.
- SARIF from `trace policy check` describes every rule. A broken `require-check`
  pointed at the description of another one.
- With `TRACE_AUTO_CLEANUP_WORKTREES=1`, only the end of a main session cleans up
  its worktree, not the end of a subagent.
- The pull request action no longer accepts an approval from someone without a
  role in the repository. On a public repository anyone can leave one.
- **Many more kinds of secrets are masked** before anything is stored: tokens of
  Docker, xAI, Groq, Linear, Notion, Supabase, Databricks, Vault, age, Telegram
  and Discord, cookies, and passwords after `--password`, `curl -u` and `mysql -p`,
  in netrc files, XML, connection strings, URLs with `@` or `/` in the password,
  and variables such as `DB_PASS`. Text that was recorded before stays as it is.
- **Sync uploads history that was imported or merged later.** Rows that sorted
  before the last uploaded one were never sent. Bundles merged by 0.0.3 or older
  cannot be recognized; delete `.trace/sync-state.json` and sync once more to send
  everything again. What the service already has is not stored twice. Two syncs of
  one repository now take turns.
- **One very long line in an agent's transcript**, such as a pasted picture, no
  longer hides everything after it (Claude Code, Codex, Antigravity).
- **An OpenCode part that cannot be recorded** no longer stops all sessions
  without a word. It is tried five times, then left out, and the log says so.
- **A missing stored version of a file** no longer stops the recording of that turn
  and all later ones.
- A file stored while another process ran `trace gc` could be collected at once.
- **`trace uninstall` finds bridge scripts written by another path of the
  `trace` program** (CrewAI, Codebuff, Aider, Hermes), and settings files that are
  symbolic links stay links.
- `trace notes setup` no longer writes through a hook that is a symbolic link into
  the working tree.
- A signed note or statement that names a field twice is refused. Readers disagree
  on which one counts.
- An optional check no longer hides a required check of the same name.
- The MCP tool `get_timeline` could skip edits made in the same millisecond. It now
  also returns `cursor_id`; pass both back for the next page. A blank history query no longer ends the MCP server.
- `trace trail list --json` prints `[]` instead of `null` when there are none.
- The GitLab template (`ci/gitlab-trace.yml`) is valid YAML.
- **Undoing a rewind on Windows.** With history recorded on a Mac or Linux
  computer, `trace undo` refused because Windows cannot keep the recorded file
  permissions. It now compares only what Windows can store.

### Removed

- Unused internal code, including an external agent interface that no command
  used, and a generated report that was committed by mistake.

## [0.0.3] - 2026-12-22

Built from `0811a60`. Changes after the 0.0.2 source (`234cb99`).

### Added

- **The TUI works like a coding agent's terminal.** Home is now a transcript
  with a status line and a prompt instead of boxed panels, and completions are
  a plain list. All screens fit the terminal exactly, down to 60 columns.
- **`/account` in the TUI.** Sign in, sign out, connect one project, sync, turn
  recording or automatic upload on and open the dashboard from one place.
  `/login` and `/connect` show the one-time code inside the TUI, and `/logout`
  asks before revoking access.
- **New commands.** `trace session intents` shows the latest recorded
  intent per session (active first, `--active-only`); `trace enable --global`
  records in every repository with `--org` allowlists and `--exclude` folder
  prefixes enforced at hook time; `trace trail timeline` shows a trail's turns
  and operations in order; `trace search --types` (alias of `--source`) adds
  `trails` and `sessions` result types; `trace changelog` prints local release
  history from `CHANGELOG.md` and git tags, offline; `trace anchor` prints the
  stable `<trace-anchor>` join key for a step, also surfaced by `trace show`.
- **7-workspace TUI Command Center.** `trace tui` is now a Hub/Timeline/Trails/Brain/Graph/Sync/System command center with a 3-tier dynamic `/commands` omnibar, guided forms and watermark polling, over the same read-only state; `trace agent-help` prints the dynamic command guide. The TUI does not add a new dependency.
- **`trace trail watch`.** Polls `trail stack` and prints it again only when a poll changes it (a pull request merged, closed, reopened, or changed head/base), stopping on merge/close or after `--polls` polls. Read-only, like `trail stack`; `--local` polls local branches only.

### Fixed

- **Codex capture on codex-cli 0.178.0.** The rollout parser rejected
  `session_meta` lines whose `source` is a plain string (`"exec"`) instead
  of an object, so the tailer's fresh-file baseline stored an empty session
  id and skipped the whole rollout. Both shapes are now accepted, and
  Codex is promoted from Preview to Verified (real Linux capture on 0.178.0
  with `scripts/live_acceptance.py`).
- **Files created right after their directory are recorded.** The daemon's
  file watcher missed a file written in the moment between listing a new
  directory and watching it, so the change was only found by a later full
  scan. New directories are now listed again once they are watched.
- **`trace sync pull` survives a poor connection.** Temporary failures are
  tried again, and an interrupted download continues from the objects it
  already has the next time the command runs.
- **Very long turns no longer slow recording down.** The text kept per turn is
  limited to 256 KiB; the start and the end are kept.
- **Clear sync messages when the daily upload limit is reached**, for the
  account or for the whole service.
- **Failures while saving a session's parent or span are reported** instead of
  being ignored.

### Changed

- **Session brief on by default.** `trace init` now enables the session brief, so a new repository hands recent recorded history to starting Claude Code, Codex and Antigravity CLI sessions without a separate `trace config set session-brief on`. Repositories initialized before 0.0.3 keep their setting; `trace config set session-brief off` turns it off anywhere. The daemon writes the brief after the first turn.
- **Fuzzy search finds inflected forms.** `--fuzzy` expands each word to its common inflections (`restart` finds `restarts`/`restarting`/`restarted`, `retry` finds `retries`, `tokeniser` finds `tokenizer`) in addition to prefixes. Exact search (no `--fuzzy`) is unchanged. On a 16-query labeled fixture, `--fuzzy` recall@5 goes from 0.81 to 1.00.

### Removed

- **Gemini CLI adapter.** Google discontinued Gemini CLI in favour of
  Antigravity CLI (`agy`, already Verified); `gemini` is no longer an
  integration. Antigravity receives the session brief as an `injectSteps`
  system message on `SessionStart`. `gemini-*` model names still appear in
  pricing, OTel and Agent Trace export, since Antigravity runs Gemini models.

### Performance

- zstd decoder pooling and parallel independent file restores in `trace rewind`/`trace restore` paths.

## [0.0.2] - 2026-12-15

0.0.2 is the current public release (source `234cb99`, pinned in the
platform's `stack.lock.json`). It adds commit notes, policy checks, reports,
trails, session briefs and turn intent, and publishes Windows archives for the
first time.

### Added

- **Attribution benchmark.** `make bench` replays a recorded agent turn and
  a person's edit through commit, amend, rebase, cherry-pick, `git mv`, a
  reformat, lines added above the agent's, and squash merges (including a teammate's clone before and after
  `trace notes carry`) and prints how many agent lines `trace blame` keeps
  and how many human lines it marks as AI.
- **Agent Trace import.** `trace import --from agent-trace --path FILE`
  reads Agent Trace records another tool wrote (JSON Lines, one record or an
  array) as attribution hints. Records must name a local Git commit; each is
  reported as used or skipped with the reason. `why`, `blame` and `report`
  use them with `--with-imported`, after Trace and git-ai notes, as
  unverified evidence.
- **Turn intent.** Each turn's one-line intent (the first sentence of its
  redacted prompt, at most 100 characters) replaces prompts cut mid-word in
  `trace log` and `trace turns`, and is the `intent` field of `log`,
  `turns`, `why`, `blame`, `search`, the MCP tools and the Markdown
  export. It is derived from recorded prompts, so older history has it too.
  `trace config set notes-intent on` (off by default) adds it to commit
  notes, so a clone with only notes shows it; `notes carry` keeps it.
- **Session brief.** `trace config set session-brief on` keeps
  `.trace/brief.md` up to date after each turn: a redacted summary of recent
  turns, the last turn's open todos, open review findings, Trace Brain
  decisions about recently changed files, and those files. A starting Claude
  Code, Codex or Gemini CLI session receives it as `additionalContext` from
  its `SessionStart` hook, which only reads the file and stays inside the
  `make perf` hook budget. Off by default.
- **Interactive `trace run` and `trace trail open`.** `trace run` discovers
  enabled launchable agents (`--list`), launches a single enabled agent
  directly or presents an interactive picker when several are available,
  while keeping `--prompt` headless execution unchanged. `trace trail open`
  creates or reuses a Git worktree on the trail's branch, writes a redacted
  `.trace/trail-brief-<id>.md` brief with open findings and evals, and
  launches an agent.
- **Unified search.** `trace search` searches history, memories and the code
  map together, with `--source`, `--compact` and a stable JSON schema; the
  MCP server gains a `search` tool.
- **Trail lifecycle.** `trace trail create|list|show|update|close|extend`
  groups recorded history under a title, goal and lifecycle status (`open`,
  `review`, `done`, `closed`). `trace trail review <trail>` reuses
  `trace review` and attaches its structured findings with stable IDs;
  `trace trail findings` lists them and `trace trail finding resolve|dismiss`
  updates their status. Findings can be marked `addressed` only by a
  confirming follow-up review, mapped to GitHub review threads read-only, and
  their threads resolved explicitly with a verified `gh` mutation.
  `trail eval <trail> --name NAME -- COMMAND` appends pass/fail, exit code,
  duration and the Git head as evidence (no model call), `trail gate` exits 2
  while a required result is failing or stale for the current head, and
  `trail stats` groups finding acceptance by rule, agent and severity.
  `trail stack` is a read-only view of the trail's commits as local branches
  and chained GitHub pull requests, falling back to the local commit range
  without `gh`. `trail show` includes the findings, `trail review` renders
  text, Markdown, SARIF 2.1.0 or JSON with the trail's metadata, and Markdown
  session exports add a Trails section. Findings and eval evidence travel
  with exported bundles but are not synced yet.
- **Review.** Reviewers come from the adapter registry (Claude Code and
  Codex, plus the `trace run` launchers Continue, Mistral Vibe, Crush and
  Aider) and from an explicitly configured OpenAI-compatible local endpoint
  (`--openai-base-url`, disabled by default). Team rules can come from a
  hierarchical rules directory scoped by path globs, and `--fail-on` adds a
  severity gate for CI.
- **Import.** Backfill of Aider and Continue chat histories
  (`trace import --from aider|continue`). `trace search` finds imported
  turns and lists them by session, for `trace messages --session`.
- **Commit notes.** `trace notes write [--rev RANGE] [--dry-run] [--force]`
  attaches each commit's attribution, as one Agent Trace record, to the
  commit as a Git note under `refs/notes/trace`, so it can travel with
  `git push`. Notes name agents, models and turn IDs and never contain
  prompt or response text. `trace notes show` prints a note, and
  `trace config set notes on` makes the daemon write a note for every
  recorded commit. `trace why` and `trace blame` read notes for lines Trace
  has no record of, and answer from notes alone in a clone without
  `.trace/`. `trace notes push` and `trace notes fetch` share notes with a
  remote without forcing or losing unpushed notes, and `trace notes setup`
  makes a plain `git fetch` bring them in. Notes are signed with a
  per-install Ed25519 key: `trace keys export` prints the line to commit in a
  repository's `.trace-keys`, `trace notes verify [--strict]` checks
  signatures, and `why` and `blame` drop forged notes and label unsigned or
  untrusted ones. `trace notes carry --from BASE..HEAD --to COMMIT` builds
  the notes of the commits a hosting service's squash or rebase merge made
  from the pull request's notes, matching lines by content; carried ranges
  are `inferred`, name their source commit, and show as `carried` in
  `blame`. Only trusted source notes are carried unless
  `--include-unverified` is given, and then the new note is left unsigned.
  The `actions/notes-carry` GitHub Action runs it on pushes to the default
  branch, signing with a key from `TRACE_NOTES_SIGNING_KEY`. See
  `docs/notes-design.md`.
- **Policy check.** `trace policy check --rev BASE..HEAD` checks the lines a
  range added against a committed `.trace-policy`: `require-signed-notes`,
  `max-ai-share PERCENT% [GLOB]`, `forbid-agent`, `forbid-model` and
  `require-review GLOB` (a `Reviewed-by` trailer or `--approved`). The
  policy is read at the range's base, so a pull request cannot loosen its
  own gate; trusted keys are read from `.trace-keys` at the same commit, so
  a pull request cannot trust a key it adds (`trace report --trust-rev`
  does the same for reports). It exits 2 on a violation and writes text,
  JSON or SARIF. The `actions/pull-request` GitHub Action comments the
  report on each pull request, runs the policy check (an approving review
  satisfies `require-review`) and writes SARIF for code scanning.
- **AI-share report.** `trace report [--rev COMMIT|A..B] [--since 30d]`
  attributes the lines a range of commits added, from recorded turns and
  Trace notes, and reports the AI share by agent, model and directory, the
  evidence behind it (recorded, verified notes, unverified, inferred), how
  many AI lines are still present 7, 30 and 90 days after they were
  committed, and, with local history, AI lines committed against lines
  recorded turns wrote. Text, `--json` and `--format markdown` for a pull
  request comment; it runs in a clone that has only notes.
- **Model per turn.** Trace records the model an agent reports for each turn:
  Claude Code from its transcript and Codex from its rollout. `trace show`,
  `trace why`, `trace blame --json` and the Agent Trace export
  (`contributor.model_id`) name it; agents that report no model leave it
  empty. The store adds a nullable `turns.model` column (schema version 25),
  which sync and history bundles carry.
- **Operation log.** An append-only local `oplog` records mutating commands
  (init, config, import, trail lifecycle and eval, sync state, rewind) with a
  retention limit. `trace op log`, `trace op show`, `trace op restore` and
  `trace undo` inspect and restore them; reversible commands have tested
  inverses, irreversible ones are documented, the log is never synced and it
  never touches Git history.
- **Windows release archives and installer.** 0.0.2 publishes
  `trace_0.0.2_windows_amd64.zip` and `trace_0.0.2_windows_arm64.zip`, and the
  PowerShell installer is hosted at `https://usetrace.si/install.ps1`. The
  `windows` CI job passed on this source: it builds and vets for Windows, runs
  the Windows-compatible package tests and a CLI smoke test. Live agent capture
  and the full test suite on Windows remain unverified.

### Changed

- **MCP server.** `trace mcp` serves 18 read-only tools, up from 14, adding
  `search` and the trail tools.
- **Companions.** `trace search` includes Trace Brain and Trace Graph
  results.

### Fixed

- **Privacy statement.** The README and [privacy](docs/privacy.md) said that
  without an account Trace contacts the network only when you run `trace
  update-check`. Since the update notice was added, a release build also
  fetches `https://usetrace.si/stack.json` on its own, at most once a day
  and only in a terminal; both pages now say so. `TRACE_NO_UPDATE_CHECK=1`
  still turns it off.
- **Imported notes in CRLF checkouts.** With `core.autocrlf=true`, the Git
  for Windows default, working-tree lines end in CRLF while the committed
  blob has LF, so `trace why --with-imported` and `trace blame
  --with-imported` dropped every imported Git AI hint as a mismatch. A
  trailing carriage return is now the only difference they ignore.

- `trace search --fuzzy` matched words exactly instead of as prefixes,
  `--rank relevance` was ignored with the default `--scope all`, and
  `--rank relevance --scope messages` failed with an SQL error. Relevance
  now ranks each turn by its best match in every scope.
- **CodeQL findings.** The retained-spool rewrite now checks its allocation
  size instead of summing two lengths unchecked, and the Slack webhook
  redaction pattern requires the same start-of-credential boundary as the
  other provider patterns, so a webhook URL glued to a preceding letter is
  no longer treated as a credential.
- **Slow release downloads.** `install.sh` no longer abandons a progressing
  archive download after 180 seconds: it shows progress, aborts only
  transfers that have stalled, and resumes interrupted ones from the bytes
  already received where the server supports ranges. `install.ps1` likewise
  gives the archive 30 minutes instead of the 30 seconds used for the small
  manifest and checksum requests.

## [0.0.1] - 2026-12-09

0.0.1 is the first version of the public version line (source `5e8126a`).
[Status](docs/status.md) states what has been verified and how.

### Added

- **Capture.** A per-repository local daemon records each completed agent turn
  as a keyframe: the prompt, the available reasoning and response, tool names,
  read and edited paths, and a compressed snapshot of the changed files, in
  `.trace/` (SQLite and zstd objects). Hooks return immediately and fall back
  to a bounded local spool when the daemon is unavailable.
- **Agent integrations.** 32 adapters: Claude Code (macOS and Linux), Factory
  Droid, OpenCode and Antigravity CLI (Linux) are verified against the real
  agents; 28 more are Preview, among them Codex, Cursor Agent, Windsurf
  Cascade, Copilot CLI, Gemini CLI, Qwen Code, Amp, Pi, Oh My Pi, Kilo, OpenClaude, Kiro, Kimi Code CLI, Auggie,
  OpenHands CLI, Cline CLI, Poolside, Hermes, Zoo Code, Grok
  Build and Goose, SDK bridges for LangGraph, CrewAI, Aider and Codebuff, and
  headless launchers for Continue, Mistral Vibe, Crush and Aider
  (`trace run`). `trace init`, `trace agent`, `trace setup`, `trace enable`,
  `trace disable` and `trace agents` manage them per repository or per user.
- **Agent Client Protocol (Preview).** `trace acp -- <agent>` records ACP
  agents launched by Zed, JetBrains IDEs and other ACP editors.
- **Inspection.** `trace log`, `show`, `diff`, `search`, `messages`,
  `sessions`, `turns`, `activity`, `dispatch`, `stats`, `tokens`, `timeline`,
  `dag`, `experts`, `trail` and `comments`, each with `--json` where it prints
  a report.
- **Line attribution.** `trace why FILE:LINE` and `trace blame FILE` map lines
  to the recorded turn that wrote them, with a confidence (`exact`,
  `normalized`, `inferred`, `uncertain`) and the chain of Git rewrites.
  Attribution follows amend, rebase (including interactive squash, fixup and
  reordering), cherry-pick, `git merge --squash`, formatter runs and whole-file
  moves, using `post-commit` and `post-rewrite` hooks that `trace init` merges
  into the repository.
- **Rewind, fork and resume.** `trace rewind` restores any step after saving a
  safety step, with `--dry-run`, `--files`, `--code-only` and a scoped
  `--undo`. `trace fork` creates a Git worktree at a step. `trace resume`
  continues a session in the same or another agent with a redacted,
  size-capped handoff.
- **Independent review (Preview).** `trace review` runs sandboxed headless
  reviewers (Claude Code, Codex) on unstaged, staged or committed changes,
  with an optional judge, recorded intent, team rules, Trace Graph impact
  evidence, Trace Brain decisions, GitHub pull request input, follow-up
  reviews, file and section selection, and text, Markdown, SARIF 2.1.0 and
  JSON output.
- **Export and import.** Agent Trace records, per-session Markdown, pull
  request provenance Markdown and portable history bundles
  (`trace export`, `trace handoff`, `trace import --bundle`); read-only import
  of git-ai authorship notes (`trace import --from git-ai`); opt-in
  `Trace-Turn:` commit trailers (`trace config set commit-trailer on`).
- **MCP server.** `trace mcp` serves 14 read-only tools over standard input
  and output and is registered in `.mcp.json` by `trace init`.
- **Companions.** Integration with the optional Trace Brain (memory) and Trace
  Graph (code map) programs: automatic refresh after completed turns,
  `trace context`, `trace companions`, and dispatch of `trace brain` and
  `trace graph`.
- **Terminal UI and local dashboard.** `trace tui` (also opened by bare
  `trace` in an interactive terminal) and the read-only `trace dashboard` on
  127.0.0.1.
- **Optional sync.** `trace login`, `connect`, `whoami`, `logout`, `sync` and
  `api` connect a computer or a repository to the hosted dashboard, with
  upload previews, background upload and recovery into a fresh checkout.
  Client-encrypted and server-encrypted GitHub-backed modes remain available.
- **Signed plugins.** `trace plugin` verifies and runs offline plugin bundles
  signed with pinned Ed25519 keys; executables named `trace-<name>` on `PATH`
  are offered as subcommands.
- **Privacy.** Redaction of provider tokens, keys, credentialed URLs and
  `<private>` blocks before storage, with per-install keyed markers; built-in
  exclusion of credential files; `.traceignore`; capture and store budgets;
  automatic retention.
- **Diagnostics and maintenance.** `trace status`, `doctor`, `gc`, `clean`,
  `configure`, `update-check`, `uninstall` and shell completion.
- **Distribution.** A checksum-verifying installer script, a Homebrew formula
  and cosign-signed release checksums for macOS and Linux on x86-64 and ARM64.
  A Nix flake (`flake.nix`) builds the CLI from a clone, with a development
  shell; it does not include the companions.
- **Windows (Preview).** The CLI and daemon compile for Windows on x64 and
  ARM64: file locks, safe file opening, process groups, the daemon's stop
  request and SQLite paths with drive letters have Windows implementations,
  and ACP agents run in a job object. Managed plugins (`trace plugin`) are
  disabled on Windows. Nothing has been verified on a Windows machine yet; see
  [Windows](docs/windows.md).
- **Windows packaging, for later releases.** A PowerShell installer
  (`scripts/install.ps1`) and a Scoop manifest generator (`scripts/scoop`) are
  in the repository. Neither can install anything yet: no release contains
  Windows archives, the installer is not hosted at `usetrace.si`, and no Scoop
  bucket exists.
- **Experimental.** `trace cloud-run` (remote jobs), `trace git-native` and
  `trace shadow`; see [status](docs/status.md).

### Known limitations

- Only Claude Code (macOS and Linux), Factory Droid, OpenCode and Antigravity
  CLI (Linux) are verified against the real agents. Codex passed live macOS
  runs with earlier builds but was not re-run for 0.0.1. `agy -p` leaves its
  turn open, and the user-wide OpenCode observer plugin is unverified
  ([status](docs/status.md)).
- `trace review` and `trace resume` into a live agent are Preview.
- Attribution of merges rewritten by a hosting service, and of commits made
  without Trace's Git hooks, relies on content matching and is not yet
  verified against a live hosting service.
- Windows is a Preview that has only been compiled, not run on Windows.
  There are no Windows release archives, so a Windows build must be made from
  a clone. Trace does not check Windows access control lists, and agent hook
  commands are written for a POSIX shell. See [Windows](docs/windows.md).
- The Nix flake has been built and run on `x86_64-linux` only.
- `trace cloud-run` has not been verified end to end.

## Earlier builds

A standalone CLI build was tagged `v1.0.0` on 2026-10-28, before the project
adopted the version numbering above. It is unrelated to the 0.0.x line, is not
a newer version than 0.0.1, and is no longer supported. Because Go's `@latest`
selects the highest release version tag, `go install ...@latest` still resolves to that
build; use the [installer or a build from a clone](docs/install.md) instead.
