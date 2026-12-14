# Trace notes carry

A squash or rebase merge on GitHub creates new commits on the default branch
that no Trace install recorded, so their lines have no Trace note. This action
runs on each push to the branch. When the push came from a merged pull
request, it runs `trace notes carry`, which builds the new commits' notes from
the notes of the pull request's commits, and then `trace notes push`.

- Each line a new commit added is matched by content to the pull request's
  head, and takes the attribution of the pull request commit that wrote it.
  Carried ranges are marked `inferred` and name their source commit; `trace
  blame` shows them as `carried`.
- Only notes signed by a key in `.trace-keys` are carried, unless
  `include-unverified` is `true`; a note built from unverified ranges is left
  unsigned. A carry never makes a range look more trusted than its source.
- A merge commit or a fast-forward needs nothing: the pull request's commits,
  and their notes, are already in the branch's history.
- Notes carry line ranges, agent names, models and turn IDs. They never
  contain prompts or responses.

Developers push their notes with `trace notes push` (or after `trace notes
setup`) before the pull request is merged; the action reads them from there.

## Setup

1. Create a signing key for the action and store it as the repository secret
   `TRACE_NOTES_SIGNING_KEY`:

   ```sh
   openssl rand -hex 32
   ```

2. Add the action's public key, and each developer's `trace keys export`
   line, to `.trace-keys` at the repository root:

   ```sh
   TRACE_NOTES_SIGNING_KEY=<the seed> trace keys export | sed 's/$/ ci/' >> .trace-keys
   ```

3. Add `.github/workflows/trace-notes.yml`:

   ```yaml
   name: Trace notes
   on:
     push:
       branches: [main]
   permissions:
     contents: write       # push refs/notes/trace
     pull-requests: read   # find the merged pull request
   concurrency:
     group: trace-notes
     cancel-in-progress: false
   jobs:
     carry:
       runs-on: ubuntu-latest
       steps:
         - uses: actions/checkout@v4
           with:
             fetch-depth: 0
         - uses: UseTrace-SI/trace-cli/actions/notes-carry@v0.0.4
           with:
             signing-key: ${{ secrets.TRACE_NOTES_SIGNING_KEY }}
   ```

Pin the action to a release tag or commit. The `trace-version` input selects
the Trace release it installs (default `latest`); it needs a release that has
`trace notes carry`.

## Checking the result

```sh
trace notes setup && git fetch
trace notes verify --rev origin/main~20..origin/main --strict
trace blame path/to/file
```
