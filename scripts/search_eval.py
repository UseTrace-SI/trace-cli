#!/usr/bin/env python3
"""Search evaluation: how often does `trace search` put the turn you meant in
its first five history results?

Score a labeled query set against a repository's recorded history:

  scripts/search_eval.py --repo PATH --queries FILE [--trace bin/trace] [--json]

FILE is JSON Lines, one labeled query per line:

  {"query": "retry backoff", "expect": "add retry to the client"}
  {"query": "flaky login test", "expect_step": 42}

"expect" matches a turn whose prompt contains the text (case ignored);
"expect_step" names the step `trace log` shows. A list of either accepts any
of them. Each query runs in every configuration (--rank recency or
relevance, with and without --fuzzy), and the script prints recall@5 (the
share of queries with an expected turn in the first five results) and MRR
(the mean of 1/rank of the first expected turn, 0 when absent).

  scripts/search_eval.py --fixture

records a small history in a temporary repository through the real hooks
and scores a fixed query set against it. That checks the harness, not search
quality: only a set labeled from real history can decide a default.
"""

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from attribution_bench import Fail, Repo  # noqa: E402

CONFIGS = [("recency", False), ("relevance", False), ("recency", True), ("relevance", True)]
K = 5

# Labeled queries against a synthetic 16-turn history (FIXTURE_TURNS). These
# are not a substitute for a set labeled from a real repository, but they
# exercise the ranking modes against distractors that share keywords with
# the intended turn: several turns mention "parser", "token" and "test".
# The previous 7-query set put "parser" and "token" in three turns each;
# this set adds multiword, synonym, and negative-control queries.
FIXTURE_TURNS = [
    "Make the tokenizer split on Unicode spaces, not only ASCII ones.",
    "Add a retry with exponential backoff to the HTTP client.",
    "Rename the parser's internal helpers to say what they parse.",
    "Fix the parser so that tabs inside quoted strings are kept.",
    "Document the parser's error messages in the README.",
    "Speed up the parser by reusing the token buffer.",
    "Write a test for the login flow that fails on expired tokens.",
    "Move the parser tests next to the parser.",
    "Add a cache for parsed files so repeated edits do not reparse everything.",
    "Fix the daemon so a crashed watcher restarts instead of losing edits.",
    "Write a test that the HTTP client retries after a 503 response.",
    "Make the search rank results by relevance instead of recency.",
    "Remove the deprecated tokenizer option that split only on spaces.",
    "Add a report of token usage per agent for the last thirty days.",
    "Fix the login test that assumed a local clock.",
    "Document the HTTP client retry policy in the runbook.",
]
FIXTURE_QUERIES = [
    {"query": "tokenizer unicode", "expect": "tokenizer split on Unicode"},
    {"query": "retry backoff", "expect": "exponential backoff"},
    {"query": "parser tabs quoted", "expect": "tabs inside quoted strings"},
    {"query": "parser README", "expect": "error messages in the README"},
    {"query": "parser", "expect": "Rename the parser's internal helpers"},
    {"query": "login token", "expect": "login flow"},
    {"query": "tokeniser", "expect": "tokenizer split on Unicode"},
    {"query": "cache parsed files", "expect": "cache for parsed files"},
    {"query": "daemon watcher restart", "expect": "crashed watcher restarts"},
    {"query": "503 retry test", "expect": "retries after a 503 response"},
    {"query": "search relevance ranking", "expect": "rank results by relevance"},
    {"query": "deprecated tokenizer option", "expect": "deprecated tokenizer option"},
    {"query": "token usage report", "expect": "report of token usage"},
    {"query": "login clock test", "expect": "login test that assumed a local clock"},
    {"query": "retry policy runbook", "expect": "retry policy in the runbook"},
    {"query": "http client 503", "expect": "retries after a 503 response"},
]


def load_queries(path):
    queries = []
    with open(path, encoding="utf-8") as f:
        for n, line in enumerate(f, 1):
            line = line.strip()
            if not line or line.startswith("//"):
                continue
            try:
                q = json.loads(line)
            except json.JSONDecodeError as e:
                sys.exit("%s:%d: not JSON: %s" % (path, n, e))
            if not isinstance(q.get("query"), str) or not q["query"].strip():
                sys.exit("%s:%d: needs a \"query\" string" % (path, n))
            if "expect" not in q and "expect_step" not in q:
                sys.exit("%s:%d: needs \"expect\" (prompt text) or \"expect_step\"" % (path, n))
            queries.append(q)
    if not queries:
        sys.exit("%s holds no queries" % path)
    return queries


