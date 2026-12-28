# Windows (preview)

Windows support in Trace is a **preview**. The `trace` CLI and daemon
compile for `windows/amd64` and `windows/arm64`, and releases since 0.0.2
include archives for both. The `windows` CI job has run on `windows-latest` and passed, but it
covers a build, the Windows-compatible package tests and a CLI smoke test, not
live agents or the full test suite.

- [What is and is not verified](#what-is-and-is-not-verified)
- [Requirements](#requirements)
- [Install](#install)
- [Not supported on Windows](#not-supported-on-windows)
- [Known limitations](#known-limitations)
- [For maintainers](#for-maintainers)

## What is and is not verified

| Area | State |
| --- | --- |
| Compilation for `windows/amd64` and `windows/arm64` | Verified: `go build ./...` and `go vet ./...` pass for both targets, and the `cross-compile` CI job repeats this on every pull request and push to `main` |
| Runtime behavior on Windows | Smoke-tested. The `windows` job passed on the 0.0.2 source (`234cb99`) on `windows-latest`: `trace version`, `trace --help`, `trace init`, `trace status` and `trace daemon stop` in a fresh Git repository, plus the Windows-compatible package tests. Live agent capture, agent hooks under `cmd.exe` or PowerShell, and the full suite are not verified |
| What that job covers | `go build ./...`, `go vet ./...`, the Windows-compatible package tests (72 packages, excluding `internal/cli`, `internal/companions`, `internal/mcp`, `internal/plugins` and `internal/search`), a subset of `internal/mcp` tests, and the CLI smoke test |
| The rest of the test suite on Windows | Not run. Many tests assume Unix (shell scripts, file modes, symbolic links). `windows-full` runs `go test ./...` on `windows-latest`; it was skipped in the 0.0.2 run, is available by hand with `windows_full_tests`, and now also runs nightly |
| The PowerShell installer | Tested on `windows-latest` with PowerShell 7 and Windows PowerShell 5.1 against a fixture release. The live `install.ps1 against usetrace.si` job is started by hand and was skipped for 0.0.2 |
| The companions `trace-brain` and `trace-graph` on Windows | Not covered here; they are built in their own repositories |

The 0.0.4 source preview also exercises line history and the editor client
with simulated events in the Windows job. This check covers the CLI and
Node client. The interactive VS Code host is a separate test.

Treat live agent behavior and the full test suite on Windows as unverified.

## Requirements

- Windows 10 version 1803 or later, 64-bit (x64 or ARM64). The daemon's local
  socket is a Unix-domain socket, which Windows supports from version 1803. If
  the socket cannot be created, the daemon still runs and hooks deliver events
  through the on-disk spool.
- Git for Windows. Trace's Git hooks are `sh` scripts, which Git for Windows
  runs.

## Install

### Installer (recommended)

Releases include Windows archives, and the PowerShell installer is hosted at
`https://usetrace.si/install.ps1`:

```powershell
irm https://usetrace.si/install.ps1 | iex
```

It installs `trace.exe`, `trc.exe`, `trace-brain.exe` and `trace-graph.exe`
into `%LOCALAPPDATA%\Programs\Trace\bin` by default, needs no administrator
rights, verifies the archive's SHA-256 checksum, and leaves an existing
installation untouched if a step fails. Set `TRACE_VERSION` to pin a release,
or download the script and pass `-Version`:

```powershell
$env:TRACE_VERSION = 'v0.0.3'; irm https://usetrace.si/install.ps1 | iex
Invoke-WebRequest https://usetrace.si/install.ps1 -OutFile install.ps1
.\install.ps1 -Version v0.0.3
```

`-AddToPath` adds the directory to the current user's `PATH`; without it the
installer prints the line to run for the current session. The installer's
source is [`scripts/install.ps1`](../scripts/install.ps1), and its parameters
and guarantees are listed below.

### Build from a clone (alternative)

A source build needs Go 1.26.0 or newer; the module selects the Go 1.27.5
toolchain, which Go downloads when necessary.

```powershell
git clone https://github.com/UseTrace-SI/trace-cli
cd trace-cli
go build -o trace.exe ./cmd/trace
```

Put `trace.exe` on your `PATH`. The build contains the CLI only, not the
companions, and reports its version as `dev`.

Do not use `go install github.com/UseTrace-SI/trace-cli/cmd/trace@latest`; it
resolves to an old standalone tag (see [install](install.md#build-from-source)).

### PowerShell installer

The installer is written for Windows PowerShell 5.1 and PowerShell 7 or newer
on x64 and ARM64. It can also be run from a clone or a downloaded copy:

```powershell
.\scripts\install.ps1 -Version v0.0.3
.\scripts\install.ps1 -Version v0.0.3 -InstallDir D:\Tools\Trace -AddToPath
.\scripts\install.ps1 -Help
```

| Parameter | Environment variable | Effect |
| --- | --- | --- |
| `-Version VERSION` | `TRACE_VERSION` | Release to install, for example `v0.0.3`. Default: the latest release |
| `-InstallDir PATH` | `TRACE_INSTALL_DIR` | Directory for the executables. Default: `%LOCALAPPDATA%\Programs\Trace\bin` |
| `-AddToPath` | | Add the directory to the `PATH` of the current user. Without it `PATH` is not modified, and the installer prints the line to run for the current session |
| `-Help` | | Show usage |
| | `TRACE_REQUIRE_COMPANIONS` | `0` installs only `trace.exe` and `trc.exe`. By default `trace-brain.exe` and `trace-graph.exe` are required, and the installer stops without changing an existing installation if either is missing |
| | `TRACE_RELEASE_BASE_URL` | An HTTPS mirror of the release directory |

How the installer is designed to behave:

- It needs no administrator rights.
- Downloads use HTTPS only, with TLS 1.2 or newer.
- The archive is verified against its SHA-256 line in `checksums.txt` before
  anything is installed.
- A failed install leaves the existing installation untouched.
- Run as a file (`powershell -NoProfile -ExecutionPolicy Bypass -File
  scripts\install.ps1 -Version v0.0.3`), it exits non-zero for every failure,
  including a misspelled parameter.

See [what is verified](#what-is-and-is-not-verified) for the fixture tests on
`windows-latest` and the unrun live job.

### Scoop (not yet available)

Releases have the Windows archives a Scoop manifest needs, but there is no Scoop
bucket yet, so there is no `scoop install` command. The manifest generator is
in the repository.

## Not supported on Windows

- `trace plugin ...` (managed plugins). Every plugin operation returns
  `managed plugins are not supported on Windows: Trace cannot yet verify there
  that plugin files are private to and owned by the current user`.

## Known limitations

- **Access control is not verified.** Trace does not read Windows access
  control lists. The `.trace` directory, the daemon socket and the redaction
  key rely on the permissions they inherit from their parent directory; the
  file modes named elsewhere in this documentation (such as `0600`) apply to
  macOS and Linux only. `trace doctor` shows the redaction key as
  `<path> (access control not verified on Windows)`.
- **Stopping the daemon.** `trace daemon stop` writes a request file
  (`.trace\daemon.stop`) that the daemon checks every 200 ms, so the daemon
  stops shortly after the command returns and not at once.
- **ACP agents.** Agents run inside a job object and are ended with it. A
  graceful stop request is sent as Ctrl+Break to the agent's console process
  group, which reaches only processes that share Trace's console.
- **Agent hooks.** The hook commands Trace installs into agent configurations
  are written for a POSIX shell. They have not been verified under `cmd.exe`
  or PowerShell.
- **Shell commands in the TUI** run through the interpreter named by `ComSpec`
  (`cmd.exe`), not `sh`.
- **File names.** Paths that contain characters Windows forbids in file names
  (such as `?`) cannot be used.

## For maintainers

- **CI.** `.github/workflows/ci.yml` cross-compiles every target, and its
  `windows` job runs the smoke test described above and passed on the 0.0.2
  source (`234cb99`). The full suite runs in `windows-full` on
  `windows-latest`: start it by hand with `windows_full_tests` enabled
  (Actions, CI, Run workflow), or wait for the nightly schedule at 03:00 UTC.
  It was skipped in the 0.0.2 run and has not completed yet.
  `.github/workflows/packaging.yml` tests the installer on `ubuntu-latest` and
  `windows-latest`, the latter also with Windows PowerShell 5.1.
- **Installer tests.** `make test-install-ps1` runs the fixture release tests
  and `make lint-install-ps1` runs PSScriptAnalyzer. Both use `pwsh` when it is
  installed and the PowerShell container image otherwise.
- **After a release with Windows archives.** 0.0.2 is the first such release.
  Start the Packaging workflow by hand: its `install-ps1-live` job runs the
  installer against `https://usetrace.si` and is not part of push or pull
  request runs. It was skipped for the 0.0.2 run.
- **Scoop manifest.** The manifest is generated from a release's published
  `checksums.txt`, never written by hand:

  ```sh
  go run ./scripts/scoop --version 0.0.3 --checksums checksums.txt --out bucket/trace.json
  ```

  The command fails with `missing checksum for
  trace_<version>_windows_amd64.zip` when the release has no Windows archives.
  The manifest installs `trace.exe`, a `trc` alias, `trace-brain.exe` and
  `trace-graph.exe` from `https://usetrace.si/downloads/v<version>/`.
