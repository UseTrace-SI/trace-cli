# Sharing review evidence

A review leaves facts behind that the whole team needs: what was found and what
became of it, how the checks ended, who wrote how many of the lines, and what a
reviewer decided. `trace evidence` shares these facts as signed statements. The
conversations, messages, code and commands stay on the computer that recorded
them.

Nothing is shared by itself. You run `trace evidence push`, or you write a file
and give it to somebody. `trace sync` is separate: it uploads your own history
to your own account and never carries these statements.

```sh
trace evidence push --dry-run    # summary of what would be shared and what stays
trace evidence push --dry-run --json  # inspect the statements
trace evidence push              # to the repository's own remote
trace evidence fetch             # what others shared
trace evidence list              # what is known about this change
```

## What is shared

| Statement | Holds |
| --- | --- |
| `finding` | Trail and finding ID, status, severity, title, file and line, rule, reviewer, the commit that was reviewed, the commit at which it was closed, and the reason |
| `check` | Name, result, exit code, duration, the commit it ran on, whether the files matched that commit, the number of passed, failed and skipped tests, and the names of at most 50 failed ones |
| `authorship` | How many added lines came from which agent, from people, or from nobody known, and the [turn references](cli.md#why-a-line-is-there) of the turns that wrote them |
| `decision` | Approved or changes requested, the commit, and the reason |
| `rewrite` | That Git replaced one commit with another one, so a finding is still found after an amend or a rebase |
| `withdrawal` | Which statements their signer takes back |

Every statement also names the repository, a time, the audience and, when you
set one, an end date.

Prompts, messages, tool calls, code, diffs, commands, test output, trail titles
and goals are never part of a statement. A turn reference names a turn; it does
not open it. Whether somebody may read the turn is decided where it is kept.

What people and agents wrote themselves (titles, reasons, rule and test names)
goes through the same [redaction](privacy.md#text-redaction) as prompts, and
paths of your computer are cut to `.` and `~`. Redaction knows many kinds of
secrets, but can miss others. Review each statement before sharing.

### Check what text will leave your computer

`--without-text` omits finding titles, reasons and failed test names from
**newly signed statements**. File paths, reviewer names, rules and check names
can still appear. The `withheld` field lists the fields Trace omitted.

By default Trace reuses your unexpired repository statements with their original
text, audience and expiry. Use `--again` to sign your statements with the current
options. Repeat any expiry or text restrictions you still want. This does not
erase earlier copies. **Statements forwarded from other signers keep their
original text, audience and expiry even with `--again`.**

Inspect each entry in `shares.statements` before sharing. The preview's
top-level audience and expiry apply to new signatures. To preview a file
instead of a push, replace `push` with `export` and include the same options
you intend to use.

```sh
trace evidence push --without-text --again --dry-run --json
```

### Files that nobody should read about

A line in [`.trace-policy`](cli.md#policy-check) keeps findings, failed tests and
line counts of matching files back:

```
no-share internal/keys/**
```

Files that Trace excludes ([built-in and `.traceignore`](privacy.md#file-exclusions-and-removal))
are kept back too. When you share, the rules of your working tree, of the
checked-out commit and of the main branch hold together: a change can add a
rule, and removing one takes effect once it is merged. `--dry-run` lists what
stays and names the rule.

## Who can read it

`trace evidence push` writes Git notes under `refs/notes/trace-evidence` on the
repository's remote. **Everybody who can read the repository can read them**, and
whoever loses access to the repository can no longer fetch new ones. A plain
`git push` or `git fetch` does not touch them.

To give statements to somebody in particular, write a file and send it yourself:

```sh
trace evidence export --recipients-only --without-text --again --dry-run --json
trace evidence export --recipients-only --without-text --again --out review.jsonl
trace evidence import review.jsonl          # on the other computer
```

With `--recipients-only`, Trace marks newly signed statements for the readers
of the file. The receiver's Trace keeps statements marked this way, and what its
user says about them, out of pushes, exports for the repository and history
bundles. Reused and forwarded statements may still be marked for the repository.
Check the audience of each entry before sending the file. Anyone with a copy
can share it manually.

`--expires 30d` sets an end date for new signatures except withdrawals.
Afterwards receivers drop the statement and the next push by anyone removes
it from the notes.

`trace evidence withdraw ID | TRAIL/FINDING | --all` takes back your own
statements. The next push removes them from the notes and tells the others to
drop them. Nobody else can take back what you said, and your own history keeps
it.

> **Git remembers.** A push adds a commit to the notes ref. What was pushed once
> stays in that ref's history on the server, also after it expired or was taken
> back, and in every copy that somebody made. Do not push what must be
> forgotten later.

## Findings that change on two computers

A statement never changes. Closing a finding or reporting it again makes a new
one, which names the earlier ones its author knew. From these every computer
works out the same state, in whatever order the statements arrive:

- A finding is closed when everybody who spoke last closed it, knowing all
  earlier reports.
- When a review reported it again in the meantime, it stays open, whichever
  arrived first and whatever the clocks said. An update from a computer that was
  offline cannot hide the newer report. `trace evidence list` says "It stays
  open: whoever closed it did not know the last report."
- Two people who close it differently both stand in the history.

Sharing the same thing twice adds nothing. When somebody else pushes at the same
moment, Trace fetches, merges and tries again; it never forces a push. If a push
fails, nothing counts as shared.

`trace trail finding resolve|dismiss|reopen TRAIL FINDING --reason TEXT` answers
a finding, also one that a teammate reported, and `trace trail finding show`
prints its whole history. A finding that was resolved is open again when a
review of later code still reports it; a dismissed one stays dismissed.

### Who counts

Every statement is signed with the key that also signs
[commit notes](cli.md#commit-notes). Anybody may report a finding. A finding is
closed only by you or by a key listed in the repository's `.trace-keys`; a
closing by another key is shown and changes nothing.

`.trace-keys`, `.trace-policy` and `.traceignore` are read as they are on the
main branch when statements come in, not as the change under review has them. A
pull request can neither trust its own key nor hide the findings about itself.
Taking a key off the list on the main branch ends its say everywhere, also for
what it closed before.

A signature shows whose key made a statement. It does not show that the
statement is true.

## What `trace verify` does with it

[`trace verify`](cli.md#verify-a-change) reads the statements that were fetched.
Open findings about the change hold it back, whoever reported them, and so does
somebody of the team who asked for changes to exactly this commit.

Nothing that was shared can make a change ready. A shared `passed` is shown as
something its signer says; a required check still needs a run on this commit,
here or on GitHub. A shared approval does not replace a review that
`.trace-policy` or GitHub asks for.

When the statements or the rules cannot be read, the change stays pending and
the report says why.

## Format

`trace evidence export` writes one JSON statement per line.
`trace evidence push --dry-run --json` lists the statements in
`shares.statements`. If you have no signing key yet, the preview shows
your new statements without signatures.

```json
{"trace_evidence":1,"kind":"finding","id":"5d0c1f8a4b7e6d32","repository":"github.com/acme/shop",
 "revision":"e8160bb37d49992faac6cf21fc595d005bebbeb8","at":1798042740000,"audience":"repository",
 "finding":{"trail":"01MAH8AMFT54T47ERDQN86HNWP","id":"09001c070da42e98","status":"open","severity":"high",
  "title":"Retry charges twice","file":"billing/retry.go","line":5,"rule":"default","reviewer":"codex"},
 "signature":{"alg":"ed25519","key_id":"ed25519:0846f8335d0fc573","public_key":"…","value":"…"}}
```

| Field | Meaning |
| --- | --- |
| `trace_evidence` | Version of the format, now 1. A newer one is left alone and reported, and `trace evidence push` keeps such lines in place |
| `kind` | One of the statements above; the field of that name holds the rest |
| `id` | Unique among the statements of one key. The same ID and key means the same statement |
| `repository` | `HOST/OWNER/NAME` without credentials, or missing for a repository without a remote |
| `revision`, `pull_request` | The commit the statement is about, and the pull request that a review read, when known |
| `at`, `expires_at` | Unix milliseconds; informative, never used to decide which statement wins |
| `audience` | `repository` or `recipients` |
| `withheld` | What the signer left out: `title`, `reason`, `failed_tests` or `some files` |
| `finding.after` | The versions of the finding that this one replaces |
| `signature` | As in commit notes: over the object without this field, keys sorted, no insignificant whitespace |

A line is refused when it is damaged, unsigned, changed after signing, expired,
about another repository, larger than 64 KiB, breaks a rule of the format, or
holds what looks like a secret. `fetch`, `import` and `list` say how many lines
were left out and why.

A new kind of statement, or a new field that changes what an old one means, gets
a new version number, so that an older Trace says "it needs a newer Trace"
instead of misreading it.

## Limits

- One repository can hold 64 MiB of statements, roughly 60,000 to 90,000. With
  10,000 of them, a push took 4 seconds and the first fetch 6 on a busy
  computer; later fetches read only what is new. `--expires` keeps the number
  down.
- Authorship is counted for changes of up to 300 files, and only by a computer
  that recorded part of the change.
- Whoever may push to the repository can also delete the notes. Statements that
  were fetched stay where they are.
- Trace does not know who a person is, only which key signed. `.trace-keys` gives
  keys their names.
