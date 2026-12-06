#!/bin/sh
# Runs scripts/install_ps1_test.ps1 with the local pwsh, or in the PowerShell
# container image when pwsh is not installed. Arguments are passed on:
#
#   scripts/install_ps1_test.sh                          fixture release tests
#   scripts/install_ps1_test.sh -Lint -InstallAnalyzer   PSScriptAnalyzer
#   scripts/install_ps1_test.sh -Live                    real transport, usetrace.si
#
# TRACE_PWSH_IMAGE selects another image, for example to test another
# PowerShell version.
set -eu
project=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
if command -v pwsh >/dev/null 2>&1; then
  exec pwsh -NoLogo -NoProfile -NonInteractive -File "$project/scripts/install_ps1_test.ps1" "$@"
fi
command -v docker >/dev/null 2>&1 || { echo 'install PowerShell (pwsh) or Docker to run the install.ps1 tests' >&2; exit 1; }
image=${TRACE_PWSH_IMAGE:-mcr.microsoft.com/powershell:7.5-ubuntu-24.04}
exec docker run --rm -v "$project:/src:ro" "$image" \
  pwsh -NoLogo -NoProfile -NonInteractive -File /src/scripts/install_ps1_test.ps1 "$@"
