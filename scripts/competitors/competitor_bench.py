#!/usr/bin/env python3
"""Competitors on the scenarios of Trace's attribution benchmark.

scripts/attribution_bench.py measures Trace. This script runs the
same scenarios (same files, agent lines, human lines and Git operations)
against another tool, driven the way that tool's own setup drives it:

  git-ai     Git AI (git-ai-project/git-ai). The agent's edit reaches the
             hooks Git AI installs for Claude Code (`git-ai checkpoint claude
             --hook-input stdin` on PreToolUse and PostToolUse,
             src/mdm/agents/claude_code.rs). Commits reach its daemon through
             the trace2 target its installer writes to the global Git config.
             Lines are read with `git-ai blame --json` (AI ranges only,
             src/commands/blame.rs). A server-side squash is followed by
             `git-ai ci local merge` in a CI clone (src/commands/ci_handlers.rs).
  agentdiff  agentdiff (codeprakhar25/agentdiff). The edit reaches the
             PostToolUse command `agentdiff configure` writes to the Claude
             Code settings; `agentdiff init` installs its Git hooks. Lines are
             read from `agentdiff blame` (one line per file line, "human" or
             the agent, src/commands/blame.rs). Its team flow (`agentdiff
             push`, `consolidate`) uses the GitHub API (src/commands/push.rs),
             so the clone and CI rows are not run.

Every tool gets the payload Claude Code sends for a Write: session_id,
transcript_path, cwd, hook_event_name, tool_name, tool_use_id and
tool_input {file_path, content}. A line the tool does not report as AI counts
as not AI.

Run it only inside a sandbox with the tool installed in the sandbox's home
and no network: see run.sh next to this file.

  competitor_bench.py --tool git-ai|agentdiff [--json]
"""

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile

MODEL = "claude-opus-5-5"
AI_LINES = ["def total(items):", "    return sum(i.price for i in items)"]
TRUTH = ["unknown", "ai", "ai", "human"]


class Fail(Exception):
    pass


class Skip(Exception):
    pass


def env(plain=False):
    e = dict(os.environ)
    e.update({"GIT_AUTHOR_NAME": "bench", "GIT_AUTHOR_EMAIL": "bench@example.invalid",
              "GIT_COMMITTER_NAME": "bench", "GIT_COMMITTER_EMAIL": "bench@example.invalid",
              "GIT_EDITOR": "true", "GIT_CONFIG_NOSYSTEM": "1", "NO_COLOR": "1"})
    if plain:
        # A hosting service's merge: none of the tool's config or hooks.
        e["GIT_CONFIG_GLOBAL"] = os.devnull
    return e


def sh(args, cwd, plain=False, input=None, check=True):
    out = subprocess.run(args, cwd=cwd, env=env(plain), input=input, capture_output=True, text=True)
    if check and out.returncode != 0:
        raise Fail("%s: %s" % (" ".join(args), (out.stderr or out.stdout).strip()[-400:]))
    return out.stdout


class GitAI:
    name = "Git AI"
    exe = shutil.which("git-ai") or os.path.expanduser("~/.git-ai/bin/git-ai")

    def version(self):
        return sh([self.exe, "--version"], os.getcwd()).strip()

    def init(self, repo):
        pass

    def hook(self, repo, event, path, content):
        payload = repo.payload(event, path, content)
        sh([self.exe, "checkpoint", "claude", "--hook-input", "stdin"], repo.dir, input=json.dumps(payload))

    def agent_write(self, repo, path, lines):
        content = "".join(line + "\n" for line in lines)
        self.hook(repo, "PreToolUse", path, content)
        repo.write(path, lines)
        self.hook(repo, "PostToolUse", path, content)

    def settle(self, cwd):
        sh([self.exe, "await", "--timeout", "30"], cwd)

    def ai_lines(self, cwd, path):
        self.settle(cwd)
        out = json.loads(sh([self.exe, "blame", "--json", path], cwd))
        ai = set()
        for key in out.get("lines", {}):
            a, _, b = key.partition("-")
            ai.update(range(int(a), int(b or a) + 1))
        return ai

    def squash(self, base):
        return squash_git_ai(self, base)