def as_list(value):
    if value is None:
        return []
    return value if isinstance(value, list) else [value]


def matches(result, q):
    text = (result.get("text") or "").lower()
    if any(isinstance(e, str) and e.lower() in text for e in as_list(q.get("expect"))):
        return True
    return result.get("step") in as_list(q.get("expect_step"))


def search(trace, repo, env, query, rank, fuzzy):
    args = [trace, "--repo", repo, "--json", "search", query, "--source", "history", "--limit", str(K), "--rank", rank]
    if fuzzy:
        args.append("--fuzzy")
    out = subprocess.run(args, env=env, capture_output=True, text=True)
    if out.returncode != 0:
        raise Fail("trace search %r: %s" % (query, (out.stderr or out.stdout).strip()))
    source = json.loads(out.stdout)["sources"]["history"]
    if source.get("status") != "ok":
        raise Fail("history search %s: %s" % (source.get("status"), source.get("reason", "")))
    return source["results"]


def evaluate(trace, repo, queries, env):
    rows = []
    for rank, fuzzy in CONFIGS:
        found, rr, misses = 0, 0.0, []
        for q in queries:
            results = search(trace, repo, env, q["query"], rank, fuzzy)
            hit = next((i for i, r in enumerate(results[:K], 1) if matches(r, q)), 0)
            found += hit > 0
            rr += 1.0 / hit if hit else 0.0
            if not hit:
                misses.append(q["query"])
        rows.append({"rank": rank, "fuzzy": fuzzy, "queries": len(queries), "recall_at_5": found / len(queries),
                     "mrr": rr / len(queries), "missed": misses})
    return rows


def fixture(trace, base):
    r = Repo(trace, base, "search")
    r.write("README.md", ["readme"])
    r.git("add", ".")
    r.git("commit", "-q", "-m", "base")
    r.init()
    for i, prompt in enumerate(FIXTURE_TURNS):
        r.agent_turn("notes/%d.txt" % i, ["change %d" % i], prompt)
    return r


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--trace", default=shutil.which("trace") or "bin/trace")
    parser.add_argument("--repo", help="repository whose recorded history is searched")
    parser.add_argument("--queries", help="labeled queries, JSON Lines")
    parser.add_argument("--fixture", action="store_true", help="check the harness on a recorded fixture history")
    parser.add_argument("--json", action="store_true", help="print the results as JSON")
    args = parser.parse_args()
    trace = os.path.abspath(args.trace)
    if not os.access(trace, os.X_OK):
        sys.exit("no trace binary at %s (build it with: go build -o bin/trace ./cmd/trace)" % trace)
    if args.fixture == bool(args.repo or args.queries) or (not args.fixture and not (args.repo and args.queries)):
        sys.exit("give --repo and --queries, or --fixture")
    base, repo = None, None
    try:
        if args.fixture:
            base = tempfile.mkdtemp(prefix="trace-search-eval-")
            repo = fixture(trace, base)
            rows = evaluate(trace, repo.dir, FIXTURE_QUERIES, repo.env())
        else:
            rows = evaluate(trace, os.path.abspath(args.repo), load_queries(args.queries), dict(os.environ))
    except Fail as e:
        sys.exit("search evaluation failed: %s" % e)
    finally:
        if repo is not None:
            repo.stop()
        if base is not None:
            shutil.rmtree(base, ignore_errors=True)
    if args.json:
        json.dump({"fixture": args.fixture, "k": K, "results": rows}, sys.stdout, indent=2)
        print()
        return
    if args.fixture:
        print("Fixture history: this checks the harness, not search quality.\n")
    print("| --rank | --fuzzy | Queries | Recall@5 | MRR | Missed |")
    print("| --- | --- | --- | --- | --- | --- |")
    for row in rows:
        print("| %s | %s | %d | %.2f | %.2f | %s |" % (row["rank"], "yes" if row["fuzzy"] else "no", row["queries"],
                                                     row["recall_at_5"], row["mrr"], "; ".join(row["missed"])))


if __name__ == "__main__":
    main()
