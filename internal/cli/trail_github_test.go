package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/review"
)

// githubTrailRepo creates a repository with a GitHub remote, a base commit and
// a topic commit, plus one trail row.
func githubTrailRepo(t *testing.T) (r *rewriteRepo, base, head string) {
	t.Helper()
	r = newRewriteRepo(t, map[string]string{"source.go": "package source\n\nfunc A() {}\n"})
	base = r.git("rev-parse", "HEAD")
	r.git("remote", "add", "upstream", "git@github.com:Owner/Repo.git")
	r.git("switch", "-qc", "topic")
	r.write("source.go", "package source\n\nfunc A() {}\n\nfunc B() {}\n")
	r.git("commit", "-qam", "feature")
	head = r.git("rev-parse", "HEAD")
	editEngine(t, r.root, func(e *engine.Engine) {
		if _, err := e.DB.Exec("INSERT INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at) VALUES('trail1','Rate limit','feature',0,0,1,'Protect the API','review',1)"); err != nil {
			t.Fatal(err)
		}
	})
	return r, base, head
}

func editEngine(t *testing.T, root string, fn func(*engine.Engine)) {
	t.Helper()
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	fn(e)
}

func insertGitHubFinding(t *testing.T, root string, f trailFinding) {
	t.Helper()
	editEngine(t, root, func(e *engine.Engine) {
		_, err := e.DB.Exec(`INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status,review_head,review_repository,review_pull_number,addressed_head,addressed_at)
VALUES('trail1',?,?,?,?,?,?,?,?,?,?,?)`, f.FindingID, f.Severity, f.Summary, f.File, f.Line, f.Status,
			f.ReviewHead, f.ReviewRepository, f.ReviewPullNumber, f.AddressedHead, f.AddressedAt)
		if err != nil {
			t.Fatal(err)
		}
	})
}

func storedGitHubFinding(t *testing.T, root, findingID string) trailFinding {
	t.Helper()
	var f trailFinding
	editEngine(t, root, func(e *engine.Engine) {
		var err error
		f, err = loadTrailFinding(e.DB.DB, "trail1", findingID)
		if err != nil {
			t.Fatal(err)
		}
	})
	return f
}

func writeJSONFile(t *testing.T, dir, name string, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func pullRequestMetadata(t *testing.T, dir, baseTip, head string) string {
	t.Helper()
	return writeJSONFile(t, dir, "pull-request.json", map[string]any{
		"number": 42,
		"base":   map[string]any{"sha": baseTip, "repo": map[string]string{"full_name": "owner/repo"}},
		"head":   map[string]string{"sha": head},
	})
}

// followUpReport writes a completed structured PR report that readPreviousReview
// accepts, with the given consolidated findings.
func followUpReport(t *testing.T, dir, base, head, baseTip, repository string, number int64, findings []review.Finding) string {
	t.Helper()
	if findings == nil {
		findings = []review.Finding{}
	}
	file, err := os.CreateTemp(dir, "follow-up-*.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	value := map[string]any{
		"protocol": 1,
		"revision": map[string]any{
			"base": base, "head": head,
			"pull_request": map[string]any{"repository": repository, "number": number, "base_tip": baseTip},
		},
		"coverage": map[string]any{"version": 1, "file_count": 1, "changes_sha256": strings.Repeat("a", 64)},
		"results":  []map[string]any{{"status": "completed", "findings": []any{}}},
		"findings": findings,
	}
	if err := json.NewEncoder(file).Encode(value); err != nil {
		t.Fatal(err)
	}
	return file.Name()
}

func threadsReply(head string, nodes ...map[string]any) []byte {
	data, err := json.Marshal(map[string]any{
		"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"headRefOid": head,
			"reviewThreads": map[string]any{
				"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
				"nodes":    nodes,
			},
		}}},
	})
	if err != nil {
		panic(err)
	}
	return data
}

func threadNode(id, path string, line, start, originalLine, originalStart any, resolved, outdated bool) map[string]any {
	return map[string]any{"id": id, "path": path, "line": line, "startLine": start,
		"originalLine": originalLine, "originalStartLine": originalStart,
		"isResolved": resolved, "isOutdated": outdated}
}

func mutationReply(threadID string, resolved bool) []byte {
	data, _ := json.Marshal(map[string]any{"data": map[string]any{"resolveReviewThread": map[string]any{
		"thread": map[string]any{"id": threadID, "isResolved": resolved},
	}}})
	return data
}

func pullRequestReply(base, head string) []byte {
	return []byte(`{"number":42,"base":{"sha":"` + base + `","repo":{"full_name":"owner/repo"}},"head":{"sha":"` + head + `"}}`)
}

