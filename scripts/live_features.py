#!/usr/bin/env python3
"""Check Trace's per-turn model, intent, commit notes and session brief with
a real Claude Code, in a disposable repository.

  scripts/live_features.py --trace bin/trace --receipt FILE

Two headless sessions run with Claude Code's own permission model
(acceptEdits, a 1 USD budget each), using its existing authentication; no
credential is copied and no user-level setting is changed. The first edits
one file; the second, a new session, is asked to name that file from its
session context alone, which only the session brief can supply. A third
session, with the brief turned off, is the control: it must not know. The receipt
records versions and pass or fail per check, never prompts or responses.
"""
import argparse
import hashlib
import json
import os
import pathlib
import shutil
import sqlite3
import subprocess
import tempfile
import time

parser = argparse.ArgumentParser()
parser.add_argument("--trace", required=True)
parser.add_argument("--receipt", required=True)
parser.add_argument("--timeout", type=int, default=240, help="seconds each session may run")
args = parser.parse_args()
binary = pathlib.Path(args.trace).resolve()
version = subprocess.check_output(["claude", "--version"], text=True, stderr=subprocess.DEVNULL).strip()
receipt = {"agent": "claude-code", "agent_version": version, "status": "unverified", "checks": {},
           "trace_binary_sha256": hashlib.sha256(binary.read_bytes()).hexdigest(), "started_at": int(time.time() * 1000)}
checks = receipt["checks"]
FILE = "greeting.txt"


def wait(ok, limit=20.0):
    end = time.time() + limit
    while time.time() < end:
        if ok():
            return True
        time.sleep(0.2)
    return False


with tempfile.TemporaryDirectory(prefix="trace-live-features-") as directory:
    root = pathlib.Path(directory) / "repo"
    root.mkdir()
    tools = pathlib.Path(directory) / "bin"
    tools.mkdir()
    shutil.copy2(binary, tools / "trace")
    env = dict(os.environ, PATH=str(tools) + os.pathsep + os.environ["PATH"], TRACE_COMPANIONS="0",
               TRACE_HOME=str(pathlib.Path(directory) / "trace-user"),
               GIT_AUTHOR_NAME="trace-live", GIT_AUTHOR_EMAIL="live@example.invalid",
               GIT_COMMITTER_NAME="trace-live", GIT_COMMITTER_EMAIL="live@example.invalid")
    env.pop("VAULTLY_HUMAN_MODE", None)

    def git(*a):
        return subprocess.run(["git", "-C", str(root), *a], env=env, check=True, capture_output=True, text=True).stdout.strip()

    def trace(*a, check=True):
        return subprocess.run([str(tools / "trace"), "--repo", str(root), *a], env=env, check=check,
                              capture_output=True, text=True).stdout

    def db(query):
        try:
            with sqlite3.connect(root / ".trace/trace.db") as c:
                return c.execute(query).fetchone()
        except sqlite3.Error:
            return None

    def claude(prompt):
        out = subprocess.run(["claude", "-p", "--permission-mode", "acceptEdits", "--max-budget-usd", "1",
                              "--settings", str(root / ".claude/settings.local.json"), "--output-format", "json", prompt],
                             cwd=root, env=env, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=args.timeout)
        try:
            return out.returncode, json.loads(out.stdout).get("result", "")
        except json.JSONDecodeError:
            return out.returncode, ""

    git("init", "-q", "-b", "main")
    (root / "README.md").write_text("fixture\n")
    git("add", "README.md")
    git("commit", "-q", "-m", "base")
    trace("init", "--agent", "claude-code")
    trace("config", "set", "notes", "on")
    trace("config", "set", "session-brief", "on")
    try:
        code, _ = claude("This is an isolated Trace test fixture. Create %s containing exactly the line "
                         "\"hello from the live check\" followed by a newline. Do not run shell commands, "
                         "access the network or change any other file. Then reply done." % FILE)
        checks["first_session_exited"] = code == 0
        checks["file_written"] = (root / FILE).is_file() and (root / FILE).read_text() == "hello from the live check\n"
        checks["turn_recorded"] = wait(lambda: (db("SELECT count(*) FROM turns WHERE ended_at IS NOT NULL") or [0])[0] > 0)
        model = (db("SELECT coalesce(model,'') FROM turns WHERE ended_at IS NOT NULL ORDER BY seq LIMIT 1") or [""])[0]
        checks["model_recorded"] = model.startswith("claude-")
        rows = json.loads(trace("--json", "log")) or []
        checks["intent_shown"] = any("isolated Trace test fixture" in (r.get("intent") or "") for r in rows)

        git("add", FILE)
        git("commit", "-q", "-m", "greeting")
        checks["note_written"] = wait(lambda: trace("notes", "show", "HEAD", check=False).strip() != "")
        note = trace("notes", "show", "HEAD", check=False)
        checks["note_names_agent_and_model"] = "claude-code" in note and model != "" and model in note
        checks["note_has_no_prompt_text"] = "isolated Trace test fixture" not in note
        why = json.loads(trace("--json", "why", FILE + ":1"))
        checks["why_attributes_line"] = any(r.get("agent") == "claude-code" and r.get("model") == model for r in why)

        brief = root / ".trace/brief.md"
        checks["brief_written"] = wait(lambda: brief.is_file() and FILE in brief.read_text())
        question = ("Do not use any tool or read any file. From your session context alone: which file "
                    "did the previous agent turn in this repository change, according to the Trace session "
                    "brief? Reply with only the file name, or the single word none.")
        code, answer = claude(question)
        checks["second_session_exited"] = code == 0
        checks["brief_reached_new_session"] = FILE in answer
        # Control: with the brief off, the same question must go unanswered,
        # or the answer above did not come from the brief.
        trace("config", "set", "session-brief", "off")
        code, answer = claude(question)
        checks["control_session_exited"] = code == 0
        checks["control_without_brief_cannot_answer"] = FILE not in answer
        receipt["status"] = "passed" if all(checks.values()) else "failed"
    except subprocess.TimeoutExpired:
        receipt["status"], receipt["reason"] = "blocked", "agent_timeout_or_authentication_unavailable"
    finally:
        trace("daemon", "stop", check=False)

receipt["finished_at"] = int(time.time() * 1000)
path = pathlib.Path(args.receipt)
path.parent.mkdir(parents=True, exist_ok=True)
fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w") as f:
    json.dump(receipt, f, indent=2)
    f.write("\n")
print(json.dumps(receipt))
raise SystemExit(0 if receipt["status"] == "passed" else 1)
