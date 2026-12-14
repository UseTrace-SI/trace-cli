package gitx

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// NotesRef is the ref Trace writes attribution notes to. Trace never pushes
// or fetches it on its own; see docs/notes-design.md.
const NotesRef = "refs/notes/trace"

// MaxNoteBytes bounds a note Trace reads or writes.
const MaxNoteBytes = 1 << 20

const notesMarker = "notes"

// NotesEnabled reports whether the repository opted into writing notes.
func NotesEnabled(root string) bool {
	_, err := os.Stat(filepath.Join(root, ".trace", notesMarker))
	return err == nil
}

// EnableNotes writes the opt-in marker. It changes no Git hook: the commit
// notes are written by the daemon after the post-commit hook that
// `trace init` already installs reports the commit.
func EnableNotes(root string) error {
	dir := filepath.Join(root, ".trace")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, notesMarker), []byte("1\n"), 0600)
}

// DisableNotes removes the marker. Notes already written stay in place.
func DisableNotes(root string) error {
	err := os.Remove(filepath.Join(root, ".trace", notesMarker))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ReadNote returns the Trace note attached to commit sha. ok is false when
// the commit has none.
func ReadNote(root, sha string) (note []byte, ok bool, err error) {
	return readNoteFrom(root, NotesRef, sha)
}

// ReadAnyNote returns commit sha's note from NotesRef or, when it has none
// there, from the first fetched copy (by ref name) that has one. ref names
// where the note was found.
func ReadAnyNote(root, sha string) (note []byte, ref string, ok bool, err error) {
	if note, ok, err = readNoteFrom(root, NotesRef, sha); err != nil || ok {
		return note, NotesRef, ok, err
	}
	out, err := gitCommand(root, "for-each-ref", "--format=%(refname)", RemoteNotesPrefix).Output()
	if err != nil {
		return nil, "", false, fmt.Errorf("listing fetched notes: %w", err)
	}
	for ref := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if !IsTraceNotesRef(ref) {
			continue
		}
		if note, ok, err = readNoteFrom(root, ref, sha); err != nil || ok {
			return note, ref, ok, err
		}
	}
	return nil, "", false, nil
}

func readNoteFrom(root, notesRef, sha string) (note []byte, ok bool, err error) {
	if !ValidSHA(sha) {
		return nil, false, errors.New("invalid commit")
	}
	// `git notes list` resolves fan-out note trees and names the note blob.
	cmd := gitCommand(root, "notes", "--ref="+notesRef, "list", sha)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && strings.Contains(stderr.String(), "no note found") {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("listing note: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	blob := strings.TrimSpace(string(out))
	if !ValidSHA(blob) {
		return nil, false, errors.New("unexpected note object")
	}
	b, truncated, err := boundedOutput(gitCommand(root, "cat-file", "blob", blob), MaxNoteBytes)
	if err != nil {
		return nil, false, fmt.Errorf("reading note: %w", err)
	}
	if truncated {
		return nil, false, fmt.Errorf("note on %s exceeds %d bytes", sha, MaxNoteBytes)
	}
	return b, true, nil
}

// WriteNote attaches body to commit sha under NotesRef. With force it
// replaces an existing note; without, an existing note is an error.
func WriteNote(root, sha string, body []byte, force bool) error {
	if !ValidSHA(sha) {
		return errors.New("invalid commit")
	}
	if len(body) > MaxNoteBytes {
		return fmt.Errorf("note exceeds %d bytes", MaxNoteBytes)
	}
	args := []string{"notes", "--ref=" + NotesRef, "add"}
	if force {
		args = append(args, "-f")
	}
	args = append(args, "-F", "-", sha)
	cmd := gitCommand(root, args...)
	cmd.Stdin = bytes.NewReader(body)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("writing note: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

// RemoveNote removes commit sha's note from NotesRef if one exists.
func RemoveNote(root, sha string) error {
	if !ValidSHA(sha) {
		return errors.New("invalid commit")
	}
	cmd := gitCommand(root, "notes", "--ref="+NotesRef, "remove", "--ignore-missing", sha)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("removing note: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

// HasNotes reports whether the repository has Trace notes, its own or
// fetched from a remote.
func HasNotes(root string) (bool, error) {
	out, err := gitCommand(root, "for-each-ref", "--format=%(refname)", NotesRef, RemoteNotesPrefix).Output()
	if err != nil {
		return false, fmt.Errorf("checking %s: %w", NotesRef, err)
	}
	for ref := range strings.SplitSeq(string(out), "\n") {
		if IsTraceNotesRef(ref) {
			return true, nil
		}
	}
	return false, nil
}