// ghStub installs a fake gh that records its arguments and answers GraphQL
// queries, mutations and REST lookups from files.
type ghStub struct {
	t    *testing.T
	dir  string
	args string
}

func installGHStub(t *testing.T, threads, mutation, pr []byte) *ghStub {
	t.Helper()
	dir := t.TempDir()
	stub := &ghStub{t: t, dir: dir, args: filepath.Join(dir, "args")}
	files := map[string][]byte{"threads.json": threads, "mutation.json": mutation, "pr.json": pr}
	for name, data := range files {
		if data == nil {
			data = []byte("{}")
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
{
  printf '%s\n' "$@"
  printf '%s\n' '---'
} >> "$TRACE_TEST_GH_ARGS"
case "$*" in
  *graphql*)
    case "$*" in
      *mutation*) cat "$TRACE_TEST_GH_DIR/mutation.json" ;;
      *) cat "$TRACE_TEST_GH_DIR/threads.json" ;;
    esac ;;
  *) cat "$TRACE_TEST_GH_DIR/pr.json" ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACE_TEST_GH_ARGS", stub.args)
	t.Setenv("TRACE_TEST_GH_DIR", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return stub
}

func (s *ghStub) calls() string {
	data, err := os.ReadFile(s.args)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return string(data)
}

func (s *ghStub) reset() {
	if err := os.Remove(s.args); err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
}

func TestTrailFindingsGitHubMapsThreadsReadOnly(t *testing.T) {
	r, base, head := githubTrailRepo(t)
	root := r.root
	insertGitHubFinding(t, root, trailFinding{FindingID: "f1", Severity: "high", Summary: "Current", File: "source.go", Line: 3, Status: "open"})
	insertGitHubFinding(t, root, trailFinding{FindingID: "f2", Severity: "low", Summary: "Outdated", File: "source.go", Line: 5, Status: "open"})
	insertGitHubFinding(t, root, trailFinding{FindingID: "f3", Severity: "low", Summary: "Ambiguous", File: "source.go", Line: 7, Status: "open"})
	stub := installGHStub(t, threadsReply(head,
		threadNode("T1", "source.go", 3, nil, 3, nil, false, false),
		threadNode("T2", "source.go", nil, nil, 5, nil, true, true),
		threadNode("T3a", "source.go", 7, nil, 7, nil, false, false),
		threadNode("T3b", "source.go", 7, nil, 7, nil, false, false),
	), nil, nil)
	pr := pullRequestMetadata(t, t.TempDir(), base, head)
	out, err := runTrail(t, root, true, "findings", "github", "trail1", "--github-pr", pr)
	if err != nil {
		t.Fatalf("mapping: %v\n%s", err, out)
	}
	var matches []trailGitHubFinding
	if err := json.Unmarshal([]byte(out), &matches); err != nil || len(matches) != 3 {
		t.Fatalf("mapping output: %v %s", err, out)
	}
	if matches[0].Thread == nil || matches[0].Thread.ID != "T1" || matches[0].Match != "current" ||
		matches[1].Thread == nil || matches[1].Thread.ID != "T2" || matches[1].Match != "outdated" ||
		matches[2].Thread != nil || matches[2].Ambiguous != 2 {
		t.Fatalf("unexpected matches: %+v", matches)
	}
	if calls := stub.calls(); strings.Contains(calls, "mutation") || !strings.Contains(calls, "reviewThreads") {
		t.Fatalf("mapping changed GitHub or did not query threads: %s", calls)
	}
}

