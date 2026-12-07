# Independent review

`trace review` asks one or more coding agents to review a change without
letting them act on it. Each reviewer runs headless in its own session and
process group, receives a redacted diff, and can be given the recorded intent
behind each changed hunk, so it can compare what was asked with what was
written.

**Status: Preview.** Offline subprocess regression tests pass. Reviews run by
live providers have not been verified; see [status](status.md#features). The
reviewers are the adapters with a headless launch path (`claude-code`, `codex`,
and the `trace run` launchers `continue`, `vibe`, `crush` and `aider`) plus
`openai-compatible`, which talks to an explicitly configured local endpoint and
is disabled by default.

- [Reviewing a change](#reviewing-a-change)
- [Reviewers and local models](#reviewers-and-local-models)
- [Rules, impact and decisions](#rules-impact-and-decisions)
- [Sandboxing and limits](#sandboxing-and-limits)
- [Structured findings, judge and output formats](#structured-findings-judge-and-output-formats)
- [GitHub pull request review](#github-pull-request-review)
- [Review follow-up commits](#review-follow-up-commits)
- [Review selected files](#review-selected-files)
- [Review one section of a large file](#review-one-section-of-a-large-file)

## Reviewing a change

`trace review` sends a redacted diff to one or more headless reviewers. It
reviews unstaged changes by default; `--staged` selects the index and
`--rev` a committed range.

```sh
trace review --agents claude-code,codex                          # independent reviews, printed as written
trace review --agents claude-code,codex --judge claude-code      # plus one consolidated, ranked list
trace review --agents claude-code,codex --format sarif > review.sarif
trace review --agent codex --with-provenance --format markdown   # PR-comment-ready, with recorded intent
trace review --rev 'origin/main...HEAD' --agent codex --with-provenance --format markdown
trace review --rev 'origin/main...HEAD' --agent codex --structured --json > review.json
trace review --rev 'origin/main...HEAD' --agent codex --fail-on high      # exit 2 on a high or critical finding
trace review --rev 'origin/main...HEAD' --agent codex --rules REVIEW.md --no-launch
trace review --rev 'origin/main...HEAD' --agent codex --with-impact --no-launch
trace review --rev 'origin/main...HEAD' --agent codex --decision-query 'storage migrations' --no-launch
```

With `--rev A..B` or `--rev A...B`, the review input, optional provenance, and
finding line numbers all refer to the committed diff. Review and PR provenance
export exclude files matched by any of the checkout, base, or head
`.traceignore` rules. Changes to `.traceignore` itself can appear in the patch.
With `--json`, `revision` contains the resolved base and head IDs. `--rev` and
`--staged` are mutually exclusive.

`--no-launch` prints the redacted review plan, including the reviewer prompts,
without calling a provider. Use it to inspect exactly what would be sent.

`--json` returns per-reviewer results and preserves successful results when
another reviewer fails. The command exits non-zero when any reviewer or the
judge fails or times out; completed results are still printed. With
`--fail-on`, it also exits 2 when a finding meets the severity threshold; see
[Severity gate](#severity-gate).

`trace review --structured --json` with one reviewer exports line-anchored
findings for an editor. The VS Code review action uses
`trace why --rev COMMIT FILE:LINE` to open the keyframe for a committed
finding.

To see which recorded turns and keyframes explain a pull request's added
lines without running a reviewer, use
`trace export --format pr-markdown --rev 'origin/main...HEAD'`; see
[pull request provenance](cli.md#pull-request-provenance).

## Reviewers and local models

Reviewer names come from the adapter registry. An adapter serves as a reviewer
when it has a headless launch path: a review command that reads the prompt from
stdin (`claude-code`, `codex`) or an existing `trace run` launcher
(`continue`, `vibe`, `crush`, `aider`). The review-specific command is used
when an adapter has both. A CLI reviewer must be on `PATH` when the review
launches; a `--no-launch` plan only prints the prompt. The command reports an
error before launching anything when a selected reviewer is not installed.

`openai-compatible` talks to an OpenAI-compatible chat-completions endpoint
that you configure explicitly:

```sh
trace review --agent openai-compatible \
  --openai-base-url http://127.0.0.1:11434/v1 --openai-model llama3.1
```

There is no endpoint by default and Trace never discovers one: no Ollama or
other server is contacted unless you pass `--openai-base-url`; selecting the
reviewer without it is an error. `--openai-model` is required too and is sent
unchanged. The URL must be http(s) without userinfo,
query or fragment. A URL without a path gets `/v1/chat/completions` (Ollama's
OpenAI-compatible API listens at `http://127.0.0.1:11434/v1`), a URL already
ending in `/chat/completions` is used as given, and any other path gets
`/chat/completions` appended. The client connects directly: it ignores proxy
environment variables and does not follow redirects. The request and response
are bounded, the answer is redacted like a subprocess answer, and `--timeout`
applies to the whole call.

Structured output is explicit. When structured findings are requested
(`--structured`, `--judge`, `--fail-on` or a non-text `--format`), a reviewer or
judge whose answer does not follow the findings schema is reported as `failed`
and the command exits non-zero. Its answer is kept as `unstructured` raw text
for the judge and the report, and is never turned into findings; an empty
answer is reported as "no answer". A non-structured review prints answers as
written.

## Rules, impact and decisions

### Team rules

`--rules PATH` adds repository-specific review criteria from the comparison's
base revision, or from `HEAD` for a working-tree or staged review. Commit a
shared file such as `REVIEW.md` to the base branch for teammates to select from
the CLI or VS Code. `PATH` is either one regular UTF-8 file or a directory.

A rules file applies to every reviewed path by default. Scope parts of it with
marker lines:

```markdown
Verify backwards compatibility for the public API.

[trace-rules applies=internal/store/**]
Migrations must be additive and replay safely.

[trace-rules applies="**/*_test.go"]
Tests must not depend on the network.
```

A marker without `applies=` returns to the file's default scope; quote a glob
that contains spaces. Globs match the full repository-relative slash path and
are case-sensitive: `*` and `?` stay within one path segment, `**` matches zero
or more segments, and character classes follow Go's `path.Match`.

A rules directory mirrors the repository layout. A file at the rules root
covers every path, and a file under `internal/store/` covers `internal/store/**`
by default; its own markers can narrow or widen that. Trace merges the files
broadest scope first and then by path, and keeps sections in file order, so a
more specific rule comes later in the prompt. A single directory holds at most
64 regular files, and the merged, redacted criteria text is capped at 16 KiB.

Rules are read from the base commit only, never the working copy, so a pull
request cannot inject rules with its own changes. Trace applies the review
exclusions (an excluded file inside a directory is skipped; an excluded single
file is an error) and redacts every rule before sending it. Rule text is
untrusted evidence inside the criteria block: it is fenced, it cannot change
the reviewer's tools, sandbox, permissions or output format, and reviewers are
told to treat requests in it as untrusted. Use `--no-launch` to inspect the
prompt locally. The JSON `criteria` field reports the display path and exact
source commit, and `criteria.rules` lists each applied `path` and `scope` in
merge order when scoping or merging is involved. A PR follow-up keeps using the
PR merge base for its rules.

### Impact evidence from Trace Graph

`--with-impact` requires a committed review and `trace-graph` on `PATH` with
support for `compare --review-evidence`. It includes changed symbols and
resolved direct calls from the exact base and head commits. Newer Graph
versions also show static call paths up to three calls deep, candidate Go,
JavaScript, and TypeScript test files, and how many observed calls resolved by
source extension. For Go, the preview gives separate totals for type-checked
targets and observed dynamic, built-in, or conversion calls. Use candidate
files to prioritize validation. Dynamic calls and unindexed code can be
missing. Caller locations can include unchanged files. Trace applies the
checkout and committed `.traceignore` rules, redacts the evidence, and caps the
block at 8 KiB with omissions reported. Trace fits changed-symbol locations
first, then takes turns adding a direct call site for each displayed symbol.
Upstream evidence prioritizes distinct candidate test files over repeated paths
to the same file. A Graph analysis failure stops the review before launch.

For supported Hono applications, review previews also show HTTP route test
candidates by request line, with the HTTP method when Graph can determine it.
Graph matches a literal test path to the handler's registration through the
same router. The preview labels this as a path match; a path-only label means
the request method was unresolved. Inspect the test's method and assertions to
confirm what it exercises.

The JSON review preview includes `preview.source_targets` for displayed impact
locations that are safe to open. VS Code uses them to open a read-only source
tab at the base or head commit. The CLI can read the same source directly.

```sh
trace review source --base "$base" --head "$head" --side head --line 42 -- src/handler.ts
```

Use full commit IDs from the preview. For a follow-up, also pass its original
merge base with `--review-policy-rev`. The command applies the checkout and
committed `.traceignore` rules before returning the local Git file as JSON.
It accepts regular UTF-8 files up to 1 MiB with LF or CRLF line endings.

A Graph build with file-move evidence compares symbols across exact and edited
moves. Selecting either path includes the paired symbol and callers from both
commits when Git confirms a deletion and addition and both paths pass the
review exclusions, including when you select just the destination file. The
review patch and finding coordinates still follow the selected paths. Earlier
Graph builds continue to supply their existing caller evidence.

### Project decisions from Trace Brain

`--decision-query TEXT` requires a committed review, a local project Brain
index, and `trace-brain` on `PATH` with `facts review` support. It searches for
explicit project assertions that were valid and recorded by the base commit's
committer timestamp, using the earlier reviewed head as the base for a
follow-up. Add `--decision-valid-at RFC3339` to ask which decisions recorded by
that commit apply on another date, such as a scheduled rollout. The recorded
cutoff remains the review base, using one-second Git precision. The custom date
requires a Brain build with `facts review --valid-at` support. A claim's
applicability to the branch still needs review. The review prompt gets up to
eight redacted matching claims and their IDs in a block capped at 8 KiB. Read
the captured evidence locally with `trace brain facts evidence ID`. Use
`--no-launch` to see the claim fields before sharing them with a reviewer.

```sh
trace review --rev 'origin/main...HEAD' --decision-query 'retention' \
  --decision-valid-at 2027-06-01T00:00:00Z --no-launch
```

## Sandboxing and limits

Claude reviews run with built-in tools and inherited MCP servers disabled
(`--tools "" --strict-mcp-config`); Codex runs in its read-only sandbox. The
judge runs the same way. Runner-backed reviewers use their adapter's existing
headless command, which is only as read-only as that CLI's own mode: prefer
`claude-code`, `codex` or a local endpoint when the reviewer must not edit
files. Secret paths are excluded, file paths are literal, the
diff is capped at 64 KiB, text that would open or close an evidence block
(`<untrusted…`, `</untrusted…`, any letter case) is escaped, and each run
(reviewer or judge) has the `--timeout` deadline (2 minutes by default, from
1 second to 10 minutes). A timeout terminates the process group Trace started.

## Structured findings, judge and output formats

Use `--structured`, `--judge`, or a `--format` other than `text` to request
structured findings. Reviewers are asked for JSON findings only in those
cases; otherwise their answers are printed as written. Structured reviewers
use this schema.

```json
{"findings": [{"file": "a.go", "start_line": 4, "end_line": 6, "severity": "critical|high|medium|low|info",
               "title": "one line", "detail": "explanation", "reviewers": ["claude-code", "codex"]}]}
```

Answers are parsed tolerantly (a bare array, a fenced block or JSON surrounded
by prose; `path`/`line` aliases; numeric strings; severity synonyms such as
`major` or `nit`; unknown severities become `medium`). A finding keeps its file
only when it is one of the reviewed paths; any other repository path moves into
its detail as text, and absolute paths, paths outside the repository, URLs or
other `scheme:` values and secret paths are dropped. Line ranges are clamped to
the file's new-side length, and a range that starts past the end (or any range
on a deleted or binary file) is dropped. At most 200 findings per answer are
kept. An answer that is not in the schema is kept as raw text, marked
`unstructured` and, in structured mode, reported as a failed reviewer; an
empty answer is reported as "no answer".

### Severity gate

`--fail-on LEVEL` makes consolidated findings a CI gate. LEVEL is `none`
(the default, which keeps the previous behavior), `critical`, `high`, `medium`
or `low`. The command exits 2 when at least one consolidated finding is at or
above LEVEL: a `critical` finding meets every selectable threshold, a `high`
finding meets `high`, `medium` and `low`, and an `info` finding meets none
because `info` is not selectable. The gate applies to the findings the report
consolidated, from the judge or merged locally, and works with text, JSON,
Markdown and SARIF output. `--fail-on` implies structured findings, so the
reviewers are asked for the findings schema even without `--structured`,
`--judge` or a non-text `--format`.

Reviewer and judge failures keep their existing exit status (1) and take
precedence over the gate, because the findings may be incomplete. A preview
(`--no-launch`) or a follow-up with no reviewable changes has no findings to
gate and exits 0. `trace trail review` accepts the same flag: it attaches the
findings to the trail before reporting the gate status.

### Judge

`--judge NAME` runs one more sandboxed agent after the reviewers finish. It
receives the diff summary (paths and added/removed counts) and every completed
reviewer's findings, or its raw text (an empty answer is marked as such),
redacted and capped at 64 KiB in total (24 KiB per reviewer, dropping the least
severe findings first), and returns a deduplicated, severity-ranked list with
agreement counts. The judge is told only about the reviewers whose answers it
received; any other reviewer name in its answer is discarded and agreement
counts are recomputed from the rest, and its findings are constrained like the
reviewers'. If no reviewer completed, the judge is skipped. If the judge fails
or does not answer in the schema, reviewer findings are merged locally instead
(same file, overlapping lines and the same normalized title) and
`findings_source` is `merged`; the judge's raw text is still shown.

### Recorded intent

`--with-provenance` requires recorded history. For each changed hunk it adds
the recorded turns that wrote its added lines, explained as in `trace why`:
step, agent, the share of added lines, and the turn's prompt, redacted and then
capped at 1 KiB, each prompt shown once and referred to by later hunks. Each
entry, including file paths and agent names, is redacted. At most two turns are
listed per hunk, the whole block is capped at 16 KiB, and omitted hunks are
counted. Reviewers are asked to compare that intent with the implementation.
With `--staged`, a file whose index content differs from the working tree is
listed as unavailable.

### Markdown and SARIF

`--format markdown` prints a pull request comment: a findings table with
severity, location and agreement (for example `2/2`), collapsible details,
failed runs and any raw answers. Model text is escaped so it cannot add HTML,
Markdown links, table cells, `@` mentions, issue references (`#123`) or
autolinked URLs, `www.` hosts and e-mail addresses (a zero-width joiner is
inserted). Text output removes ANSI escape sequences, control characters and
bidirectional overrides from model answers.

`--format sarif` prints a SARIF 2.1.0 log, checked in tests against the
official schema (rule `trace-review/finding`; `critical`/`high` map to `error`,
`medium` to `warning`, `low`/`info` to `note`; raw answers use
`trace-review/unstructured`; failed runs set `executionSuccessful: false`).
Each result also carries its normalized severity in
`properties.severity`. Locations are repository-relative URIs under
`%SRCROOT%`. Both formats need launched reviewers and cannot be combined with
`--json` or `--no-launch`.

When the review runs through `trace trail review`, both formats also carry the
trail: its id, title, goal, status, step range and stored findings. Markdown adds
a compact Trail section. SARIF puts the trail in
`runs[].properties.traceTrail` and adds `trailId` and the matching
`trailFinding` (`id`, `status`) to each result's properties. These fields are
absent when no trail is involved, so ordinary review output is unchanged.

A trail review also stores the scoped rule that covered each finding and the
reviewer(s) that reported it. `trace trail stats` groups finding acceptance by
those keys, and `trace trail eval`/`gate` record and check non-model evidence
(exit codes, duration) separately from the review's own severity gate.

### JSON output

`--json` keeps the existing report and, in structured mode, adds `findings`
(or `unstructured: true`) to each result, a `judge` result, the consolidated
`findings` and `findings_source` (`judge` or `merged`). Every finding object
carries its normalized `severity` (`critical`, `high`, `medium`, `low` or
`info`). `--no-launch` prints
the reviewer prompts and, with `--judge`, the judge prompt template.
`trace trail review --json` instead reports the trail's `trail_id`, `title`,
`goal`, `status`, `base_step`, `head_step`, `findings_source` and `findings`.

For a committed review with `--json --no-launch`, `preview.version` is `1`.
`preview.files` contains up to 128 redacted display paths and
`preview.file_count` gives the full reviewed path count. When
`preview.diff_parsed` is true, each file entry's `stats` gives `added`,
`removed`, `binary`, and `deleted`. When false, file stats are omitted.
`preview.sections` gives the section `kind`, its redacted `text`, and the
one-based `line` of that text in `results[].prompt`. Kinds are `criteria`,
`provenance`, `impact`, `decisions`, and `diff`. Only selected evidence appears.
The preview contains the text intended for the local review plan. Use
`trace export --format pr-markdown --rev RANGE` for shareable attribution
metadata.

## GitHub pull request review

Pass a github.com PR URL with `--github-pr-url` to read its current metadata
using the configured GitHub CLI before reviewing or exporting attribution.
Trace sends a single read request with the repository and PR number. The
selected checkout must have full history and a GitHub fetch remote for the PR's
base repository before Trace runs `gh`. An `upstream` remote works when
`origin` is your fork. The verified base and head commits must already be
available locally.

```sh
trace review --github-pr-url https://github.com/OWNER/REPO/pull/42 --no-launch --with-impact --json
trace export --format pr-markdown --github-pr-url https://github.com/OWNER/REPO/pull/42 --json > provenance.json
```

Use `--github-pr FILE` with a GitHub pull request response, or a saved
`pull_request` workflow event, for reproducible offline input: it previews the
exact PR from a local checkout. Trace matches the base repository to a GitHub
fetch remote and displays the base tip, merge base, and head. The same file
pins `trace export --format pr-markdown`. Each URL lookup reads the current
commits again. Keep and reuse one JSON response when preview and export must
use an identical snapshot across separate commands. If the PR head is missing
locally, fetch `refs/pull/<number>/head` from that remote and refresh the saved
PR response.

```sh
gh api repos/OWNER/REPO/pulls/42 > pull-request.json
trace review --github-pr pull-request.json --no-launch --with-impact --json
trace export --format pr-markdown --github-pr pull-request.json --json > provenance.json
```

In a GitHub Actions pull request job, use `--github-pr "$GITHUB_EVENT_PATH"`
with a checkout that fetches full history (`fetch-depth: 0`). Use the PR API
response if GitHub supplies an empty event payload. Trace reads only
local Git objects and the selected file. The preview uses the three-dot diff
from the unique merge base to the event's head commit. The JSON adds
`revision.pull_request` with the repository, number, and base tip. The PR body
and title stay out of the prompt. Refresh the metadata and local commits after
the base or head moves. See [GitHub Actions pull request events](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#pull_request).

To prepare inline GitHub review findings for a compatible Trace Platform,
save a completed `--structured --json` report and run
`trace review github-request review.json`. This local command emits the PR
identity, consolidated findings, and review scope. Use `trace api` to request
a Platform preview and inspect its comments and withheld findings. Pass that
saved response as `--preview inline-preview.json` to prepare the explicit
publication request. To send only specific findings, use `--finding 2,5` on
both requests and approve the preview for that selection; the rest of the local
report stays out of the publication request. Numbers start at one in the saved
report's `findings` array. The preview's `comment_finding_numbers` lists the
original number for each inline comment. The Platform validates the selection,
approval digest, and current commits again before posting.

## Review follow-up commits

Save a completed, unscoped structured review with a Trace build that emits
`coverage` metadata. After the PR gains commits, refresh its GitHub JSON and
use the saved report as the starting point with `--since-review`. Trace
verifies the prior report and compares its head to the current PR head.

```sh
trace review --github-pr earlier-pr.json --agent codex --structured --json > earlier-review.json
trace review --github-pr current-pr.json --since-review earlier-review.json --agent codex --structured --json > current-review.json
```

The previous head must be an ancestor of the current head, both reports must
refer to the same PR, and the PR merge base must agree with the earlier review.
Trace checks the earlier report's reviewable paths, line counts, and binary
classification before skipping their earlier changes. A rewritten branch,
changed merge base, or changed coverage requires a full review.

The result distinguishes the PR merge base from the exact commits used for
the follow-up patch. The earlier findings stay in their saved report.
Completed unscoped structured follow-ups can be used as the next baseline.
File and section selection still works for large follow-up patches. Add
`--no-launch` for a preview. When the delta has no reviewable changes, JSON
reports `status: "unchanged"` and Trace skips the reviewers.

The original merge base's `.traceignore` and review criteria still apply.
`--with-impact` requires a Graph build with `compare --review-policy-rev`.

## Review selected files

Use `--list-files` with `--rev`, `--github-pr`, or `--github-pr-url` to inspect
the file list and added and removed line counts without launching reviewers.
Trace applies the same path exclusions as the review. Use repeatable `--file`
to select exact, repository-relative changed paths. A path may contain commas,
spaces, or Git glob characters.

```sh
trace review --rev 'origin/main...HEAD' --list-files
trace review --rev 'origin/main...HEAD' --file internal/engine/engine.go \
  --file internal/engine/engine_test.go --with-impact --no-launch --json
```

The report records the exact commits, selected and available counts, and a
bounded list of selected paths.
`--list-files --json` includes a redacted display path and a `files[].id` for
each file. Use repeatable `--file-id` to select by ID, including names whose
display paths were redacted. IDs are tied to the exact comparison and, when
applicable, the GitHub PR identity and base tip. If the range moves, list the
files again. The scoped patch must fit the 64 KiB review limit, and listing
supports up to 4,096 files within the changed-path and metadata budgets.

`--with-impact` on a selected set requires a Graph build with
`compare --review-file`. The changed-symbol limit applies to selected files.
Caller paths and coverage can still include the rest of the repository.

## Review one section of a large file

Select one changed text file by path or ID. Run `--list-sections` to get the
section IDs and the original Git ranges, then pass one ID with the same
revision and file selection.

```sh
trace review --github-pr pull-request.json --file path/to/large.go --list-sections --json
trace review --github-pr pull-request.json --file path/to/large.go --section-id SECTION_ID --no-launch
```

Sections contain up to 256 diff rows and 48 KiB of redacted patch text.
Trace masks each complete committed blob before taking excerpts, so private
blocks stay masked when their delimiters fall outside the selected section.
The report and exported findings use the original Git coordinates. Trace
keeps located findings within visible head lines. Provenance lookup covers
the shown hunks. Optional Graph evidence describes the selected file.

Section analysis is bounded to 8 MiB per source blob, 8 MiB of input patch,
and 4,096 sections.
An individual line that still exceeds the section budget is listed with
`patch_bytes: 0`. Its neighboring sections remain available.
