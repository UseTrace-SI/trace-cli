package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// RemoteNotesPrefix holds the Trace notes fetched from each remote, at
// refs/notes/remotes/REMOTE/trace. Fetching never writes NotesRef directly,
// so local notes that were not pushed yet survive a fetch.
const RemoteNotesPrefix = "refs/notes/remotes/"

// notesSetupKey records in the repository's Git config that `trace notes
// setup` added NotesRef to notes.rewriteRef, so only that value is removed.
const notesSetupKey = "trace.notesRewriteRef"

// notesChannel is a notes ref that travels between clones.
type notesChannel struct {
	ref string
	// strategy says how Git merges two different notes of one commit.
	strategy string
}

var (
	// A commit's attribution is written once, so the local note wins.
	traceNotes = notesChannel{ref: NotesRef, strategy: "ours"}
	// Each line is a statement of its own, so both notes' lines are kept.
	evidenceNotes = notesChannel{ref: EvidenceRef, strategy: "cat_sort_uniq"}
)

// remoteRef is where the notes of remote are fetched to.
func (c notesChannel) remoteRef(remote string) string {
	return RemoteNotesPrefix + remote + "/" + strings.TrimPrefix(c.ref, "refs/notes/")
}

// RemoteNotesRef is where remote's Trace notes are fetched to.
func RemoteNotesRef(remote string) string { return traceNotes.remoteRef(remote) }

// NotesRefspec is the fetch refspec `trace notes setup` adds for remote. It is
// a pattern, which a remote without notes may leave unmatched; `git fetch`
// fails for a ref that is named in full and missing. It also matches
// EvidenceRef, whose fetched copy goes where Trace expects it.
func NotesRefspec(remote string) string { return "+" + NotesRef + "*:" + RemoteNotesRef(remote) + "*" }

// oldNotesRefspec is what earlier versions added.
func oldNotesRefspec(remote string) string { return "+" + NotesRef + ":" + RemoteNotesRef(remote) }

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
	return traceNotes.fetch(ctx, root, remote)
}

func (c notesChannel) fetch(ctx context.Context, root, remote string) (FetchStatus, error) {
	if err := checkRemote(ctx, root, remote); err != nil {
		return "", err
	}
	copied := c.remoteRef(remote)
	if _, err := runGit(ctx, root, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", remote, "+"+c.ref+":"+copied); err != nil {
		if strings.Contains(err.Error(), "couldn't find remote ref") {
			return NoRemoteNotes, nil
		}
		return "", err
	}
	remoteTip, err := refTip(ctx, root, copied)
	if err != nil || remoteTip == "" {
		return "", errors.Join(errors.New("fetched notes are missing"), err)
	}
	localTip, err := refTip(ctx, root, c.ref)
	if err != nil {
		return "", err
	}
	if localTip == "" {
		// An empty old value makes Git refuse if the ref appeared meanwhile.
		if _, err := runGit(ctx, root, "update-ref", "-m", "trace notes fetch", c.ref, remoteTip, ""); err != nil {
			return "", err
		}
		return NotesCreated, nil
	}
	if isAncestor(ctx, root, remoteTip, localTip) {
		return NotesUpToDate, nil
	}
	if _, err := runGit(ctx, root, "notes", "--ref="+c.ref, "merge", "--quiet", "--strategy="+c.strategy, copied); err != nil {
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
	if !dryRun {
		return traceNotes.push(ctx, root, remote, nil)
	}
	if err := checkRemote(ctx, root, remote); err != nil {
		return "", err
	}
	_, err = runGit(ctx, root, "push", "--quiet", "--dry-run", "--", remote, NotesRef+":"+NotesRef)
	return "", err
}

// pushAttempts bounds how often a push starts over because somebody else
// pushed in between.
const pushAttempts = 5

// push merges remote's notes, lets prepare change the result, and sends it.
// When it cannot be sent, what prepare did is taken back.
func (c notesChannel) push(ctx context.Context, root, remote string, prepare func() error) (FetchStatus, error) {
	for attempt := 1; ; attempt++ {
		status, err := c.fetch(ctx, root, remote)
		if err != nil {
			return "", err
		}
		merged, err := refTip(ctx, root, c.ref)
		if err != nil {
			return status, err
		}
		if prepare != nil {
			if err := prepare(); err != nil {
				return status, errors.Join(err, c.reset(root, merged))
			}
		}
		tip, err := refTip(ctx, root, c.ref)
		if err != nil || tip == "" {
			return status, err // there is nothing to send
		}
		// The commit is named, so what arrives is what was merged.
		if _, err := runGit(ctx, root, "push", "--quiet", "--", remote, tip+":"+c.ref); err != nil {
			if back := c.reset(root, merged); back != nil {
				return status, errors.Join(err, back)
			}
			if attempt < pushAttempts && overtaken(err) {
				continue
			}
			return status, err
		}
		if _, err := runGit(ctx, root, "update-ref", "-m", "trace notes push", c.remoteRef(remote), tip); err != nil {
			return status, fmt.Errorf("notes were pushed, but the local copy of the remote's notes was not updated: %w", err)
		}
		return status, nil
	}
}

// reset puts the ref back to tip, also when the push was interrupted.
func (c notesChannel) reset(root, tip string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now, err := refTip(ctx, root, c.ref)
	if err != nil || now == tip {
		return err
	}
	if tip == "" {
		_, err = runGit(ctx, root, "update-ref", "-d", c.ref, now)
	} else {
		_, err = runGit(ctx, root, "update-ref", "-m", "trace notes: not sent", c.ref, tip, now)
	}
	return err
}

// overtaken reports whether a push failed because the ref had moved.
func overtaken(err error) bool {
	for _, sign := range []string{
		"(fetch first)", "(non-fast-forward)", "(incorrect old value provided)",
		"cannot lock ref", "failed to update ref", "reference already exists",
	} {
		if strings.Contains(err.Error(), sign) {
			return true
		}
	}
	return false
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
		if old := oldNotesRefspec(remote); i == 0 && hasConfigValue(ctx, root, ch.Key, old) {
			if _, err := runGit(ctx, root, "config", "--local", "--fixed-value", "--unset-all", ch.Key, old); err != nil {
				return changes[:i+1], err
			}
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
		if value != NotesRefspec(remote) && value != oldNotesRefspec(remote) {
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