func TestTrailFindingAddressRequiresConfirmingFollowUp(t *testing.T) {
	r, base, head := githubTrailRepo(t)
	root := r.root
	finding := review.Finding{File: "source.go", StartLine: 1, Severity: "high", Title: "Hard-coded key"}
	findingID := trailFindingID(finding)
	insertGitHubFinding(t, root, trailFinding{FindingID: findingID, Severity: "high", Summary: "Hard-coded key",
		File: "source.go", Line: 1, Status: "open", ReviewHead: base, ReviewRepository: "owner/repo", ReviewPullNumber: 42})
	dir := t.TempDir()

	for _, tc := range []struct {
		name, want string
		path       string
	}{
		{"still reported", "still reports", followUpReport(t, dir, base, head, base, "owner/repo", 42, []review.Finding{finding})},
		{"other pull request", "different GitHub pull request", followUpReport(t, dir, base, head, base, "other/repo", 42, nil)},
		{"same head", "not a follow-up", followUpReport(t, dir, base, base, base, "owner/repo", 42, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := runTrail(t, root, true, "finding", "address", "trail1", findingID, "--review", tc.path); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("address accepted an invalid report: %v", err)
			}
		})
	}
	// A follow-up that did not see the finding's file cannot confirm it.
	r.write("other.go", "package source\n")
	r.git("add", "other.go")
	r.git("commit", "-qm", "unrelated")
	third := r.git("rev-parse", "HEAD")
	notCovering := followUpReport(t, dir, head, third, base, "owner/repo", 42, nil)
	if _, err := runTrail(t, root, true, "finding", "address", "trail1", findingID, "--review", notCovering); err == nil ||
		!strings.Contains(err.Error(), "did not cover") {
		t.Fatalf("addressed from a review that skipped the file: %v", err)
	}

	// A report from a diverged branch is not a follow-up either.
	confirming := followUpReport(t, dir, base, head, base, "owner/repo", 42, nil)
	out, err := runTrail(t, root, true, "finding", "address", "trail1", findingID, "--review", confirming)
	if err != nil {
		t.Fatalf("address: %v\n%s", err, out)
	}
	var change trailFindingLifecycle
	if err := json.Unmarshal([]byte(out), &change); err != nil || !change.Changed || change.Status != "addressed" ||
		change.PreviousStatus != "open" || change.AddressedHead != head {
		t.Fatalf("address change: %v %+v", err, change)
	}
	if stored := storedGitHubFinding(t, root, findingID); stored.Status != "addressed" || stored.AddressedHead != head || stored.AddressedAt == 0 {
		t.Fatalf("stored finding: %+v", stored)
	}
	// Repeating the same confirmation changes nothing.
	out, err = runTrail(t, root, true, "finding", "address", "trail1", findingID, "--review", confirming)
	if err != nil || !strings.Contains(out, `"unchanged":true`) {
		t.Fatalf("repeat address: %v %s", err, out)
	}
	// A resolved finding is final.
	if _, err := runTrail(t, root, false, "finding", "resolve", "trail1", findingID); err != nil {
		t.Fatal(err)
	}
	if _, err := runTrail(t, root, true, "finding", "address", "trail1", findingID, "--review", confirming); err == nil || !strings.Contains(err.Error(), "already resolved") {
		t.Fatalf("addressed a resolved finding: %v", err)
	}
}

