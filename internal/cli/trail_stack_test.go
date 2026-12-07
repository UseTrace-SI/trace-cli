package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

// stackRepo records a parent commit on feature/x, a child on feature/y, and
// an unrelated commit on feature/z, then makes a trail covering the first two.
func stackRepo(t *testing.T) (r *rewriteRepo, trailID, base, parent, child, unrelated string) {
	t.Helper()
	r = newRewriteRepo(t, map[string]string{"a.go": "package a\n"})
	base = r.git("rev-parse", "HEAD")
	r.git("switch", "-qc", "feature/x")
	r.write("a.go", "package a\n\nfunc A() {}\n")
	r.git("commit", "-qam", "parent")
	parent = r.git("rev-parse", "HEAD")
	r.git("switch", "-qc", "feature/y")
	r.write("a.go", "package a\n\nfunc A() {}\n\nfunc B() {}\n")
	r.git("commit", "-qam", "child")
	child = r.git("rev-parse", "HEAD")
	r.git("switch", "-q", "main")
	r.git("switch", "-qc", "feature/z")
	r.write("z.go", "package z\n")
	r.git("add", "z.go")
	r.git("commit", "-qm", "unrelated")
	unrelated = r.git("rev-parse", "HEAD")
	r.git("switch", "-q", "feature/y")
	trailID = "trail1"
	editEngine(t, r.root, func(e *engine.Engine) {
		for i, sha := range []string{parent, child} {
			if _, err := e.DB.Exec(`INSERT INTO keyframes(id,seq,manifest_hash,git_head,tag,created_at)
SELECT ?,?,(SELECT manifest_hash FROM keyframes ORDER BY seq LIMIT 1),?,'turn',1`,
				[]string{"k1", "k2"}[i], i+1, sha); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.DB.Exec("INSERT INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at) VALUES(?,'Stack','feature',0,2,1,'','open',1)", trailID); err != nil {
			t.Fatal(err)
		}
	})
	return r, trailID, base, parent, child, unrelated
}

func pullRequestList(t *testing.T, base, parent, child, unrelated string) []byte {
	t.Helper()
	data, err := json.Marshal([]map[string]any{
		{"number": 43, "title": "Child", "state": "OPEN", "headRefName": "feature/y", "baseRefName": "feature/x", "headRefOid": child, "baseRefOid": parent, "url": "https://github.com/o/r/pull/43", "isDraft": false},
		{"number": 44, "title": "Unrelated", "state": "OPEN", "headRefName": "feature/z", "baseRefName": "main", "headRefOid": unrelated, "baseRefOid": base, "url": "https://github.com/o/r/pull/44", "isDraft": false},
		{"number": 42, "title": "Parent", "state": "OPEN", "headRefName": "feature/x", "baseRefName": "main", "headRefOid": parent, "baseRefOid": base, "url": "https://github.com/o/r/pull/42", "isDraft": false},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestTrailStackChainsPullRequests(t *testing.T) {
	r, trailID, base, parent, child, unrelated := stackRepo(t)
	stub := installGHStub(t, nil, nil, pullRequestList(t, base, parent, child, unrelated))
	out, err := runTrail(t, r.root, true, "stack", trailID)
	if err != nil {
		t.Fatalf("stack: %v\n%s", err, out)
	}
	var report trailStackReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if report.Source != "github" || report.Base != base || report.Head != child || len(report.Commits) != 3 {
		t.Fatalf("stack report = %+v", report)
	}
	if len(report.PullRequests) != 2 {
		t.Fatalf("stack pull requests = %+v", report.PullRequests)
	}
	pr42, pr43 := report.PullRequests[0], report.PullRequests[1]
	if pr42.Number != 42 || pr42.Depth != 0 || pr42.Parent != 0 || !pr42.InTrail {
		t.Fatalf("parent = %+v", pr42)
	}
	if pr43.Number != 43 || pr43.Depth != 1 || pr43.Parent != 42 || !pr43.InTrail {
		t.Fatalf("child = %+v", pr43)
	}
	calls := stub.calls()
	if !strings.Contains(calls, "pr\nlist") || strings.Contains(calls, "mutation") ||
		strings.Contains(calls, "merge") || strings.Contains(calls, "create") || strings.Contains(calls, "edit") {
		t.Fatalf("stack used unexpected gh calls:\n%s", calls)
	}
	out, err = runTrail(t, r.root, false, "stack", trailID)
	if err != nil || !strings.Contains(out, "#42") || !strings.Contains(out, "  #43") || strings.Contains(out, "#44") {
		t.Fatalf("stack text = %q, %v", out, err)
	}
}

func TestTrailStackDegradesWithoutGH(t *testing.T) {
	r, trailID, _, _, _, _ := stackRepo(t)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(dir, "git")); err != nil {
		t.Skipf("cannot stage a PATH without gh: %v", err)
	}
	t.Setenv("PATH", dir)
	out, err := runTrail(t, r.root, true, "stack", trailID)
	if err != nil {
		t.Fatalf("stack without gh: %v\n%s", err, out)
	}
	var report trailStackReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if report.Source != "local" || !strings.Contains(report.Note, "gh") || len(report.PullRequests) != 0 || len(report.Commits) != 3 {
		t.Fatalf("local stack = %+v", report)
	}
	out, err = runTrail(t, r.root, false, "stack", trailID)
	if err != nil || !strings.Contains(out, "Source: local") || !strings.Contains(out, "Commits:") {
		t.Fatalf("local stack text = %q, %v", out, err)
	}
}

func TestTrailStackLocalFlagSkipsGitHub(t *testing.T) {
	r, trailID, base, parent, child, unrelated := stackRepo(t)
	stub := installGHStub(t, nil, nil, pullRequestList(t, base, parent, child, unrelated))
	if _, err := runTrail(t, r.root, false, "stack", trailID, "--local"); err != nil {
		t.Fatal(err)
	}
	if calls := stub.calls(); calls != "" {
		t.Fatalf("--local called gh:\n%s", calls)
	}
}

func TestTrailStackWithoutRecordedCommits(t *testing.T) {
	root := trailRepo(t, 1)
	if _, err := runTrail(t, root, false, "create", "--title", "No commits"); err != nil {
		t.Fatal(err)
	}
	var trailID string
	editEngine(t, root, func(e *engine.Engine) {
		if err := e.DB.QueryRow("SELECT id FROM trails").Scan(&trailID); err != nil {
			t.Fatal(err)
		}
	})
	out, err := runTrail(t, root, true, "stack", trailID)
	if err != nil {
		t.Fatal(err)
	}
	var report trailStackReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Commits) != 0 || report.Note == "" || report.Source != "local" {
		t.Fatalf("empty stack = %+v", report)
	}
}

func TestStackPullRequestsIncludesParentAndCutsCycles(t *testing.T) {
	pulls := []trailStackPull{
		{Number: 42, HeadRef: "feature/x", BaseRef: "main", HeadSHA: "sha-parent", BaseSHA: "sha-base"},
		{Number: 43, HeadRef: "feature/y", BaseRef: "feature/x", HeadSHA: "sha-child", BaseSHA: "sha-parent"},
	}
	got := stackPullRequests(pulls, []trailStackCommit{{SHA: "sha-child"}}, nil)
	if len(got) != 2 || got[0].Number != 42 || got[0].InTrail || got[1].Number != 43 || got[1].Parent != 42 || got[1].Depth != 1 {
		t.Fatalf("chain = %+v", got)
	}

	cycle := []trailStackPull{
		{Number: 1, HeadRef: "a", BaseRef: "b", HeadSHA: "sha-a", BaseSHA: "sha-b"},
		{Number: 2, HeadRef: "b", BaseRef: "a", HeadSHA: "sha-b", BaseSHA: "sha-a"},
	}
	got = stackPullRequests(cycle, []trailStackCommit{{SHA: "sha-a"}}, nil)
	if len(got) != 2 {
		t.Fatalf("cycle = %+v", got)
	}
	for _, pr := range got {
		if pr.Depth > 1 {
			t.Fatalf("cycle depth = %+v", got)
		}
	}
}
