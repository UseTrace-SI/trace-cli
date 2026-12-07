package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFollowUpReviewVerifiesSavedCoverageAndChains(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"first.go": baseGo, "second.go": baseGo, "REVIEW.md": "Stable base criteria.\n"})
	base := r.git("rev-parse", "HEAD")
	r.git("remote", "add", "origin", "git@github.com:owner/repo.git")
	r.git("switch", "-qc", "topic")
	r.write("first.go", baseGo+"\nfunc PriorWork() {}\n")
	r.write("REVIEW.md", "PR-authored replacement criteria.\n")
	r.git("commit", "-qam", "first reviewable change")
	first := r.git("rev-parse", "HEAD")
	writeFile := func(name, text string) string {
		t.Helper()
		file := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	metadata := func(number int, tip, head string) string {
		t.Helper()
		value := map[string]any{
			"number": number, "base": map[string]any{"sha": tip, "repo": map[string]string{"full_name": "owner/repo"}},
			"head": map[string]string{"sha": head},
		}
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return writeFile("pr.json", string(data))
	}
	installReviewStubs(t, map[string]string{"codex.reviewer": `{"findings":[]}`})
	completed := func(pr string, flags ...string) (string, reviewReport) {
		t.Helper()
		args := append([]string{"--github-pr", pr, "--agent", "codex", "--structured"}, flags...)
		text, err := runReview(t, r.root, true, args...)
		var report reviewReport
		if err != nil || json.Unmarshal([]byte(text), &report) != nil || report.Coverage == nil {
			t.Fatalf("expected a completed baseline report: %v %s", err, text)
		}
		return writeFile("review.json", text), report
	}
	pr := metadata(42, base, first)
	firstReport, firstReview := completed(pr)
	if firstReview.Coverage.Files != 2 || firstReview.Revision.Base != base {
		t.Fatalf("incorrect baseline: %+v", firstReview)
	}
	info, err := runReview(t, r.root, true, "--github-pr", pr, "--since-review", firstReport, "--no-launch")
	var unchanged reviewReport
	if err != nil || json.Unmarshal([]byte(info), &unchanged) != nil || unchanged.Status != "unchanged" || len(unchanged.Results) != 0 {
		t.Fatalf("unchanged follow-up launched or missed the status: %v %s", err, info)
	}
	r.git("switch", "-q", "main")
	r.write("upstream-only.txt", "base branch moved\n")
	r.git("add", "upstream-only.txt")
	r.git("commit", "-qm", "advance base without changing the merge base")
	baseTip := r.git("rev-parse", "HEAD")
	r.git("switch", "-q", "topic")
	r.write("second.go", baseGo+"\nfunc FollowUpWork() {}\n")
	r.git("commit", "-qam", "second reviewable change")
	second := r.git("rev-parse", "HEAD")
	pr2 := metadata(42, baseTip, second)
	args := []string{"--github-pr", pr2, "--since-review", firstReport, "--no-launch", "--rules", "REVIEW.md"}
	text, err := runReview(t, r.root, true, args...)
	var preview reviewReport
	if err != nil || json.Unmarshal([]byte(text), &preview) != nil || preview.Revision == nil ||
		preview.Revision.Base != first || preview.Revision.Head != second || preview.Revision.PullRequest.BaseTip != baseTip ||
		preview.Revision.FollowUp == nil || preview.Revision.FollowUp.PullRequestBase != base ||
		preview.Criteria == nil || !equalCriteria(preview.Criteria, reviewCriteriaSource{Path: "REVIEW.md", Commit: base}) ||
		preview.Preview == nil || preview.Preview.FileCount != 1 || preview.Preview.Files[0].Path != "second.go" {
		t.Fatalf("incorrect preview revisions or scope: %v %s", err, text)
	}
	if strings.Contains(text, "PriorWork") || strings.Contains(text, "PR-authored replacement") || strings.Contains(text, "upstream-only") ||
		!strings.Contains(text, "FollowUpWork") || !strings.Contains(text, "Stable base criteria") {
		t.Fatalf("follow-up included previously reviewed or upstream-only content: %s", text)
	}
	nextReport, secondReview := completed(pr2, "--since-review", firstReport)
	if secondReview.Coverage.Files != 3 || secondReview.Revision.Base != first {
		t.Fatalf("the full baseline coverage was not carried forward: %+v", secondReview)
	}
	r.write("third.go", baseGo+"\nfunc AnotherChange() {}\n")
	r.git("add", "third.go")
	r.git("commit", "-qm", "third reviewable change")
	third := r.git("rev-parse", "HEAD")
	pr3 := metadata(42, baseTip, third)
	_, chained := completed(pr3, "--since-review", nextReport)
	if chained.Coverage.Files != 4 || chained.Revision.Base != second {
		t.Fatalf("follow-up did not chain from the last reviewed head: %+v", chained)
	}
	for _, test := range []struct{ pr, report, message string }{
		{metadata(43, baseTip, third), firstReport, "different GitHub pull request"},
		{pr3, writeFile("preview.json", text), "completed, unscoped"},
	} {
		out, err := runReview(t, r.root, true, "--github-pr", test.pr, "--since-review", test.report, "--no-launch")
		if err == nil || !strings.Contains(err.Error(), test.message) || out != "" {
			t.Fatalf("invalid earlier report was accepted: %v %s", err, out)
		}
	}
	r.write(".traceignore", "first.go\n")
	if _, err := runReview(t, r.root, true, "--github-pr", pr3, "--since-review", firstReport, "--no-launch"); err == nil ||
		!strings.Contains(err.Error(), "review coverage changed") {
		t.Fatalf("changed coverage accepted: %v", err)
	}
	if err := os.Remove(filepath.Join(r.root, ".traceignore")); err != nil {
		t.Fatal(err)
	}
	r.write(".gitattributes", "first.go binary\n")
	if _, err := runReview(t, r.root, true, "--github-pr", pr3, "--since-review", firstReport, "--no-launch"); err == nil ||
		!strings.Contains(err.Error(), "review coverage changed") {
		t.Fatalf("changed diff classification accepted: %v", err)
	}
	if err := os.Remove(filepath.Join(r.root, ".gitattributes")); err != nil {
		t.Fatal(err)
	}
	r.git("switch", "-qc", "rewritten", base)
	r.write("second.go", baseGo+"\nfunc RewrittenWork() {}\n")
	r.git("commit", "-qam", "rewritten branch head")
	rewritten := r.git("rev-parse", "HEAD")
	if _, err := runReview(t, r.root, true, "--github-pr", metadata(42, baseTip, rewritten), "--since-review", firstReport, "--no-launch"); err == nil ||
		!strings.Contains(err.Error(), "history was rewritten") {
		t.Fatalf("rewritten history accepted: %v", err)
	}
	r.git("switch", "-q", "topic")
	r.git("merge", "--no-ff", "--no-edit", "main")
	merged := r.git("rev-parse", "HEAD")
	if _, err := runReview(t, r.root, true, "--github-pr", metadata(42, baseTip, merged), "--since-review", firstReport, "--no-launch"); err == nil ||
		!strings.Contains(err.Error(), "merge base changed") {
		t.Fatalf("changed merge base accepted: %v", err)
	}

	r.git("switch", "-qc", "policy", base)
	r.write(".traceignore", "second.go\n")
	r.git("add", ".traceignore")
	r.git("commit", "-qm", "add policy in the first head")
	policyHead := r.git("rev-parse", "HEAD")
	policyReport, _ := completed(metadata(44, base, policyHead))
	r.git("rm", ".traceignore")
	r.write("second.go", baseGo+"\nfunc ExcludedFromEarlierSnapshot() {}\n")
	r.git("commit", "-qam", "remove policy and change a previously protected file")
	newPolicyHead := r.git("rev-parse", "HEAD")
	if _, err := runReview(t, r.root, true, "--github-pr", metadata(44, base, newPolicyHead), "--since-review", policyReport, "--no-launch"); err == nil ||
		!strings.Contains(err.Error(), "previous head's exclusions") {
		t.Fatalf("a new change hidden by the previous head policy was accepted: %v", err)
	}
}
