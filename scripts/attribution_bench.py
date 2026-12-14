#!/usr/bin/env python3
"""Attribution benchmark: does `trace blame` keep agent lines attributed
after the Git operations teams use every day?

Each scenario makes a fresh repository, records one agent turn through the
same hook events an agent sends, adds human lines, runs a Git operation and
then scores `trace blame --json` against the known author of every line:

  ai_recall  agent lines still attributed to the agent
  false_ai   human lines attributed to an agent (should be 0)

Lines Trace cannot explain count as missed, never as correct. The script
needs only Python 3, Git and a trace binary; it touches no network and
nothing outside its temporary directory.

  scripts/attribution_bench.py [--trace bin/trace] [--json] [--keep]

Only Trace is measured. The exit status is non-zero when a scenario could
not run, not when a score is low: the scores are for reading.
"""

import argparse
import json
import os
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time

AGENT = "claude-code"
MODEL = "claude-opus-5-5"


class Fail(Exception):
    pass


class Repo:
    def __init__(self, trace, base, name):
        self.trace = trace
        self.dir = os.path.join(base, name)
        self.home = os.path.join(base, name + "-home")
        self.transcript = os.path.join(base, name + ".jsonl")
        self.turns = 0
        os.makedirs(self.dir)
        open(self.transcript, "w").close()
        self.git("init", "-q", "-b", "main")

    def env(self, home=None):
        env = dict(os.environ)
        env.update({"TRACE_HOME": home or self.home, "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1",
                    "GIT_AUTHOR_NAME": "bench", "GIT_AUTHOR_EMAIL": "bench@example.invalid",
                    "GIT_COMMITTER_NAME": "bench", "GIT_COMMITTER_EMAIL": "bench@example.invalid", "GIT_EDITOR": "true"})
        return env

    def git(self, *args, cwd=None):
        out = subprocess.run(["git", "-C", cwd or self.dir, *args], env=self.env(), capture_output=True, text=True)
        if out.returncode != 0:
            raise Fail("git %s: %s" % (" ".join(args), out.stderr.strip()))
        return out.stdout.strip()

    def run(self, *args, input=None, home=None, cwd=None, check=True):
        out = subprocess.run([self.trace, "--repo", cwd or self.dir, *args], env=self.env(home), input=input,
                             capture_output=True, text=True)
        if check and out.returncode != 0:
            raise Fail("trace %s: %s" % (" ".join(args), (out.stderr or out.stdout).strip()))
        return out.stdout

    def write(self, path, lines):
        full = os.path.join(self.dir, path)
        os.makedirs(os.path.dirname(full), exist_ok=True)
        with open(full, "w") as f:
            f.write("".join(line + "\n" for line in lines))

    def read(self, path):
        with open(os.path.join(self.dir, path)) as f:
            return f.read().splitlines()

    def init(self):
        self.run("init")
        self.hook("SessionStart", {"session_id": "bench", "hook_event_name": "SessionStart"})

    def hook(self, event, payload):
        payload.setdefault("transcript_path", self.transcript)
        self.run("hook", AGENT, event, input=json.dumps(payload) + "\n")

    def wait(self, what, ok, limit=10.0):
        end = time.time() + limit
        while time.time() < end:
            if ok():
                return
            time.sleep(0.05)
        raise Fail("timed out waiting for " + what)

    def count(self, query):
        """Read one number from the store, read-only."""
        db = sqlite3.connect("file:%s?mode=ro" % os.path.join(self.dir, ".trace", "trace.db"), uri=True, timeout=5)
        try:
            return db.execute(query).fetchone()[0]
        finally:
            db.close()

    def agent_turn(self, path, lines, prompt):
        """Record one agent turn that writes lines to path."""
        self.turns += 1
        self.hook("UserPromptSubmit", {"session_id": "bench", "hook_event_name": "UserPromptSubmit", "prompt": prompt})
        self.wait("the turn to open", lambda: self.count("SELECT count(*) FROM turns WHERE ended_at IS NULL") > 0)
        self.write(path, lines)
        with open(self.transcript, "a") as f:
            f.write(json.dumps({"type": "assistant", "message": {"model": MODEL, "content": [{"type": "text", "text": "done"}]}}) + "\n")
        self.hook("PostToolUse", {"session_id": "bench", "hook_event_name": "PostToolUse", "tool_name": "Write",
                                  "tool_input": {"file_path": os.path.join(self.dir, path)}})
        self.hook("Stop", {"session_id": "bench", "hook_event_name": "Stop", "last_assistant_message": "done"})
        self.wait("the turn to be recorded", lambda: '"model":"%s"' % MODEL in self.run("--json", "show", str(self.turns), check=False))

    def human_edit(self, path, lines):
        """Write lines as a person would, outside any turn, and wait for the
        daemon's watcher to record the change."""
        query = "SELECT count(*) FROM ops WHERE coalesce(turn_id,'')='' AND path='%s'" % path.replace("'", "''")
        before = self.count(query)
        self.write(path, lines)
        self.wait("the watcher to record " + path, lambda: self.count(query) > before)

    def blame(self, path, *extra, home=None, cwd=None):
        return json.loads(self.run("--json", "blame", path, *extra, home=home, cwd=cwd))["lines"]

    def stop(self, home=None, cwd=None):
        self.run("daemon", "stop", home=home, cwd=cwd, check=False)


