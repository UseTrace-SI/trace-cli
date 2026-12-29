"""Resolve merged GitHub pull requests and carry only their published notes."""
import json
import os
import re
import subprocess
import sys
import time
from dataclasses import dataclass
from pathlib import Path
from urllib.parse import quote


class CarryError(Exception):
    pass


def require(ok, message):
    if not ok:
        raise CarryError(message)


def is_sha(value):
    return bool(re.fullmatch(r"(?:[0-9a-f]{40}|[0-9a-f]{64})", value))


def log(message):
    print("Trace notes: " + message, flush=True)


@dataclass(frozen=True)
class Pull:
    number: int
    head: str
    merge: str

    def __post_init__(self):
        require(self.number > 0 and is_sha(self.head) and is_sha(self.merge),
                "Expected a pull request number and full commit IDs.")


def associations(output, branch):
    """Only consider merged PRs targeting the pushed branch."""
    result = set()
    for line in output.splitlines():
        fields = line.split("\t")
        require(len(fields) == 4 and fields[0].isdigit(), "Unexpected GitHub pull request data.")
        number, head, merge, target = fields
        if not branch or branch == target:
            result.add(Pull(int(number), head, merge))
    return result


def ranges(before, pushes):
    """A rebase group may only extend over commits associated with that PR.

    A direct push before a squash must never be included in its target range.
    Commit order is oldest to newest, following the first parent.
    """
    result = []
    floor = 0
    for i, (sha, pulls) in enumerate(pushes):
        matches = [pr for pr in pulls if pr.merge == sha]
        require(len(matches) <= 1, "Several merged pull requests claim the same commit.")
        if matches:
            pr = matches[0]
            start = i
            while start > floor and pr in pushes[start - 1][1]:
                start -= 1
            first_parent = pushes[start - 1][0] if start else before
            result.append((pr, first_parent + ".." + sha))
            floor = i + 1
    return result


def flag(env, key):
    raw = env.get(key, "false")
    require(raw in ("true", "false"), key + " must be true or false.")
    return raw == "true"


