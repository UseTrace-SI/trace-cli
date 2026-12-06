# Optional sync

Trace works fully offline; nothing is uploaded until you sign in. Signing in
connects this computer, or a single repository, to the hosted Trace service at
`https://usetrace.si` so history can be browsed in your private dashboard and
recovered into another checkout. Run `trace connect --preview` or
`trace sync --dry-run` before approving uploads to see what would be sent; see
[privacy](privacy.md#preview-and-project-exclusions).

- [Computer-wide sign-in](#computer-wide-sign-in)
- [Personal hosted dashboard](#personal-hosted-dashboard)
- [Connect a repository](#connect-a-repository) (legacy GitHub-backed Pro and Team modes)
- [Encryption modes](#encryption-modes)
- [Recover history](#recover-history)
- [Protocol 2 upgrade](#protocol-2-upgrade)
- [Server protocol](#server-protocol)
- [Upload health and hosted removal](#upload-health-and-hosted-removal)
- [History schema 1](#history-schema-1)

## Computer-wide sign-in

Run `trace login` outside or inside a repository, enter its code on the
website, approve the computer, then run `trace enable`. No GitHub repository
authorization is required.
Supported agents route events to the active Git project and the daemon uploads
history, plus bounded derived Brain and Graph context, automatically.
`trace sync` is optional for immediate upload and `trace sync status` reports
progress.
`trace disable` pauses recording and automatic uploads across projects,
including existing daemons; `trace enable` resumes them. Login
and history remain saved, and new snapshots after resuming reflect the current
checkout. Explicit project connections and project pauses take
precedence. Use `trace sync disable-auto` to keep a particular project local
and `trace sync enable-auto` to resume its uploads. `trace connect` still
approves one project only. Agent trust, extension activation and restart steps
still apply, and Preview integrations keep the limits listed in
[agent integrations](agents.md).

Computer login uses an account-scoped, revocable credential in the OS
credential store. `~/.trace/device.json` contains connection metadata only. An
absolute `TRACE_HOME` selects a separate Trace state profile. New computers and
OS users sign in separately. First login starts paused until `trace enable`.
Local recording without a hosted account remains available through
`trace enable`.

`trace login --status --json` inspects saved login metadata without starting
browser approval. `trace login --no-browser --json` emits the pending
device-code event as JSON on stderr and the final result on stdout.

On macOS, credential writes use private command input rather than terminal
password prompts, and connections are accepted only after the stored credential
is read back unchanged. On Linux, hosted sync requires `secret-tool`, an
unlocked Secret Service and its D-Bus session; local recording remains
available without them.

## Personal hosted dashboard

Install Trace together with its Brain and Graph companions (the
[installer](install.md) does this) and sign in to the hosted dashboard. From an
initialized repository, run `trace connect --remote you/project`, then approve
the device in your browser. An account alone does not authorize a CLI until
that approval. `--no-browser` prints an approval URL for a remote
terminal. Personal connections work with your Trace account without GitHub
repository authorization. The server encrypts content for authenticated browsing;
this is separate from opaque Pro client encryption.

Each connection is project-scoped, expires after 90 days, and is revocable from
the dashboard. Tokens stay in the OS credential store or Trace's private
credential file when the store is unavailable. New CLI and Platform versions
renew active personal connections as expiry approaches. The CLI saves the
replacement before requesting rotation, so a later run can finish renewal
after an interrupted response or local save. Existing and new history
upload automatically after approval; `trace sync disable-auto` stops background
uploads. A fresh connection identity resets the upload cursor when reconnecting,
including when switching accounts. Recovery uses the same `trace sync pull` path.

`trace connect` requests the `/connect` approval URL and reports the dashboard
at `/workspace`. Older servers remain supported; their approval links redirect
to the current page. Personal connections require a current hosted service; an
older deployment cannot accept this connection (operators: see
[release setup](release.md#validation)).

The dashboard displays synced sessions, recorded turn context, file activity
and derived memory and code snapshots. Personal uploads include bounded derived Brain/Graph snapshots. Manual notes and
raw companion databases remain local. The project view displays the latest
snapshot with source step and index timestamp. The source checkout still determines
the code graph; it is not a historical code graph for every turn.

The following sections describe the legacy GitHub-backed Pro/Team modes.

## Connect a repository

Sync is off by default. In these modes (`trace login --mode pro` or `--mode team`), `trace login` connects one repository but does not upload history unless you choose automatic sync or run `trace sync`. The hosted service runs on Cloudflare and is maintained in a separate private repository.

From an initialized repository with a GitHub `origin`, run:

```sh
trace login
```

To opt in to background uploads after sign-in, add `--auto-sync`:

```sh
trace login --auto-sync
```

The repository daemon starts after login and uploads existing history as well as new turns in the background. It wakes after completed turns, backs off while idle, and retries network or authorization errors with increasing delays. Hook delivery remains local and does not wait for uploads. Stop future background uploads with `trace sync disable-auto`; one-shot `trace sync` remains available. Automatic sync starts only after the repository is explicitly connected with `--auto-sync`.

Trace discovers the repository and public sign-in settings from `https://usetrace.si`, then displays a GitHub device code. Pro mode is the default and keeps history encrypted on your device. For Team mode, which allows browsing history on the web, run `trace login --mode team` instead. Add `--auto-sync` to either command to upload local history in the background; without it, upload manually with `trace sync`.

For custom setups, `--remote owner/repo`, `--endpoint`, `--client-id`, `--github-app`, `--device-auth`, and `--auto-sync` are available. `TRACE_SYNC_URL` and `TRACE_GITHUB_CLIENT_ID` can also supply the endpoint and client ID. Browser login uses authorization code with PKCE; enable device flow on the server's GitHub App for remote/headless login. The app must have access to the repository.

`trace login` shows a GitHub verification code and stores the resulting access and refresh credentials in the operating system credential store (Keychain on macOS, Secret Service through `secret-tool` on Linux). They are saved for that Trace server and repository and are sent only to that server. The `.trace/login.json` file contains the endpoint, repository, mode, public client ID, GitHub App mode, and automatic-sync choice. Tokens and the optional Pro encryption key are never written to Trace's database. GitHub App mode requests `offline_access` and renews expiring user tokens before sync and recovery. For an existing OAuth App, omit `--github-app`; that mode still requests `read:user` and `repo` scopes.

Older versions saved this login under the repository name alone. Trace no longer uses such an entry: it does not record which server it was issued for, and `.trace/login.json` can arrive with a cloned repository. After upgrading, run `trace login` again for each server and repository; until then, sync stops with an error asking you to do so.

## Encryption modes

For Pro, supply a passphrase of at least 12 characters during login. Trace saves the derived key, with the salt it was derived from, in the OS credential store for background use; the passphrase itself is not saved:

```sh
export TRACE_SYNC_PASSPHRASE='a long passphrase kept outside the repo'
trace login --auto-sync
```

Trace derives a 256-bit key with scrypt using a random 32-byte salt in `.trace/sync-salt`. Rows and blobs are encrypted with XChaCha20-Poly1305 before upload. The key and passphrase are never uploaded. Losing the passphrase prevents Pro recovery. Team mode uses HTTPS and sends plaintext to the server for its server-side encryption and repository access control.

Background sync uses the saved key only with the `.trace/sync-salt` it was derived from. Checkouts of one repository on one server share a saved login, so an automatic Pro login from another checkout replaces the key. The earlier checkout then stops uploading and reports `run trace login again`, rather than uploading rows that could not be recovered; log in there again with `TRACE_SYNC_PASSPHRASE` set, or set it for `trace sync`.

## Recover history

To recover uploaded history, sign in from an initialized Trace checkout and pull into a separate, existing Git checkout that does not have a `.trace` directory:

```sh
trace sync pull --into /path/to/fresh-checkout
trace --repo /path/to/fresh-checkout log
```

For Pro, set `TRACE_SYNC_PASSPHRASE` to the original passphrase before pulling. The server returns each row's salt, so a separate salt file transfer is unnecessary. Trace verifies decryption and blob hashes, then publishes the recovered `.trace` history only when the download is complete. It does not change working-tree files; use `trace rewind <step>` in the recovered checkout after inspecting the timeline. Team recovery requires current GitHub read access. Existing `.trace` history is never overwritten.

## Protocol 2 upgrade

Upgrade the CLI and platform together for chunked transfers. The platform advertises protocol 2 in `/api/health`. Requests still use `owner/repo`, but the server resolves GitHub's immutable repository ID and permissions together, then stores history under that ID. Renaming a repository preserves access through its new name; recreating an old name does not grant access to the previous repository's history.

The first sync from this client resets the old upload cursor and re-uploads retained local rows. Legacy hosted history keyed only by a name is quarantined; re-sync from the authoritative local history. Do not bind old hosted data to the name's current owner without independent evidence of its original repository ID. Older clients cannot recover chunked history and must be upgraded first.

## Server protocol

The client sends `Authorization: Bearer <GitHub user access token>` to the configured HTTPS endpoint. The server must validate that token and repository access. All requests and responses use JSON and HTTP 200 for success.

- `POST /v1/sync/blobs/have`: `{"repo":"owner/repo","mode":"pro|team","hashes":["sha256",...]}`. Up to 500 hashes; response `{"need":["sha256",...]}`. The response may only name hashes from the request.
- `POST /v1/sync/blobs`: `{"repo":"owner/repo","mode":"pro|team","hash":"sha256","payload":"base64","salt":"base64"}`. For Pro, payload is a random 24-byte nonce followed by XChaCha20-Poly1305 ciphertext, with `blob:<hash>` as associated data. Salt is present only for Pro. For Team, payload is base64 plaintext. The server should make this operation idempotent by hash.
- `POST /v1/sync/chunks/have` and `POST /v1/sync/chunks`: same shapes as the corresponding blob endpoints, with chunks bounded to 64 KiB before client encryption. Pro uses `chunk:<hash>` as associated data.
- Chunked blobs use the regular blob endpoint with `"encoding":"chunked-v1"` and a payload containing `{"chunks":["sha256",...]}`. Pro encrypts that manifest using `manifest:<whole-file-hash>` as associated data. Chunks are uploaded first; blob and chunk namespaces are separate. A manifest may contain up to 100,000 chunks.
- `GET /v1/sync/chunks?repo=owner/repo&mode=pro|team&hash=HASH`: fetch one bounded chunk. Chunked blob downloads include `encoding`; recovery verifies each chunk and the whole-file hash before publishing the local blob.
- `POST /v1/sync/rows`: `{"repo":"owner/repo","mode":"pro|team","rows":[{"table":"sessions|turns|keyframes|ops|commits|messages|sync_updates","id":"...","data":{...}}],"salt":"base64"}`. Up to 40 rows per request. Pro replaces `data` with `ciphertext`, using `<table>:<id>` as associated data. The server should make this operation idempotent by table and ID. A `sync_updates` row carries a completed snapshot of a previously uploaded session, turn, or operation; its own ID is a new ULID and its payload names the original table and row ID.
- `GET /v1/sync/rows?repo=owner/repo&mode=pro|team&table=sessions&after=ID`: up to 20 rows and a `next` cursor. Team returns decrypted row data after checking read access; Pro returns client ciphertext and its salt.
- `GET /v1/sync/blobs/list?repo=owner/repo&mode=pro|team&after=HASH`: up to 100 blob hashes and a `next` cursor.
- `GET /v1/sync/blobs?repo=owner/repo&mode=pro|team&hash=HASH`: base64 blob payload. Team returns decrypted bytes after checking read access; Pro returns client ciphertext and its salt.

Only blobs referenced by retained keyframes or operations are offered to the server. Blobs are uploaded before rows. The client targets 128 KiB and 40 rows per request to fit Worker CPU and D1 query budgets; a single large row can use up to 7 MiB. It records a separate cursor for each table only after an acknowledged row batch. Switching endpoint, repository, or mode resets those cursors. Uploads are append-only, including corrections made after an early upload. Recovery applies those corrections after the original rows and blobs are downloaded.

`trace login` uses a browser authorization-code flow with PKCE on local machines. It starts a temporary callback listener on `127.0.0.1`, opens GitHub, verifies the returned state, and saves credentials in the operating system credential store. The Worker exchanges the one-time code so the GitHub client secret never ships with the CLI. Use `--device-auth` for remote/headless machines; that flow needs Device Flow enabled on the Trace GitHub App. Users do not need to create or configure an OAuth application themselves.

## Upload health and hosted removal

Use `trace sync status --json` to inspect pending rows, the last upload attempt and success, the last redacted error, connection expiry and credential-store availability without a network request. `trace doctor` flags recorded sync failures. The background daemon records credential failures as well as upload failures. Run `trace sync` to retry immediately; reconnect when a device is expired or revoked. Linux unattended sync requires an unlocked Secret Service on the daemon's D-Bus session.

Personal credentials are isolated per connection identity, so two accounts using the same project label cannot replace each other's local credentials. Legacy entries migrate only after their saved identity matches the checkout; otherwise reconnect explicitly. Hosted accounts have cumulative storage/record limits and a write-rate budget; quota errors explain how to remove a hosted project. Deleting a synced project in the dashboard disconnects its devices and schedules removal of hosted history and objects. Local history is preserved. Reconnect only after cleanup finishes if you want to upload that project again.

## History schema 1

A server that accepts comments and trails advertises `history-schema-v1` in
its health capabilities. Upgrade the server before clients that upload comments
and trails; older servers reject those table names. Transport protocol remains 2. Portable
history now shares one explicit column contract covering usage/cost, actors,
operation parent IDs, comments and trails. A schema coverage regression fails
when a persisted history column is omitted from recovery. Runtime transcript
offsets, device credentials and companion databases remain local.

Trail step references are uploaded with immutable keyframe IDs so recovery can
resolve their steps after merging histories with overlapping sequence numbers.
Recovery inserts all rows in a transaction with deferred reference checks, then
checks manifests and file hashes before publishing the new local history.

Imports validate and stage portable bundles, merge database rows
transactionally, and preserve usage, attribution, operation ancestry, comments
and trails during recovery. Sync transfers message rows as well as turn
summaries. Local chunk reads close synchronously, including partial reads and
errors; large files are transferred as bounded chunks in Team and Pro modes
(see [protocol 2](#protocol-2-upgrade)).
