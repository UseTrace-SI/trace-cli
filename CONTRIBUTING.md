# Contributing to Trace

Thank you for helping. This repository contains the Trace CLI and its local
daemon. Bug reports, documentation fixes and pull requests are welcome.

- Questions and bugs: <https://github.com/UseTrace-SI/trace-cli/issues>.
  Attach `trace version` and, when relevant, `trace doctor --bundle doctor.json`
  (review the file first).
- Security problems: follow [SECURITY.md](SECURITY.md); do not open a public
  issue.

## Prerequisites

| Tool | Version | Needed for |
| --- | --- | --- |
| Go | 1.26.0 or newer. The module selects the Go 1.27.5 toolchain, which Go downloads when necessary | Everything |
| Git | Any recent version | Tests create repositories and worktrees |
| Python 3 | Any recent version | `make lint` (syntax check of a script) and the script tests |
| Staticcheck | v0.8.2 | `make lint` |
| A C compiler | | Only `make test-structure` (the optional `treesitter` build tag uses cgo) |
| Docker, or PowerShell 7 (`pwsh`) | | Only the packaging checks: `make test-install-ps1` and `make lint-install-ps1` use `pwsh` when it is installed and a container otherwise; `make test-nix` always uses a container |

Install the lint tools exactly as CI does:

```sh
GOTOOLCHAIN=local go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
go install golang.org/x/vuln/cmd/govulncheck@v1.9.0
```

The default build is pure Go (`CGO_ENABLED=0`). macOS and Linux are supported.
Windows is a preview: CI builds it and runs the Windows-compatible package
tests and a CLI smoke test on `windows-latest`, and release builds publish
x64/ARM64 archives; live agent behavior and the full test suite are not
verified. See
[Windows](docs/windows.md). With Nix, `nix develop` opens a shell with Go,
Staticcheck, govulncheck, make, Git, Python 3 and ShellCheck.

## Build and test

```sh
git clone https://github.com/UseTrace-SI/trace-cli.git
cd trace-cli
make build     # bin/trace
make lint      # go vet, staticcheck
make test      # go test -race -p 1 ./...
```

| Command | What it runs | When |
| --- | --- | --- |
| `make build` | `CGO_ENABLED=0 go build -o bin/trace ./cmd/trace` | Always |
| `make lint test` | `go vet`, Staticcheck and the race-enabled test suite | Before every pull request |
| `govulncheck ./...` | Known-vulnerability scan | Before every pull request |
| `python3 -m unittest discover -s scripts -p '*_test.py'` | Tests of the release and installer tooling | When you touch `scripts/` |
| `make test-structure` | Engine and parser tests with the `treesitter` tag | When you touch `internal/structure` or `internal/engine` |
| `make test-sync` | Sync client tests | When you touch `internal/syncclient` |
| `make build e2e` | `scripts/e2e.sh` against the built binary | When behavior visible on the command line changes |
| `node editors/vscode/test/client.test.js` and `python3 -B editors/vscode/test/run.py --trace bin/trace` | Line history, shared notes and editor client using simulated hooks | When the line dashboard or [editor extension](editors/vscode/README.md) changes |
| `make perf` | Hook latency gate | When you touch hooks or the daemon's intake |
| `GOOS=windows GOARCH=amd64 go build ./... && GOOS=windows GOARCH=amd64 go vet ./...` | Cross-compiles for Windows and type-checks the tests for it | When you touch `internal/platform` or any file with an operating-system suffix or build constraint |
| `make test-install-ps1`, `make lint-install-ps1` | Fixture release tests and PSScriptAnalyzer for `scripts/install.ps1` | When you touch `scripts/install.ps1` or its tests |
| `go test ./scripts/scoop` | Tests of the Scoop manifest generator (also part of `make test`) | When you touch `scripts/scoop` |
| `make test-nix` | Evaluates `flake.nix` for all four systems, builds the package and runs it | When you touch `flake.nix`, `go.mod` or `go.sum` |
| `make companions`, `make test-companions` | Build and test with Trace Brain and Trace Graph | Needs `trace-brain` and `trace-graph` checked out next to this repository |
| `make test-sync-integration` | Both sides of the sync protocol | Maintainers only; needs the private platform repository |

CI (`.github/workflows/ci.yml`) runs these on Linux and macOS, repeats the
companion regressions 100 times, builds a GoReleaser snapshot and tests the
installer against it. It also cross-compiles for Windows, macOS and Linux on
ARM64, and runs a small set of tests and a command-line smoke test on
`windows-latest`. The Packaging workflow (`.github/workflows/packaging.yml`)
runs the PowerShell installer, Scoop generator and Nix flake checks. A pull
request must be green in both.

Two jobs start only by hand (Actions, Run workflow): the full test suite on
Windows (CI, with `windows_full_tests` enabled) and the PowerShell installer
against the production site (Packaging, job `install-ps1-live`).

### Operating-system specific code

Code that differs between operating systems lives behind the helpers in
`internal/platform` (file locks, opening without following symbolic links,
process groups, replacing a file, SQLite file URIs), each with a Unix and a
Windows file. Use them instead of calling `syscall` directly, and do not
weaken a check on one system to make it pass on another: where Windows cannot
give the same guarantee, the Windows implementation returns an error. The
documented exception is file access checks, which are not made on Windows
(see the package comment in `internal/platform/doc.go`).

