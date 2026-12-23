package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPolicyJudgesLinesWrittenInAMerge(t *testing.T) {
	root, agent := notesRepo(t)
	jsonOut := false
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(base string) (string, error) {
		return runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD")
	}
	git("checkout", "-q", "--orphan", "base")
	git("rm", "-q", "-r", "--cached", ".")
	if err := os.Remove(filepath.Join(root, "f.txt")); err != nil {
		t.Fatal(err)
	}
	write(".trace-policy", "forbid-agent claude-code\n")
	git("add", ".trace-policy")
	git("commit", "-qm", "policy")
	base := git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "side", base)
	write("side.txt", "side\n")
	git("add", "side.txt")
	git("commit", "-qm", "side")
	git("checkout", "-q", "-b", "pr", base)
	write("pr.txt", "pr\n")
	git("add", "pr.txt")
	git("commit", "-qm", "pr")
	before := git("rev-parse", "HEAD")

	git("merge", "-q", "--no-ff", "-m", "clean merge", "side")
	if out, err := check(base); err != nil {
		t.Fatalf("a merge that adds nothing itself: %v\n%s", err, out)
	}
	git("reset", "-q", "--hard", before)
	git("merge", "-q", "--no-ff", "--no-commit", "side")
	write("f.txt", "header\nagent line\n")
	git("add", "f.txt")
	git("commit", "-qm", "merge")
	if out, err := check(base); err == nil || !strings.Contains(out, "f.txt") {
		t.Fatalf("the merge adds a forbidden agent's line: %v\n%s", err, out)
	}
	// The same content that a parent brings in is that commit's, not the merge's.
	git("reset", "-q", "--hard", before)
	git("merge", "-q", "--no-ff", "-m", "merge the agent's branch", "--allow-unrelated-histories", agent)
	out, err := check(before)
	if err == nil || strings.Contains(out, git("rev-parse", "--short=7", "HEAD")) {
		t.Fatalf("a line of a merged commit: %v\n%s", err, out)
	}
}