def classify(line):
    imported = line.get("imported")
    if imported:
        return imported.get("contributor", "unknown")
    agent = line.get("agent", "")
    if agent == "human":
        return "human"
    if agent in ("", "baseline", "unknown"):
        return "unknown"
    return "ai"


def score(name, lines, truth, note=""):
    if len(lines) != len(truth):
        raise Fail("%s: blame has %d lines, expected %d" % (name, len(lines), len(truth)))
    ai = [i for i, t in enumerate(truth) if t == "ai"]
    human = [i for i, t in enumerate(truth) if t == "human"]
    got = [classify(line) for line in lines]
    return {"scenario": name, "ai_lines": len(ai), "ai_found": sum(got[i] == "ai" for i in ai),
            "human_lines": len(human), "false_ai": sum(got[i] == "ai" for i in human),
            "confidence": sorted({lines[i].get("confidence", "") for i in ai}), "note": note}


AI_LINES = ["def total(items):", "    return sum(i.price for i in items)"]


def base_repo(trace, base, name):
    """main: a committed module; an agent turn adds a function; a person adds
    a comment. Returns the repository, uncommitted."""
    r = Repo(trace, base, name)
    r.write("shop.py", ["# shop"])
    r.git("add", ".")
    r.git("commit", "-q", "-m", "base")
    r.init()
    r.agent_turn("shop.py", ["# shop"] + AI_LINES, "Add a total() helper.")
    r.human_edit("shop.py", ["# shop"] + AI_LINES + ["# reviewed by a person"])
    return r


TRUTH = ["unknown", "ai", "ai", "human"]


def plain_commit(trace, base):
    r = base_repo(trace, base, "plain")
    r.git("commit", "-q", "-am", "total")
    return [score("commit", r.blame("shop.py"), TRUTH)], r


def amend(trace, base):
    r = base_repo(trace, base, "amend")
    r.git("commit", "-q", "-am", "total")
    r.human_edit("shop.py", r.read("shop.py") + ["# amended by a person"])
    r.git("commit", "-q", "--amend", "-am", "total, amended")
    return [score("amend", r.blame("shop.py"), TRUTH + ["human"])], r


def rebase(trace, base):
    r = base_repo(trace, base, "rebase")
    r.git("checkout", "-q", "-b", "feature")
    r.git("commit", "-q", "-am", "total")
    r.git("checkout", "-q", "main")
    r.write("README.md", ["readme"])
    r.git("add", "README.md")
    r.git("commit", "-q", "-m", "main moves")
    r.git("checkout", "-q", "feature")
    r.git("rebase", "-q", "main")
    return [score("rebase", r.blame("shop.py"), TRUTH)], r


def cherry_pick(trace, base):
    r = base_repo(trace, base, "cherry")
    r.git("checkout", "-q", "-b", "feature")
    r.git("commit", "-q", "-am", "total")
    pick = r.git("rev-parse", "HEAD")
    r.git("checkout", "-q", "main")
    r.git("cherry-pick", pick)
    return [score("cherry-pick", r.blame("shop.py"), TRUTH)], r


def rename(trace, base):
    r = base_repo(trace, base, "rename")
    r.git("commit", "-q", "-am", "total")
    r.git("mv", "shop.py", "store.py")
    r.git("commit", "-q", "-m", "rename")
    return [score("git mv", r.blame("store.py"), TRUTH)], r


def formatter(trace, base):
    r = base_repo(trace, base, "format")
    r.git("commit", "-q", "-am", "total")
    # A formatter changes only whitespace: tabs for spaces, trailing blanks.
    r.human_edit("shop.py", [line.replace("    ", "\t") + "  " for line in r.read("shop.py")])
    r.git("commit", "-q", "-am", "format")
    return [score("formatter", r.blame("shop.py"), TRUTH)], r


def edit_above(trace, base):
    """A person adds lines above the agent's in a later commit, so the
    agent's lines move down."""
    r = base_repo(trace, base, "above")
    r.git("commit", "-q", "-am", "total")
    r.human_edit("shop.py", ["# Copyright the shop's authors", "import decimal"] + r.read("shop.py"))
    r.git("commit", "-q", "-am", "header")
    return [score("lines move down", r.blame("shop.py"), ["human", "human"] + TRUTH)], r


