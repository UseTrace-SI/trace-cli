#!/bin/sh
# Retain the original entry point for callers and tests. Ignore Python
# modules in the target checkout and the runner's user site directory.
set -eu
exec python3 -IB "$(dirname "$0")/carry.py"
