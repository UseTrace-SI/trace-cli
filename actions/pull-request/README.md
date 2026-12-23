# Trace pull request report

Says whether a pull request is proven ready to review, in one comment that is
updated on each push:

- **Required checks.** Each `require-check NAME` rule in `.trace-policy` needs a
  pass on the pull request's current commit. The action reads the results CI
  already reported and runs no test itself. A pass on an older commit is
  `stale`; skipped, cancelled and missing checks are not passes; a rerun
  replaces the attempt before it.
- **Tests of the changed code**, when a job passes on its test reports: for each
  changed function, whether a test that uses it passed. See
  [below](#tests-of-the-changed-code).
- **Policy.** The other `.trace-policy` rules, with SARIF for code scanning.
- **Approval.** Whether an owner, member or collaborator approved this commit.
- **Open conversations**, by file and line.
- **Who wrote the changed lines:** agent, model, turn and evidence, from the
  repository's Trace notes, and the
  [`trace explain`](../../docs/cli.md#why-a-line-is-there) command that shows
  in a clone why a line is there.
- **What to do next.**

The policy and the trusted keys in `.trace-keys` are read from the pull
request's base commit, so a pull request cannot loosen its own gate or trust
a key it adds. The action checks out nothing from the pull request and runs no
code from it. The report holds paths, line numbers and names, never prompts,
code or review text.

Notes are written on developers' machines (`trace config set notes on`) and
pushed with `trace notes push`. Without them the checks still work and the
authors are unknown.

## Workflow

Run it after the tests, in the same workflow, so their results exist:

```yaml
name: CI
on:
  pull_request:
permissions:
  contents: read
jobs:
  test:
    name: unit tests
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: make test
  trace:
    needs: [test]
    if: always()
    runs-on: ubuntu-latest
    permissions:
      actions: read            # tell a rerun from another workflow
      checks: read             # check results
      contents: read
      pull-requests: write     # reviews, conversations and the comment
      security-events: write   # upload SARIF
      statuses: read           # results from older CI services
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - id: trace
        uses: UseTrace-SI/trace-cli/actions/pull-request@v0.0.4
      - if: always() && steps.trace.outputs.sarif != ''
        uses: github/codeql-action/upload-sarif@v3
        with:
          sarif_file: ${{ steps.trace.outputs.sarif }}
          category: trace-policy
```

With this `.trace-policy` on the base branch:

```
require-check unit tests
```

A check that is still running is reported as `running`. Add a
`pull_request_review` trigger (`types: [submitted, dismissed]`) to refresh the
report after an approval.

## Tests of the changed code

A green check does not say that a test of the changed code ran. Save the report
of the test job and hand it to this action; no test runs twice:

```yaml
  test:
    # ...
      - run: go test -json ./... > go-test.json
      - if: always()
        uses: actions/upload-artifact@v4
        with:
          name: test-report
          path: go-test.json
  trace:
    # ...
      - uses: actions/download-artifact@v4
        continue-on-error: true   # report even if the tests never started
        with:
          name: test-report
          path: test-reports
      - uses: UseTrace-SI/trace-cli/actions/pull-request@v0.0.4
        with:
          test-reports: test-reports
```

In a matrix, give each job's artifact its own name and fetch them all with
`pattern: test-report-*`.

`go test -json`, JUnit XML (pytest, Vitest, gotestsum and others) and the JSON
of Jest, Vitest and Mocha are read; see the
[report formats](../../docs/cli.md#tests-of-the-changed-code). The comment then
lists each changed function with its result, the test that decided and why that
test was selected. Add `require-relevant-tests src/**` to `.trace-policy` to
make a pass for each of them a condition.

A report does not say which commit it tested. The action assumes the merge that
`actions/checkout` checks out for a pull request. If the test job checks out
something else, name it with `test-reports-commit`, for example
`${{ github.event.pull_request.head.sha }}`. Take reports from the same workflow
run only, and remember that they are written by the pull request's own code.

## Inputs and outputs

| Input | Default | Meaning |
|---|---|---|
| `test-reports` | none | Files or directories with test reports, one per line |
| `test-reports-commit` | `github.sha` | The commit the test job had checked out |
| `approved` | `auto` | `auto` reads the reviews; `true` or `false` overrides them |
| `fail-on-policy` | `true` | Fail when a `.trace-policy` rule is broken, including `require-check` |
| `require-verified` | `false` | Also fail unless the pull request is `ready` |
| `check-run-id` | none | Pass `${{ job.check_run_id }}` if this job's own name is a required check |

`readiness` is `ready`, `pending`, `blocked` or `unverified` (no check is
required, so nothing was proven). The full report is JSON at the `json` output.

GitHub runs `pull_request` workflows on a temporary merge of the pull request
with its base, and the report says so. It does not notice a base that moved
after the run; require branches to be up to date for that.

A pull request from a fork gets a read-only token, so the comment is skipped
with a warning. The report is in the job summary, and the policy check still
runs. Pair this action with [`notes-carry`](../notes-carry/README.md), which
keeps attribution on the default branch after a squash or rebase merge.