func TestTrailFindingAddressRejectsUnrelatedHistory(t *testing.T) {
	r, base, head := githubTrailRepo(t)
	root := r.root
	finding := review.Finding{File: "source.go", StartLine: 1, Severity: "high", Title: "Hard-coded key"}
	findingID := trailFindingID(finding)
	insertGitHubFinding(t, root, trailFinding{FindingID: findingID, Severity: "high", Summary: "Hard-coded key",
		File: "source.go", Line: 1, Status: "open", ReviewHead: head, ReviewRepository: "owner/repo", ReviewPullNumber: 42})
	// A commit on a branch that does not contain the reviewed head.
	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("switch", "-q", "main")
	runGit("switch", "-qc", "diverged")
	if err := os.WriteFile(filepath.Join(root, "other.go"), []byte("package source\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "other.go")
	runGit("commit", "-qm", "diverged")
	diverged := runGit("rev-parse", "HEAD")
	report := followUpReport(t, t.TempDir(), head, diverged, base, "owner/repo", 42, nil)
	if _, err := runTrail(t, root, true, "finding", "address", "trail1", findingID, "--review", report); err == nil ||
		!strings.Contains(err.Error(), "not an ancestor") {
		t.Fatalf("accepted unrelated history: %v", err)
	}
}

func TestTrailFindingResolveGitHubNeedsEvidenceAndResolvesOutdatedThread(t *testing.T) {
	r, base, head := githubTrailRepo(t)
	root := r.root
	const findingID = "f1"
	insertGitHubFinding(t, root, trailFinding{FindingID: findingID, Severity: "high", Summary: "Current", File: "source.go", Line: 3,
		Status: "addressed", ReviewHead: base, ReviewRepository: "owner/repo", ReviewPullNumber: 42, AddressedHead: head, AddressedAt: 2})
	stub := installGHStub(t, threadsReply(head, threadNode("T1", "source.go", nil, nil, 3, nil, false, true)),
		mutationReply("T1", true), pullRequestReply(base, head))
	url := "https://github.com/owner/repo/pull/42"

	out, err := runTrail(t, root, true, "finding", "resolve-github", "trail1", findingID, "--github-pr-url", url, "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	var dry trailGitHubResolution
	if err := json.Unmarshal([]byte(out), &dry); err != nil || !dry.DryRun || dry.Changed || !dry.Outdated || dry.ThreadID != "T1" {
		t.Fatalf("dry run result: %v %+v", err, dry)
	}
	if calls := stub.calls(); strings.Contains(calls, "mutation") {
		t.Fatalf("dry run mutated GitHub: %s", calls)
	}

	stub.reset()
	out, err = runTrail(t, root, true, "finding", "resolve-github", "trail1", findingID, "--github-pr-url", url)
	if err != nil {
		t.Fatalf("resolve: %v\n%s", err, out)
	}
	var done trailGitHubResolution
	if err := json.Unmarshal([]byte(out), &done); err != nil || !done.Changed || !done.Resolved || done.PreviousResolved || done.ThreadID != "T1" {
		t.Fatalf("resolution result: %v %+v", err, done)
	}
	if calls := stub.calls(); !strings.Contains(calls, "mutation") || !strings.Contains(calls, "thread=T1") {
		t.Fatalf("no explicit mutation for T1: %s", calls)
	}

	// An open finding has no confirming follow-up review.
	editEngine(t, root, func(e *engine.Engine) {
		if _, err := e.DB.Exec("UPDATE trail_findings SET status='open', addressed_head='', addressed_at=0"); err != nil {
			t.Fatal(err)
		}
	})
	stub.reset()
	if _, err := runTrail(t, root, true, "finding", "resolve-github", "trail1", findingID, "--github-pr-url", url); err == nil ||
		!strings.Contains(err.Error(), "must mark it addressed") {
		t.Fatalf("resolved without evidence: %v", err)
	}
	if calls := stub.calls(); calls != "" {
		t.Fatalf("an unaddressed finding still called gh: %s", calls)
	}

	// A thread that is already resolved is reported, not mutated.
	editEngine(t, root, func(e *engine.Engine) {
		if _, err := e.DB.Exec("UPDATE trail_findings SET status='addressed', addressed_head=?", head); err != nil {
			t.Fatal(err)
		}
	})
	stub = installGHStub(t, threadsReply(head, threadNode("T1", "source.go", 3, nil, 3, nil, true, false)), mutationReply("T1", true), pullRequestReply(base, head))
	out, err = runTrail(t, root, true, "finding", "resolve-github", "trail1", findingID, "--github-pr-url", url)
	if err != nil || !strings.Contains(out, `"previous_resolved":true`) {
		t.Fatalf("already resolved thread: %v %s", err, out)
	}
	if calls := stub.calls(); strings.Contains(calls, "mutation") {
		t.Fatalf("resolved an already resolved thread: %s", calls)
	}

	// Ambiguous threads are refused.
	installGHStub(t, threadsReply(head,
		threadNode("T1", "source.go", 3, nil, 3, nil, false, false),
		threadNode("T2", "source.go", 3, nil, 3, nil, false, false)), mutationReply("T1", true), pullRequestReply(base, head))
	if _, err := runTrail(t, root, true, "finding", "resolve-github", "trail1", findingID, "--github-pr-url", url); err == nil ||
		!strings.Contains(err.Error(), "match finding") {
		t.Fatalf("ambiguous thread: %v", err)
	}

	// A pull request whose head moved cannot resolve threads against a
	// stale local snapshot.
	installGHStub(t, threadsReply(strings.Repeat("f", 40), threadNode("T1", "source.go", 3, nil, 3, nil, false, false)), mutationReply("T1", true), pullRequestReply(base, head))
	if _, err := runTrail(t, root, true, "finding", "resolve-github", "trail1", findingID, "--github-pr-url", url); err == nil ||
		!strings.Contains(err.Error(), "head moved") {
		t.Fatalf("moved head: %v", err)
	}
}

func TestMatchGitHubThreadPrefersUnresolvedAndUnique(t *testing.T) {
	f := trailFinding{File: "a.go", Line: 4}
	threads := []githubReviewThread{
		{ID: "resolved", Path: "a.go", Line: 4, Resolved: true},
		{ID: "other-file", Path: "b.go", Line: 4},
		{ID: "current", Path: "a.go", StartLine: 2, Line: 6},
	}
	thread, kind, ambiguous := matchGitHubThread(f, threads)
	if thread == nil || thread.ID != "current" || kind != "current" || ambiguous != 0 {
		t.Fatalf("match = %+v %q %d", thread, kind, ambiguous)
	}
	if thread, kind, ambiguous := matchGitHubThread(f, threads[1:2]); thread != nil || kind != "" || ambiguous != 0 {
		t.Fatalf("unrelated match = %+v %q %d", thread, kind, ambiguous)
	}
	if thread, kind, _ := matchGitHubThread(f, threads[:1]); thread == nil || thread.ID != "resolved" || kind != "current" {
		t.Fatalf("resolved fallback = %+v %q", thread, kind)
	}
	pathOnly := trailFinding{File: "a.go"}
	if thread, kind, _ := matchGitHubThread(pathOnly, []githubReviewThread{{ID: "p", Path: "a.go", Resolved: true}}); thread == nil || thread.ID != "p" || kind != "path" {
		t.Fatalf("path-only match = %+v %q", thread, kind)
	}
}
