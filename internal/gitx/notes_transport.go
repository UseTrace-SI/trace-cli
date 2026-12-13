package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// RemoteNotesPrefix holds the Trace notes fetched from each remote, at
// refs/notes/remotes/REMOTE/trace. Fetching never writes NotesRef directly,
// so local notes that were not pushed yet survive a fetch.
const RemoteNotesPrefix = "refs/notes/remotes/"

// notesSetupKey records in the repository's Git config that `trace notes
// setup` added NotesRef to notes.rewriteRef, so only that value is removed.
const notesSetupKey = "trace.notesRewriteRef"

// RemoteNotesRef is where remote's Trace notes are fetched to.
func RemoteNotesRef(remote string) string { return RemoteNotesPrefix + remote + "/trace" }

// NotesRefspec is the fetch refspec `trace notes setup` adds for remote.
func NotesRefspec(remote string) string { return "+" + NotesRef + ":" + RemoteNotesRef(remote) }

// IsTraceNotesRef reports whether ref holds Trace notes: NotesRef or a
// fetched copy under RemoteNotesPrefix.
func IsTraceNotesRef(ref string) bool {
	if ref == NotesRef {
		return true
	}
	remote, ok := strings.CutPrefix(ref, RemoteNotesPrefix)
	remote, ok2 := strings.CutSuffix(remote, "/trace")
	return ok && ok2 && remote != ""
}

// FetchStatus says what fetching notes from a remote changed.
type FetchStatus string

const (
	// NoRemoteNotes: the remote has no refs/notes/trace.
	NoRemoteNotes FetchStatus = "no-remote-notes"
	// NotesCreated: there were no local notes; they now equal the remote's.
	NotesCreated FetchStatus = "created"
	// NotesUpToDate: the local notes already contain the remote's.
	NotesUpToDate FetchStatus = "up-to-date"
	// NotesMerged: the remote's notes were merged into the local ones.
	NotesMerged FetchStatus = "merged"
)

func runGit(ctx context.Context, root string, args ...string) (string, error) {
	cmd := gitCommandContext(ctx, root, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("git %s: %s: %w", args[0], msg, err)
	}
	return stdout.String(), nil
}

// checkRemote accepts only a configured remote whose name makes a valid ref.
func checkRemote(ctx context.Context, root, remote string) error {
	if remote == "" || strings.HasPrefix(remote, "-") {
		return fmt.Errorf("invalid remote %q", remote)
	}
	if _, err := runGit(ctx, root, "check-ref-format", RemoteNotesRef(remote)); err != nil {
		return fmt.Errorf("invalid remote %q", remote)
	}
	if _, err := runGit(ctx, root, "config", "--get", "remote."+remote+".url"); err != nil {
		return fmt.Errorf("no remote named %q", remote)
	}
	return nil
}

func refTip(ctx context.Context, root, ref string) (string, error) {
	out, err := runGit(ctx, root, "for-each-ref", "--format=%(objectname)", ref)
	if err != nil {
		return "", err
	}
	tip := strings.TrimSpace(out)
	if tip != "" && !ValidSHA(tip) {
		return "", fmt.Errorf("invalid %s", ref)
	}
	return tip, nil
}

// FetchNotes fetches remote's Trace notes into RemoteNotesRef(remote) and
// merges them into NotesRef. A note for a commit that has one locally keeps
// the local note (merge strategy "ours").
func FetchNotes(ctx context.Context, root, remote string) (FetchStatus, error) {
	if err := checkRemote(ctx, root, remote); err != nil {
		return "", err
	}
	if _, err := runGit(ctx, root, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", remote, NotesRefspec(remote)); err != nil {
		if strings.Contains(err.Error(), "couldn't find remote ref") {
			return NoRemoteNotes, nil
		}
		return "", err
	}
	remoteTip, err := refTip(ctx, root, RemoteNotesRef(remote))
	if err != nil || remoteTip == "" {
		return "", errors.Join(errors.New("fetched notes are missing"), err)
	}
	localTip, err := refTip(ctx, root, NotesRef)
	if err != nil {
		return "", err
	}
	if localTip == "" {
		// An empty old value makes Git refuse if the ref appeared meanwhile.
		if _, err := runGit(ctx, root, "update-ref", "-m", "trace notes fetch", NotesRef, remoteTip, ""); err != nil {
			return "", err
		}
		return NotesCreated, nil
	}
	if isAncestor(ctx, root, remoteTip, localTip) {
		return NotesUpToDate, nil
	}
	if _, err := runGit(ctx, root, "notes", "--ref="+NotesRef, "merge", "--quiet", "--strategy=ours", RemoteNotesRef(remote)); err != nil {
		return "", err
	}
	return NotesMerged, nil
}