`.gitattributes` checks every text file out with LF line endings on all
systems, so embedded files and test data are identical everywhere.

### The Nix flake

`flake.nix` pins the hash of the vendored Go modules (`vendorHash`). When
`go.mod` or `go.sum` change, `make test-nix` fails with a hash mismatch that
prints the new value; put it into `flake.nix`. Update `version` there when the
product version changes.

The test suite is large. While iterating, run one package, for example
`go test -race ./internal/adapters/...`, and run the whole suite before you
push. Timing-sensitive tests can fail on a heavily loaded machine; rerun the
package alone with `go test -p 1 -count=1 ./path/to/package` before assuming a
regression.

### Golden tests

`cmd/trace/testdata/golden` records the hook, install, setup, launch, review
and run behavior of every agent, checked against the built binary. After an
intended behavior change, regenerate the results and review their diff:

```sh
go test ./cmd/trace -run Golden -update-golden
git diff cmd/trace/testdata/golden
```

### Tests that read the documentation

What each agent integration records, whether it was checked live, and since
when each command exists come from one manifest (`internal/capability`).
`TestCapabilityDocs` keeps `docs/capabilities.json` and the tables in
`docs/agents.md` equal to it. After an intended change, regenerate them and
review the diff:

```sh
go test ./internal/cli -run TestCapabilityDocs -update-docs
```

`TestDocsQuoteTheManifest` compares the README's agent counts and lists, the
current version in the install instructions and every command the README names.
Whether an agent is "Verified" follows from recorded receipts and is never
edited by hand; see [adding an agent](docs/adding-an-agent.md).

## Repository layout

| Path | Purpose |
| --- | --- |
| `cmd/trace` | The program's entry point and the golden tests |
| `internal/cli` | Commands |
| `internal/daemon`, `internal/engine` | The local daemon, event intake and history |
| `internal/adapters` | Agent integrations: one adapter file per agent implementing `adapters.Adapter` and its optional capabilities, listed in `registry.go`; parsers, installers and plugin sources live in `internal/adapters/<agent>` |
| `internal/capability` | The manifest of what each integration records and its live checks |
| `internal/redact` | Secret redaction; every stored text passes through it |
| `internal/platform` | Per-operating-system primitives, each with a Unix and a Windows implementation |
| `internal/syncclient` | The optional sync client |
| `docs/` | User and maintainer documentation |
| `scripts/` | Installers (`install.sh`, `install.ps1`), end-to-end, performance, release, Homebrew and Scoop tooling |
| `Formula/` | The Homebrew formula, generated by `scripts/homebrew` |
| `flake.nix`, `flake.lock` | The Nix package and development shell |

[AGENTS.md](AGENTS.md) holds the project's hard rules, which apply to human
contributors and coding agents alike. The most important ones: hooks must
never block or fail the agent, Trace never changes Git history by default,
text is redacted before it is stored, and a rewind is always undoable.

## Adding an agent

Write the agent's package in `internal/adapters/<agent>`, one adapter file
`internal/adapters/<agent>.go` and one entry in `registry.go`, then add its
hook payloads and name to the golden tests; `TestGoldenAgentListsMatchRegistry`
fails until the golden lists match the registry. The hook, init, agent,
uninstall, setup, enable, agents, doctor, run, review, fork and resume
commands, the daemon's session readers and the engine's transcript reading
pick it up from the registry, so no code outside `internal/adapters` changes.
[Adding an agent](docs/adding-an-agent.md) lists the steps and what still
names agents outside the adapters.

A new integration is a **Preview** until it has passed live verification with
the real agent. Do not label it Verified, in code or in the documentation,
before that.

## Commit messages

Use [Conventional Commits](https://www.conventionalcommits.org/) with an
optional scope, as the recent history does:

```text
feat(tui): add Ctrl+R slash command history recall
fix(cli,engine,adapters): harden transcripts and overlapping turns
test(golden): pin stubAgent umask for a consistent log file mode
docs: describe cosign verification
```

Common types are `feat`, `fix`, `docs`, `test`, `build`, `ci`, `refactor` and
`chore`; scopes are package or area names such as `cli`, `tui`, `mcp`,
`redact`, `review`, `sync` or `adapters`. Write the subject in the imperative
and keep each commit to one logical change.

## Pull requests

- Turn on the Git hooks once per clone with `git config core.hooksPath .githooks`.
  They check formatting and private keys before a commit, and lint before a
  push. AI tools are not credited as co-authors: the hooks remove such lines
  and CI refuses them.
- Keep a pull request focused, and explain what changed and why.
- Add or update tests for every behavior change. Recorded agent payloads live
  in `testdata/`.
- Run `make lint test` and the additional commands from the table above that
  match what you touched.
- Update the documentation in the same pull request: the relevant page under
  `docs/`, `docs/status.md` when verification status changes, and the
  unreleased section at the top of [CHANGELOG.md](CHANGELOG.md) for anything a user
  can notice.
- Describe only behavior you verified. Commands, flags, paths and limits in
  the documentation must match the code; state what has not been verified.
- Ask before adding a direct dependency.
- Do not commit build outputs, `.trace/` directories, credentials or files
  that contain machine-specific paths.

Maintainers publish releases; see [release setup](docs/release.md).

## License

By contributing, you agree that your contributions are licensed under the
[Apache License 2.0](LICENSE).
