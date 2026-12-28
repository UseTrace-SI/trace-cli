package gitx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOvertaken(t *testing.T) {
	for _, tt := range []struct {
		message string
		want    bool
	}{
		{"! [remote rejected] a34224b -> refs/notes/trace-evidence (incorrect old value provided)", true},
		{"! [rejected] f37edff -> refs/notes/trace (fetch first)", true},
		{"! [rejected] f37edff -> refs/notes/trace (non-fast-forward)", true},
		{"! [remote rejected] f37edff -> refs/notes/trace (pre-receive hook declined)", false},
		{"error: failed to push some refs to 'origin'", false},
	} {
		if got := overtaken(errors.New(tt.message)); got != tt.want {
			t.Errorf("overtaken(%q) = %v, want %v", tt.message, got, tt.want)
		}
	}
}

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

// moFile makes a message catalogue for Git with one translation.
func moFile(message, translated string) []byte {
	const header = "Content-Type: text/plain; charset=UTF-8\n"
	ids, strs := "\x00"+message+"\x00", header+"\x00"+translated+"\x00"
	const start = 7*4 + 2*2*8
	numbers := []uint32{0x950412de, 0, 2, 7 * 4, 7*4 + 2*8, 0, 0,
		0, start, uint32(len(message)), start + 1,
		uint32(len(header)), uint32(start + len(ids)), uint32(len(translated)), uint32(start + len(ids) + len(header) + 1)}
	var b []byte
	for _, n := range numbers {
		b = binary.LittleEndian.AppendUint32(b, n)
	}
	return append(b, ids+strs...)
}

// Trace reads some of Git's messages. With a translated Git, the first push of
// notes once failed.
func TestNotesWorkWithATranslatedGit(t *testing.T) {
	gitIdentity(t)
	_, a, _, base := twoClones(t)
	catalogues := t.TempDir()
	t.Setenv("GIT_TEXTDOMAINDIR", catalogues)
	os.Unsetenv("LANGUAGE")
	const translated = "Konnte Remote-Referenz %s nicht finden"
	found := false
	for _, locale := range []string{"en_US.UTF-8", "en_US.utf8", "en_GB.UTF-8", "en_GB.utf8", "de_DE.UTF-8"} {
		dir := filepath.Join(catalogues, locale[:5], "LC_MESSAGES")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "git.mo"), moFile("couldn't find remote ref %s", translated), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("LC_ALL", locale)
		out, _ := exec.Command("git", "-C", a, "fetch", "origin", "refs/notes/none").CombinedOutput()
		if found = strings.Contains(string(out), "Konnte Remote-Referenz"); found {
			break
		}
	}
	if !found {
		t.Skip("Git translates nothing here: none of the locales is installed")
	}
	if status, err := FetchNotes(t.Context(), a, "origin"); err != nil || status != NoRemoteNotes {
		t.Errorf("fetching where there are none: %q, %v", status, err)
	}
	notesGit(t, a, "notes", "--ref="+NotesRef, "add", "-m", "mine", base)
	if _, err := PushNotes(t.Context(), a, "origin", false); err != nil {
		t.Errorf("the first push: %v", err)
	}
}

func lines(texts ...string) (out [][]byte) {
	for _, text := range texts {
		out = append(out, []byte(text))
	}
	return out
}

