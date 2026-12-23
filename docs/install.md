# Install, upgrade and uninstall

Trace is distributed as one bundle of three programs: the `trace` CLI and its
two optional companions, `trace-brain` and `trace-graph` (see
[companions](companions.md)). The installer and the Homebrew formula install
all three plus `trc`, a short alias for `trace`. A source build and the Nix
package contain the CLI only.

Examples on this page use the current version, `0.0.3` (tag `v0.0.3`). Which version is
currently published is reported by `trace update-check` and by
`https://usetrace.si/stack.json`.

- [Requirements](#requirements)
- [Installer script](#installer-script)
- [Homebrew](#homebrew)
- [Build from source](#build-from-source)
- [Nix](#nix)
- [Windows](#windows)
- [Shell completion](#shell-completion)
- [Verify a download](#verify-a-download)
- [Upgrade](#upgrade)
- [Uninstall](#uninstall)

## Requirements

| | |
| --- | --- |
| Operating system | macOS, Linux or Windows. Windows is a [preview](windows.md); x64 and ARM64 archives are published |
| Architecture | x86-64 (`amd64`) or ARM64 (`arm64`) |
| Runtime | Git. The binaries are statically linked pure Go and need nothing else |
| Installer script | A POSIX shell with `curl`, `tar`, `awk`, `install`, `mktemp` and either `shasum` or `sha256sum` |
| Hosted sync on Linux only | `secret-tool` and an unlocked Secret Service; local recording does not need them |

## Installer script

```sh
curl -fsSL https://usetrace.si/install.sh | sh
```

The script detects your operating system and architecture, downloads
`trace_<version>_<os>_<arch>.tar.gz` and `checksums.txt` from
`https://usetrace.si/downloads/v<version>/`, verifies the archive's SHA-256
checksum, and installs `trace`, `trc`, `trace-brain` and `trace-graph` into
`$HOME/.local/bin`. No `sudo` is needed for the default directory, and shell
profiles are not modified. An existing installation is replaced atomically and
restored if a step fails.

If `$HOME/.local/bin` is not on your `PATH`, add it:

```sh
export PATH="$HOME/.local/bin:$PATH"
trace version
```

Options are passed after `sh -s --`, or as environment variables:

| Flag | Environment variable | Effect |
| --- | --- | --- |
| `--version VERSION` | `TRACE_VERSION` | Install a specific version, for example `v0.0.3`. Without it, the installer installs the version the hosted service currently publishes |
| `--install-dir PATH` | `TRACE_INSTALL_DIR` | Install into another directory (default `$HOME/.local/bin`) |
| `--help` | | Print usage |

```sh
curl -fsSL https://usetrace.si/install.sh | sh -s -- --version v0.0.3
curl -fsSL https://usetrace.si/install.sh | sh -s -- --install-dir "$HOME/bin"
```

To read the script before running it, download it first:

```sh
curl -fsSL https://usetrace.si/install.sh -o install.sh
less install.sh
sh install.sh
```

Its source is [`scripts/install.sh`](../scripts/install.sh) in this
repository. Two more variables exist for release testing:
`TRACE_RELEASE_BASE_URL` (an HTTPS URL to download from) and
`TRACE_REQUIRE_COMPANIONS` (`1` by default installs the full bundle; `0` installs the CLI alone).

## Homebrew

Install from the official Homebrew tap (`UseTrace-SI/homebrew-tap`):

```sh
brew tap UseTrace-SI/tap
brew install trace
brew test UseTrace-SI/tap/trace
```

It downloads the same hosted archives as the installer script and installs all
three executables (`trace`, `trace-brain`, `trace-graph`) plus the `trc` alias
and shell completions. The identical formula is kept in sync at `Formula/trace.rb`
in this repository.

Use either Homebrew or the installer script, not both: do not overwrite
Homebrew-managed binaries with the script.

## Build from source

Building needs Go 1.26.0 or newer; the module selects the Go 1.27.5 toolchain,
which Go downloads automatically when necessary.

```sh
git clone https://github.com/UseTrace-SI/trace-cli.git
cd trace-cli
make build
export PATH="$PWD/bin:$PATH"
trace version
```

`make build` runs `CGO_ENABLED=0 go build -o bin/trace ./cmd/trace`; plain
`go build ./cmd/trace` works as well. A source build reports its version as
`dev` and contains the CLI only. To build the companions too, check out
[trace-brain](https://github.com/UseTrace-SI/trace-brain) and
[trace-graph](https://github.com/UseTrace-SI/trace-graph) next to `trace-cli`
and run `make companions`.

Do not use `go install github.com/UseTrace-SI/trace-cli/cmd/trace@latest`.
`@latest` selects the highest release version tag in the repository, which is an old
standalone `v1.0.0` build and not the current release. Use the installer, or
build from a clone as shown above.

## Nix

The repository contains a flake (`flake.nix`). In a clone, with flakes enabled
(for example with `--extra-experimental-features "nix-command flakes"`):

```sh
nix build
./result/bin/trace version
```

```sh
nix run . -- version   # build and run without keeping a result link
nix develop            # a shell with the development tools
```

- The package builds the CLI from source with nixpkgs' Go 1.27.4 (not yet the
  1.27.5 the module selects) and reports version
  `0.0.1`.
- It installs `trace`, the `trc` alias and bash, fish and zsh completions. It
  does not include the companions `trace-brain` and `trace-graph`.
- The development shell provides Go 1.27.4, gopls, Staticcheck, govulncheck,
  make, Git, Python 3 and ShellCheck.
- Outputs exist for `x86_64-linux`, `aarch64-linux`, `x86_64-darwin` and
  `aarch64-darwin`. Only `x86_64-linux` has been built and run; the other
  three are evaluated only.
- `nix build` creates a `result` link in the checkout, which Git ignores.

Use the flake from a clone. Referring to it remotely (`github:...`) has not
been verified.

## Windows

Windows support is a preview: each release publishes
`trace_0.0.3_windows_amd64.zip` and `trace_0.0.3_windows_arm64.zip`, each with
`trace.exe`, `trace-brain.exe` and `trace-graph.exe`. The PowerShell installer
is hosted:

```powershell
irm https://usetrace.si/install.ps1 | iex
```

It installs `trace.exe`, `trc.exe`, `trace-brain.exe` and `trace-graph.exe`
into `%LOCALAPPDATA%\Programs\Trace\bin` by default, needs no administrator
rights, verifies the archive's SHA-256 checksum and leaves an existing
installation untouched if a step fails. Set `TRACE_VERSION` to pin a release,
or download the script and pass `-Version`:

```powershell
$env:TRACE_VERSION = 'v0.0.3'; irm https://usetrace.si/install.ps1 | iex
Invoke-WebRequest https://usetrace.si/install.ps1 -OutFile install.ps1
.\install.ps1 -Version v0.0.3
```

`-AddToPath` adds the directory to the current user's `PATH`; without it the
installer prints the line to run for the current session. The installer's
source is [`scripts/install.ps1`](../scripts/install.ps1). It is tested on
`windows-latest` with PowerShell 7 and Windows PowerShell 5.1 against a fixture
release. The `install-ps1-live` packaging job, which installs from
`https://usetrace.si`, is started by hand and was skipped for the 0.0.2 run.

A Windows build can still be made from a clone:

```powershell
git clone https://github.com/UseTrace-SI/trace-cli
cd trace-cli
go build -o trace.exe ./cmd/trace
```

The `windows` CI job passed on the 0.0.2 source (`234cb99`): it builds and vets
for Windows, runs the Windows-compatible package tests and a CLI smoke test on
`windows-latest`. The full `go test ./...` suite and live agent capture on
Windows have not been verified. There is no Scoop bucket yet.
[Windows](windows.md) has the requirements, the installer's options and the
known limitations.

Running the Linux build under WSL has not been verified.

## Shell completion

`trace completion bash`, `zsh`, `fish` or `powershell` prints a completion
script for that shell; `trace completion SHELL --help` explains how to load
it. For example, for the current bash session:

```sh
source <(trace completion bash)
```

The Nix package installs the bash, fish and zsh completions itself. There are
no man pages.

## Verify a download

The installer script and the Homebrew formula verify SHA-256 checksums
themselves. To verify independently, download the release's `checksums.txt`
from `https://usetrace.si/downloads/v<version>/` and check your archive
against it:

```sh
curl -fsSLO https://usetrace.si/downloads/v0.0.3/checksums.txt
curl -fsSLO https://usetrace.si/downloads/v0.0.3/trace_0.0.3_linux_amd64.tar.gz
grep 'trace_0.0.3_linux_amd64.tar.gz' checksums.txt | sha256sum --check -
```

On macOS use `shasum -a 256 --check -` for the last step, and replace
`linux_amd64` with your platform (`darwin_arm64`, `darwin_amd64`,
`linux_arm64`, `windows_amd64` or `windows_arm64`; Windows archives are
`.zip`). The hosted download does not include a cosign bundle. GitHub
releases published by this repository's release workflow also contain
`checksums.sigstore.json`; the example below uses `v0.0.1`, a
[cosign](https://docs.sigstore.dev/cosign/system_config/installation/) keyless
signature of `checksums.txt`:

```sh
gh release download v0.0.1 --repo UseTrace-SI/trace-cli \
  --pattern checksums.txt --pattern checksums.sigstore.json \
  --pattern 'trace_0.0.1_linux_amd64.tar.gz'

cosign verify-blob --bundle checksums.sigstore.json \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github.com/UseTrace-SI/trace-cli/\.github/workflows/release\.yml@refs/(tags/v[0-9][^/]*|heads/main)$' \
  checksums.txt

grep 'trace_0.0.1_linux_amd64.tar.gz' checksums.txt | sha256sum --check -
```

The cosign command proves that `checksums.txt` was signed by this repository's
release workflow; the last command that your archive matches it.
[Release setup](release.md) explains the two accepted signing identities.

## Upgrade

- **Installer script:** run it again. It replaces the installed programs in
  place.
- **Homebrew:** `brew update`, then `brew upgrade UseTrace-SI/tap/trace`.
- **Source build:** `git pull`, then `make build`.

`trace update-check`, run in an initialized repository, compares the installed
version with the published one. It contacts `https://usetrace.si/stack.json`
at most once a day and reports only newer versions; `TRACE_NO_UPDATE_CHECK=1`
disables it. Trace never updates itself.

A daemon that is already running keeps using the old program. After an
upgrade, restart it in each active repository:

```sh
trace daemon stop
trace daemon start
```

Re-run `trace setup` (or `trace setup --agent NAME`) after an upgrade when the
[agent's section](agents.md) says newer hooks were added.

## Uninstall

1. In each repository, remove the integration, the MCP entry and the Git
   hooks:

   ```sh
   trace uninstall           # keeps the history in .trace/
   trace uninstall --purge   # also deletes .trace/
   ```

2. Remove user-level agent hooks, if you installed any:

   ```sh
   trace setup --remove               # Claude Code and Codex
   trace setup --agent NAME --remove  # any other agent you set up
   ```

3. If you signed in, run `trace logout` to revoke this computer's login.

4. Remove the programs:

   ```sh
   rm "$HOME/.local/bin/trace" "$HOME/.local/bin/trc" \
      "$HOME/.local/bin/trace-brain" "$HOME/.local/bin/trace-graph"
   ```

   or, with Homebrew, `brew uninstall UseTrace-SI/tap/trace`.

5. Optionally delete `~/.trace` (or your `TRACE_HOME`), which holds the
   per-install redaction key and note signing key, login metadata, generated
   integrations and installed plugins. Deleting the signing key means notes
   you write later carry a new key ID, which repositories must trust again.
