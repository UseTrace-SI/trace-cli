package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubPRPreviewAndExportUseTheSameCommits(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"app.go": baseGo})
	base := r.git("rev-parse", "HEAD")
	r.git("remote", "add", "origin", "https://github.com/fork/repo.git")
	r.git("remote", "add", "upstream", "git@github.com:Owner/Repo.git")
	r.git("switch", "-qc", "topic")
	r.agentTurn("recorded PR context", map[string]string{"app.go": baseGo + "\nfunc Topic() {}\n"})
	r.git("commit", "-qam", "feature")
	head := r.git("rev-parse", "HEAD")
	r.git("switch", "-q", "main")
	r.write("base-only.txt", "unrelated base branch change\n")
	r.git("add", "base-only.txt")
	r.git("commit", "-qm", "base branch advance")
	tip := r.git("rev-parse", "HEAD")
	r.write("app.go", "dirty version\n")
	pull := map[string]any{
		"number": 42, "body": "untrusted PR body",
		"base": map[string]any{"sha": tip, "repo": map[string]string{"full_name": "owner/Repo"}},
		"head": map[string]any{"sha": head, "repo": map[string]string{"full_name": "fork/repo"}},
	}
	event := map[string]any{
		"number": 42, "repository": map[string]string{"full_name": "OWNER/repo"}, "pull_request": pull,
	}
	writeMetadata := func(value any) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "pull request.json")
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	eventPath, restPath := writeMetadata(event), writeMetadata(pull)
	want := reviewPullRequest{Repository: "owner/repo", Number: 42, BaseTip: tip}
	for _, metadata := range []string{eventPath, restPath} {
		out, err := runReview(t, r.root, true, "--github-pr", metadata, "--no-launch", "--with-provenance")
		var result reviewReport
		if err != nil || json.Unmarshal([]byte(out), &result) != nil ||
			result.Revision == nil || result.Revision.Base != base || result.Revision.Head != head ||
			result.Revision.PullRequest == nil || *result.Revision.PullRequest != want || len(result.Results) != 1 {
			t.Fatalf("invalid PR preview: %v %s", err, out)
		}
		prompt := result.Results[0].Prompt
		for _, text := range []string{"func Topic()", "recorded PR context"} {
			if !strings.Contains(prompt, text) {
				t.Errorf("preview missing %q", text)
			}
		}
		for _, text := range []string{"unrelated base branch change", "dirty version", "untrusted PR body"} {
			if strings.Contains(out, text) {
				t.Errorf("preview included %q", text)
			}
		}
	}

	jsonOutput := true
	var output bytes.Buffer
	export := exportCommand(&r.root, &jsonOutput)
	export.SetOut(&output)
	export.SetArgs([]string{"--format", "pr-markdown", "--github-pr", eventPath})
	var report prRevisionExport
	if err := export.Execute(); err != nil || json.Unmarshal(output.Bytes(), &report) != nil ||
		report.Revision == nil || report.Revision.Base != base || report.Revision.Head != head ||
		report.Revision.PullRequest == nil || *report.Revision.PullRequest != want || len(report.Ranges) == 0 {
		t.Fatalf("invalid PR provenance export: %v %s", err, &output)
	}

	for _, args := range [][]string{{"--staged"}, {"--rev", "main...topic"}} {
		if _, err := runReview(t, r.root, true, append([]string{"--github-pr", eventPath, "--no-launch"}, args...)...); err == nil {
			t.Fatalf("accepted conflicting flags %v", args)
		}
	}
	shallow := filepath.Join(t.TempDir(), "shallow")
	r.git("clone", "-q", "--depth=1", "file://"+r.root, shallow)
	r.git("-C", shallow, "remote", "set-url", "origin", "https://github.com/owner/repo.git")
	if _, err := runReview(t, shallow, true, "--github-pr", eventPath, "--no-launch"); err == nil || !strings.Contains(err.Error(), "complete Git history") {
		t.Fatalf("shallow checkout: %v", err)
	}
	event["repository"] = map[string]string{"full_name": "fork/repo"}
	if _, err := runReview(t, r.root, true, "--github-pr", writeMetadata(event), "--no-launch"); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("mismatched event: %v", err)
	}
	pull["head"] = map[string]string{"sha": strings.Repeat("f", 40)}
	if _, err := runReview(t, r.root, true, "--github-pr", writeMetadata(pull), "--no-launch"); err == nil || !strings.Contains(err.Error(), "unavailable as a local commit") {
		t.Fatalf("missing PR head: %v", err)
	}
	r.git("remote", "remove", "upstream")
	if _, err := runReview(t, r.root, true, "--github-pr", restPath, "--no-launch"); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("wrong remote: %v", err)
	}
	if r.git("rev-parse", "HEAD") != tip || r.read("app.go") != "dirty version\n" {
		t.Fatal("review changed the checkout")
	}
}
