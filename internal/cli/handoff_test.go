package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func gitStatus(t *testing.T, root string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", root, "status", "--porcelain", "--untracked-files=all").CombinedOutput()
	if err != nil {
		t.Fatalf("git status: %v: %s", err, out)
	}
	return string(out)
}

func runHandoff(t *testing.T, root string, args ...string) map[string]any {
	t.Helper()
	jsonOutput := true
	cmd := handoffCommand(&root, &jsonOutput)
	cmd.SetArgs(args)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("handoff %v: %v", args, err)
	}
	var result map[string]any
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	return result
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	want = testpath.Perm(want)
	if runtime.GOOS == "windows" && info.IsDir() {
		want = 0777
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode %o, want %o", path, got, want)
	}
}

// trace handoff used to write the history bundle and a world-readable
// context file into the repository root, where git add -A would commit them.
func TestHandoffKeepsFilesOutOfWorktree(t *testing.T) {
	root := competitiveRepo(t)
	// Commands resolve the repository root, so on macOS /var becomes /private/var.
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := addExclude(root); err != nil {
		t.Fatal(err)
	}
	before := gitStatus(t, root)
	result := runHandoff(t, root)
	bundle, context := result["path"].(string), result["context"].(string)
	handoffs := filepath.Join(root, ".trace", "handoff")
	if filepath.Dir(bundle) != filepath.Dir(context) || filepath.Dir(filepath.Dir(bundle)) != handoffs {
		t.Fatalf("handoff files outside .trace/handoff: %q %q", bundle, context)
	}
	assertMode(t, filepath.Dir(bundle), 0700)
	assertMode(t, bundle, 0600)
	assertMode(t, context, 0600)
	if b, err := os.ReadFile(context); err != nil || !strings.HasPrefix(string(b), "# Trace handoff context\n") {
		t.Fatalf("context: %q %v", b, err)
	}
	for _, name := range []string{"trace-handoff.tar.gz", "trace-handoff-context.md"} {
		if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("%s written into the worktree: %v", name, err)
		}
	}
	if after := gitStatus(t, root); after != before {
		t.Fatalf("git status changed:\nbefore %q\nafter  %q", before, after)
	}
	// A second handoff gets its own directory.
	if again := runHandoff(t, root); again["path"] == bundle {
		t.Fatal("second handoff overwrote the first")
	}
}

func TestHandoffExplicitWorktreePathIsExcluded(t *testing.T) {
	root := competitiveRepo(t)
	if err := addExclude(root); err != nil {
		t.Fatal(err)
	}
	before := gitStatus(t, root)
	if err := os.MkdirAll(filepath.Join(root, "out dir"), 0755); err != nil {
		t.Fatal(err)
	}
	result := runHandoff(t, root, "--out", filepath.Join(root, "out dir", "h[1].tar.gz"))
	if want := filepath.Join(root, "out dir", "h[1]-context.md"); result["context"] != want {
		t.Fatalf("context = %v, want %s", result["context"], want)
	}
	assertMode(t, result["path"].(string), 0600)
	assertMode(t, result["context"].(string), 0600)
	if after := gitStatus(t, root); after != before {
		t.Fatalf("explicit handoff output is not excluded:\nbefore %q\nafter  %q", before, after)
	}
	// Running it again does not repeat the exclude lines.
	runHandoff(t, root, "--out", filepath.Join(root, "out dir", "h[1].tar.gz"))
	exclude, err := gitExcludePath(root)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exclude)
	if err != nil || strings.Count(string(b), "/out dir/h\\[1].tar.gz\n") != 1 || strings.Count(string(b), "/out dir/h\\[1]-context.md\n") != 1 {
		t.Fatalf("exclude file: %q %v", b, err)
	}
}

func TestHandoffOutsideWorktreeLeavesExcludeAlone(t *testing.T) {
	root := competitiveRepo(t)
	if err := addExclude(root); err != nil {
		t.Fatal(err)
	}
	exclude, err := gitExcludePath(root)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(exclude)
	out := filepath.Join(t.TempDir(), "handoff.tgz")
	result := runHandoff(t, root, "--out", out)
	if result["context"] != filepath.Join(filepath.Dir(out), "handoff-context.md") {
		t.Fatalf("context = %v", result["context"])
	}
	if after, _ := os.ReadFile(exclude); !bytes.Equal(before, after) {
		t.Fatalf("exclude changed for a path outside the repository: %q", after)
	}
}

func TestGitignoreEscape(t *testing.T) {
	for in, want := range map[string]string{
		"a.tar.gz":   "a.tar.gz",
		"a*b?[c]\\d": `a\*b\?\[c]\\d`,
		"trailing  ": `trailing\ \ `,
	} {
		if got := gitignoreEscape(in); got != want {
			t.Errorf("gitignoreEscape(%q) = %q, want %q", in, got, want)
		}
	}
}
