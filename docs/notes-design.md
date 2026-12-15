# Trace notes design

Status: Phases 0 through 5 are implemented: per-turn model and notes writing
(`trace notes write`, `trace notes show`, `trace config set notes`, automatic
`post-commit` and `post-rewrite` refresh), Phase 2 reading in `why` and
`blame` (including clones without `.trace/`) plus `notes fetch`, `push` and
`setup`, Phase 3 signing (`keys export`, `notes verify`, `.trace-keys`),
Phase 4 `notes carry` and `actions/notes-carry`, and Phase 5 `notes-intent`.

## Problem

Attribution lives only in `.trace/`, which Git ignores
([attribution limits](attribution-limits.md#where-attribution-is-stored)).
The machine that recorded a turn can answer `trace why`; nobody else can:

- a teammate who clones the repository sees no origin for any line;
- CI and pull request reviewers have nothing to check or gate on;
- a hosting service's squash merge creates a commit that no recorded turn
  knows about, so its lines are explained only by content matching
  ([status](status.md#features): "Not yet verified");
- `trace gc` removes unlinked history after 30 days by default.

The hosted sync solves this for one account, but it needs sign-in and a
service. Other tools keep attribution next to the code instead: git-ai writes
Git notes under `refs/notes/ai`, Entire writes checkpoint refs under
`refs/entire/checkpoints/`, and agentdiff keeps signed records in Git. Trace
already *reads* git-ai notes (`trace import --from git-ai`).

## Goals

1. Attribution that travels with `git push` and `git fetch`, with no account.
2. `why` and `blame` work in a clone that has no `.trace/` directory.
3. An open format: [Agent Trace](https://agent-trace.dev) records, which
   `trace export --format agent-trace` already writes.
4. Nothing leaves the machine unless the user pushes it, and no prompt or
   response text is ever written by default.
5. Tamper evidence: a note can be verified against its author's key.

## Non-goals

- Storing transcripts, prompts or keyframes in Git. Notes carry attribution
  only; history stays in `.trace/` and the optional sync.
- Replacing the local store. Local turns stay authoritative on the machine
  that recorded them.
- Writing git-ai's format. Trace keeps reading it.

## Storage

- Ref: `refs/notes/trace`. One note per commit.
- Content: one Agent Trace record (`application/vnd.agent-trace.record+json`)
  describing the lines **that commit added or changed**, with `vcs.revision`
  set to the commit. By default, a commit with no agent-attributed lines gets
  no note; pass `--include-human` (or enable `require-signed-notes` in
  `.trace-policy`) to also sign attestation notes for human-only commits.
- Trace-specific fields go under `metadata["dev.usetrace"]`:
  `schema` (`trace.notes/v1`), per-range `confidence`
  (`exact`, `normalized`, `inferred`), the turn ID, the agent name, and
  the rewrite chain when the note was carried (see [Rewrites](#rewrites-and-merges)).
- `contributor.model_id` comes from the recorded per-turn model; it is omitted
  when the agent did not report one. It is never guessed.
- Limits: at most 20000 ranges per note and 2000 per path, the same limits as
  the git-ai reader. A larger commit gets a note that says it was truncated.

### What a note never contains

- Prompt, reasoning, response or tool-call text. The opt-in
  `trace config set notes-intent on` adds each turn's one-line intent as
  `turns[URL].intent`: the first sentence of the redacted prompt, at most 100
  characters (`textutil.Intent`), and nothing else. Readers treat it as
  untrusted text and make it one bounded line again. `notes carry` keeps the
  intents the pull request's notes published.
- Paths excluded by the built-in credential rules or `.traceignore`.
- Human names or emails.

## Writing

- `trace config set notes on` writes `.trace/notes`. The default is off.
  When the `post-commit` hook that `trace init` already merges reports a
  commit, the daemon records it and then writes the commit's note; when
  `post-rewrite` reports an amend or rebase, the daemon recomputes and
  replaces each rewritten commit's note (removing stale copied Trace notes
  if a rewritten commit no longer warrants one). A note that cannot be
  written is logged and never blocks capture; `trace notes write --rev SHA`
  retries it.
- `trace notes write [--rev RANGE] [--dry-run]` backfills notes for existing
  commits from local attribution. `--dry-run` prints the records.
- `trace notes show [COMMIT]` prints a commit's note.
- Commits with no agent-attributed line get no note, and a record over the
  range limits or 1 MiB is skipped and reported as `too-large`.
- Writing uses `git notes --ref=refs/notes/trace add -F -` with the same isolated Git
  environment as the rest of Trace. It never overwrites a note it did not
  write: an existing note is left alone and reported, unless `--force` is given.

## Transport

Git does not push or fetch notes by default, and Trace does not change that
silently.

- `trace notes fetch [REMOTE]` fetches the remote's notes into
  `refs/notes/remotes/REMOTE/trace`, then merges them into `refs/notes/trace`
  with `git notes merge -s ours`. Fetching never replaces the local ref
  directly, so notes written here and not yet pushed survive.
- `trace notes push [REMOTE]` runs `fetch` first, then pushes
  `refs/notes/trace` as a fast-forward. It never force-pushes.
- On a conflict (two notes for one commit, which happens only when a note was
  rewritten with `--force` or written on two machines), the local note wins.
  `cat_sort_uniq` is not used: it would join two records into one note, and
  the reader rejects a note with more than one record.
- `trace notes setup [REMOTE]` adds
  `+refs/notes/trace:refs/notes/remotes/REMOTE/trace` to the remote's fetch
  refspecs, after showing the change, so a plain `git fetch` brings notes in
  without touching local ones; `why` and `blame` read the fetched copies after
  the local ref, so no read command writes a ref. It never adds `+refs/notes/trace:refs/notes/trace`, which would
  discard unpushed local notes on every fetch. `trace uninstall` removes the
  refspec.

## Reading

`why` and `blame` keep their current order and add notes as a source:

1. a recorded local turn (unchanged);
2. **a Trace note** on the commit that Git blame names for the line;
3. an imported git-ai hint (`--with-imported`, unchanged);
4. `uncertain`.

Notes are read through the existing imported-attribution path
(`imported_attributions`, used today for git-ai), with source `trace-notes`,
refreshed from the notes ref on demand. A note never upgrades confidence: a
carried or unsigned note is at most `inferred`. A signed note is shown with
its own confidence.

The output names the source, so `trace why` says whether an answer came from
this machine's history or from a note, and from which signer.

## Rewrites and merges

- **Amend and rebase on the recording machine.** `trace notes setup` also
  sets `notes.rewriteRef=refs/notes/trace`, so Git copies notes to rewritten
  commits. The `post-rewrite` hook then recomputes ranges for the new commit
  from local attribution and replaces the copied note.
- **Hosting-service squash and rebase merges.** These commits are made on the
  server, so no local hook runs. `trace notes carry --from BASE..HEAD --to
  COMMIT` builds each new commit's note from the notes of the pull request's
  commits: every line the commit added is located in the pull request head
  through the diff between the two files, then attributed with `git blame
  BASE..HEAD` to the pull request commit whose note covers it. Carried ranges
  are labeled `inferred` and name their source commit in `related`
  (`trace.carried-from`). Only notes signed by trusted keys are carried by
  default; carrying unverified ranges leaves the new note unsigned, so a
  carry never raises trust. A merge commit needs no carry, because the pull
  request's commits stay in history. The `actions/notes-carry` GitHub Action
  runs carry for each push to the default branch that came from a merged
  pull request, with the push's `before..after` range as the targets, and
  signs with a CI key from the `TRACE_NOTES_SIGNING_KEY` secret that
  `.trace-keys` lists.

## Signing

- `trace notes` signs each record with a per-install Ed25519 key kept in
  `TRACE_HOME` next to the redaction key. The signature and key ID go in
  `metadata["dev.usetrace"].signature` over the canonical JSON of the record
  without that field.
- `trace keys export` prints the public key. A repository can list trusted
  keys in a committed `.trace-keys` file.
- `trace notes verify [--rev RANGE] [--strict]` reports valid, invalid,
  unknown-key and unsigned notes. A note with an invalid signature is ignored
  by `why` and `blame` and makes `verify` fail; `--strict` also fails on
  unsigned and unknown-key notes. (`trace doctor` does not scan notes.)
- Signing proves who wrote a note, not that a note is present: anyone who can
  push notes can strip a signature. Readers therefore label unsigned and
  unknown-key notes, and CI uses `verify --strict`.
- The key is per install, so its key ID links the notes one install writes
  across repositories.

## Privacy review checklist

- A secret in a prompt, response, path or tool argument never appears in a note
  (test with the redaction corpus).
- Excluded paths never appear in a note, even when Git tracks them.
- `trace notes write --dry-run` and `trace notes push --dry-run` show exactly
  what would be written or sent.
- With notes off, Trace writes no refs and runs no `git notes` command.
- With `notes-intent` off (the default), no prompt-derived text is written;
  with it on, only the redacted one-line intent.

## Phasing

| Phase | Contents | Exit criterion |
| --- | --- | --- |
| 0 | Record the model per turn (`turns.model`) and show it in `show`, `why`, `blame` and the Agent Trace export | Live receipts for verified agents include a model |
| 1 | `notes on`, `notes write`, `notes show`, the `post-commit` writer | Offline tests for commit, amend, rebase, cherry-pick and `merge --squash` |
| 2 | Reading in `why` and `blame`; `notes fetch`, `push`, `setup` | In a fresh clone with no `.trace/`, `blame` matches the recording machine |
| 3 | Signing, `keys export`, `notes verify`, `.trace-keys` | A tampered note fails verification and is not shown |
| 4 | `notes carry` and the GitHub Action | A squash-merged pull request keeps correct `blame` on the default branch |
| 5 | `notes-intent`: the turn's one-line intent in notes, shown by `why` and `blame` in a clone | A clone with only notes shows the intent; it is off by default |

## Open questions

- Should the post-commit writer also run for commits made with user-level
  hooks only (`trace setup`), where attribution cannot follow Git rewrites?
  Proposed: no, and `trace doctor` says why.
- Should notes be written for commits whose lines are only `normalized` or
  `inferred`? Proposed: yes, with the confidence recorded.
