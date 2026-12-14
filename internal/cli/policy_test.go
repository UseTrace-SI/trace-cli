package cli

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPolicyCheck(t *testing.T) {
	root, agentCommit := notesRepo(t)
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	// notesRepo's single commit adds an agent line to f.txt. Make it the
	// pull request: a base commit with the policy goes underneath it.
	git("checkout", "-q", "--orphan", "base")
	git("rm", "-q", "-r", "--cached", ".")
	if err := os.Remove(filepath.Join(root, "f.txt")); err != nil {
		t.Fatal(err)
	}
	write := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".trace-policy", "max-ai-share 30%\nrequire-review *.txt\n")
	git("add", ".trace-policy")
	git("commit", "-q", "-m", "policy")
	base := git("rev-parse", "HEAD")
	git("cherry-pick", "--allow-empty", agentCommit)
	// The pull request also tries to loosen its own policy.
	write(".trace-policy", "max-ai-share 100%\n")
	git("commit", "-q", "-am", "loosen the policy")
	head := git("rev-parse", "HEAD")
	_ = head

	jsonOut := false
	for _, bad := range [][]string{{"check"}, {"check", "--rev", "..HEAD"}, {"check", "--rev", base + "..HEAD", "--format", "xml"},
		{"check", "--rev", base + "..HEAD", "--policy", "x", "--policy-rev", "HEAD"}, {"check", "--rev", "HEAD~2"}} {
		if _, err := runTestCommand(t, policyCommand(&root, &jsonOut), bad...); err == nil || errors.As(err, new(policyGateExit)) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD")
	if !errors.As(err, new(policyGateExit)) || exitCode(err) != 2 {
		t.Fatalf("a broken policy must exit 2: %v\n%s", err, out)
	}
	for _, want := range []string{"FAIL max-ai-share 30%: AI wrote 1 of 3 added lines (33.3%), above 30%", "FAIL require-review *.txt: f.txt:2-2", "policy failed: 2 violations"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// The pull request's own looser policy is not used unless asked for.
	if out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--policy-rev", "HEAD"); err != nil {
		t.Fatalf("--policy-rev HEAD: %v\n%s", err, out)
	}
	strict := filepath.Join(t.TempDir(), "policy")
	if err := os.WriteFile(strict, []byte("require-review **\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--policy", strict, "--approved"); err != nil ||
		!strings.Contains(out, "policy passed") {
		t.Fatalf("--approved: %v\n%s", err, out)
	}
	if _, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", "HEAD~1", "--policy", strict); exitCode(err) != 2 {
		t.Fatalf("one commit: %v", err)
	}
	if _, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base); err == nil || !strings.Contains(err.Error(), "no base") {
		t.Fatalf("a root commit has no base: %v", err)
	}
	out, err = runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--format", "sarif")
	var sarif struct {
		Version string `json:"version"`
		Runs    []struct {
			Results []map[string]any `json:"results"`
		} `json:"runs"`
	}
	if exitCode(err) != 2 || json.Unmarshal([]byte(out), &sarif) != nil || sarif.Version != "2.1.0" || len(sarif.Runs[0].Results) != 2 {
		t.Fatalf("sarif: %v\n%s", err, out)
	}
	jsonOut = true
	out, err = runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD")
	var res struct {
		Passed     bool              `json:"passed"`
		Commits    int               `json:"commits"`
		Violations []json.RawMessage `json:"violations"`
	}
	if exitCode(err) != 2 || json.Unmarshal([]byte(out), &res) != nil || res.Passed || res.Commits != 2 || len(res.Violations) != 2 {
		t.Fatalf("json: %v\n%s", err, out)
	}
}