def squash(trace, base):
    """A pull request of two commits squash-merged by the hosting service,
    which runs no Trace, read in a teammate's clone that has only the notes:
    before CI carries them onto the squash commit (a control) and after."""
    r = Repo(trace, base, "squash")
    remote = os.path.join(base, "squash-remote.git")
    subprocess.run(["git", "init", "-q", "--bare", "-b", "main", remote], check=True, env=r.env())
    r.write("shop.py", ["# shop"])
    r.git("add", ".")
    r.git("commit", "-q", "-m", "base")
    r.git("remote", "add", "origin", remote)
    r.init()
    r.run("config", "set", "notes", "on")
    with open(os.path.join(r.dir, ".trace-keys"), "w") as f:
        f.write(r.run("keys", "export"))
    r.git("add", ".trace-keys")
    r.git("commit", "-q", "-m", "trust this install")
    r.git("push", "-q", "origin", "main")
    start = r.git("rev-parse", "HEAD")
    r.git("checkout", "-q", "-b", "pr")
    r.agent_turn("shop.py", ["# shop"] + AI_LINES, "Add a total() helper.")
    r.git("commit", "-q", "-am", "agent")
    agent = r.git("rev-parse", "HEAD")
    # Only a commit with agent lines gets a note.
    r.wait("the daemon's note", lambda: r.run("notes", "show", agent, check=False) != "")
    r.human_edit("shop.py", ["# shop"] + AI_LINES + ["# reviewed by a person"])
    r.git("commit", "-q", "-am", "review")
    head = r.git("rev-parse", "HEAD")
    r.git("push", "-q", "origin", "pr")
    r.run("notes", "push")

    server = os.path.join(base, "squash-server")
    subprocess.run(["git", "clone", "-q", "-b", "main", remote, server], check=True, env=r.env(), capture_output=True)
    r.git("fetch", "-q", "origin", "pr", cwd=server)
    r.git("merge", "-q", "--squash", "origin/pr", cwd=server)
    r.git("commit", "-q", "-m", "Total (#1)", cwd=server)
    r.git("push", "-q", "origin", "main", cwd=server)

    clone = os.path.join(base, "squash-clone")
    subprocess.run(["git", "clone", "-q", remote, clone], check=True, env=r.env(), capture_output=True)
    home = os.path.join(base, "squash-clone-home")
    r.run("notes", "fetch", home=home, cwd=clone)
    lost = score("squash merge (clone, not carried)", r.blame("shop.py", home=home, cwd=clone), TRUTH,
                 "control: the notes describe the pull request's commits, not the squash commit")

    # What the notes-carry CI action does after the merge.
    r.git("fetch", "-q", "origin", "main")
    r.run("notes", "carry", "--from", start + ".." + head, "--to", "origin/main")
    r.run("notes", "push")
    r.run("notes", "fetch", home=home, cwd=clone)
    team = score("squash merge (clone, notes carried)", r.blame("shop.py", home=home, cwd=clone), TRUTH,
                 "only the carried, signed note; notes never raise confidence")
    return [lost, team], r


def local_squash(trace, base):
    r = base_repo(trace, base, "local-squash")
    r.git("checkout", "-q", "-b", "pr")
    r.git("commit", "-q", "-am", "total")
    r.git("checkout", "-q", "main")
    r.git("merge", "-q", "--squash", "pr")
    r.git("commit", "-q", "-m", "squash")
    return [score("squash merge (local)", r.blame("shop.py"), TRUTH)], r


SCENARIOS = [plain_commit, amend, rebase, cherry_pick, rename, formatter, edit_above, local_squash, squash]


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--trace", default=shutil.which("trace") or "bin/trace")
    parser.add_argument("--json", action="store_true", help="print the results as JSON")
    parser.add_argument("--keep", action="store_true", help="keep the scenario repositories")
    args = parser.parse_args()
    trace = os.path.abspath(args.trace)
    if not os.access(trace, os.X_OK):
        sys.exit("no trace binary at %s (build it with: go build -o bin/trace ./cmd/trace)" % trace)
    version = subprocess.run([trace, "version"], capture_output=True, text=True).stdout.strip()
    base = tempfile.mkdtemp(prefix="trace-bench-")
    results, failed = [], False
    try:
        for scenario in SCENARIOS:
            repo = None
            try:
                rows, repo = scenario(trace, base)
                results.extend(rows)
            except Fail as e:
                failed = True
                results.append({"scenario": scenario.__name__, "error": str(e)})
            finally:
                if repo is not None:
                    repo.stop()
    finally:
        subprocess.run([trace, "--repo", os.path.join(base, "squash-clone"), "daemon", "stop"],
                       env=dict(os.environ, TRACE_HOME=os.path.join(base, "squash-clone-home")), capture_output=True)
        if args.keep:
            print("kept " + base, file=sys.stderr)
        else:
            shutil.rmtree(base, ignore_errors=True)
    if args.json:
        json.dump({"trace": version, "results": results}, sys.stdout, indent=2)
        print()
    else:
        print("Trace attribution benchmark (%s)\n" % version)
        print("| Scenario | AI lines found | Human lines marked AI | Confidence | Note |")
        print("| --- | --- | --- | --- | --- |")
        for r in results:
            if "error" in r:
                print("| %s | error: %s | | | |" % (r["scenario"], r["error"]))
                continue
            print("| %s | %d of %d | %d of %d | %s | %s |" % (r["scenario"], r["ai_found"], r["ai_lines"], r["false_ai"],
                                                             r["human_lines"], ", ".join(r["confidence"]), r["note"]))
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
