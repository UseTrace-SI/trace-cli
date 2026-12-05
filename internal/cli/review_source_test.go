package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewSourceUsesExactCommitsAndAllExclusions(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{
		".traceignore":      "merge-only.ts\n",
		".gitattributes":    "*.ts -text\n",
		"src/with space.ts": "base first\r\nbase second\r\n",
		"merge-only.ts":     "merge policy private\n",
		"base-only.ts":      "base policy private\n",
		"head-only.ts":      "head policy private\n",
		"checkout-only.ts":  "current policy private\n",
		"binary.ts":         "a\x00b\n",
		"bare-cr.ts":        "a\rb\n",
	})
	policy := r.git("rev-parse", "HEAD")
	r.write(".traceignore", "base-only.ts\n")
	if err := os.Symlink("head-only.ts", filepath.Join(r.root, "alias.ts")); err != nil {
		t.Fatal(err)
	}
	r.git("add", ".traceignore", "alias.ts")
	r.git("commit", "-qm", "base")
	base := r.git("rev-parse", "HEAD")
	r.write(".traceignore", "head-only.ts\n")
	r.write("src/with space.ts", "head first\r\nhead second\r\n")
	r.git("commit", "-qam", "head")
	head := r.git("rev-parse", "HEAD")
	r.git("replace", head, base)
	r.write("src/with space.ts", "dirty worktree")
	r.write(".traceignore", "checkout-only.ts\n")
	run := func(side, file, line, baseID string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		command := reviewSourceCommand(&r.root)
		command.SetOut(&out)
		command.SetErr(&bytes.Buffer{})
		command.SilenceErrors, command.SilenceUsage = true, true
		command.SetArgs([]string{"--base=" + baseID, "--head=" + head, "--review-policy-rev=" + policy, "--side=" + side, "--line=" + line, "--", file})
		err := command.Execute()
		return out.String(), err
	}
	for _, side := range []string{"base", "head"} {
		output, err := run(side, "src/with space.ts", "2", base)
		var source committedReviewSource
		commit := map[string]string{"base": base, "head": head}[side]
		if err != nil || json.Unmarshal([]byte(output), &source) != nil || source != (committedReviewSource{
			Protocol: 1, Commit: commit, Path: "src/with space.ts", Line: 2, Text: side + " first\r\n" + side + " second\r\n",
		}) {
			t.Fatalf("%s did not use the Git blob: %v %q", side, err, output)
		}
	}
	for _, file := range []string{"merge-only.ts", "base-only.ts", "head-only.ts", "checkout-only.ts",
		".env", "alias.ts", "binary.ts", "bare-cr.ts", "../outside.ts"} {
		if output, err := run("head", file, "1", base); err == nil || output != "" {
			t.Fatalf("unexpected source for %q: %v %q", file, err, output)
		}
	}
	if output, err := run("head", "src/with space.ts", "3", base); err == nil || !strings.Contains(err.Error(), "line is absent") || output != "" {
		t.Fatalf("nonexistent line: %v %q", err, output)
	}
	if output, err := run("head", "src/with space.ts", "2", "HEAD"); err == nil || output != "" {
		t.Fatalf("mutable revision accepted: %v %q", err, output)
	}
}