func isAncestor(ctx context.Context, root, a, b string) bool {
	err := gitCommandContext(ctx, root, "merge-base", "--is-ancestor", a, b).Run()
	return err == nil
}

// PushNotes fetches and merges remote's notes, then pushes NotesRef to it as
// a fast-forward. It never force-pushes. With dryRun nothing is fetched,
// merged or sent; Git reports what the push would do.
func PushNotes(ctx context.Context, root, remote string, dryRun bool) (FetchStatus, error) {
	localTip, err := refTip(ctx, root, NotesRef)
	if err != nil {
		return "", err
	}
	if localTip == "" {
		return "", errors.New("there are no Trace notes to push; write some with `trace notes write`")
	}
	var status FetchStatus
	if dryRun {
		if err := checkRemote(ctx, root, remote); err != nil {
			return "", err
		}
	} else if status, err = FetchNotes(ctx, root, remote); err != nil {
		return "", err
	}
	args := []string{"push", "--quiet"}
	if dryRun {
		args = append(args, "--dry-run")
	}
	if _, err := runGit(ctx, root, append(args, "--", remote, NotesRef+":"+NotesRef)...); err != nil {
		return status, err
	}
	if !dryRun {
		tip, err := refTip(ctx, root, NotesRef)
		if err == nil && tip != "" {
			_, err = runGit(ctx, root, "update-ref", "-m", "trace notes push", RemoteNotesRef(remote), tip)
		}
		if err != nil {
			return status, fmt.Errorf("notes were pushed, but the local copy of the remote's notes was not updated: %w", err)
		}
	}
	return status, nil
}

// SetupChange is one Git config change `trace notes setup` makes.
type SetupChange struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	// Applied is false when the value was already there.
	Applied bool `json:"applied"`
}

func hasConfigValue(ctx context.Context, root, key, value string) bool {
	out, _ := runGit(ctx, root, "config", "--get-all", key)
	for line := range strings.SplitSeq(out, "\n") {
		if strings.TrimSpace(line) == value {
			return true
		}
	}
	return false
}

// NotesSetup makes a plain `git fetch` from remote bring in its Trace notes,
// next to rather than over local ones, and makes Git copy notes to rewritten
// commits on amend and rebase. With dryRun it only reports the changes.
func NotesSetup(ctx context.Context, root, remote string, dryRun bool) ([]SetupChange, error) {
	if err := checkRemote(ctx, root, remote); err != nil {
		return nil, err
	}
	changes := []SetupChange{
		{Key: "remote." + remote + ".fetch", Value: NotesRefspec(remote)},
		{Key: "notes.rewriteRef", Value: NotesRef},
	}
	for i := range changes {
		ch := &changes[i]
		if hasConfigValue(ctx, root, ch.Key, ch.Value) {
			continue
		}
		ch.Applied = true
		if dryRun {
			continue
		}
		if _, err := runGit(ctx, root, "config", "--local", "--add", ch.Key, ch.Value); err != nil {
			return changes[:i], err
		}
		if ch.Key == "notes.rewriteRef" {
			if _, err := runGit(ctx, root, "config", "--local", notesSetupKey, "true"); err != nil {
				return changes[:i+1], err
			}
		}
	}
	return changes, nil
}

// RemoveNotesSetup undoes NotesSetup for every remote: it removes the Trace
// notes fetch refspecs, and notes.rewriteRef's NotesRef value when setup
// added it. Fetched notes and NotesRef are kept.
func RemoveNotesSetup(ctx context.Context, root string) ([]SetupChange, error) {
	out, err := runGit(ctx, root, "config", "--local", "--get-regexp", `^remote\..*\.fetch$`)
	if err != nil && !isConfigMissing(err) {
		return nil, err
	}
	var removed []SetupChange
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		remote := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".fetch")
		if value != NotesRefspec(remote) {
			continue
		}
		if _, err := runGit(ctx, root, "config", "--local", "--fixed-value", "--unset-all", key, value); err != nil {
			return removed, err
		}
		removed = append(removed, SetupChange{Key: key, Value: value, Applied: true})
	}
	if v, _ := runGit(ctx, root, "config", "--local", "--get", notesSetupKey); strings.TrimSpace(v) == "true" {
		if hasConfigValue(ctx, root, "notes.rewriteRef", NotesRef) {
			if _, err := runGit(ctx, root, "config", "--local", "--fixed-value", "--unset-all", "notes.rewriteRef", NotesRef); err != nil {
				return removed, err
			}
			removed = append(removed, SetupChange{Key: "notes.rewriteRef", Value: NotesRef, Applied: true})
		}
		if _, err := runGit(ctx, root, "config", "--local", "--unset", notesSetupKey); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// git config exits 1 when no value matches.
func isConfigMissing(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}
