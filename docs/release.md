# Release setup

This page is for maintainers. Users install Trace as one bundle of three
programs (the CLI, Trace Brain and Trace Graph) with
[the hosted installer or Homebrew](install.md). A release is "coordinated": the
three programs are built together from pinned source commits and published
under one version, for example `0.0.1` (tag `v0.0.1`).

The version users receive is the one the hosted `stack.json` names. This page
describes the process and does not state which version is currently
published; check `https://usetrace.si/stack.json` and the repository's GitHub
releases for that.

Because Go's `@latest` selects the highest release version tag in the
repository, and an earlier `v1.0.0` tag exists,
`go install github.com/UseTrace-SI/trace-cli/cmd/trace@latest` resolves to that
old standalone CLI. Do not recommend it; point users to the installer or to a
build from a clone.

## Homebrew

The public CLI repository also contains its coordinated formula. Use an explicit
repository URL, as supported by [Homebrew custom taps](https://docs.brew.sh/Taps):

```sh
brew tap usetrace-si/trace https://github.com/UseTrace-SI/trace-cli
brew install usetrace-si/trace/trace
brew test usetrace-si/trace/trace
```

The formula downloads the exact hosted archives and installs all three executables
plus `trc`. The old `usetrace-si/tap` repository is unavailable; its legacy formula
installed only the standalone CLI. Existing users can keep using the hosted
installer under `~/.local/bin`; do not overwrite Homebrew-managed binaries with it.
Use the fully qualified formula name for a fresh Homebrew installation.

## Publish tested artifacts

The private platform builds all four target bundles (macOS and Linux, each for
x86-64 and ARM64, named `trace_<version>_<os>_<arch>.tar.gz`) from committed
source pins and hosts them with `checksums.txt` under
`https://usetrace.si/downloads/v<version>/`.
Test and deploy that coordinated version first. Review the resulting public
`stack.json` and checksum inventory, then generate the matching formula:

```sh
go run ./scripts/homebrew --version 0.0.1 --checksums /private/path/checksums.txt --out Formula/trace.rb
```

Commit the formula and release tooling before creating a `vX.Y.Z` publication tag.
The tag workflow applies the Workers static asset limit of 25 MiB per archive.
It verifies the hashes, required binary members, compiler and source metadata,
and embedded manifests. Missing targets and ambiguous checksums fail validation.
It also checks that the published CLI source is an ancestor of the publication
tag and that `cmd`, `internal`, `go.mod` and `go.sum` match. Packaging and docs
commits can publish the already-tested binaries without rebuilding them.
[Workers static asset limits](https://developers.cloudflare.com/workers/platform/limits/)

The publication tooling sends a `trace-cli-release` User-Agent because the hosted
origin's bot protection answered urllib's default `Python-urllib/3.x` agent with
HTTP 403 while curl, an empty agent and a descriptive agent were accepted. If a tag
run fails for a tooling reason, do not move or recreate the signed tag. Fix the
tooling on `main` (the manual trigger exists once the updated workflow is on the
default branch), then run
`gh workflow run release.yml --ref main -f tag=v<version>` (or Actions, Release,
Run workflow, using the workflow from `main`) and follow it with `gh run watch`.
The manual run refuses any branch other than `main`, requires the tag to be an
ancestor of `main`, checks the hosted source against the tag's own `cmd`,
`internal`, `go.mod` and `go.sum`, regenerates the formula with `main`'s tooling
and publishes with `--verify-tag`. It marks the release as Latest, so use it only
for the newest publication tag. Its cosign bundle carries the `refs/heads/main`
workflow identity rather than the tag's.

The workflow signs the checksum file with keyless cosign and publishes those
same archives, source manifest, checksums, signing bundle and formula to GitHub.
Verify a published bundle with

```sh
cosign verify-blob --bundle checksums.sigstore.json \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github.com/UseTrace-SI/trace-cli/\.github/workflows/release\.yml@refs/(tags/v[0-9][^/]*|heads/main)$' \
  checksums.txt
```

Tag runs carry the `refs/tags/v<version>` identity and manual republications
carry `refs/heads/main`; accept only those two. The `v1.0.0` release predates the
coordinated workflow and names its bundle `checksums.txt.sigstore.json`.
Its standard repository `GITHUB_TOKEN` and OIDC permission are sufficient. No
cross-repository tap token is required. The checked-in formula must match the
published version exactly. Existing release assets are never replaced by the
workflow; retries against an already-created release require review.

Tag the exact four source commits from `stack.json` separately as
`stack/<version>` in their respective repositories. Those provenance tags do not
trigger standalone companion publication, although they do run the CI workflow,
including its release-snapshot job (see Validation). A `v<version>` CLI publication tag
identifies the release tooling commit; the archived `stack.json` remains the
source of truth for the exact binary revisions.

## Windows, Scoop and Nix

The coordinated build produces macOS and Linux archives only. The repository
already holds the Windows packaging for a later release, none of which is
published:

- `scripts/install.ps1` expects `trace_<version>_windows_amd64.zip` and
  `trace_<version>_windows_arm64.zip`, each with `trace.exe`,
  `trace-brain.exe` and `trace-graph.exe` at its root, and their lines in
  `checksums.txt`. It is not hosted at `https://usetrace.si/install.ps1`.
- After a release that has those archives, start the Packaging workflow by
  hand (`gh workflow run packaging.yml`); its `install-ps1-live` job runs the
  installer against the production site.
- The Scoop manifest is generated from the same checksum file with
  `go run ./scripts/scoop --version <version> --checksums <checksums.txt>
  --out <bucket>/trace.json`. No bucket repository exists yet.

Do not announce Windows support beyond "preview" before the `windows` job in
`ci.yml` and the `windows-latest` jobs in `packaging.yml` have passed; see
[Windows](windows.md).

`flake.nix` carries its own `version` and `vendorHash`. Update the version
with the product version, and the hash whenever `go.mod` or `go.sum` change
(`make test-nix` reports a stale hash).

## Validation

Run `make lint test test-structure test-sync build e2e perf` before runtime changes
are released. Run `python3 scripts/prepare_coordinated_release_test.py` for
publication validation. Linux/macOS CI checks race safety, optional parsing,
repeated companion integration, sync, end-to-end behavior, release snapshots and
performance. The macOS snapshot job also performs a fresh coordinated Homebrew
installation and tests all three executables. GoReleaser snapshots remain
standalone CLI fixtures; their installer test explicitly opts out of companions.
Snapshots built from `stack/<version>` provenance tags drop that prefix so archive
names stay flat and the installer's version check passes.
The normal installer requires the complete coordinated bundle.

The platform deployment gate requires current security scans, browser checks,
real Claude/Codex capture, application-level staging recovery and delivered alert
evidence. Preserve raw acceptance receipts and record any reviewed equivalence
of unchanged execution inputs rather than rewriting their source metadata.
Successful Codex interruption, daemon crash/restart, same-thread resume and exact
file restoration were verified on macOS. Other provider and platform
lifecycle coverage is listed in [status](status.md).

Personal connections created by `trace connect` need the hosted service's
database migration 0010 and the matching server encryption key; a deployment
without them cannot accept the connection.

Review user changes before committing them. Build production archives from clean
committed checkouts, pin companion revisions after committing them, and retain
previous release archives. Private backup files, recovery vaults, credentials and
owner receipts belong outside these repositories.

Local object writes flush contents before atomic publication. Checkpoints do not
force every parent-directory metadata update to stable storage and do not promise
recovery from every sudden power loss. Maintain verified, encrypted backups of
release inputs and recovery keys, including a copy kept off the build machine.

## Toolchain

Production builds select the Go 1.27.5 toolchain to include the patched
certificate verifier and the HTTP/2 fix for GO-2026-7052. CI pins this toolchain and runs Govulncheck. The language
version remains Go 1.26.0; release builds reject a different toolchain.
Runtime dependencies are pinned to their reviewed updates in `go.mod` and
`go.sum`.

Snapshot CI pins GoReleaser 2.20.0. If its binary download fails, CI builds the
same version through the Go module proxy before running the required archive
and installation checks. Terminal fixtures wait for the child exit after PTY
closure while enforcing the original deadline and checking its exit status and
output.
