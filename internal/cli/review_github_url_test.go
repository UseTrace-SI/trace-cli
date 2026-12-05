package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubPRURLParsing(t *testing.T) {
	for _, value := range []string{
		"https://github.com/Owner/repo/pull/42",
		" https://GITHUB.com/Owner/repo/pull/42/ ",
		"https://github.com/Owner/repo/pull/42/files?view=split#diff-a",
		"https://github.com/Owner/repo/pull/42/commits",
	} {
		repository, number, err := parseGitHubPRURL(value)
		if err != nil || repository != "Owner/repo" || number != 42 {
			t.Errorf("%q: %s #%d, %v", value, repository, number, err)
		}
	}
	for _, value := range []string{
		"http://github.com/owner/repo/pull/42",
		"https://github.com.example/owner/repo/pull/42",
		"https://github.com:443/owner/repo/pull/42",
		"https://user@github.com/owner/repo/pull/42",
		"https://github.com/owner/../pull/42",
		"https://github.com/owner%2Frepo/repo/pull/42",
		"https://github.com/owner/repo/issues/42",
		"https://github.com/owner/repo/pull/42/files/other",
		"https://github.com/owner/repo/pull/+42",
		"https://github.com/owner/repo/pull/9007199254740992",
	} {
		if _, _, err := parseGitHubPRURL(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestGitHubPRURLReviewAndExportUseVerifiedLocalCommits(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"app.go": baseGo})
	base := r.git("rev-parse", "HEAD")
	r.git("remote", "add", "upstream", "git@github.com:Owner/Repo.git")
	r.git("switch", "-qc", "topic")
	r.agentTurn("recorded review context", map[string]string{"app.go": baseGo + "\nfunc Feature() {}\n"})
	r.git("commit", "-qam", "feature")
	head := r.git("rev-parse", "HEAD")
	r.git("switch", "-q", "main")
	r.write("base-only.txt", "base branch change\n")
	r.git("add", "base-only.txt")
	r.git("commit", "-qm", "base branch advance")
	tip := r.git("rev-parse", "HEAD")
	r.write("app.go", "dirty worktree\n")

	stubs := t.TempDir()
	argsPath := filepath.Join(stubs, "args")
	replyPath := filepath.Join(stubs, "reply")
	t.Setenv("PATH", stubs+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TRACE_TEST_GH_ARGS", argsPath)
	t.Setenv("TRACE_TEST_GH_REPLY", replyPath)
	if err := os.WriteFile(filepath.Join(stubs, "gh"), []byte(`#!/bin/sh
printf '%s\n' "$@" > "$TRACE_TEST_GH_ARGS"
[ "$GH_PROMPT_DISABLED" = 1 ] && [ "$GH_TELEMETRY" = 0 ] || exit 2
if [ "$TRACE_TEST_GH_FAIL" = 1 ]; then
    printf '%s\n' 'private-helper-stderr' >&2
    exit 3
fi
cat "$TRACE_TEST_GH_REPLY"
`), 0700); err != nil {
		t.Fatal(err)
	}
	pr := githubPRResponse{Number: 42}
	pr.Base.Repository.Name, pr.Base.SHA, pr.Head.SHA = "OWNER/Repo", tip, head
	writeReply := func(raw []byte) {
		t.Helper()
		if err := os.WriteFile(replyPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	saveReply := func() {
		t.Helper()
		raw, err := json.Marshal(pr)
		if err != nil {
			t.Fatal(err)
		}
		writeReply(raw)
	}
	saveReply()

	url := "https://github.com/owner/repo/pull/42/files?private_query=value#diff-id"
	flags := []string{"--github-pr-url", url, "--no-launch", "--with-provenance"}
	out, err := runReview(t, r.root, true, flags...)
	var preview reviewReport
	if err != nil || json.Unmarshal([]byte(out), &preview) != nil || preview.Revision == nil ||
		preview.Revision.Base != base || preview.Revision.Head != head || preview.Revision.PullRequest == nil ||
		*preview.Revision.PullRequest != (reviewPullRequest{Repository: "owner/repo", Number: 42, BaseTip: tip}) {
		t.Fatalf("invalid preview: %v %s", err, out)
	}
	if strings.Contains(out, "dirty worktree") || !strings.Contains(out, "recorded review context") {
		t.Fatalf("preview used wrong evidence: %s", out)
	}
	if args, _ := os.ReadFile(argsPath); string(args) != "api\n--hostname\ngithub.com\n--method\nGET\nrepos/owner/repo/pulls/42\n" {
		t.Fatalf("unexpected GitHub request: %q", args)
	}
	var output bytes.Buffer
	jsonOutput := true
	export := exportCommand(&r.root, &jsonOutput)
	export.SetOut(&output)
	export.SetArgs([]string{"--format", "pr-markdown", "--github-pr-url", url})
	var report prRevisionExport
	if err := export.Execute(); err != nil || json.Unmarshal(output.Bytes(), &report) != nil ||
		report.Revision == nil || report.Revision.Base != base || report.Revision.Head != head ||
		report.Revision.PullRequest == nil || *report.Revision.PullRequest != *preview.Revision.PullRequest || len(report.Ranges) == 0 {
		t.Fatalf("invalid attribution export: %v %s", err, &output)
	}

	for _, check := range []struct {
		name, want string
		number     int64
		repo, head string
	}{
		{"different PR", "differs from", 43, "owner/repo", head},
		{"different repo", "differs from", 42, "fork/repo", head},
		{"missing head", "unavailable as a local commit", 42, "owner/repo", strings.Repeat("f", 40)},
	} {
		t.Run(check.name, func(t *testing.T) {
			pr.Number, pr.Base.Repository.Name, pr.Head.SHA = check.number, check.repo, check.head
			saveReply()
			if _, err := runReview(t, r.root, true, flags...); err == nil || !strings.Contains(err.Error(), check.want) {
				t.Fatalf("invalid PR response was accepted: %v", err)
			}
		})
	}
	writeReply(bytes.Repeat([]byte(" "), maxGitHubPRMetadata+1))
	if _, err := runReview(t, r.root, true, flags...); err == nil || !strings.Contains(err.Error(), "exceeds 1 MiB") {
		t.Fatalf("oversized response was accepted: %v", err)
	}
	t.Setenv("TRACE_TEST_GH_FAIL", "1")
	if _, err := runReview(t, r.root, true, flags...); err == nil || !strings.Contains(err.Error(), "lookup failed") ||
		strings.Contains(err.Error(), "private-helper-stderr") {
		t.Fatalf("unexpected GitHub failure: %v", err)
	}
	if err := os.Remove(argsPath); err != nil {
		t.Fatal(err)
	}
	pr.Base.Repository.Name, pr.Head.SHA = "owner/repo", head
	saveReply()
	if _, err := runReview(t, r.root, true, "--github-pr", replyPath, "--no-launch"); err != nil {
		t.Fatalf("saved JSON should work with an unavailable GitHub helper: %v", err)
	}
	if _, err := runReview(t, r.root, true, append([]string{"--github-pr", replyPath}, flags...)...); err == nil {
		t.Fatal("accepted two GitHub PR sources")
	}
	if _, err := runReview(t, r.root, true, "--github-pr-url", "https://github.com/other/repo/pull/42", "--no-launch"); err == nil ||
		!strings.Contains(err.Error(), "does not match any local GitHub fetch remote") {
		t.Fatalf("wrong checkout: %v", err)
	}
	if _, err := os.Stat(argsPath); !os.IsNotExist(err) {
		t.Fatalf("offline, conflicting, or unmatched command executed gh: %v", err)
	}
	if r.git("rev-parse", "HEAD") != tip || r.read("app.go") != "dirty worktree\n" {
		t.Fatal("review changed the checkout")
	}
}