class Transfer:
    def __init__(self, env):
        self.env = dict(env)
        self.trace = env.get("TRACE") or "trace"
        self.remote = env.get("CARRY_REMOTE") or "origin"
        require(re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_./-]*", self.remote), "Expected a named Git remote.")
        self.repo = env.get("GITHUB_REPOSITORY", "")
        require(re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", self.repo), "Missing GitHub repository.")
        self.branch = env.get("CARRY_BRANCH", "")
        self.strict = flag(env, "CARRY_REQUIRE_SIGNED")
        self.unverified = flag(env, "CARRY_INCLUDE_UNVERIFIED")
        require(not (self.strict and self.unverified), "Signed transfers cannot include unverified ranges.")
        retries = env.get("CARRY_RETRIES", "0")
        require(retries in ("0", "1", "2", "3"), "Use 0 to 3 retries.")
        self.retries = int(retries)
        self.auth = self.env.pop("GH_TOKEN", None)
        self.signing_key = self.env.pop("TRACE_NOTES_SIGNING_KEY", None)
        self.env.setdefault("GIT_COMMITTER_NAME", "github-actions[bot]")
        self.env.setdefault("GIT_COMMITTER_EMAIL", "41898282+github-actions[bot]@users.noreply.github.com")
        for key in ("NAME", "EMAIL"):
            self.env.setdefault("GIT_AUTHOR_" + key, self.env["GIT_COMMITTER_" + key])
        self.summary = {"pull-requests": 0, "commits-written": 0, "lines-carried": 0,
                        "skipped-notes": 0, "pushed": "false"}

    def command(self, *args, sign=False, allow_missing=False):
        env = self.env.copy()
        if args[0] == "gh" and self.auth:
            env["GH_TOKEN"] = self.auth
        if sign and self.signing_key:
            env["TRACE_NOTES_SIGNING_KEY"] = self.signing_key
        p = subprocess.run(args, env=env, capture_output=True, timeout=180)
        if p.returncode and allow_missing:
            return None
        require(p.returncode == 0, f"{Path(args[0]).name} {args[1]} failed (exit {p.returncode}). "
                "Check the event, available Git objects, notes and repository permissions.")
        return p.stdout.decode("utf-8").strip()

    def git(self, *args, **kw):
        return self.command("git", *args, **kw)

    def notes(self, operation, *args):
        return json.loads(self.command(self.trace, "notes", operation, *args, "--json", sign=operation == "carry"))

    def retry_empty(self, read, reason):
        for attempt in range(self.retries + 1):
            value = read()
            if value or attempt == self.retries:
                return value
            log(reason + ". Checking again.")
            time.sleep(2 ** (attempt + 1))

    def lookup(self, sha, *, fallback=False):
        fields = '.[] | select(.merged_at != null) | [.number, .head.sha, .merge_commit_sha, .base.ref] | @tsv'
        path = f"repos/{self.repo}/commits/{sha}/pulls?per_page=100"
        result = self.command("gh", "api", path, "--paginate", "--jq", fields)
        matches = associations(result, self.branch)
        if fallback and self.branch and not any(p.merge == sha for p in matches):
            # The reverse index can lag the push. Use only an exact merge SHA
            # on the same target branch, never the PR number in the subject.
            path = (f"repos/{self.repo}/pulls?state=closed&base={quote(self.branch, safe='')}"
                    "&sort=updated&direction=desc&per_page=100")
            recent = self.command("gh", "api", path, "--jq", fields)
            matches.update(p for p in associations(recent, self.branch) if p.merge == sha)
        return matches

    def ensure_commit(self, sha, ref):
        require(is_sha(sha), "Expected a full commit ID.")
        if self.git("cat-file", "-e", sha + "^{commit}", allow_missing=True) is None:
            self.git("fetch", "--quiet", "--no-tags", "--", self.remote, ref)
            self.git("cat-file", "-e", sha + "^{commit}")

    def targets(self):
        event = self.env.get("GITHUB_EVENT_NAME", "push")
        if event == "pull_request":
            if self.env.get("CARRY_PR_ACTION") != "closed" or not flag(self.env, "CARRY_PR_MERGED"):
                return []
            after = self.env.get("CARRY_PR_MERGE", "")
            number = self.env.get("CARRY_PR_NUMBER", "")
            require(number.isdigit(), "Missing pull request number.")
            pr = Pull(int(number), self.env.get("CARRY_PR_HEAD", ""), after)
        else:
            require(event == "push", "Expected a push or merged pull_request event.")
            before, after = self.env.get("CARRY_BEFORE", ""), self.env.get("CARRY_AFTER", "")
            require(is_sha(before) and is_sha(after), "Expected full push commit IDs.")
            if not before.strip("0") or not after.strip("0") or before == after:
                return []
        require(self.git("rev-parse", "HEAD") == after,
                "Check out the exact event commit before running the action.")
        if self.git("rev-parse", "--is-shallow-repository") == "true":
            self.git("fetch", "--quiet", "--no-tags", "--unshallow", "--", self.remote)
        if event == "pull_request":
            return [(pr, after)]
        chain = self.git("rev-list", "--first-parent", "--max-count=201", after).splitlines()
        require(before in chain, "The push is not a first-parent advance of at most 200 commits. "
                "Review the range and run trace notes carry explicitly.")
        commits = list(reversed(chain[:chain.index(before)]))
        pushes = []
        for sha in commits:
            if len(commits) == 1:
                found = self.retry_empty(lambda: self.lookup(sha, fallback=True), "No merged PR is visible yet")
            else:
                found = self.lookup(sha)
            pushes.append((sha, found))
        return ranges(before, pushes)

    def check_key(self):
        require(self.signing_key, "Set the signing-key input and commit its public key in .trace-keys.")
        key = json.loads(self.command(self.trace, "keys", "export", "--json", sign=True))
        listed = self.git("show", "HEAD:.trace-keys", allow_missing=True) or ""
        self.git("diff", "--quiet", "HEAD", "--", ".trace-keys")
        require(any(line.split()[:2] == [key["algorithm"], key["public_key"]] for line in listed.splitlines()),
                "The signing key is not listed in the merge commit's .trace-keys.")
        return key["key_id"]

    def run(self):
        targets = self.targets()
        self.summary["pull-requests"] = len(targets)
        if not targets:
            return "no-merge"
        published = self.retry_empty(
            lambda: self.notes("fetch", self.remote)["status"] != "no-remote-notes",
            "No remote Trace notes are visible yet")
        if not published:
            log("No notes published. Push the original notes with trace notes push, then rerun this job.")
            return "no-notes"
        outcomes = set()
        for pr, target in targets:
            log(f"PR #{pr.number}, merge {pr.merge[:12]}, source {pr.head[:12]}")
            self.ensure_commit(pr.head, f"refs/pull/{pr.number}/head")
            args = ["--from", pr.head, "--to", target]
            if self.unverified:
                args.append("--include-unverified")
            # Plan first. A rerun, an ordinary merge or an unrelated note
            # must not require a CI key or republish the runner's local ref.
            plan = self.notes("carry", *args, "--dry-run")
            skipped = len(plan.get("skipped_notes") or [])
            self.summary["skipped-notes"] += skipped
            commits = plan["commits"]
            outcomes.update(c["status"] for c in commits)
            require("too-large" not in outcomes, "An attribution note would exceed the size limit.")
            expected = {c["commit"] for c in commits if c["status"] == "would-write"}
            if not expected:
                continue
            key_id = self.check_key() if self.strict else None
            if not self.signing_key:
                log("No persistent signing key configured. Recipients may see an unverified note.")
            result = self.notes("carry", *args)
            written = [c for c in result["commits"] if c["status"] == "written"]
            require({c["commit"] for c in written} == expected, "Carry no longer matches the preview.")
            for entry in written:
                if self.strict:
                    require(entry.get("key_id") == key_id, "The carried note lacks the configured signature.")
                    verified = self.notes("verify", "--strict", "--rev", entry["commit"])["commits"]
                    require(len(verified) == 1 and verified[0]["status"] == "valid"
                            and verified[0]["commit"] == entry["commit"] and verified[0]["key_id"] == key_id,
                            "The carried note did not verify against the configured key.")
                self.summary["commits-written"] += 1
                self.summary["lines-carried"] += entry["lines"]
        if self.summary["commits-written"]:
            require(self.notes("push", self.remote).get("pushed") is True, "Push did not confirm success.")
            self.summary["pushed"] = "true"
            return "carried"
        if self.summary["skipped-notes"]:
            return "unverified"
        if "no-agent-lines" in outcomes:
            log("No matching agent ranges. Confirm the PR notes are published, then rerun if needed.")
            return "no-match"
        if "exists" in outcomes:
            return "already-present"
        return "no-rewrite"

    def report(self, status):
        values = {"status": status, **self.summary}
        log(", ".join(f"{key}={value}" for key, value in values.items()))
        if self.env.get("GITHUB_OUTPUT"):
            with open(self.env["GITHUB_OUTPUT"], "a", encoding="utf-8") as f:
                for key, value in values.items():
                    print(f"{key}={value}", file=f)
        if self.env.get("GITHUB_STEP_SUMMARY"):
            with open(self.env["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as f:
                print("### Trace attribution transfer\n", file=f)
                for key, value in values.items():
                    print(f"- {key.replace('-', ' ').capitalize()} · {value}", file=f)
                print("\nCarried ranges are inferred. A signature identifies a key. "
                      "It does not prove who wrote a line.", file=f)


if __name__ == "__main__":
    try:
        transfer = Transfer(os.environ)
        transfer.report(transfer.run())
    except (CarryError, OSError, subprocess.TimeoutExpired, ValueError, KeyError, TypeError) as exc:
        log(str(exc) if isinstance(exc, CarryError) else "Could not process a command or its response.")
        sys.exit(1)
