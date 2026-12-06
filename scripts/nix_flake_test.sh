#!/bin/sh
# Checks flake.nix in the Nix container image, so that only Docker is needed:
# evaluates every output for all four systems, builds the package for this
# machine and runs the result. Used by .github/workflows/packaging.yml.
#
# TRACE_NIX_IMAGE selects another image.
set -eu
project=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
command -v docker >/dev/null 2>&1 || { echo 'install Docker to run the flake check' >&2; exit 1; }
image=${TRACE_NIX_IMAGE:-nixos/nix:2.36.0}
# A clone is read through Git, so the build sees exactly the committed files
# and stamps the commit. A linked worktree keeps its Git directory elsewhere
# and is read as a plain directory instead.
if [ -d "$project/.git" ]; then mode=git; else mode=path; fi
exec docker run --rm -e TRACE_FLAKE_MODE="$mode" -v "$project:/src:ro" "$image" sh -euc '
  export NIX_CONFIG="extra-experimental-features = nix-command flakes"
  if [ "$TRACE_FLAKE_MODE" = git ]; then
    # The checkout belongs to another user than the one in the container.
    git config --global --add safe.directory /src
    flake="git+file:///src"
    expected="trace $(nix eval --raw "$flake#default.version") ($(git -C /src rev-parse HEAD)"
  else
    flake="path:/src"
    expected="trace $(nix eval --raw "$flake#default.version") ("
  fi
  nix flake check --no-build --all-systems "$flake"
  nix build --print-build-logs --out-link /tmp/trace "$flake"
  reported=$(/tmp/trace/bin/trace version)
  printf "%s\n" "$reported"
  case "$reported" in
    "$expected"*) ;;
    *) echo "expected the version to start with: $expected" >&2; exit 1 ;;
  esac
  [ "$(/tmp/trace/bin/trc version)" = "$reported" ] || { echo "trc does not run trace" >&2; exit 1; }
'
