#!/bin/sh
# Run competitor_bench.py against Git AI and agentdiff, each inside its own
# bubblewrap sandbox: the real home and /tmp are replaced by throwaway
# directories, there is no network, and every process the tool starts dies
# with the sandbox.
#
# Why a sandbox: Git AI's daemon finds the home directory from the user
# account, not $HOME, and restarts itself when stopped. Outside a mount
# namespace it reads the user's agent transcripts (~/.claude*, ~/.codex) and
# writes ~/.git-ai. With network it sends telemetry (Sentry, PostHog).
#
# Downloads (the only network use, all outside the sandbox and verified):
#   Git AI v1.7.7 release binary and installer, against the release's SHA256SUMS
#   agentdiff 0.1.30 crate from crates.io, against the crates.io index checksum
#   agentdiff's crate dependencies (cargo fetch --locked, checked by Cargo.lock)
# agentdiff is built inside the sandbox with the stable Rust toolchain; it
# does not compile with Rust 1.88 despite declaring rust-version 1.85.
#
# Needs: bwrap, git, python3, curl, gh (for the Git AI release), cargo/rustup.
#   scripts/competitors/run.sh WORKDIR
set -eu
work=${1:?usage: scripts/competitors/run.sh WORKDIR}
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$work" && work=$(cd "$work" && pwd)
case "$work" in "$HOME"|"$HOME"/*) echo "WORKDIR must be outside \$HOME: the sandbox hides it" >&2; exit 2;; esac

sandbox() { # sandbox HOME_DIR [extra bwrap args...] -- command...
	home=$1; shift
	extra=""
	while [ "$1" != "--" ]; do extra="$extra $1"; shift; done
	shift
	mkdir -p "$work/tmp"
	# shellcheck disable=SC2086
	bwrap --dev-bind / / --bind "$work/tmp" /tmp --bind "$work" "$work" --bind "$home" "$HOME" $extra \
		--unshare-net --unshare-pid --die-with-parent --setenv HOME "$HOME" "$@"
}

# Git AI
ga=$work/git-ai
mkdir -p "$ga/dl" "$ga/home"
(cd "$ga/dl" && gh release download v1.7.7 --repo git-ai-project/git-ai \
	-p git-ai-linux-x64 -p SHA256SUMS -p install.sh --clobber && sha256sum -c --ignore-missing SHA256SUMS)
sandbox "$ga/home" -- env GIT_AI_LOCAL_BINARY="$ga/dl/git-ai-linux-x64" bash "$ga/dl/install.sh" >/dev/null

# agentdiff
ad=$work/agentdiff
mkdir -p "$ad/dl" "$ad/home/.cargo/bin" "$ad/cargo-home"
crate=$ad/dl/agentdiff-0.1.30.crate
curl -fsSL https://static.crates.io/crates/agentdiff/agentdiff-0.1.30.crate -o "$crate"
want=$(curl -fsSL https://index.crates.io/ag/en/agentdiff | python3 -I -c \
	'import json,sys; print([json.loads(l)["cksum"] for l in sys.stdin if json.loads(l)["vers"]=="0.1.30"][0])')
echo "$want  $crate" | sha256sum -c -
rm -rf "$ad/src" && mkdir "$ad/src" && tar -xzf "$crate" -C "$ad/src"
(cd "$ad/src/agentdiff-0.1.30" && CARGO_HOME=$ad/cargo-home cargo fetch --locked)
(cd "$ad/src/agentdiff-0.1.30" && sandbox "$ad/home" --ro-bind "$HOME/.rustup" "$HOME/.rustup" \
	--ro-bind "$HOME/.cargo/bin" "$HOME/.cargo/bin" --setenv CARGO_HOME "$ad/cargo-home" \
	--setenv RUSTUP_HOME "$HOME/.rustup" -- "$HOME/.cargo/bin/cargo" +stable build --release --offline --locked)
cp "$ad/src/agentdiff-0.1.30/target/release/agentdiff" "$ad/home/.cargo/bin/"
# shellcheck disable=SC2016 # $HOME expands inside the sandbox
sandbox "$ad/home" -- sh -c 'PATH=$HOME/.cargo/bin:$PATH agentdiff configure --agents claude-code --no-mcp' >/dev/null

# The benchmark
cp "$here/competitor_bench.py" "$work/"
sandbox "$ga/home" -- sh -c "PATH=\$HOME/.git-ai/bin:\$PATH TMPDIR=$work python3 -I $work/competitor_bench.py --tool git-ai"
echo
sandbox "$ad/home" -- sh -c "PATH=\$HOME/.cargo/bin:\$PATH TMPDIR=$work python3 -I $work/competitor_bench.py --tool agentdiff"
