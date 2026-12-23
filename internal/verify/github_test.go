package verify

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func githubDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func checkRun(id, suite, name, status, conclusion, sha string) string {
	return `{"id":` + id + `,"name":"` + name + `","head_sha":"` + sha + `","status":"` + status + `","conclusion":"` + conclusion +
		`","started_at":"2026-12-22T10:00:00Z","completed_at":"2026-12-22T10:01:00Z","html_url":"https://github.com/o/r/runs/` + id +
		`","check_suite":{"id":` + suite + `},"app":{"slug":"github-actions"}}`
}

func TestReadGitHubJudgesTheLatestAttempt(t *testing.T) {
	// Two pages, as --slurp prints them, newest first as GitHub lists them.
	dir := githubDir(t, map[string]string{
		"check-runs-" + revB + ".json": `[{"total_count":3,"check_runs":[` + checkRun("31", "2", "test", "completed", "success", revB) + `,` +
			checkRun("30", "2", "test", "completed", "failure", revB) + `]},{"total_count":3,"check_runs":[` + checkRun("40", "2", "trace", "in_progress", "", revB) + `]}]`,
		"statuses-" + revB + ".json": `[[{"id":5,"context":"legacy","state":"success","target_url":"javascript:alert(1)"},{"id":4,"context":"legacy","state":"failure"}]]`,
		"reviews.json":               `[[]]`,
		"threads.json":               `[{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"isResolved":true,"path":"a"},{"isResolved":false,"path":"b","line":3}]}}}}}]`,
	})
	g, err := ReadGitHub(dir, revB, "40")
	if err != nil || len(g.Problems) != 0 || !g.ChecksRead {
		t.Fatalf("read = %+v, %v", g, err)
	}
	v := Evaluate([]string{"test", "legacy"}, g.Runs, revB, Options{})
	if !v.Verified || v.Checks[0].Attempt != 2 || v.Checks[0].Run.URL != "https://github.com/o/r/runs/31" || v.Checks[1].Run.URL != "" {
		t.Fatalf("verdict = %+v", v)
	}
	if o := Observed([]string{"test", "legacy"}, g.Runs, revB, Options{}); len(o) != 0 {
		t.Fatalf("the reporting job is listed as a check: %+v", o)
	}
	if g.Approval.State != NoApproval || len(g.Threads.Unresolved) != 1 || g.Threads.Unresolved[0].Path != "b" {
		t.Fatalf("approval %+v, threads %+v", g.Approval, g.Threads)
	}
}

func TestGitHubConclusions(t *testing.T) {
	for in, want := range map[[2]string]State{
		{"completed", "success"}: Passed, {"completed", "failure"}: Failed, {"completed", "timed_out"}: Failed,
		{"completed", "skipped"}: Skipped, {"completed", "neutral"}: Skipped, {"completed", "cancelled"}: Cancelled,
		{"completed", "action_required"}: Pending, {"completed", "stale"}: Unverifiable, {"completed", "brand_new"}: Unverifiable,
		{"in_progress", ""}: Running, {"queued", ""}: Pending, {"waiting", ""}: Pending,
	} {
		if got := checkResult(in[0], in[1]); got != want {
			t.Errorf("%v = %s, want %s", in, got, want)
		}
	}
}

