package gitx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadWorktreeState(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string { return notesGit(t, root, args...) }
	gitIdentity(t)
	git("init", "-q", "-b", "main")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() WorktreeState {
		t.Helper()
		s, err := ReadWorktreeState(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	write("a.txt", "one\n")
	if s := read(); s.Clean || s.Head != "" {
		t.Fatalf("before the first commit: %+v", s)
	}
	write(".gitignore", "out/\n")
	git("add", ".")
	git("commit", "-qm", "base")
	clean := read()
	if !clean.Clean || clean.Head == "" {
		t.Fatalf("committed: %+v", clean)
	}
	if err := os.MkdirAll(filepath.Join(root, "out"), 0700); err != nil {
		t.Fatal(err)
	}
	write("out/coverage", "x")
	if s := read(); s != clean {
		t.Fatalf("an ignored file changed the state: %+v", s)
	}
	seen := map[string]string{clean.Fingerprint: "clean"}
	step := func(name string) {
		t.Helper()
		s := read()
		if other, dup := seen[s.Fingerprint]; dup || s.Clean {
			t.Fatalf("%s: %+v, same as %q", name, s, other)
		}
		seen[s.Fingerprint] = name
	}
	write("a.txt", "two\n")
	step("modified")
	write("a.txt", "six\n")
	step("modified again to the same size")
	git("add", "a.txt")
	step("staged")
	write("new file ", "n")
	step("untracked")
	write("new file ", "m")
	step("untracked content")
	git("add", ".")
	git("commit", "-qm", "next")
	if s := read(); !s.Clean || s.Fingerprint == clean.Fingerprint {
		t.Fatalf("a new commit must change the fingerprint: %+v", s)
	}
}

func TestCloneAtLeavesTheRepositoryAlone(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string { return notesGit(t, root, args...) }
	gitIdentity(t)
	git("init", "-q", "-b", "main")
	path := filepath.Join(root, "a.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-qm", "base")
	if err := os.WriteFile(path, []byte("edited\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := ReadWorktreeState(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	refs := git("for-each-ref")
	dir := t.TempDir()
	if err := CloneAt(t.Context(), root, before.Head, dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil || string(b) != "one\n" {
		t.Fatalf("clone has %q, %v", b, err)
	}
	after, err := ReadWorktreeState(t.Context(), root)
	if err != nil || after != before || git("for-each-ref") != refs || git("worktree", "list", "--porcelain") == "" {
		t.Fatalf("the repository changed: %+v, %v", after, err)
	}
}

func TestTrustedBase(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string { return notesGit(t, root, args...) }
	gitIdentity(t)
	git("init", "-q", "-b", "work")
	git("commit", "-q", "--allow-empty", "-m", "base")
	base, _ := Head(root)
	if sha, named, err := TrustedBase(root); err != nil || sha != base || named != "" {
		t.Fatalf("without a main branch: %s %q %v", sha, named, err)
	}
	git("branch", "main")
	git("commit", "-q", "--allow-empty", "-m", "feature")
	if sha, named, err := TrustedBase(root); err != nil || sha != base || named != "main" {
		t.Fatalf("with a main branch: %s %q %v", sha, named, err)
	}
	git("update-ref", "refs/remotes/origin/main", base)
	if sha, named, err := TrustedBase(root); err != nil || sha != base || named != "origin/main" {
		t.Fatalf("with a remote: %s %q %v", sha, named, err)
	}
}