class AgentDiff:
    name = "agentdiff"
    exe = shutil.which("agentdiff") or os.path.expanduser("~/.cargo/bin/agentdiff")

    def version(self):
        return sh([self.exe, "--version"], os.getcwd()).strip()

    def hook_command(self):
        """The PostToolUse command `agentdiff configure` wrote for Claude Code."""
        with open(os.path.expanduser("~/.claude/settings.json")) as f:
            settings = json.load(f)
        for block in settings.get("hooks", {}).get("PostToolUse", []):
            for hook in block.get("hooks", []):
                if "agentdiff" in hook.get("command", "") or "capture-claude" in hook.get("command", ""):
                    return hook["command"]
        raise Fail("no agentdiff PostToolUse hook in ~/.claude/settings.json")

    def init(self, repo):
        sh([self.exe, "init"], repo.dir)

    def agent_write(self, repo, path, lines):
        content = "".join(line + "\n" for line in lines)
        repo.write(path, lines)
        payload = repo.payload("PostToolUse", path, content)
        sh(["sh", "-c", self.hook_command()], repo.dir, input=json.dumps(payload))

    def settle(self, cwd):
        pass

    def ai_lines(self, cwd, path):
        ai = set()
        for line in sh([self.exe, "blame", path], cwd).splitlines():
            m = re.match(r"^\s+(\d+) (\S+)", line)
            if m and m.group(2) != "human":
                ai.add(int(m.group(1)))
        return ai

    def squash(self, base):
        raise Skip("agentdiff push and consolidate use the GitHub API (src/commands/push.rs); no local remote")


class Repo:
    def __init__(self, tool, base, name):
        self.tool = tool
        self.dir = os.path.join(base, name)
        self.transcript = os.path.join(base, name + ".jsonl")
        self.tools = 0
        os.makedirs(self.dir)
        with open(self.transcript, "w") as f:
            f.write(json.dumps({"type": "assistant", "message": {"model": MODEL, "content": []}}) + "\n")
        self.git("init", "-q", "-b", "main")

    def payload(self, event, path, content):
        return {"session_id": "bench", "transcript_path": self.transcript, "cwd": self.dir,
                "hook_event_name": event, "tool_name": "Write", "tool_use_id": "tu-%d" % self.tools,
                "tool_input": {"file_path": os.path.join(self.dir, path), "content": content}}

    def git(self, *args, cwd=None, plain=False):
        return sh(["git", *args], cwd or self.dir, plain=plain).strip()

    def write(self, path, lines):
        with open(os.path.join(self.dir, path), "w") as f:
            f.write("".join(line + "\n" for line in lines))

    def read(self, path):
        with open(os.path.join(self.dir, path)) as f:
            return f.read().splitlines()

    def agent_turn(self, path, lines):
        self.tools += 1
        self.tool.agent_write(self, path, lines)

    def settle(self):
        self.tool.settle(self.dir)

    def blame(self, path, cwd=None):
        cwd = cwd or self.dir
        ai = self.tool.ai_lines(cwd, path)
        with open(os.path.join(cwd, path)) as f:
            n = len(f.read().splitlines())
        return ["ai" if i + 1 in ai else "not ai" for i in range(n)]


def score(name, got, truth, note=""):
    if len(got) != len(truth):
        raise Fail("%s: file has %d lines, expected %d" % (name, len(got), len(truth)))
    ai = [i for i, t in enumerate(truth) if t == "ai"]
    human = [i for i, t in enumerate(truth) if t == "human"]
    return {"scenario": name, "ai_lines": len(ai), "ai_found": sum(got[i] == "ai" for i in ai),
            "human_lines": len(human), "false_ai": sum(got[i] == "ai" for i in human), "note": note}


