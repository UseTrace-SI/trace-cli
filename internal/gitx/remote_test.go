package gitx

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRemotes(t *testing.T) {
	bare, a, b, base := twoClones(t)
	ctx := t.Context()
	notesGit(t, a, "remote", "add", "upstream", "https://github.com/acme/shop.git")
	notesGit(t, a, "config", "url."+bare+".insteadOf", "https://github.com/acme/shop.git")
	got, err := Remotes(ctx, a)
	want := []Remote{{"origin", []string{bare}}, {"upstream", []string{"https://github.com/acme/shop.git", bare}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("remotes: %+v, %v", got, err)
	}
	if got, err := Remotes(ctx, bare); err != nil || len(got) != 0 {
		t.Errorf("no remotes: %+v, %v", got, err)
	}

	if branch := CurrentBranch(ctx, a); branch != "main" {
		t.Errorf("branch %q", branch)
	}
	notesGit(t, a, "checkout", "-q", "--detach")
	if branch := CurrentBranch(ctx, a); branch != "" {
		t.Errorf("a detached HEAD is on branch %q", branch)
	}

	notesGit(t, a, "commit", "-q", "--allow-empty", "-m", "next")
	next := notesGit(t, a, "rev-parse", "HEAD")
	notesGit(t, a, "tag", "-a", "v1", "-m", "v1")
	notesGit(t, a, "push", "-q", "origin", "HEAD:refs/heads/fix/next", "v1")
	refs, err := RemoteRefs(ctx, b, "origin", "refs/heads/*", "refs/tags/*")
	if want := map[string]string{"refs/heads/main": base, "refs/heads/fix/next": next, "refs/tags/v1": next}; err != nil || !reflect.DeepEqual(refs, want) {
		t.Errorf("refs %v, %v; want %v", refs, err, want)
	}

	if HasCommit(ctx, b, next) || !HasCommit(ctx, b, base) || HasCommit(ctx, b, "main") {
		t.Error("HasCommit is wrong before the fetch")
	}
	notesGit(t, b, "config", "remote.origin.tagOpt", "--tags")
	before := notesGit(t, b, "for-each-ref")
	if err := FetchCommit(ctx, b, "origin", next); err != nil || !HasCommit(ctx, b, next) {
		t.Fatalf("fetch: %v", err)
	}
	if after := notesGit(t, b, "for-each-ref"); after != before {
		t.Errorf("fetching one commit moved refs:\n%s\n%s", before, after)
	}
	if _, err := os.Stat(filepath.Join(b, ".git", "FETCH_HEAD")); !os.IsNotExist(err) {
		t.Errorf("FETCH_HEAD was written: %v", err)
	}
	for _, bad := range [][2]string{{"origin", "main"}, {"origin", strings.Repeat("0a", 20)}, {"--upload-pack=x", next}, {"nope", next}, {bare, next}} {
		if err := FetchCommit(ctx, b, bad[0], bad[1]); err == nil {
			t.Errorf("fetched %q from %q", bad[1], bad[0])
		}
	}
	if err := FetchCommit(ctx, b, "origin", "main"); err == nil || err.Error() != "invalid commit" {
		t.Errorf("a branch was asked for instead of a commit: %v", err)
	}
	if _, err := RemoteRefs(ctx, b, "nope", "refs/heads/*"); err == nil {
		t.Error("asked a remote that is not configured")
	}
}

// What TryRevert says about a commit is what `git revert` then does.
func TestTryRevertAgreesWithGit(t *testing.T) {
	gitIdentity(t)
	root := t.TempDir()
	git := func(args ...string) string { t.Helper(); return notesGit(t, root, args...) }
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(message string) string {
		git("add", "-A")
		git("commit", "-q", "-m", message)
		return git("rev-parse", "HEAD")
	}
	git("init", "-q", "-b", "main")
	write("a.txt", "1\n2\n3\n4\n5\n6\n7\n8\n9\n")
	write("b b.txt", "b\n")
	commit("first")
	write("a.txt", "1\nTWO\n3\n4\n5\n6\n7\n8\n9\n")
	overwritten := commit("two")
	write("a.txt", "1\nTWO\n3\n4\n5\n6\n7\n8\nNINE\n")
	free := commit("nine")
	write("b b.txt", "B\n")
	other := commit("b")
	write("a.txt", "1\nzwei\n3\n4\n5\n6\n7\n8\nNINE\n")
	commit("two again")
	git("checkout", "-q", "-b", "side", "HEAD~1")
	write("side.txt", "side\n")
	commit("side")
	git("checkout", "-q", "main")
	git("merge", "-q", "--no-ff", "--no-edit", "side")
	merge := git("rev-parse", "HEAD")

	check := func(name, sha string, dirty, conflicts []string) {
		t.Helper()
		objects := git("count-objects", "-v")
		got, err := TryRevert(t.Context(), root, sha, git("rev-parse", sha+"^1"))
		if err != nil {
			t.Fatalf("%s: %v (this test needs Git 2.40)", name, err)
		}
		if !slices.Equal(got.Dirty, dirty) || !slices.Equal(got.Conflicts, conflicts) {
			t.Errorf("%s: %+v; want %v %v", name, got, dirty, conflicts)
		}
		if after := git("count-objects", "-v"); after != objects {
			t.Errorf("%s: the trial wrote objects:\n%s\n%s", name, objects, after)
		}
		args := []string{"-C", root, "revert", "--no-edit"}
		if sha == merge {
			args = append(args, "-m", "1")
		}
		head, state := git("rev-parse", "HEAD"), git("status", "--porcelain")
		out, err := exec.Command("git", append(args, sha)...).CombinedOutput()
		if (err == nil) != (len(dirty)+len(conflicts) == 0) {
			t.Errorf("%s: git revert said %v: %s", name, err, out)
		}
		if len(dirty) == 0 {
			git("reset", "-q", "--hard", head) // this also ends a revert that stopped
		} else if after := git("status", "--porcelain"); after != state || git("rev-parse", "HEAD") != head {
			t.Errorf("%s: git revert went ahead over local changes:\n%s\n%s", name, state, after)
		}
	}
	check("lines nobody touched since", free, nil, nil)
	check("another file", other, nil, nil)
	check("lines that changed since", overwritten, nil, []string{"a.txt"})
	check("a merge", merge, nil, nil)
	write("a.txt", "1\nzwei\n3\n4\nfive\n6\n7\n8\nNINE\n")
	check("a file with changes", free, []string{"a.txt"}, nil)
	git("checkout", "-q", "--", "a.txt")
	write("new.txt", "new\n")
	git("add", "new.txt")
	check("something staged", other, []string{"new.txt"}, nil)
	git("reset", "-q")
	check("a file that Git does not know", other, nil, nil)
	if _, err := TryRevert(t.Context(), root, "HEAD", "HEAD~1"); err == nil {
		t.Error("a name that is not a commit ID was accepted")
	}
}

func TestFileChanged(t *testing.T) {
	gitIdentity(t)
	root := t.TempDir()
	git := func(args ...string) { t.Helper(); notesGit(t, root, args...) }
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string, want map[string]bool) {
		t.Helper()
		for file, want := range want {
			if got, err := FileChanged(t.Context(), root, file); err != nil || got != want {
				t.Errorf("%s: %s changed: %v, %v; want %v", when, file, got, err, want)
			}
		}
	}
	git("init", "-q", "-b", "main")
	for _, name := range []string{"same.txt", "edited.txt", "staged.txt", "crlf.txt", "a[b].txt"} {
		write(name, "one\n")
	}
	check("before the first commit", map[string]bool{"same.txt": true})
	write(".gitignore", "ignored.txt\n")
	git("add", "-A")
	git("commit", "-q", "-m", "all")
	write("edited.txt", "two\n")
	write("staged.txt", "two\n")
	git("add", "staged.txt")
	write("new.txt", "new\n")
	write("ignored.txt", "ignored\n")
	write("ab.txt", "a glob would find this file for a[b].txt\n")
	git("config", "core.autocrlf", "true")
	if err := os.Remove(filepath.Join(root, "crlf.txt")); err != nil {
		t.Fatal(err)
	}
	git("checkout", "--", "crlf.txt")
	if b, err := os.ReadFile(filepath.Join(root, "crlf.txt")); err != nil || string(b) != "one\r\n" {
		t.Fatalf("Git checked out %q: %v", b, err)
	}
	check("after it", map[string]bool{"same.txt": false, "edited.txt": true, "staged.txt": true, "new.txt": true, "ignored.txt": true, "crlf.txt": false, "a[b].txt": false})
}