func TestGitHubWorkflowsWithOneJobName(t *testing.T) {
	runs := `{"total_count":2,"check_runs":[` + checkRun("30", "1", "test", "completed", "failure", revB) + `,` + checkRun("31", "2", "test", "completed", "success", revB) + `]}`
	state := func(files map[string]string) Check {
		t.Helper()
		files["check-runs-"+revB+".json"] = runs
		g, err := ReadGitHub(githubDir(t, files), revB, "")
		if err != nil {
			t.Fatal(err)
		}
		return Evaluate([]string{"test"}, g.Runs, revB, Options{}).Checks[0]
	}
	// Without workflow details two suites could be two workflows: both count.
	if c := state(map[string]string{}); c.State != Failed {
		t.Fatalf("unknown workflows = %+v", c)
	}
	// The same workflow started again replaces its earlier run.
	name := "workflow-runs-" + revB + ".json"
	if c := state(map[string]string{name: `{"workflow_runs":[{"check_suite_id":1,"workflow_id":7,"event":"push"},{"check_suite_id":2,"workflow_id":7,"event":"workflow_dispatch"}]}`}); c.State != Passed || c.Attempt != 2 {
		t.Fatalf("a second run of one workflow = %+v", c)
	}
	// A pull_request run tests the merge, which a push run does not.
	if c := state(map[string]string{name: `{"workflow_runs":[{"check_suite_id":1,"workflow_id":7,"event":"pull_request"},{"check_suite_id":2,"workflow_id":7,"event":"push"}]}`}); c.State != Failed || !c.Run.OnMerge {
		t.Fatalf("a failed merge test = %+v", c)
	}
}

func TestGitHubApproval(t *testing.T) {
	review := func(id, user, role, state, sha string) string {
		return `{"id":` + id + `,"user":{"login":"` + user + `"},"author_association":"` + role + `","state":"` + state + `","commit_id":"` + sha + `"}`
	}
	for _, tt := range []struct {
		name, want string
		reviews    []string
	}{
		{"nobody", NoApproval, nil},
		{"on this commit", Approved, []string{review("1", "ann", "MEMBER", "APPROVED", revB)}},
		{"on an older commit", ApprovalStale, []string{review("1", "ann", "MEMBER", "APPROVED", revA)}},
		{"by a stranger", NoApproval, []string{review("1", "eve", "NONE", "APPROVED", revB)}},
		{"by a past contributor", NoApproval, []string{review("1", "eve", "CONTRIBUTOR", "APPROVED", revB)}},
		{"dismissed", NoApproval, []string{review("1", "ann", "MEMBER", "APPROVED", revB), review("2", "ann", "MEMBER", "DISMISSED", revB)}},
		{"changes asked for after approving", ChangesRequested, []string{review("2", "ann", "OWNER", "CHANGES_REQUESTED", revB), review("1", "ann", "OWNER", "APPROVED", revB)}},
		{"one approves, one objects on an old commit", ChangesRequested, []string{review("1", "ann", "OWNER", "APPROVED", revB), review("2", "bob", "COLLABORATOR", "CHANGES_REQUESTED", revA)}},
		{"a comment does not undo an approval", Approved, []string{review("1", "ann", "MEMBER", "APPROVED", revB), review("2", "ann", "MEMBER", "COMMENTED", revB)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, err := parseReviews([]byte("["+strings.Join(tt.reviews, ",")+"]"), revB)
			if err != nil || a.State != tt.want {
				t.Fatalf("approval = %+v, %v; want %s", a, err, tt.want)
			}
		})
	}
}

func TestReadGitHubSaysWhatIsMissing(t *testing.T) {
	g, err := ReadGitHub(githubDir(t, nil), revB, "")
	if err != nil || g.ChecksRead || g.Approval.State != Unavailable || g.Threads.State != Unavailable || len(g.Problems) != 3 || len(g.Missing) != 3 {
		t.Fatalf("empty directory = %+v, %v", g, err)
	}
	g, err = ReadGitHub(githubDir(t, map[string]string{"check-runs-" + revB + ".json": `{"total_count":150,"check_runs":[]}`}), revB, "")
	if err != nil || !slices.ContainsFunc(g.Problems, func(p string) bool { return strings.Contains(p, "only some") }) || !slices.ContainsFunc(g.Missing, func(p string) bool { return strings.Contains(p, "only some") }) {
		t.Fatalf("truncated list = %+v, %v", g, err)
	}
	if _, err := ReadGitHub(githubDir(t, map[string]string{"check-runs-" + revB + ".json": `<html>`}), revB, ""); err == nil {
		t.Fatal("a broken answer must be an error")
	}
}
