package gitx

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallHookLeavesAHookLinkedIntoTheProject(t *testing.T) {
	const own = "#!/bin/sh\necho hi\n"
	for name, target := range map[string]func(root string) string{
		"relative": func(string) string { return "../../scripts/post-commit" },
		"absolute": func(root string) string { return filepath.Join(root, "scripts", "post-commit") },
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("%s", out)
			}
			for _, dir := range []string{".trace", "scripts", ".git/hooks"} {
				if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
					t.Fatal(err)
				}
			}
			tracked := filepath.Join(root, "scripts", "post-commit")
			if err := os.WriteFile(tracked, []byte(own), 0755); err != nil {
				t.Fatal(err)
			}
			hook := filepath.Join(root, ".git", "hooks", "post-commit")
			if err := os.Symlink(target(root), hook); err != nil {
				t.Skip("no symlinks here: ", err)
			}
			err := InstallHook(root)
			var manual *ManualHookError
			if !errors.As(err, &manual) || len(manual.Hooks) != 1 || manual.Hooks[0].Path != hook {
				t.Errorf("install: %v", err)
			}
			if err := UninstallHook(root); err != nil {
				t.Error(err)
			}
			if b, err := os.ReadFile(tracked); err != nil || string(b) != own {
				t.Errorf("the project's own file changed: %v\n%s", err, b)
			}
			if _, err := os.Lstat(hook); err != nil {
				t.Errorf("the link is gone: %v", err)
			}
		})
	}
}

func TestNotesSetupKeepsFetchWorkingWithoutRemoteNotes(t *testing.T) {
	_, a, b, base := twoClones(t)
	ctx := t.Context()
	// What 0.0.3 added is replaced.
	notesGit(t, b, "config", "--add", "remote.origin.fetch", oldNotesRefspec("origin"))
	if _, err := NotesSetup(ctx, b, "origin", false); err != nil {
		t.Fatal(err)
	}
	if got := notesGit(t, b, "config", "--get-all", "remote.origin.fetch"); strings.Count(got, "refs/notes") != 2 || !strings.Contains(got, NotesRefspec("origin")) {
		t.Fatalf("fetch refspecs:\n%s", got)
	}
	notesGit(t, b, "fetch", "-q", "origin") // the remote has no notes yet
	for _, ref := range []string{NotesRef, EvidenceRef} {
		notesGit(t, a, "notes", "--ref="+ref, "add", "-m", "x", base)
		notesGit(t, a, "push", "-q", "origin", ref)
	}
	notesGit(t, b, "fetch", "-q", "origin")
	for _, c := range []notesChannel{traceNotes, evidenceNotes} {
		if ref := c.remoteRef("origin"); notesGit(t, b, "for-each-ref", "--format=%(refname)", ref) != ref {
			t.Errorf("%s was not fetched", ref)
		}
	}
	notesGit(t, b, "config", "--add", "remote.origin.fetch", oldNotesRefspec("origin"))
	if _, err := RemoveNotesSetup(ctx, b); err != nil {
		t.Fatal(err)
	}
	if got := notesGit(t, b, "config", "--get-all", "remote.origin.fetch"); strings.Contains(got, "notes") {
		t.Fatalf("left after removal:\n%s", got)
	}
}
