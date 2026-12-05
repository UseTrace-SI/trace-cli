#!/usr/bin/env python3
"""Exercise the actual CLI, Brain and Graph binaries in isolated checkouts."""
import base64
import json
import os
from pathlib import Path
import select
import shutil
import sqlite3
import subprocess
import tempfile
import time
import zipfile
from xml.sax.saxutils import escape


SOURCE = Path(__file__).resolve().parents[1]


def main():
    with tempfile.TemporaryDirectory(prefix="trace-companions-") as temporary:
        temporary = Path(temporary).resolve()
        binaries = temporary / "bin"
        binaries.mkdir()
        for name in ("trace-cli", "trace-brain", "trace-graph"):
            repo = SOURCE if name == "trace-cli" else SOURCE.parent / name
            binary = "trace" if name == "trace-cli" else name
            subprocess.run(
                ["go", "build", "-buildvcs=false", "-o", str(binaries / binary), "./cmd/" + binary],
                cwd=repo, check=True, env=dict(os.environ, CGO_ENABLED="0"),
            )
        environment = dict(os.environ, PATH=str(binaries) + os.pathsep + os.environ["PATH"], TRACE_COMPANIONS="1", TRACE_HOME=str(temporary / "trace-user"))
        trace = str(binaries / "trace")
        project = temporary / "project"
        recovered = temporary / "recovered"
        daemons = []

        def run(root, *args, data=None, json_output=False, cwd=None):
            command = [trace, "--repo", str(root)]
            if json_output:
                command.append("--json")
            result = subprocess.run(command + list(args), cwd=cwd or temporary, env=environment,
                                    input=data, text=True, capture_output=True, timeout=30)
            if result.returncode:
                raise AssertionError(f"{args}: {result.stderr}")
            return json.loads(result.stdout) if json_output else result.stdout

        def wait_for(predicate, description):
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                value = predicate()
                if value:
                    return value
                time.sleep(0.05)
            raise AssertionError("timed out: " + description)

        def initialize(root, content):
            root.mkdir()
            subprocess.run(["git", "init", "-q", str(root)], check=True)
            (root / "main.go").write_text(content)

        def write_docx(path, content):
            with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED) as archive:
                archive.writestr("[Content_Types].xml", '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Override PartName="/content/body.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>')
                archive.writestr("_rels/.rels", '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="main" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="content/body.xml"/></Relationships>')
                archive.writestr("content/body.xml", '<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>' + escape(content) + '</w:t></w:r></w:p></w:body></w:document>')
                archive.writestr("word/comments.xml", "comment-must-not-be-imported")

        def hook(event, **fields):
            fields.update(session_id="companion-e2e", hook_event_name=event)
            run(project, "hook", "claude-code", event, data=json.dumps(fields) + "\n")

        def check_semantic_mcp(root, enabled):
            command = [str(binaries / "trace-brain"), "--db", str(root / ".trace-brain/memory.db"), "mcp"]
            if enabled:
                command.extend(["--semantic-model", "fixture:never-pull", "--semantic-endpoint", "http://127.0.0.1:1"])
            process = subprocess.Popen(command, cwd=root, env=environment, stdin=subprocess.PIPE,
                                       stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            sequence = 0

            def rpc(method, params):
                nonlocal sequence
                sequence += 1
                process.stdin.write(json.dumps({"jsonrpc": "2.0", "id": sequence, "method": method, "params": params}) + "\n")
                process.stdin.flush()
                deadline = time.monotonic() + 15
                while time.monotonic() < deadline:
                    if not select.select([process.stdout], [], [], max(0, deadline - time.monotonic()))[0]:
                        break
                    line = process.stdout.readline()
                    if not line:
                        raise AssertionError("MCP server closed before replying")
                    reply = json.loads(line)
                    if reply.get("id") == sequence:
                        return reply
                raise AssertionError("MCP request timed out: " + method)

            try:
                initialized = rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "trace-e2e", "version": "1"}})
                assert initialized["result"]["serverInfo"]["name"] == "trace-brain", initialized
                process.stdin.write(json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}) + "\n")
                process.stdin.flush()
                tools = rpc("tools/list", {})["result"]["tools"]
                learned = [tool for tool in tools if tool["name"] == "brain_semantic"]
                assert bool(learned) == enabled, tools
                if enabled:
                    assert learned[0]["annotations"]["readOnlyHint"], learned
                    assert not ({"endpoint", "model"} & set(learned[0]["inputSchema"]["properties"])), learned
                    invalid = rpc("tools/call", {"name": "brain_semantic", "arguments": {"query": ""}})
                    assert invalid.get("error") or invalid.get("result", {}).get("isError"), invalid
                # Ordinary recall succeeds with no installed/reachable model.
                recalled = rpc("tools/call", {"name": "brain_recall", "arguments": {"query": "offline_mcp_keyword"}})
                assert not recalled.get("error") and not recalled["result"].get("isError"), recalled
                assert "offline_mcp_keyword" in json.dumps(recalled), recalled
            finally:
                process.stdin.close()
                process.stdin = None
                try:
                    _, stderr = process.communicate(timeout=10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.communicate(timeout=5)
                    raise AssertionError("MCP server did not exit after stdin closed")
                assert process.returncode == 0, stderr

        try:
            semantic_project = temporary / "semantic-mcp"
            initialize(semantic_project, "package p\n")
            run(semantic_project, "brain", "remember", "offline_mcp_keyword remains local")
            semantic_capabilities = json.loads(run(semantic_project, "brain", "capabilities"))
            assert semantic_capabilities["retrieval"]["mcp_learned_default"] is False and semantic_capabilities["context_network"] is False, semantic_capabilities
            assert "--semantic-model" in run(semantic_project, "brain", "mcp", "--help")
            check_semantic_mcp(semantic_project, False)
            check_semantic_mcp(semantic_project, True)

            # A separate repository has no Trace hooks or daemon: only the
            # disposable fixture commits may write Git history here.
            history = temporary / "git-history"
            initialize(history, "package p\nfunc Version() int {return 1}\n")

            def history_git(*args, timestamp=None):
                git_env = None if timestamp is None else dict(os.environ, GIT_COMMITTER_DATE=f"@{timestamp} +0000")
                return subprocess.check_output(
                    ["git", "-C", str(history), "-c", "user.name=Fixture",
                     "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
                     "-c", "core.hooksPath=/dev/null", *args], text=True, env=git_env,
                ).strip()

            (history / "caller.go").write_text("package p\nfunc UsesVersion() int {return Version()}\n")
            (history / "version_test.go").write_text('package p\nimport "testing"\nfunc TestVersion(t *testing.T) {UsesVersion()}\n')
            history_git("add", "main.go", "caller.go", "version_test.go")
            history_git("commit", "-qm", "base")
            base_commit = history_git("rev-parse", "HEAD")
            (history / "main.go").write_text("package p\nfunc Version() int {return 2}\nfunc Added() {}\n")
            history_git("add", "main.go")
            history_git("commit", "-qm", "head")
            head_commit = history_git("rev-parse", "HEAD")
            dirty_source = "package p\nfunc DirtyMustNotAppear() {}\n"
            (history / "main.go").write_text(dirty_source)
            git_index = (history / ".git/index").read_bytes()
            revision_changes = json.loads(run(history, "graph", "compare", "--base", base_commit, "--head", "HEAD"))
            assert revision_changes["base_commit"] == base_commit and revision_changes["head_commit"] == head_commit, revision_changes
            assert {(item["name"], item["kind"]) for item in revision_changes["changes"]} == {("Version", "source_changed"), ("Added", "added")}, revision_changes
            assert revision_changes["source_mode"] == "local_git_objects" and revision_changes["signatures"] == "sha256_only", revision_changes
            assert "DirtyMustNotAppear" not in json.dumps(revision_changes), revision_changes
            history_git("remote", "add", "origin", "https://github.com/fixtures/history.git")
            pull_request = {"number": 42, "base": {"sha": base_commit, "repo": {"full_name": "fixtures/history"}},
                            "head": {"sha": head_commit}}
            pr_file = temporary / "pull-request.json"
            pr_file.write_text(json.dumps(pull_request))
            catalog = run(history, "review", "--github-pr", str(pr_file), "--list-files", json_output=True)
            assert len(catalog["files"]) == 1 and catalog["files"][0]["path"] == "main.go", catalog
            review_plan = run(history, "review", "--github-pr", str(pr_file), "--file-id", catalog["files"][0]["id"],
                              "--with-impact", "--no-launch", json_output=True)
            assert review_plan["scope"] == {"selected": 1, "available": 1, "paths": ["main.go"]}, review_plan
            assert review_plan["revision"] == {
                "base": base_commit, "head": head_commit,
                "pull_request": {"repository": "fixtures/history", "number": 42, "base_tip": base_commit},
            }, review_plan
            prompt = review_plan["results"][0]["prompt"]
            assert '<untrusted_change_impact>' in prompt and 'head direct call "caller.go":2 in "UsesVersion"' in prompt, prompt
            assert 'head candidate Go test file "version_test.go":3 "TestVersion" -> "caller.go":2 "UsesVersion"' in prompt, prompt
            assert 'Resolved call observations: 2/2 base, 2/2 head' in prompt, prompt
            assert '.go resolved: 2/2 base, 2/2 head. Go type-checked targets: 2 base, 2 head.' in prompt, prompt
            assert "DirtyMustNotAppear" not in prompt, prompt
            assert (history / "main.go").read_text() == dirty_source
            assert (history / ".git/index").read_bytes() == git_index and history_git("rev-parse", "HEAD") == head_commit
            assert not (history / ".trace").exists() and not (history / ".trace-graph").exists()

            (history / "main.go").write_text("package p\nfunc Version() int {return 2}\nfunc Added() {}\n")
            history_git("mv", "main.go", "renamed.go")
            history_git("commit", "-qm", "relocate")
            relocated_commit = history_git("rev-parse", "HEAD")
            (history / "renamed.go").write_text(dirty_source)
            git_index = (history / ".git/index").read_bytes()
            relocations = json.loads(run(history, "graph", "compare", "--base", head_commit, "--detect-renames"))
            assert relocations["head_commit"] == relocated_commit and relocations["rename_detection"] == "unique_exact_content_same_extension", relocations
            assert len(relocations["file_renames"]) == 1 and relocations["file_renames"][0]["from"] == "main.go" and relocations["file_renames"][0]["to"] == "renamed.go", relocations
            assert relocations["rename_ambiguities"] == [] and {(item["name"], item["kind"]) for item in relocations["changes"]} == {("Version", "file_moved"), ("Added", "file_moved")}, relocations
            assert all(item["before"][0]["file"] == "main.go" and item["after"][0]["file"] == "renamed.go" for item in relocations["changes"]), relocations
            assert "DirtyMustNotAppear" not in json.dumps(relocations) and (history / "renamed.go").read_text() == dirty_source
            assert (history / ".git/index").read_bytes() == git_index and history_git("rev-parse", "HEAD") == relocated_commit
            assert not (history / ".trace").exists() and not (history / ".trace-graph").exists()

            evidence_id = run(history, "brain", "remember", "private implementation acceptance evidence").split()[-1]
            decision = json.loads(run(history, "brain", "facts", "assert", "versioning", "requires", "compatibility", "--evidence", evidence_id))["fact"]
            cutoff = decision["recorded_at"] // 1000 + 1
            history_git("commit", "--allow-empty", "-qm", "decision baseline", timestamp=cutoff)
            decision_base = history_git("rev-parse", "HEAD")
            (history / "renamed.go").write_text("package p\nfunc Version() int {return 3}\nfunc Added() {}\n")
            history_git("commit", "-qam", "change version", timestamp=cutoff + 1)
            decision_plan = run(history, "review", "--rev", "HEAD^...HEAD", "--decision-query", "versioning",
                                "--with-impact", "--no-launch", json_output=True)
            assert decision_plan["revision"]["base"] == decision_base, decision_plan
            prompt = decision_plan["results"][0]["prompt"]
            assert decision["id"] in prompt and '"versioning" "requires" "compatibility"' in prompt, prompt
            assert '<untrusted_change_impact>' in prompt and "private implementation acceptance evidence" not in prompt, prompt
            preview = decision_plan["preview"]
            assert preview["version"] == 1 and preview["file_count"] == 1 and preview["files"][0]["path"] == "renamed.go", preview
            assert [section["kind"] for section in preview["sections"]] == ["impact", "decisions", "diff"], preview
            for section in preview["sections"]:
                assert "\n".join(prompt.split("\n")[section["line"] - 1:]).startswith(section["text"]), section

            script_source = history / "pricing.ts"
            script_source.write_text("export function price() {\n  return 1\n}\n")
            (history / "pricing-api.ts").write_text("export { price as readPrice } from './pricing.js'\n")
            (history / "pricing.spec.ts").write_text(
                "import { test } from 'vitest'\nimport { readPrice } from './pricing-api.js'\n"
                "test('test-title-not-in-impact', () => readPrice())\n"
            )
            (history / "router.ts").write_text(
                "import { Hono } from 'hono'\nimport { readPrice } from './pricing-api.js'\n"
                "const app = new Hono()\napp.get('/price', () => readPrice())\n"
                "app.post('/price', () => writePrice())\napp.get('/readonly', () => readPrice())\n"
                "function writePrice() { return 99 }\n"
                "export function dispatch(req: Request) { return app.fetch(req) }\n"
            )
            (history / "price-route.test.ts").write_text(
                "import { test } from 'vitest'\nimport { dispatch } from './router.js'\n"
                "const origin = 'https://fixture.invalid'\n"
                "function request(path: string) { return dispatch(new Request(origin + path)) }\n"
                "test('route', () => request('/price'))\n"
            )
            (history / "price-mismatch.test.ts").write_text(
                "import { test } from 'vitest'\nimport { dispatch } from './router.js'\n"
                "test('wrong method', () => dispatch(new Request('https://fixture.invalid/readonly', { method: 'POST' })))\n"
            )
            history_git("add", "pricing.ts", "pricing-api.ts", "pricing.spec.ts", "router.ts", "price-route.test.ts", "price-mismatch.test.ts")
            history_git("commit", "-qm", "add pricing fixture")
            script_source.write_text("export function price() {\n  return 2\n}\n")
            history_git("commit", "-qam", "change pricing")
            script_plan = run(history, "review", "--rev", "HEAD^..HEAD", "--with-impact", "--no-launch", json_output=True)
            section = next(section["text"] for section in script_plan["preview"]["sections"] if section["kind"] == "impact")
            assert 'head candidate JavaScript/TypeScript test file "pricing.spec.ts":3 "test" -> "pricing.ts":1 "price"' in section, section
            assert "test-title-not-in-impact" not in section, section
            assert 'head candidate HTTP route test (GET path match) "price-route.test.ts":5 -> "pricing.ts":1 "price"' in section, section
            assert "price-mismatch.test.ts" not in section, section
            source_target = {"side": "head", "kind": "http_test", "path": "price-route.test.ts", "line": 5}
            assert source_target in script_plan["preview"]["source_targets"], script_plan["preview"]
            route_test = history / source_target["path"]
            committed = route_test.read_text()
            route_test.write_text("a different working-tree file\n")
            revision = script_plan["revision"]
            opened = run(history, "review", "source", "--base", revision["base"], "--head", revision["head"],
                         "--side", "head", "--line", "5", "--", source_target["path"], json_output=True)
            assert opened == {"protocol": 1, "commit": revision["head"], "path": source_target["path"], "line": 5, "text": committed}, opened
            route_test.write_text(committed)

            # Only the committed alias changes. The callers and both possible
            # targets already exist at the base revision.
            (history / "retail.ts").write_text("export function quote() { return 10 }\n")
            (history / "wholesale.ts").write_text("export function quote() { return 5 }\n")
            caller = "import { quote } from '@pricing/current'\nexport function total() { return quote() }\n"
            (history / "total.ts").write_text(caller)
            tsconfig = history / "tsconfig.json"

            def map_price(target):
                tsconfig.write_text(json.dumps({"compilerOptions": {"paths": {"@pricing/current": [target]}}}) + "\n")

            map_price("./retail.ts")
            history_git("add", "retail.ts", "wholesale.ts", "total.ts", "tsconfig.json")
            history_git("commit", "-qm", "Add configurable price")
            map_price("./wholesale.ts")
            history_git("commit", "-qam", "Use wholesale price")
            map_price("./uncommitted.ts")
            config_plan = run(history, "review", "--rev", "HEAD^..HEAD", "--file", "tsconfig.json",
                              "--with-impact", "--no-launch", json_output=True)
            impact = next(section["text"] for section in config_plan["preview"]["sections"] if section["kind"] == "impact")
            for row in ('Existing call "total.ts":2 in "total"', 'base target "retail.ts":1 "quote"',
                        'head target "wholesale.ts":1 "quote"'):
                assert row in impact, impact
            assert config_plan["preview"]["file_count"] == 1
            assert {(target["side"], target["kind"], target["path"], target["line"])
                    for target in config_plan["preview"]["source_targets"]} == {
                ("base", "caller", "total.ts", 2), ("head", "caller", "total.ts", 2),
                ("base", "symbol", "retail.ts", 1), ("head", "symbol", "wholesale.ts", 1),
            }
            revision = config_plan["revision"]
            opened = run(history, "review", "source", "--base", revision["base"], "--head", revision["head"],
                         "--side", "head", "--line", "2", "--", "total.ts", json_output=True)
            assert opened == {"protocol": 1, "commit": revision["head"], "path": "total.ts", "line": 2, "text": caller}, opened

            initialize(project, "package p\nfunc Validate() bool {return true}\n")
            (project / ".trace").mkdir()
            (project / ".trace/login.json").write_text(json.dumps({
                "endpoint": "https://trace.example", "remote": "solo/project", "mode": "personal", "auto_sync": False,
            }))
            # Own the test process handle so cleanup does not need process-list
            # permissions or trust a PID that another process could recycle.
            process = subprocess.Popen([trace, "--repo", str(project), "daemon"], env=environment,
                                       stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
            daemons.append(process)
            wait_for(lambda: (project / ".trace/spool.ready").exists() or (project / ".trace/sock").exists(), "daemon readiness")
            run(project, "init")
            run(project, "daemon", "start")
            manual_id = run(project, "brain", "remember", "authentication manual note ghp_abcdefghijklmnopqrstuvwxyz").strip().split()[-1]
            private_docs = temporary / "private-docs"
            private_docs.mkdir()
            document = private_docs / "guide.md"
            document.write_text("authentication localdocumentkeyword ghp_abcdefghijklmnopqrstuvwxyz")
            document_sync = json.loads(run(project, "brain", "documents", "sync", "--root", str(private_docs)))
            assert document_sync["result"]["imported"] == 1 and document_sync["local_only"], document_sync
            document_recall = run(project, "brain", "recall", "localdocumentkeyword")
            assert "localdocumentkeyword" in document_recall and "ghp_abcdefghijklmnopqrstuvwxyz" not in document_recall
            office_root = temporary / "office-docs"
            office_root.mkdir()
            subprocess.run(["git", "init", "-q", str(office_root)], check=True)
            (office_root / ".gitignore").write_text("ignored.docx\n")
            (office_root / "ignored.docx").write_bytes(b"not a ZIP")
            (office_root / "~$guide.docx").write_bytes(b"temporary lock file")
            office_document = office_root / "guide.docx"
            write_docx(office_document, "authentication docx-private-keyword ghp_abcdefghijklmnopqrstuvwxyz")
            office_original = office_document.read_bytes()
            office_preview = json.loads(run(project, "brain", "documents", "sync", "--root", str(office_root), "--dry-run"))
            assert office_preview["files"] == ["guide.docx"] and office_preview["database_changed"] is False, office_preview
            office_import = json.loads(run(project, "brain", "documents", "sync", "--root", str(office_root)))
            assert office_import["result"]["imported"] == 1 and office_import["local_only"] and office_document.read_bytes() == office_original, office_import
            office_recall = run(project, "brain", "recall", "docx-private-keyword")
            assert "docx-private-keyword" in office_recall and "ghp_abcdefghijklmnopqrstuvwxyz" not in office_recall, office_recall
            run(project, "brain", "update", manual_id, "authentication revised note ghp_abcdefghijklmnopqrstuvwxyz")
            manual = json.loads(run(project, "brain", "get", manual_id))
            assert "revised note" in manual["content"] and "ghp_abcdefghijklmnopqrstuvwxyz" not in manual["content"], manual
            versions = json.loads(run(project, "brain", "history", manual_id))
            fact = json.loads(run(project, "brain", "facts", "assert", "project", "uses", "sqlite", "--evidence", manual_id,
                                  "--from", "2024-01-01T00:00:00Z", "--exclusive"))
            assert fact["source_verified"] is False and fact["local_only"], fact
            claims = json.loads(run(project, "brain", "facts", "query", "--subject", "project", "--at", "2024-02-01T00:00:00Z"))
            assert len(claims["result"]["facts"]) == 1 and claims["result"]["facts"][0]["object"] == "sqlite", claims
            fact_graph = json.loads(run(project, "brain", "facts", "graph", "project"))
            assert any(item["id"] == fact["fact"]["id"] for item in fact_graph["result"]["facts"]), fact_graph
            assert len(versions["revisions"]) == 2, versions
            verified = json.loads(run(project, "brain", "verify", manual_id))
            assert verified["status"] == "unlinked" and verified["content_verified"] is False, verified
            capture = json.loads(run(project, "brain", "facts", "evidence", fact["fact"]["id"]))
            assert "revised note" in capture["evidence"]["content"] and "ghp_abcdefghijklmnopqrstuvwxyz" not in capture["evidence"]["content"], capture
            run(project, "brain", "update", manual_id, "authentication final source version")
            current_claims = json.loads(run(project, "brain", "facts", "query", "--subject", "project", "--at", "2024-02-01T00:00:00Z"))
            assert current_claims["result"]["facts"] == [], current_claims
            captured_claims = json.loads(run(project, "brain", "facts", "query", "--subject", "project", "--at", "2024-02-01T00:00:00Z", "--evidence-mode", "captured"))
            assert len(captured_claims["result"]["facts"]) == 1 and captured_claims["result"]["facts"][0]["evidence_stale"] and captured_claims["result"]["facts"][0]["evidence_captured"], captured_claims
            hook("SessionStart")
            hook("UserPromptSubmit", prompt="authentication Login change")
            (project / "main.go").write_text("package p\nfunc Validate() bool {return true}\nfunc Login() bool {return Validate()}\n")
            hook("PostToolUse", tool_name="Write", tool_input={"file_path": str(project / "main.go")})
            hook("Stop", last_assistant_message="authentication Login finished")

            def complete_context():
                out = run(project, "context", "authentication", "--path", "main.go", json_output=True)
                return out if (out["steps"] and any(m.get("turn_id") for m in out["brain"]["memories"])
                               and any(s["name"] == "Login" for s in out["graph"]["symbols"])) else None

            context = wait_for(complete_context, "automatic post-turn import and indexing")
            # An explicit personal connection publishes bounded derived context,
            # while manual memories remain private to this machine.
            def personal_snapshot():
                with sqlite3.connect(project / ".trace/trace.db") as db:
                    row = db.execute("SELECT payload FROM context_snapshots ORDER BY id DESC LIMIT 1").fetchone()
                    if not row:
                        return None
                    value = json.loads(row[0])
                    return value if any(m.get("turn_id") for m in value["brain"]["memories"]) else None
            snapshot = wait_for(personal_snapshot, "Brain and Graph snapshot for personal dashboard")
            assert snapshot["brain"]["status"] == snapshot["graph"]["status"] == "ready", snapshot
            assert snapshot["graph"]["repo"] == "solo/project", snapshot
            assert snapshot["brain"]["memories"], snapshot
            assert all(m["source"] in ("trace-import", "agent-extract") for m in snapshot["brain"]["memories"]), snapshot
            assert "localdocumentkeyword" not in json.dumps(snapshot), "local document was uploaded"
            assert "docx-private-keyword" not in json.dumps(snapshot), "local DOCX body was uploaded"
            assert str(project) not in json.dumps(snapshot), "snapshot exposed the local repository path"
            assert context["brain"]["status"] == context["graph"]["status"] == "ready", context
            assert any(r["from_symbol"] == "Login" and r["to_symbol"] == "Validate" for r in context["graph"]["relations"]), context
            assert "ghp_abcdefghijklmnopqrstuvwxyz" not in json.dumps(context), "context leaked manual memory token"
            assert (project / ".trace/brain/memory.db").exists(), "Brain wrote outside integrated state"
            assert (project / ".trace/graph/graph.db").exists(), "Graph wrote outside integrated state"
            # Exercise the new graph API through the parent CLI's real plugin
            # dispatch, including complete exports and a later symbol change.
            graph_health = json.loads(run(project, "graph", "health"))
            assert graph_health["resolved_calls"] >= 1, graph_health
            graph_base = temporary / "graph-before.ndjson"
            graph_base.write_text(run(project, "graph", "snapshot"))
            exported = [json.loads(line) for line in graph_base.read_text().splitlines()]
            assert exported[0]["format"] == "trace.graph/v1" and exported[-1]["type"] == "complete", exported
            assert exported[-1]["truncated"] is False, exported
            with (project / "main.go").open("a") as changed:
                changed.write("func Controller() bool {return Login()}\n")
                changed.write("type Worker struct{}\ntype WorkerAlias = Worker\nfunc (Worker) Execute(){}\nfunc Dispatch(){instance:=WorkerAlias{};instance.Execute()}\n")
            run(project, "companions", "refresh", json_output=True)
            impact = json.loads(run(project, "graph", "impact", "Validate", "--json"))
            assert {node["name"] for node in impact["nodes"]} == {"Login", "Controller"}, impact
            receiver_impact = json.loads(run(project, "graph", "impact", "Execute", "--json"))
            assert {node["name"] for node in receiver_impact["nodes"]} == {"Dispatch"}, receiver_impact
            changes = json.loads(run(project, "graph", "changes", "--base", str(graph_base)))
            assert any(item["name"] == "Controller" and item["kind"] == "added" for item in changes["changes"]), changes
            # Pausing also affects an already-running daemon, without deleting
            # the project history or requiring hooks to be uninstalled.
            run(project, "disable")
            with sqlite3.connect(project / ".trace/trace.db") as db:
                before_pause = db.execute("SELECT count(*) FROM turns").fetchone()[0]
                before_ops = db.execute("SELECT count(*) FROM ops").fetchone()[0]
            (project / "paused-note.txt").write_text("edited while paused\n")
            time.sleep(0.5)
            hook("UserPromptSubmit", prompt="must-not-record-while-paused")
            hook("Stop")
            with sqlite3.connect(project / ".trace/trace.db") as db:
                # Earlier, already admitted watcher work can finish after the
                # marker is written. Test the paused mutations themselves and
                # preserve the existing history rather than racing row totals.
                assert db.execute("SELECT count(*) FROM turns").fetchone()[0] >= before_pause
                assert db.execute("SELECT count(*) FROM ops").fetchone()[0] >= before_ops
                assert db.execute("SELECT count(*) FROM turns WHERE prompt='must-not-record-while-paused'").fetchone()[0] == 0
                assert db.execute("SELECT count(*) FROM ops WHERE path='paused-note.txt'").fetchone()[0] == 0, "file watcher recorded while paused"
            setup_home = temporary / "enable-home"
            setup_home.mkdir()
            subprocess.run([trace, "enable", "--agent", "claude-code"],
                           env=dict(environment, HOME=str(setup_home), CLAUDE_CONFIG_DIR=str(setup_home / "claude")),
                           check=True, capture_output=True, text=True, timeout=30)
            hook("UserPromptSubmit", prompt="authentication resumed capture")
            hook("Stop")
            def resumed():
                with sqlite3.connect(project / ".trace/trace.db") as db:
                    return db.execute("SELECT count(*) FROM turns WHERE prompt='authentication resumed capture' AND ended_at IS NOT NULL").fetchone()[0] == 1
            wait_for(resumed, "recording resumed without restarting the daemon")
            run(project, "companions", "disable-auto")
            assert not run(project, "companions", "status", json_output=True)["automatic"]
            run(project, "companions", "enable-auto")
            assert run(project, "companions", "status", json_output=True)["automatic"]

            # Rebuild the same recovered history in a different checkout. The
            # existing sync protocol is tested separately; this isolates the
            # post-recovery rebuild and proves manual memories stay local.
            initialize(recovered, (project / "main.go").read_text())
            (recovered / ".trace").mkdir()
            source = sqlite3.connect((project / ".trace/trace.db").as_uri() + "?mode=ro", uri=True)
            target = sqlite3.connect(recovered / ".trace/trace.db")
            try:
                source.backup(target)
            finally:
                source.close()
                target.close()
            shutil.copytree(project / ".trace/objects", recovered / ".trace/objects")
            cold_hybrid = run(recovered, "context", "authentication", "--learned-model", "fixture:never-pull",
                              "--learned-hybrid", "--learned-endpoint", "http://127.0.0.1:1", json_output=True)["brain"]
            assert cold_hybrid["status"] == "missing_index" and cold_hybrid["retrieval"] == "hybrid_local_ollama", cold_hybrid
            assert cold_hybrid["learned"]["model_status"] == "not_probed" and not cold_hybrid["memories"], cold_hybrid
            report = run(recovered, "companions", "refresh", json_output=True)
            assert report["brain"]["status"] == report["graph"]["status"] == "ready", report
            recovery = run(recovered, "context", "authentication", "--path", "main.go", json_output=True)
            recovered_claims = json.loads(run(recovered, "brain", "facts", "query", "--subject", "project"))
            assert recovered_claims["result"]["facts"] == [], "local fact assertions were transferred"
            assert recovery["steps"] and any(m.get("turn_id") for m in recovery["brain"]["memories"]), recovery
            assert recovery["graph"]["repo"] == str(recovered), recovery
            assert not any(m["source"] == "manual" for m in recovery["brain"]["memories"]), "manual memories were transferred"
            # An unchanged import must preserve manual memory in the source.
            run(project, "companions", "refresh", json_output=True)
            source_context = run(project, "context", "authentication", json_output=True)
            assert any(m["source"] == "manual" for m in source_context["brain"]["memories"]), source_context
            workspace = json.loads(run(project, "brain", "workspace", "query", "authentication", "--databases",
                                       str(project / ".trace/brain/memory.db"), "--databases", str(recovered / ".trace/brain/memory.db")))
            assert workspace["partial"] is False and len(workspace["sources"]) == 2, workspace
            run(project, "brain", "forget", manual_id)
            assert json.loads(run(project, "brain", "facts", "query", "--subject", "project"))["result"]["facts"] == [], "forgotten evidence left fact content"
            assert json.loads(run(project, "brain", "facts", "query", "--subject", "project", "--evidence-mode", "captured"))["result"]["facts"] == [], "captured evidence survived forgetting its source"
            document.write_text("freshdocumentkeyword")
            refreshed = json.loads(run(project, "brain", "documents", "sync", "--root", str(private_docs)))
            assert refreshed["result"]["imported"] == 1, refreshed
            assert "localdocumentkeyword" not in run(project, "brain", "recall", "localdocumentkeyword")
            assert "freshdocumentkeyword" in run(project, "brain", "recall", "freshdocumentkeyword")
            office_before_failure = json.loads(run(project, "brain", "documents", "list", "--root", str(office_root)))
            write_docx(office_document, "freshdocxkeyword")
            (office_root / "zzz-bad.docx").write_bytes(b"not a ZIP")
            failed_office = subprocess.run([trace, "--repo", str(project), "brain", "documents", "sync", "--root", str(office_root), "--prune"], env=environment, text=True, capture_output=True, timeout=30)
            assert failed_office.returncode != 0, "invalid DOCX scan succeeded"
            assert json.loads(run(project, "brain", "documents", "list", "--root", str(office_root))) == office_before_failure
            assert "docx-private-keyword" in run(project, "brain", "recall", "docx-private-keyword")
            (office_root / "zzz-bad.docx").unlink()
            office_refresh = json.loads(run(project, "brain", "documents", "sync", "--root", str(office_root)))
            assert office_refresh["result"]["imported"] == 1 and "freshdocxkeyword" in run(project, "brain", "recall", "freshdocxkeyword"), office_refresh
            office_document.unlink()
            office_prune = json.loads(run(project, "brain", "documents", "sync", "--root", str(office_root), "--prune"))
            assert office_prune["result"]["pruned"] == 1 and "freshdocxkeyword" not in run(project, "brain", "recall", "freshdocxkeyword"), office_prune
            document.unlink()
            pruned = json.loads(run(project, "brain", "documents", "sync", "--root", str(private_docs), "--prune"))
            assert pruned["result"]["pruned"] == 1, pruned
            # Exercise the shipped CLI's offline trust/install/run/revoke flow.
            # The fixture key is ephemeral; no existing credential is accessed.
            plugin_bundle = temporary / "plugin-bundle"
            plugin_bundle.mkdir()
            generator = """import {generateKeyPairSync,sign,createHash} from 'node:crypto';
import {writeFileSync} from 'node:fs';import {join} from 'node:path';
const path=process.argv[1],keys=generateKeyPairSync('ed25519');
const binary=Buffer.from(process.argv[2],'base64');
const manifest={format:1,name:'example',publisher:'fixture',version:'1.0.0',os:process.platform,arch:process.arch==='x64'?'amd64':process.arch,sha256:createHash('sha256').update(binary).digest('hex'),bytes:binary.length};
const raw=Buffer.from(JSON.stringify(manifest));
writeFileSync(join(path,'publisher.pem'),keys.publicKey.export({type:'spki',format:'pem'}));
writeFileSync(join(path,'manifest.json'),raw);writeFileSync(join(path,'manifest.sig'),sign(null,raw,keys.privateKey).toString('base64'));writeFileSync(join(path,'plugin'),binary);
"""
            plugin_code = base64.b64encode(b'#!/bin/sh\nprintf \'%s\\n\' "$@"\n').decode()
            subprocess.run(["node", "--input-type=module", "-e", generator, str(plugin_bundle), plugin_code], check=True, cwd=temporary, env=environment, timeout=15)
            trusted = run(project, "plugin", "trust", "--publisher", "fixture", "--key", str(plugin_bundle / "publisher.pem"), json_output=True)
            assert trusted["trusted"], trusted
            installed = run(project, "plugin", "install", str(plugin_bundle), json_output=True)
            assert installed["verified"] and installed["executed"] is False and installed["network"] is False, installed
            assert run(project, "plugin", "run", "example", "--", "$(literal)", "--repo=literal") == "$(literal)\n--repo=literal\n"
            run(project, "plugin", "untrust", "fixture", json_output=True)
            verified_plugins = run(project, "plugin", "list", json_output=True)
            assert len(verified_plugins) == 1 and verified_plugins[0]["verified"] is False, verified_plugins
            run(project, "plugin", "remove", "example", json_output=True)
            run(project, "plugin", "prune", "example", json_output=True)
            with sqlite3.connect(project / ".trace/brain/memory.db") as db:
                assert db.execute("SELECT count(*) FROM memories WHERE id=?", (manual_id,)).fetchone()[0] == 0
                assert db.execute("SELECT count(*) FROM memory_revisions WHERE memory_id=?", (manual_id,)).fetchone()[0] == 0
            print("companions e2e passed: automatic refresh, local documents, temporal facts, memory lifecycle, federated retrieval, graph impact/snapshots/changes and Git commits, signed plugins, redaction, pause/resume and derived recovery")
        finally:
            for process in daemons:
                process.terminate()
                try:
                    process.communicate(timeout=10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.communicate(timeout=5)
                    raise AssertionError("test daemon did not shut down gracefully")


if __name__ == "__main__":
    main()