func TestEvidenceNotes(t *testing.T) {
	gitIdentity(t)
	bare, a, b, base := twoClones(t)
	ctx := t.Context()
	push := func(root string, change func(EvidenceLines) EvidenceLines) error {
		_, err := PushEvidence(ctx, root, "origin", change)
		return err
	}
	add := func(texts ...string) func(EvidenceLines) EvidenceLines {
		return func(now EvidenceLines) EvidenceLines {
			return EvidenceLines{base: append(slices.Clone(now[base]), lines(texts...)...)}
		}
	}
	read := func(root string) string {
		t.Helper()
		now, err := ReadEvidence(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return string(bytes.Join(now[base], []byte(" ")))
	}
	if got := read(a); got != "" {
		t.Errorf("without notes: %q", got)
	}
	if err := push(a, add()); err != nil || read(a) != "" {
		t.Errorf("nothing to push: %v", err)
	}
	if err := push(a, add("one", "two", "one")); err != nil || read(a) != "one two" {
		t.Fatalf("first push: %q, %v", read(a), err)
	}
	// b does not know a's lines; both arrive, each once, and one goes.
	if err := push(b, add("three", "two")); err != nil || read(b) != "one three two" {
		t.Fatalf("second push: %q, %v", read(b), err)
	}
	if status, err := FetchEvidence(ctx, a, "origin"); err != nil || status != NotesMerged || read(a) != "one three two" {
		t.Errorf("fetch: %q, %q, %v", status, read(a), err)
	}
	if err := push(a, func(EvidenceLines) EvidenceLines { return EvidenceLines{base: lines("three")} }); err != nil || read(a) != "three" {
		t.Errorf("leaving lines out: %q, %v", read(a), err)
	}
	if err := push(b, func(now EvidenceLines) EvidenceLines { return nil }); err != nil || read(b) != "" {
		t.Errorf("leaving all out: %q, %v", read(b), err)
	}

	// The server moves while a pushes: it starts over with what is there.
	calls := 0
	if err := push(b, func(now EvidenceLines) EvidenceLines {
		now[base] = append(now[base], lines("four")...)
		return now
	}); err != nil || read(b) != "four" {
		t.Errorf("adding to what it was given: %q, %v", read(b), err)
	}
	if err := push(b, func(EvidenceLines) EvidenceLines { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := push(a, func(now EvidenceLines) EvidenceLines {
		if calls++; calls == 1 {
			if err := push(b, add("meanwhile")); err != nil {
				t.Fatal(err)
			}
		}
		return add("mine")(now)
	}); err != nil || calls != 2 || read(a) != "meanwhile mine" {
		t.Errorf("a push in between: %q after %d calls, %v", read(a), calls, err)
	}

	// A push that cannot be sent leaves the notes as they were.
	before := notesGit(t, a, "rev-parse", EvidenceRef)
	hook := filepath.Join(bare, "hooks", "update")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := push(a, add("never")); err == nil {
		t.Error("a refused push gave no error")
	}
	if after := notesGit(t, a, "rev-parse", EvidenceRef); after != before || strings.Contains(read(a), "never") {
		t.Errorf("after a refused push: %q", read(a))
	}
	if err := push(a, func(EvidenceLines) EvidenceLines { return EvidenceLines{"main": lines("x")} }); err == nil {
		t.Error("a name in place of a commit was accepted")
	}
	if err := push(a, func(EvidenceLines) EvidenceLines {
		return EvidenceLines{base: lines(strings.Repeat("x", MaxNoteBytes))}
	}); err == nil || notesGit(t, a, "rev-parse", EvidenceRef) != before {
		t.Errorf("a note that is too large: %v", err)
	}
	// Trace notes are another ref and stay as they are.
	if out := notesGit(t, bare, "for-each-ref", "--format=%(refname)", "refs/notes"); out != EvidenceRef {
		t.Errorf("refs on the server: %q", out)
	}
}

func TestBetweenAndDiffPaths(t *testing.T) {
	gitIdentity(t)
	_, a, _, base := twoClones(t)
	if err := os.WriteFile(filepath.Join(a, "new name.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	notesGit(t, a, "add", "-A")
	notesGit(t, a, "commit", "-qm", "two")
	two := notesGit(t, a, "rev-parse", "HEAD")
	notesGit(t, a, "mv", "new name.txt", "é.txt")
	notesGit(t, a, "commit", "-qm", "three")
	three := notesGit(t, a, "rev-parse", "HEAD")
	got, err := Between(a, base, three, 10)
	if err != nil || len(got) != 2 || !got[two] || !got[three] {
		t.Errorf("between: %v, %v", got, err)
	}
	if got, err := Between(a, base, three, 1); err != nil || got != nil {
		t.Errorf("more than the limit: %v, %v", got, err)
	}
	if got, err := Between(a, three, base, 1); err != nil || got == nil || len(got) != 0 {
		t.Errorf("an empty range: %v, %v", got, err)
	}
	if paths, err := DiffPaths(t.Context(), a, two, three); err != nil || !slices.Equal(paths, []string{"new name.txt", "é.txt"}) {
		t.Errorf("paths: %q, %v", paths, err)
	}
	if paths, err := DiffPaths(t.Context(), a, two, two); err != nil || len(paths) != 0 {
		t.Errorf("no difference: %q, %v", paths, err)
	}
	for _, bad := range []string{"", "HEAD", "--all"} {
		if _, err := Between(a, bad, three, 1); err == nil {
			t.Errorf("base %q was accepted", bad)
		}
		if _, err := DiffPaths(t.Context(), a, two, bad); err == nil {
			t.Errorf("head %q was accepted", bad)
		}
	}
}
