# Privacy and redaction

Trace is local-first. This page describes what is stored, what is masked or
never read, and exactly when anything leaves your machine. To report a
vulnerability, see the [security policy](../SECURITY.md).

In short:

- History, the daemon's data and the database stay in the repository's
  `.trace/` directory, which `trace init` adds to `.git/info/exclude`.
- The daemon listens only on a Unix socket with mode `0600`. In the Windows
  preview, Trace neither restricts nor checks file access; files rely on the
  permissions of their directory (see [Windows](windows.md#known-limitations)).
- Without an account, the only network request Trace makes by itself is a version
  lookup: an HTTPS `GET` of `https://usetrace.si/stack.json` with no
  identifiers. `trace update-check` makes it when you run it, and a release
  build makes it on its own at most once a day, when a command runs in a
  terminal, to print a notice about a newer or security release. The
  automatic check never runs in CI or for `--json` output.
  `TRACE_NO_UPDATE_CHECK=1` turns off both.
- There is no telemetry, no remote code fetch, no grammar or parser download
  during indexing and no hosted model call. `trace review`, `trace fork` and
  `trace resume` start agent programs you have installed, which talk to their
  own providers, and `--github-pr-url` runs your GitHub CLI.
- `trace notes fetch|push`, `trace evidence fetch|push` and
  `trace explain --fetch` run Git against your repository's remote, only when you
  call them.
- Uploads start only after you sign in and approve them, and can be previewed
  first.

## Local history and network access

Trace stores data locally in `.trace/` by default. It contacts the sync server for explicit login/connection or manual sync, and for background uploads after you approve computer login and enable Trace, opt into legacy `trace login --mode pro --auto-sync`, or approve `trace connect`. Automatic sync sends existing and new history from the local daemon in the background; stop it with `trace sync disable-auto`. Pro sync encrypts rows and blobs on the client, with its derived key held in the OS credential store for unattended sync. Team sync sends rows and blobs over HTTPS for server-side encryption. See [sync](sync.md) for the protocol and setup.

An approved personal connection uploads history and bounded derived Brain/Graph
snapshots to your hosted account. Payloads are encrypted on the server and readable
in your signed-in dashboard; this mode is not end-to-end encrypted. Tokens stay
in the OS credential store, expire, and can be revoked. `trace connect` grants
access to one project; `trace login` explicitly approves this computer for all
traced projects in the signed-in account. First computer login starts paused
until `trace enable`. `trace disable` pauses recording and automatic uploads
without deleting history or credentials. Per-agent pause stops that integration
from recording; previously captured history can still sync.
Manual memories and raw companion SQLite files are excluded from derived uploads.
Revoking a device does not delete uploaded history.

With the session brief on (on by default for repositories initialized since 0.0.3), a starting Claude Code,
Codex or Antigravity CLI session receives `.trace/brief.md`: redacted first sentences
of recent prompts, the last turn's open todos, changed file names, open review
findings and, with Trace Brain, recorded decisions. That text becomes part of the
agent's context, so it is sent to the agent's model provider like the rest of
the session.

In the 0.0.4 source preview, `trace brief` reads local history and current
Git status on demand, independently of the session-start setting. It can
include excerpts of requests and replies, file names, unfinished requests
from other sessions, local checks and review findings. Trace applies text
redaction and the project's current path exclusions. A file exclusion
cannot remove every mention of that file from free text. Inspect the brief
before sharing it. The MCP tool `get_brief` returns this information to the
calling client, which can include it in an agent conversation.

The local handoff dashboard listens on 127.0.0.1. The printed launch URL
grants access to local history while the dashboard is running. Keep it out
of issue reports and chat. History is displayed as text, and copying a
brief puts it on your device's clipboard. Stop the server with Ctrl+C.

[Line history](cli.md#line-history) can show working source, including
saved but uncommitted changes, from a file edited in a saved turn. Opening a handoff
alone does not load that source. Trace applies the current exclusions
and masks recognized secrets across the complete file before it selects
lines or builds a displayed patch. A short recorded request can still
contain private text. The source and patch stay out of the copied brief.
The launch URL omits the selected path. Requests for a file travel to the
local server and may include its name. The browser cannot apply a revert.

The optional [VS Code extension](../editors/vscode/README.md) starts the
same server in a trusted workspace. The extension host holds the launch
token and cookie in memory. The panel receives the selected line, its
evidence, recent edit summaries and any requested preview or handoff.
Closing the panel stops the server. Keep private text out of screenshots.

Shared review uses a temporary database of locally available Trace notes.
It reads committed source and the committed trust list. It does not open
the recorder's history, include note intent in the view or start a fetch.
The active checkout and the selected commit can both exclude a path. A
key ID and a turn reference may identify related work across repositories.
Temporary review data is removed on normal shutdown.

Resume previews and rewind dry runs can compare file contents without
saving drafts. A selective revert preview needs the draft and proposed
contents to prepare a patch. It uses a private temporary directory and
removes it on return. A forced stop can leave temporary files behind.
Applying a restore records a safety snapshot under `.trace/`.

## Text redaction

Prompt text is redacted before it reaches the event spool or SQLite. Trace masks common API keys and tokens (including AWS, GitHub, GitLab, Google, OpenAI, Anthropic, Slack, Stripe, SendGrid, npm, PyPI, Hugging Face, DigitalOcean, Twilio, Shopify, Azure AD, Atlassian, Docker, xAI, Groq, Linear, Notion, Supabase, Databricks, Vault, age, Telegram and Discord formats), HTTP `Authorization` header credentials and cookies, passwords after `--password` and similar flags, `curl -u`, `mysql -p`, `machine … password` in a netrc file, `<password>` elements, `Pwd=` in connection strings and `passphrase:`, private-key blocks, credentialed URLs, high-entropy values near secret labels or directly after a masked provider credential (such as an AWS secret after its access key), and environment variable values with secret-like names, including JSON values under secret-like names when that JSON is itself escaped inside a string (`{\"password\": \"…\"}`). Provider tokens are also caught directly after a digit or underscore (`build7ghp_…`, `AUTH_AKIA…`), except Hugging Face `hf_` tokens after an underscore, which look like snake_case identifiers; a preceding letter still rules a match out. A variable reference such as `$DB_PASS` and a placeholder such as `--password VALUE` stay readable. Detection works by format, so a secret that looks like an ordinary word and has no telling name or flag beside it is not recognized. Optional PII masking covers email addresses and phone numbers.

Hook events redact recognized secrets in text and metadata before spooling; sensitive session identifiers are hashed so events still correlate.

Text wrapped in `<private>` and `</private>` in a prompt is replaced by a marker before it is stored, so you can keep a passage out of history deliberately.

A redacted value becomes a marker such as `⟨redacted:api-key:1a2b3c4d⟩`. Its digits are an HMAC of the value under a random per-install key, `~/.trace/redaction.key` (mode 0600; under `$TRACE_HOME` when set), so equal secrets share a marker on one machine but a marker cannot be used to confirm a guessed secret. Markers from different machines differ. If the key cannot be created or read, each process uses its own temporary key and markers stop matching; `trace doctor` checks the key.

[Commit notes](cli.md#commit-notes), when you write them, are signed with another per-install key, `~/.trace/notes-signing.key` (mode 0600). The private key never leaves the file; each note carries the public key and its key ID. That key ID is the same in every repository you write notes in, so anyone who can read those repositories' notes can tell they came from one install. In CI, `TRACE_NOTES_SIGNING_KEY` supplies the key from a secret instead; `trace notes carry` copies only line ranges, agent names, models, turn IDs and, when present, turn intents from the pull request's notes, never prompt or response text. Notes contain no prompt-derived text unless you run `trace config set notes-intent on`; then each note carries the one-line intent of its turns (the first sentence of the redacted prompt, at most 100 characters), which anyone who can fetch the notes can read.

For Claude Code and Antigravity CLI, the daemon reads newly appended assistant transcript records after a turn ends and redacts text before storing it. Tool call records keep names and safe repository paths; they do not store raw tool inputs or tool results.

Codex assistant output and reasoning summaries, Cursor Agent CLI response and thought hooks, Windsurf Cascade response summaries, and Qwen Code final responses pass through the same redactor before storage. Copilot CLI hooks record prompts, tool names, and safe paths without raw tool arguments or results. Windsurf's full transcript file is not read by the hook. The available context depends on what each agent actually emits.

## Explaining a line

`trace explain` and the MCP tool `explain_line` show code, names, commit data and
of the conversation one line: what the turn was asked to do. Messages need
`--conversation`, which only works on the computer that recorded them. The names
of the turn's tools are counted; their input and output are never shown. A clone
learns nothing that its files, its commits and the repository's notes do not say
already. An address from GitHub is not opened: Trace reads the commit, the file
and the line from it. The pull request comment holds the command to run, and no
prompt, message or code.

When the turn was uploaded, the answer ends with its address on the dashboard.
It holds the project's name and the turn's ID, nothing that was said. The server
checks at every visit whether the visitor may read this history, and gives the
same answer for a turn that does not exist and one that belongs to somebody
else.

## Shared review evidence

`trace evidence push` and `trace evidence export` share [signed
statements](evidence.md) about a change: review findings with their title, file,
line and history, how checks ended with the names of failed tests, how many
lines came from which agent, and what a reviewer decided, with the reasons
people gave. They hold no prompts, messages, code, commands or test output, and
no paths outside the repository.

- `--dry-run` summarizes what would be shared and what stays.
  Add `--json` to inspect each statement.
- `--without-text` leaves out titles, reasons and failed test names when
  signing new statements. Use `--again` for your earlier statements.
  Forwarded statements can still contain text. [Inspect each
  statement](evidence.md#check-what-text-will-leave-your-computer) with
  `--dry-run --json` before sharing.
- `no-share GLOB` in
  `.trace-policy`, `.traceignore` and the built-in exclusions keep back everything
  about a file.
- Pushed statements are Git notes: everybody who can read the repository can read
  them, and the ref's history on the remote keeps them, also after they expired or
  were taken back.
- They are signed with the same key as commit notes, so they can be tied to the
  same install across repositories.
- `trace sync` does not upload them. The log of statements, yours and those you
  fetched, is in `.trace/trace.db`. It travels in a history bundle, except for
  statements that were given to you personally.

A finding that a teammate closed is closed in your trail too, with the reason
they gave.

## Test reports

`trace trail eval --report` keeps the name, file, result and duration of each test in `.trace/trace.db`. It keeps no output, no failure message and no local path outside the repository, and redacts the names like other text. Evals stay on this computer: they are not uploaded, and they leave it only in a bundle or database you export yourself, or as the counts and failed names that `trace evidence` shares when you ask it to. `trace verify` prints test names, which are part of your code, so mind where you post its report.

## File exclusions and removal

Trace does not read `.env*`, `*.pem`, `*.key`, SSH key files (`id_rsa*`, `id_dsa*`, `id_ecdsa*`, `id_ed25519*`), `.aws/`, `.ssh/`, key stores (`*.p12`, `*.pfx`, `*.jks`, `*.keystore`), credential files (`.npmrc`, `.pypirc`, `.netrc`, `_netrc`, `.git-credentials`, `.pgpass`, `credentials.json`, `service-account*.json`), Terraform state (`*.tfstate`, `*.tfstate.backup`), or cluster and registry configs (`kubeconfig`, `kubeconfig.yaml`, `*.kubeconfig`, `.kube/config`, `.docker/config.json`); these names match in any directory and letter case. Excluded files are also never restored by rewind.

History recorded before one of these exclusions existed can still hold such a file. It stays in local history, but by default it is left out of everything that leaves the machine: `trace export --format bundle` and `trace handoff` rewrite the bundle's copy of the history so snapshots no longer list the file and no record references its bytes, which are not included, and they list the paths they left out; sync uploads the same stripped history. The file's path can still appear in recorded operations. Importing such a bundle back into the history it came from (or an unstripped copy into a stripped one) keeps the local rows and reports duplicates. Pass `--include-excluded-history` to `trace export` or `trace handoff` to keep them; the command then warns that the bundle may hold credentials. History uploaded before this change is not erased from the server. File blobs for other paths are kept byte-exact so rewind can restore them. Do not put credentials in ordinary source files if you do not want those bytes in local snapshots.

`trace uninstall` removes integrations while keeping history. `trace uninstall --purge` removes `.trace/` data as well.

Commit rows record, for each commit the Git hooks report, its patch ID, the commits it rewrote and the origin (step, agent, time and line ranges) of the lines it introduced in non-excluded files. They store no file contents or commit messages; Trace reads a squash commit's message only to find the commit IDs Git lists there.

## Preview and project exclusions

`trace connect --preview --json` and `trace sync --dry-run --json` run locally,
without provider login or upload. They report history scope and paths with
potential credentials; they never print matched credential values. Scanning
samples up to 1 MiB per file version and 20 MiB overall and reports incomplete
coverage. Detection is best effort, not a guarantee that source contains no secrets.

A project-root `.traceignore` excludes paths from future CLI snapshots and Graph
indexes, even when tracked by Git. Use a relative filename, a directory prefix
ending in `/`, or a single-level glob such as `secrets/*.json` or `*.local`.
Blank lines and `#` comments are supported. Negation and `**` patterns are rejected.
Built-in secret exclusions always apply. Existing snapshots and hosted history
are not erased when `.traceignore` changes, and those snapshots are still exported and uploaded; the preview lists them as
`historical_paths_still_uploaded`, and lists earlier credential files that
uploads leave out as `historical_paths_left_out` (neither counted nor scanned). Review or delete that history before connecting if needed.

Default capture budgets are 64 MiB per file, 512 MiB per scan/batch, and 64 MiB of
free disk reserved beyond the source size. Positive byte-count environment
variables `TRACE_MAX_FILE_BYTES`, `TRACE_MAX_CAPTURE_BYTES` and
`TRACE_MIN_FREE_BYTES` override them. Propagate these variables to the daemon
process and restart it after changing them. A file above the per-file limit is
left out of the history and reported as not recorded. When a capture would
exceed one of the other two limits, the previous keyframe is kept and the event
fails, which `trace status` and `trace doctor` report; hooks remain nonblocking.

The daemon garbage-collects history older than 30 days, as `trace gc` does, at
most once a day, and hourly while `.trace` exceeds `TRACE_MAX_STORE_BYTES`
(default 5 GiB, which `trace doctor` also checks). Steps with commits, comments
or trails and the baseline are kept, and the budget never shortens retention.
It does not run while sync is configured, so history that has not been uploaded
is never removed unattended; `TRACE_AUTO_GC=0` turns it off.

Portable handoff bundles contain a consistent SQLite snapshot and referenced
objects, with mode 0600. Runtime credentials, logs, hook configuration and manual
companion databases are excluded. Bundles contain exact source bytes and must
still be treated as private. Import requires an idle/stopped daemon, rejects
archive links, path traversal, duplicate entries, excessive expansion and
truncated compression, and validates object hashes before committing history.
Database imports reject incompatible schemas and conflicting entity IDs rather
than silently losing rows. Importing the same unchanged history reports duplicates.