def base_repo(tool, base, name):
    r = Repo(tool, base, name)
    r.write("shop.py", ["# shop"])
    r.git("add", ".")
    r.git("commit", "-q", "-m", "base")
    tool.init(r)
    r.agent_turn("shop.py", ["# shop"] + AI_LINES)
    r.write("shop.py", ["# shop"] + AI_LINES + ["# reviewed by a person"])
    return r


def plain_commit(tool, base):
    r = base_repo(tool, base, "plain")
    r.git("commit", "-q", "-am", "total")
    return [score("commit", r.blame("shop.py"), TRUTH)]


def amend(tool, base):
    r = base_repo(tool, base, "amend")
    r.git("commit", "-q", "-am", "total")
    r.settle()
    r.write("shop.py", r.read("shop.py") + ["# amended by a person"])
    r.git("commit", "-q", "--amend", "-am", "total, amended")
    return [score("amend", r.blame("shop.py"), TRUTH + ["human"])]


def rebase(tool, base):
    r = base_repo(tool, base, "rebase")
    r.git("checkout", "-q", "-b", "feature")
    r.git("commit", "-q", "-am", "total")
    r.git("checkout", "-q", "main")
    with open(os.path.join(r.dir, "README.md"), "w") as f:
        f.write("readme\n")
    r.git("add", "README.md")
    r.git("commit", "-q", "-m", "main moves")
    r.git("checkout", "-q", "feature")
    r.settle()
    r.git("rebase", "-q", "main")
    return [score("rebase", r.blame("shop.py"), TRUTH)]


def cherry_pick(tool, base):
    r = base_repo(tool, base, "cherry")
    r.git("checkout", "-q", "-b", "feature")
    r.git("commit", "-q", "-am", "total")
    pick = r.git("rev-parse", "HEAD")
    r.git("checkout", "-q", "main")
    r.settle()
    r.git("cherry-pick", pick)
    return [score("cherry-pick", r.blame("shop.py"), TRUTH)]


def rename(tool, base):
    r = base_repo(tool, base, "rename")
    r.git("commit", "-q", "-am", "total")
    r.settle()
    r.git("mv", "shop.py", "store.py")
    r.git("commit", "-q", "-m", "rename")
    return [score("git mv", r.blame("store.py"), TRUTH)]


def formatter(tool, base):
    r = base_repo(tool, base, "format")
    r.git("commit", "-q", "-am", "total")
    r.settle()
    # A formatter changes only whitespace: tabs for spaces, trailing blanks.
    r.write("shop.py", [line.replace("    ", "\t") + "  " for line in r.read("shop.py")])
    r.git("commit", "-q", "-am", "format")
    return [score("formatter", r.blame("shop.py"), TRUTH)]


def edit_above(tool, base):
    r = base_repo(tool, base, "above")
    r.git("commit", "-q", "-am", "total")
    r.settle()
    # A person adds a header above everything; the agent's lines move down.
    r.write("shop.py", ["# Copyright the shop's authors", "import decimal"] + r.read("shop.py"))
    r.git("commit", "-q", "-am", "header")
    return [score("lines move down", r.blame("shop.py"), ["human", "human"] + TRUTH)]


def local_squash(tool, base):
    r = base_repo(tool, base, "local-squash")
    r.git("checkout", "-q", "-b", "pr")
    r.git("commit", "-q", "-am", "total")
    r.git("checkout", "-q", "main")
    r.settle()
    r.git("merge", "-q", "--squash", "pr")
    r.git("commit", "-q", "-m", "squash")
    return [score("squash merge (local)", r.blame("shop.py"), TRUTH)]


def squash(tool, base):
    return tool.squash(base)


