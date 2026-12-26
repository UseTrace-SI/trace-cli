package gitx

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	if s := read(); s.Clean || s.Head != "" || s.ChangedPath != "a.txt" {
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
	odd := " new file" // Windows would drop a space at the end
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
	write(odd, "n")
	step("untracked")
	write(odd, "m")
	step("untracked content")
	// A report that a command wrote is not an input of it.
	named := func(ignore ...string) WorktreeState {
		t.Helper()
		s, err := ReadWorktreeState(t.Context(), root, ignore...)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	without := named(odd)
	write(odd, "k")
	write("report.xml", "<a/>")
	if s := named("report.xml", odd); s != without || s.Clean || s.ChangedPath != "a.txt" {
		t.Fatalf("ignored files count: %+v, want %+v", s, without)
	}
	if named("report.xml") == without || named("a.txt", "file", odd, "report.xml") != without {
		t.Fatal("only untracked files with exactly this name may be ignored")
	}
	if err := os.Remove(filepath.Join(root, "report.xml")); err != nil {
		t.Fatal(err)
	}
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
	tipIs := func(want string) {
		t.Helper()
		if tip, err := TrustedTip(root); err != nil || tip != want {
			t.Errorf("trusted tip %s, %v; want %s", tip, err, want)
		}
	}
	base, _ := Head(root)
	if sha, named, err := TrustedBase(root); err != nil || sha != base || named != "" {
		t.Fatalf("without a main branch: %s %q %v", sha, named, err)
	}
	tipIs(base)
	git("branch", "main")
	git("commit", "-q", "--allow-empty", "-m", "feature")
	if sha, named, err := TrustedBase(root); err != nil || sha != base || named != "main" {
		t.Fatalf("with a main branch: %s %q %v", sha, named, err)
	}
	tipIs(base)
	git("update-ref", "refs/remotes/origin/main", base)
	if sha, named, err := TrustedBase(root); err != nil || sha != base || named != "origin/main" {
		t.Fatalf("with a remote: %s %q %v", sha, named, err)
	}
	// The branch goes on after the change has left it.
	next := git("commit-tree", "-p", base, "-m", "next", base+"^{tree}")
	git("update-ref", "refs/remotes/origin/main", next)
	if sha, _, err := TrustedBase(root); err != nil || sha != base {
		t.Fatalf("after the branch went on: %s %v", sha, err)
	}
	tipIs(next)
	if _, err := TrustedTip(t.TempDir()); err == nil {
		t.Error("a directory without commits has a trusted tip")
	}
}

func TestFilesAt(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string { return notesGit(t, root, args...) }
	gitIdentity(t)
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "empty")
	empty := git("rev-parse", "HEAD")
	want := []string{"a.txt", "dir/ü b.go"}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range want {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte("x\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-qm", "files")
	head := git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(root, "later.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := FilesAt(t.Context(), root, head); err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
	if got, err := FilesAt(t.Context(), root, empty); err != nil || len(got) != 0 {
		t.Errorf("an empty commit has %q, %v", got, err)
	}
	for _, rev := range []string{"HEAD", "", "--help", strings.Repeat("0", 40)} {
		if got, err := FilesAt(t.Context(), root, rev); err == nil {
			t.Errorf("%q gave %q", rev, got)
		}
	}
}

func TestFirstChangedPath(t *testing.T) {
	for status, want := range map[string]string{
		"?  new file\x00": " new file",
		"1 .M N... 100644 100644 100644 ab cd a file.go\x00":              "a file.go",
		"2 R. N... 100644 100644 100644 ab cd R100 dest.go\x00old.go\x00": "dest.go",
		"u UU N... 100644 100644 100644 100644 ab cd ef conflict.go\x00":  "conflict.go",
		"bad": "",
	} {
		if got := firstChangedPath(status); got != want {
			t.Errorf("%q: %q, want %q", status, got, want)
		}
	}
}
