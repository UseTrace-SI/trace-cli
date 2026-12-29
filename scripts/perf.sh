#!/usr/bin/env bash
set -euo pipefail

project_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$project_root"

results=$(go test ./internal/engine ./internal/cli -run '^$' \
  -bench 'Benchmark(Keyframe100ChangedFilesIn10000FileRepo|Rewind1000Files|Log5000Steps|Why5000UnrelatedChanges)$' \
  -benchtime=1x -count=3)
printf '%s\n' "$results"

# Report every timing miss in one run. Incorrect output or missing
# measurements still stop the run immediately.
bench_failed=0
check_benchmark() {
  local name=$1 limit_ns=$2 measured samples
  samples=$(awk -v name="$name" '$1 ~ ("^Benchmark" name "-[0-9]+$") {
    for (i=2; i<NF; i++) if ($(i+1)=="ns/op") { print $i; break }
  }' <<< "$results")
  if [[ $(wc -l <<< "$samples") -ne 3 ]]; then
    echo "expected three benchmark samples for $name" >&2
    exit 1
  fi
  measured=$(sort -n <<< "$samples" | sed -n '2p')
  if awk -v measured="$measured" -v limit="$limit_ns" 'BEGIN { exit !(measured > limit) }'; then
    echo "$name exceeded ${limit_ns} ns/op: $measured" >&2
    bench_failed=1
  fi
}

# Limits allow 20% above the phase 11 targets in IMPLEMENTATION_PLAN.md.
check_benchmark Keyframe100ChangedFilesIn10000FileRepo 240000000
check_benchmark Rewind1000Files 1200000000
check_benchmark Log5000Steps 120000000
check_benchmark Why5000UnrelatedChanges 120000000

# Match the stripped binaries shipped by GoReleaser.
go build -ldflags='-s -w' -o bin/trace ./cmd/trace
perf_repo=$(mktemp -d)
export TRACE_HOME="$perf_repo/trace-user"
# shellcheck disable=SC2329 # invoked via trap cleanup EXIT
cleanup() {
  if [[ -f "$perf_repo/.trace/daemon.pid" ]]; then
    ./bin/trace --repo "$perf_repo" daemon stop >/dev/null 2>&1 || true
  fi
  rm -rf "$perf_repo"
}
trap cleanup EXIT
git -C "$perf_repo" init -q
./bin/trace --repo "$perf_repo" init --agent claude-code >/dev/null
pid=$(cat "$perf_repo/.trace/daemon.pid")
if rss_output=$(ps -o rss= -p "$pid" 2>/dev/null); then
  rss_kb=$(awk '{print $1}' <<< "$rss_output")
  if [[ -z "$rss_kb" || "$rss_kb" -gt 98304 ]]; then
    echo "daemon idle RSS exceeds 96 MiB: ${rss_kb:-unavailable} KiB" >&2
    exit 1
  fi
  echo "daemon idle RSS: $rss_kb KiB"
else
  if [[ ${TRACE_PERF_ALLOW_NO_PS:-0} != 1 ]]; then
    echo "daemon RSS check could not run" >&2
    exit 1
  fi
  echo "daemon RSS check unavailable on this host" >&2
fi

# A session start with the session brief on, at its largest, stays inside the
# same hook budget: the hook only reads .trace/brief.md.
python3 -u - "$perf_repo" <<'PY'
import os
import json
import subprocess
import sys
import time

root = sys.argv[1]
failures = []

# New repos enable the brief by default. Wait for the daemon's atomic
# startup write before installing the fixture. A config set would itself
# write the file, masking whether the startup refresh had finished.
brief_path = os.path.join(root, ".trace", "brief.md")
deadline = time.monotonic() + 30
while not os.path.isfile(brief_path):
    if time.monotonic() >= deadline:
        raise SystemExit("daemon did not produce its startup brief")
    time.sleep(0.05)

# Exercise the largest accepted brief. internal/brief.Read deliberately
# skips files over MaxBytes, even if the excess is only one byte.
max_brief_bytes = 6 * 1024
line = b"brief line of recorded history " * 3 + b"\n"
brief = (line * (1 + max_brief_bytes // len(line)))[:max_brief_bytes - 1] + b"\n"
with open(brief_path, "wb") as fixture:
    fixture.write(brief)
brief_text = brief.decode("ascii")

def child_cpu():
    times = os.times()
    return times.children_user + times.children_system

def report(label, samples, start_cpu, count):
    # Child CPU is diagnostic only. Elapsed time includes process startup,
    # scheduling and I/O and remains the gate the agent experiences.
    mean_cpu_ms = (child_cpu() - start_cpu) * 1000 / count
    p95 = sorted(samples)[1]
    print(f"{label} p95 samples: {', '.join(f'{sample:.2f}' for sample in samples)} ms")
    print(f"{label} p95 (median of 3 runs): {p95:.2f} ms (target <20 ms), mean child CPU {mean_cpu_ms:.2f} ms")
    if p95 >= 20:
        if os.environ.get("TRACE_PERF_HOOK_ADVISORY") == "1":
            print(f"{label} timing is advisory on this host", file=sys.stderr)
        else:
            failures.append(label)

payload = '{"conversationId":"perf-turn","invocationNum":0}\n'
samples = []
start_cpu = child_cpu()
for _ in range(3):
    durations = []
    for _ in range(200):
        start = time.perf_counter()
        result = subprocess.run(
            ["./bin/trace", "--repo", root, "hook", "agy", "PreInvocation"],
            input=payload, text=True, capture_output=True,
        )
        if result.returncode != 0 or result.stdout.strip() != "{}":
            raise SystemExit("hook process failed or changed agent output")
        durations.append((time.perf_counter() - start) * 1000)
    samples.append(sorted(durations)[189])
report("full hook process", samples, start_cpu, 600)

# Exercise the payload-based global routing and multi-event batch paths too.
cases = [
    ("cursor global read", "cursor-global", "beforeReadFile",
     {"workspace_roots": [root], "conversation_id": "perf-global",
      "hook_event_name": "beforeReadFile", "file_path": os.path.join(root, "file.txt")},
     '{"permission":"allow"}'),
    ("agy session start with the brief", "agy", "SessionStart",
     {"cwd": root, "conversationId": "perf-agy", "hookEventName": "SessionStart"},
     json.dumps({"injectSteps": [{"systemMessage": {"systemMessage": brief_text}}]}, separators=(",", ":"))),
    ("claude session start with the brief", "claude-code", "SessionStart",
     {"cwd": root, "session_id": "perf-brief", "hook_event_name": "SessionStart", "source": "startup"},
     json.dumps({"hookSpecificOutput": {"additionalContext": brief_text,
                                        "hookEventName": "SessionStart"}}, separators=(",", ":"))),
]
for label, agent, hook_event, body, expected in cases:
    samples = []
    start_cpu = child_cpu()
    for _ in range(3):
        durations = []
        for _ in range(100):
            start = time.perf_counter()
            result = subprocess.run(
                ["./bin/trace", "--repo", root, "hook", agent, hook_event],
                input=json.dumps(body), text=True, capture_output=True,
            )
            if result.returncode != 0 or result.stdout.strip() != expected:
                raise SystemExit(f"{label} hook failed or changed agent output")
            durations.append((time.perf_counter() - start) * 1000)
        samples.append(sorted(durations)[94])
    report(f"{label} hook", samples, start_cpu, 300)
with open(brief_path, "rb") as fixture:
    if fixture.read() != brief:
        raise SystemExit("session brief changed during the hook checks")
if failures:
    raise SystemExit("20 ms p95 limit missed: " + ", ".join(failures))
PY
exit "$bench_failed"
