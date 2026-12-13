package gitx

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func notesGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func gitIdentity(t *testing.T) {
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"},
		{"GIT_CONFIG_GLOBAL", os.DevNull}, {"GIT_CONFIG_NOSYSTEM", "1"}} {
		t.Setenv(kv[0], kv[1])
	}
}

// twoClones returns a bare remote and two clones of it sharing one commit.
func twoClones(t *testing.T) (bare, a, b, base string) {
	t.Helper()
	gitIdentity(t)
	dir := t.TempDir()
	bare, a, b = filepath.Join(dir, "remote.git"), filepath.Join(dir, "a"), filepath.Join(dir, "b")
	notesGit(t, dir, "init", "-q", "--bare", "-b", "main", bare)
	notesGit(t, dir, "clone", "-q", bare, a)
	notesGit(t, a, "commit", "-q", "--allow-empty", "-m", "base")
	notesGit(t, a, "push", "-q", "origin", "HEAD:main")
	notesGit(t, dir, "clone", "-q", bare, b)
	return bare, a, b, notesGit(t, a, "rev-parse", "HEAD")
}

func note(t *testing.T, root, sha string) string {
	t.Helper()
	body, ok, err := ReadNote(root, sha)
	if err != nil || !ok {
		t.Fatalf("note for %s: ok=%v %v", sha, ok, err)
	}
	return strings.TrimSpace(string(body))
}

func TestFetchAndPushNotesMergeWithoutLosingLocalNotes(t *testing.T) {
	bare, a, b, base := twoClones(t)
	ctx := t.Context()
	if status, err := FetchNotes(ctx, b, "origin"); err != nil || status != NoRemoteNotes {
		t.Fatalf("fetch before any notes: %v %v", status, err)
	}
	if _, err := PushNotes(ctx, a, "origin", false); err == nil || !strings.Contains(err.Error(), "no Trace notes") {
		t.Fatalf("push without notes: %v", err)
	}

	if err := WriteNote(a, base, []byte("from a\n"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := PushNotes(ctx, a, "origin", true); err != nil {
		t.Fatal(err)
	}
	if out := notesGit(t, bare, "for-each-ref", NotesRef); out != "" {
		t.Fatalf("a dry run pushed notes: %s", out)
	}
	if status, err := PushNotes(ctx, a, "origin", false); err != nil || status != NoRemoteNotes {
		t.Fatalf("first push: %v %v", status, err)
	}

	// b has its own unpushed note before it first fetches.
	notesGit(t, b, "commit", "-q", "--allow-empty", "-m", "b work")
	bWork := notesGit(t, b, "rev-parse", "HEAD")
	if err := WriteNote(b, bWork, []byte("from b\n"), false); err != nil {
		t.Fatal(err)
	}
	if status, err := FetchNotes(ctx, b, "origin"); err != nil || status != NotesMerged {
		t.Fatalf("fetch into diverged notes: %v %v", status, err)
	}
	if note(t, b, base) != "from a" || note(t, b, bWork) != "from b" {
		t.Fatal("merging lost a note")
	}
	if status, err := FetchNotes(ctx, b, "origin"); err != nil || status != NotesUpToDate {
		t.Fatalf("second fetch: %v %v", status, err)
	}

	// Both rewrite the note for base; b's own note wins in b.
	if err := WriteNote(a, base, []byte("a again\n"), true); err != nil {
		t.Fatal(err)
	}
	if _, err := PushNotes(ctx, a, "origin", false); err != nil {
		t.Fatal(err)
	}
	if err := WriteNote(b, base, []byte("b's version\n"), true); err != nil {
		t.Fatal(err)
	}
	if _, err := PushNotes(ctx, b, "origin", false); err != nil {
		t.Fatalf("push after a remote change: %v", err)
	}
	if note(t, b, base) != "b's version" || note(t, b, bWork) != "from b" {
		t.Fatal("the local note did not win the conflict")
	}
	if status, err := FetchNotes(ctx, a, "origin"); err != nil || status != NotesCreated && status != NotesMerged && status != NotesUpToDate {
		t.Fatalf("fetch in a: %v %v", status, err)
	}
	if note(t, a, bWork) != "from b" {
		t.Fatal("a did not receive b's note")
	}

	// A fresh clone with no local notes gets the remote's.
	c := filepath.Join(t.TempDir(), "c")
	notesGit(t, filepath.Dir(c), "clone", "-q", bare, c)
	if status, err := FetchNotes(ctx, c, "origin"); err != nil || status != NotesCreated || note(t, c, bWork) != "from b" {
		t.Fatalf("fetch into a fresh clone: %v %v", status, err)
	}

	for _, bad := range []string{"-x", "nope", "a..b", ""} {
		if _, err := FetchNotes(ctx, b, bad); err == nil {
			t.Errorf("fetch accepted remote %q", bad)
		}
	}
}

func TestNotesSetupKeepsLocalNotesOnPlainFetchAndRemoves(t *testing.T) {
	_, a, b, base := twoClones(t)
	ctx := t.Context()
	if err := WriteNote(a, base, []byte("from a\n"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := PushNotes(ctx, a, "origin", false); err != nil {
		t.Fatal(err)
	}
	notesGit(t, b, "config", "--add", "notes.rewriteRef", "refs/notes/commits")
	if err := WriteNote(b, base, []byte("b local\n"), false); err != nil {
		t.Fatal(err)
	}

	changes, err := NotesSetup(ctx, b, "origin", true)
	if err != nil || len(changes) != 2 || !changes[0].Applied || !changes[1].Applied {
		t.Fatalf("dry run: %+v %v", changes, err)
	}
	if strings.Contains(notesGit(t, b, "config", "--get-all", "remote.origin.fetch"), "notes") {
		t.Fatal("a dry run changed the config")
	}
	if _, err := NotesSetup(ctx, b, "origin", false); err != nil {
		t.Fatal(err)
	}
	if changes, err := NotesSetup(ctx, b, "origin", false); err != nil || changes[0].Applied || changes[1].Applied {
		t.Fatalf("setup is not idempotent: %+v %v", changes, err)
	}
	notesGit(t, b, "fetch", "-q", "origin")
	if note(t, b, base) != "b local" {
		t.Fatal("a plain fetch replaced the local note")
	}
	if notesGit(t, b, "for-each-ref", "--format=%(refname)", RemoteNotesRef("origin")) != RemoteNotesRef("origin") {
		t.Fatal("a plain fetch did not bring in the remote's notes")
	}
	if has, err := HasNotes(b); err != nil || !has {
		t.Fatalf("HasNotes: %v %v", has, err)
	}

	removed, err := RemoveNotesSetup(ctx, b)
	if err != nil || len(removed) != 2 {
		t.Fatalf("remove: %+v %v", removed, err)
	}
	if strings.Contains(notesGit(t, b, "config", "--get-all", "remote.origin.fetch"), "notes") {
		t.Fatal("the refspec was not removed")
	}
	if got := notesGit(t, b, "config", "--get-all", "notes.rewriteRef"); got != "refs/notes/commits" {
		t.Fatalf("removal touched the user's own rewriteRef: %q", got)
	}
	if removed, err := RemoveNotesSetup(ctx, b); err != nil || len(removed) != 0 {
		t.Fatalf("second remove: %+v %v", removed, err)
	}
}
