# Windows (preview)

Windows support in Trace 0.0.1 is a **preview**. The `trace` CLI and daemon
compile for `windows/amd64` and `windows/arm64`. That is all that has been
verified so far: the code has not yet run on a real Windows machine.

- [What is and is not verified](#what-is-and-is-not-verified)
- [Requirements](#requirements)
- [Install](#install)
- [Not supported on Windows](#not-supported-on-windows)
- [Known limitations](#known-limitations)
- [For maintainers](#for-maintainers)

## What is and is not verified

| Area | State |
| --- | --- |
| Compilation for `windows/amd64` and `windows/arm64` | Verified: `go build ./...` and `go vet ./...` pass for both targets, and the `cross-compile` CI job repeats this on every push |
| Runtime behavior on Windows | Not yet verified. The `windows` job in `.github/workflows/ci.yml` is written to check it on `windows-latest`, but has not run yet |
| What that job covers once it runs | `trace version`, `trace --help`, `trace init`, `trace status` and `trace daemon stop` in a fresh Git repository, plus the unit tests of the platform, database and daemon stop code |
| The rest of the test suite on Windows | Not run. Many tests assume Unix (shell scripts, file modes, symbolic links). A manually started CI job (`windows_full_tests`) exists to work through them |
| The PowerShell installer | Tested on PowerShell 7 in Linux containers against a fixture release only. It has not run on Windows or on Windows PowerShell 5.1 |
| The companions `trace-brain` and `trace-graph` on Windows | Not covered here; they are built in their own repositories |

Until the Windows CI jobs have run and passed, treat everything on this page as
unverified.

## Requirements

- Windows 10 version 1803 or later, 64-bit (x64 or ARM64). The daemon's local
  socket is a Unix-domain socket, which Windows supports from version 1803. If
  the socket cannot be created, the daemon still runs and hooks deliver events
  through the on-disk spool.
- Git for Windows. Trace's Git hooks are `sh` scripts, which Git for Windows
  runs.

## Install

### Build from a clone (works today)

This is the only way to get a Windows build today. It needs Go 1.26.0 or
newer; the module selects the Go 1.27.4 toolchain, which Go downloads when
necessary.

```powershell
git clone https://github.com/UseTrace-SI/trace-cli
cd trace-cli
go build -o trace.exe ./cmd/trace
```

Put `trace.exe` on your `PATH`. The build contains the CLI only, not the
companions, and reports its version as `dev`.

Do not use `go install github.com/UseTrace-SI/trace-cli/cmd/trace@latest`; it
resolves to an old standalone tag (see [install](install.md#build-from-source)).

### PowerShell installer (not yet available)

The repository contains a PowerShell installer,
[`scripts/install.ps1`](../scripts/install.ps1), the Windows counterpart of
`install.sh`. **It cannot install anything today**, for two reasons:

- No release contains Windows archives yet. The installer downloads
  `trace_<version>_windows_amd64.zip` or `trace_<version>_windows_arm64.zip`
  and its line in `checksums.txt` from
  `https://usetrace.si/downloads/v<version>/`. When they are missing it stops
  with `Trace installer: Windows builds are not published for this version yet`
  and changes nothing.
- The script is not hosted. `https://usetrace.si/install.ps1` does not exist,
  so there is no `irm ... | iex` one-liner.

Once a release publishes Windows archives, the installer can be run from a
clone:

```powershell
.\scripts\install.ps1 -Version v0.0.1
.\scripts\install.ps1 -Version v0.0.1 -InstallDir D:\Tools\Trace -AddToPath
.\scripts\install.ps1 -Help
```

| Parameter | Environment variable | Effect |
| --- | --- | --- |
| `-Version VERSION` | `TRACE_VERSION` | Release to install, for example `v0.0.1`. Default: the latest release |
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
  scripts\install.ps1 -Version v0.0.1`), it exits non-zero for every failure,
  including a misspelled parameter.

It is written for Windows PowerShell 5.1 and PowerShell 7 or newer on x64 and
ARM64, but see [what is verified](#what-is-and-is-not-verified).

### Scoop (not yet available)

There is no Scoop bucket and no Windows archive, so there is no
`scoop install` command yet.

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
  `windows` job runs the smoke test described above. To run the whole test
  suite on Windows, start the workflow by hand with `windows_full_tests`
  enabled (Actions, CI, Run workflow). `.github/workflows/packaging.yml` tests
  the installer on `ubuntu-latest` and `windows-latest`, the latter also with
  Windows PowerShell 5.1.
- **Installer tests.** `make test-install-ps1` runs the fixture release tests
  and `make lint-install-ps1` runs PSScriptAnalyzer. Both use `pwsh` when it is
  installed and the PowerShell container image otherwise.
- **After a release with Windows archives.** Start the Packaging workflow by
  hand: its `install-ps1-live` job runs the installer against
  `https://usetrace.si` and is not part of push or pull request runs.
- **Scoop manifest.** The manifest is generated from a release's published
  `checksums.txt`, never written by hand:

  ```sh
  go run ./scripts/scoop --version 0.0.1 --checksums checksums.txt --out bucket/trace.json
  ```

  The command fails with `missing checksum for
  trace_<version>_windows_amd64.zip` when the release has no Windows archives.
  The manifest installs `trace.exe`, a `trc` alias, `trace-brain.exe` and
  `trace-graph.exe` from `https://usetrace.si/downloads/v<version>/`.
