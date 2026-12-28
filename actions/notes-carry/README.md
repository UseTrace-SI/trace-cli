# Keep line attribution after GitHub squash merges

GitHub gives a squash a new commit ID. This action finds the merged pull request, reads the original commits’ Trace notes and attributes matching lines on the new commit. A teammate can review those claims without your local history. A carried match is always inferred.

## Set up a repository

With the Trace source preview, run `trace notes github` to inspect this workflow and `trace notes github --write` to create it in `.github/workflows/trace-notes.yml`. Select a different target with `--branch`. The command makes no network requests, leaves existing files in place and does not stage changes.

1. Pick a trusted bot identity for this repository. Store its 64-hex-digit Ed25519 seed in the Actions secret `TRACE_NOTES_SIGNING_KEY` through your secret manager. Use `trace keys export` in an isolated environment configured with that identity to obtain the **public** line. Add it and each contributor’s public line to the root `.trace-keys`. Review and commit the public file only.
2. Add the workflow below on your trusted target branch. Pin the action to a reviewed full commit ID. Use a runner with Git, Python 3, the GitHub CLI and permission to update `refs/notes/trace`. The checkout must retain push access and match the exact event SHA.
3. Before merging, contributors publish signed notes. For example, run `trace notes write --rev origin/main..HEAD` and `trace notes push origin`. To generate future notes locally, use `trace config set notes on`. Publishing is explicit. Review any optional shared intent first.
4. Merge a pull request. No manual carry step is needed. Review the action summary, then run `trace notes fetch` and `trace blame path/to/file` in another clone. `trace notes setup` makes subsequent Git fetches bring in the notes.

```yaml
name: Trace attribution
on:
  push:
    branches: ['main']
permissions:
  contents: write
  pull-requests: read
jobs:
  carry:
    runs-on: ubuntu-latest
    timeout-minutes: 15
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1
        with:
          fetch-depth: 0
      - uses: UseTrace-SI/trace-cli/actions/notes-carry@87f6e6bbe308ff2089acf2f8bb826c72a1fcc5ab
        with:
          trace-version: v0.0.3
          signing-key: ${{ secrets.TRACE_NOTES_SIGNING_KEY }}
          require-signed: "true"
```

Every push gets its own run. Trace merges remote notes and retries racing updates without force-pushing. Avoid a single concurrency group with the default pending limit, which can drop intermediate pushes.

## What runs

On `push` the action walks up to 200 commits on the first-parent path. It looks for an exact merged commit ID on the target branch. For a one-commit push it can also match the latest 100 closed pull requests on that branch while GitHub’s reverse lookup catches up. Adjacent rebase commits are grouped only when GitHub associates each with the same merged PR. The action fetches the original head if needed and never checks it out. A direct commit next to a squash cannot silently join the squash range.

For same-repository squash-only workflows, the action also accepts a `pull_request` event with `types: [closed]`. Run the job only if `github.event.pull_request.merged == true` and check out `github.event.pull_request.merge_commit_sha`. This path uses the event’s original head and single merge result. Prefer the push workflow for forks and multi-commit rebases. Do not run the action from the pull request head or a privileged pull request event.

By default only trusted, signed source notes qualify. Without a persistent signer the action uses the local Trace identity, which other clones typically see as unverified. `require-signed: "true"` checks the configured public key against the committed file and verifies every newly written note before publishing. An existing target note always wins on rerun. Ordinary merge commits and fast-forwards need no rewrite. A signature verifies a key’s claim. It cannot establish who typed a line.

## Inputs and results

- `token` defaults to the GitHub job token for pull request lookups. Git writes use the checkout’s configured Git credentials.
- `trace-version` defaults to `latest`. Set a release such as `v0.0.3` or use `source` with the pinned Go toolchain to build the action checkout. A source build ignores the target repository’s Go workspace.
- `retries` controls additional attempts for delayed associations and a missing remote notes ref. It defaults to 2 and accepts 0 through 3.
- `include-unverified` defaults to false. Enabling it also permits untrusted evidence. A note built from any unverified range stays unsigned. This is incompatible with `require-signed`.

The job writes `status`, `pull-requests`, `commits-written`, `lines-carried`, `skipped-notes` and `pushed` to the action outputs and the step summary.

| Status | Meaning |
| --- | --- |
| `carried` | New notes were published. Check skipped notes for partial coverage. |
| `already-present` | The target already had a note. Nothing was pushed. |
| `no-merge`, `no-rewrite` | No associated merge or no rewritten commits. |
| `no-notes`, `no-match` | No published ref or no matching agent ranges. Check publication and rerun the original job if the notes arrived late. |
| `unverified` | The available evidence could not be trusted. Review the public keys and signatures before retrying. |

Unexpected event data, missing required signing configuration, an unverified new note in strict mode or a rejected push fails the job. For a non-linear push or a range above 200 commits, review each source and target explicitly using `trace notes carry --dry-run`.