def squash_git_ai(tool, base):
    """Two pull request commits squash-merged by a server without Git AI;
    read in a teammate's clone before and after `git-ai ci local merge`."""
    r = Repo(tool, base, "squash")
    remote = os.path.join(base, "squash-remote.git")
    sh(["git", "init", "-q", "--bare", "-b", "main", remote], base)
    r.write("shop.py", ["# shop"])
    r.git("add", ".")
    r.git("commit", "-q", "-m", "base")
    r.git("remote", "add", "origin", remote)
    r.git("push", "-q", "origin", "main")
    start = r.git("rev-parse", "HEAD")
    r.git("checkout", "-q", "-b", "pr")
    r.agent_turn("shop.py", ["# shop"] + AI_LINES)
    r.git("commit", "-q", "-am", "agent")
    r.write("shop.py", ["# shop"] + AI_LINES + ["# reviewed by a person"])
    r.git("commit", "-q", "-am", "review")
    head = r.git("rev-parse", "HEAD")
    r.settle()
    r.git("push", "-q", "origin", "pr")
    r.settle()
    note = "Git AI pushed its notes with the branch"
    if not sh(["git", "ls-remote", remote, "refs/notes/ai"], base, plain=True).strip():
        r.git("push", "-q", "origin", "refs/notes/ai")
        note = "notes pushed by hand: git push did not send refs/notes/ai"

    server = os.path.join(base, "squash-server")
    sh(["git", "clone", "-q", "-b", "main", remote, server], base, plain=True)
    r.git("fetch", "-q", "origin", "pr", cwd=server, plain=True)
    r.git("merge", "-q", "--squash", "origin/pr", cwd=server, plain=True)
    r.git("commit", "-q", "-m", "Total (#1)", cwd=server, plain=True)
    r.git("push", "-q", "origin", "main", cwd=server, plain=True)
    merged = r.git("rev-parse", "HEAD", cwd=server, plain=True)

    clone = os.path.join(base, "squash-clone")
    sh(["git", "clone", "-q", remote, clone], base)
    r.git("fetch", "-q", "origin", "+refs/notes/ai:refs/notes/ai", cwd=clone)
    lost = score("squash merge (clone, before CI)", r.blame("shop.py", cwd=clone), TRUTH,
                 "control: the notes describe the pull request's commits, not the squash commit")

    ci = os.path.join(base, "squash-ci")
    sh(["git", "clone", "-q", remote, ci], base)
    r.git("fetch", "-q", "origin", "pr:pr", cwd=ci)
    sh([tool.exe, "ci", "local", "merge", "--merge-commit-sha", merged, "--base-ref", "main", "--head-ref", "pr",
        "--head-sha", head, "--base-sha", start], ci)
    tool.settle(ci)
    r.git("fetch", "-q", "origin", "+refs/notes/ai:refs/notes/ai", cwd=clone)
    team = score("squash merge (clone, after CI)", r.blame("shop.py", cwd=clone), TRUTH,
                 "after `git-ai ci local merge`; " + note)
    return [lost, team]


SCENARIOS = [plain_commit, amend, rebase, cherry_pick, rename, formatter, edit_above, local_squash, squash]
TOOLS = {"git-ai": GitAI, "agentdiff": AgentDiff}


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--tool", choices=sorted(TOOLS), required=True)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    tool = TOOLS[args.tool]()
    version = tool.version()
    base = tempfile.mkdtemp(prefix="competitor-bench-")
    results, failed = [], False
    try:
        for scenario in SCENARIOS:
            try:
                results.extend(scenario(tool, base))
            except Skip as e:
                results.append({"scenario": scenario.__name__, "skipped": str(e)})
            except Fail as e:
                failed = True
                results.append({"scenario": scenario.__name__, "error": str(e)})
    finally:
        shutil.rmtree(base, ignore_errors=True)
    if args.json:
        json.dump({"tool": tool.name, "version": version, "results": results}, sys.stdout, indent=2)
        print()
    else:
        print("%s attribution benchmark (%s)\n" % (tool.name, version))
        print("| Scenario | AI lines found | Human lines marked AI | Note |")
        print("| --- | --- | --- | --- |")
        for r in results:
            if "error" in r or "skipped" in r:
                print("| %s | %s | | |" % (r["scenario"], ("error: " + r["error"]) if "error" in r else
                                           ("not run: " + r["skipped"])))
                continue
            print("| %s | %d of %d | %d of %d | %s |" % (r["scenario"], r["ai_found"], r["ai_lines"],
                                                       r["false_ai"], r["human_lines"], r["note"]))
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
