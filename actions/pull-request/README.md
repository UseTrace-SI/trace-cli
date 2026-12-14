# Trace pull request report

Runs on pull requests. It fetches the repository's Trace notes, then:

- comments one report on the pull request (updated on each push): the AI
  share of the lines the pull request added, by agent, model and path, and
  how much of it comes from verified notes (`trace report --format markdown`);
- when the base branch has a `.trace-policy`, runs `trace policy check` and
  writes SARIF for code scanning, failing the job when a rule is broken.

The policy and the trusted keys in `.trace-keys` are read from the pull
request's base commit, so a pull request cannot loosen its own gate or trust
a key it adds. With `approved: auto` (the default), an approving review
satisfies `require-review` rules; run the workflow on
`pull_request_review` too so an approval re-checks the pull request.

Notes are written on developers' machines (`trace config set notes on`) and
pushed with `trace notes push`. The report never contains prompts or
responses: notes do not carry them.

## Workflow

```yaml
name: Trace
on:
  pull_request:
  pull_request_review:
    types: [submitted, dismissed]
permissions:
  contents: read
  pull-requests: write     # comment
  security-events: write   # upload SARIF
jobs:
  trace:
    runs-on: ubuntu-latest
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

A pull request from a fork gets a read-only token, so the comment is skipped
with a warning; the policy check still runs. Pair this action with
[`notes-carry`](../notes-carry/README.md), which keeps attribution on the
default branch after a squash or rebase merge.
