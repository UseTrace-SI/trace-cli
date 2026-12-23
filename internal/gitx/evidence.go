package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// EvidenceRef is the notes ref that carries shared review evidence: one
// signed statement per line, on the commit it is about. Trace sends and gets
// it only when `trace evidence push` or `fetch` is run.
const EvidenceRef = "refs/notes/trace-evidence"

// maxEvidenceBytes bounds the evidence of a whole repository.
const maxEvidenceBytes = 64 << 20

// EvidenceLines maps commits to the lines of their evidence notes.
type EvidenceLines map[string][][]byte

// EvidenceTip is the commit that holds the evidence notes, or "" without any.
func EvidenceTip(ctx context.Context, root string) (string, error) {
	return refTip(ctx, root, EvidenceRef)
}

// ReadEvidence reads all evidence notes of the repository.
func ReadEvidence(ctx context.Context, root string) (EvidenceLines, error) {
	return EvidenceSince(ctx, root, "")
}

// EvidenceSince reads the evidence notes that changed since an earlier
// EvidenceTip, or all of them when since is empty or no longer here. A note
// that went away since is not mentioned.
func EvidenceSince(ctx context.Context, root, since string) (EvidenceLines, error) {
	tip, err := refTip(ctx, root, EvidenceRef)
	if err != nil || tip == "" {
		return nil, err
	}
	var commits, blobs []string
	if since != "" && CommitExists(root, since) {
		out, err := runGit(ctx, root, "diff-tree", "-r", "-z", "--raw", "--no-abbrev", "--no-renames", "--diff-filter=AM", since, tip)
		if err != nil {
			return nil, err
		}
		// ":100644 100644 OLD NEW M", then the name of the note in its tree.
		fields := strings.Split(out, "\x00")
		for i := 0; i+1 < len(fields); i += 2 {
			change := strings.Fields(fields[i])
			commit := strings.ReplaceAll(fields[i+1], "/", "")
			if len(change) != 5 || !ValidSHA(change[3]) {
				return nil, errors.New("git returned an unexpected list of evidence notes")
			}
			if ValidSHA(commit) { // else it is a file that somebody put there
				commits, blobs = append(commits, commit), append(blobs, change[3])
			}
		}
	} else {
		list, err := runGit(ctx, root, "notes", "--ref="+EvidenceRef, "list")
		if err != nil {
			return nil, err
		}
		for row := range strings.Lines(list) {
			fields := strings.Fields(row)
			if len(fields) != 2 || !ValidSHA(fields[0]) || !ValidSHA(fields[1]) {
				return nil, errors.New("git returned an unexpected list of evidence notes")
			}
			commits, blobs = append(commits, fields[1]), append(blobs, fields[0])
		}
	}
	return readNotes(ctx, root, commits, blobs)
}

// readNotes reads the note of each commit from its blob.
func readNotes(ctx context.Context, root string, commits, blobs []string) (EvidenceLines, error) {
	if len(commits) == 0 {
		return EvidenceLines{}, nil
	}
	cmd := gitCommandContext(ctx, root, "cat-file", "--batch=%(objecttype) %(objectsize)")
	cmd.Stdin = strings.NewReader(strings.Join(blobs, "\n") + "\n")
	out, truncated, err := boundedOutput(cmd, maxEvidenceBytes)
	if err != nil {
		return nil, fmt.Errorf("reading evidence notes: %w", err)
	}
	if truncated {
		return nil, fmt.Errorf("the evidence notes are larger than %d MiB", maxEvidenceBytes>>20)
	}
	lines := make(EvidenceLines, len(commits))
	for _, commit := range commits {
		head, rest, ok := bytes.Cut(out, []byte("\n"))
		kind, digits, _ := strings.Cut(string(head), " ")
		size, err := strconv.Atoi(digits)
		if !ok || kind != "blob" || err != nil || size < 0 || size >= len(rest) {
			return nil, errors.New("git returned an unexpected evidence note")
		}
		for line := range bytes.SplitSeq(rest[:size], []byte("\n")) {
			if line = bytes.TrimSpace(line); len(line) > 0 {
				lines[commit] = append(lines[commit], line)
			}
		}
		out = rest[size+1:]
	}
	return lines, nil
}

// FetchEvidence gets remote's evidence notes and merges them into this
// repository's. No line of either side is lost.
func FetchEvidence(ctx context.Context, root, remote string) (FetchStatus, error) {
	return evidenceNotes.fetch(ctx, root, remote)
}

// PushEvidence sends the evidence notes to remote after merging what is
// there. change gets all notes as they are then and returns what they are to
// be; the history of the notes still holds what it leaves out. When somebody
// else pushes in between, it is asked again.
func PushEvidence(ctx context.Context, root, remote string, change func(EvidenceLines) EvidenceLines) (FetchStatus, error) {
	return evidenceNotes.push(ctx, root, remote, func() error {
		now, err := ReadEvidence(ctx, root)
		if err != nil {
			return err
		}
		given := EvidenceLines{} // which change may modify
		maps.Copy(given, now)
		return writeEvidence(ctx, root, now, change(given))
	})
}

func writeEvidence(ctx context.Context, root string, now, want EvidenceLines) error {
	commits := EvidenceLines{}
	maps.Copy(commits, now)
	maps.Copy(commits, want)
	for _, commit := range slices.Sorted(maps.Keys(commits)) {
		if !ValidSHA(commit) {
			return errors.New("invalid commit")
		}
		was, body := noteBody(now[commit]), noteBody(want[commit])
		switch {
		case bytes.Equal(was, body):
			continue
		case len(body) == 0:
			if _, err := runGit(ctx, root, "notes", "--ref="+EvidenceRef, "remove", "--ignore-missing", commit); err != nil {
				return err
			}
			continue
		case len(body) > MaxNoteBytes:
			return fmt.Errorf("the evidence about commit %s is larger than %d bytes", commit[:8], MaxNoteBytes)
		}
		cmd := gitCommandContext(ctx, root, "notes", "--ref="+EvidenceRef, "add", "-f", "-F", "-", commit)
		cmd.Stdin = bytes.NewReader(body)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("writing evidence notes: %s: %w", strings.TrimSpace(string(out)), err)
		}
	}
	return nil
}

// noteBody writes each line once, in the order that Git's merge also uses.
func noteBody(lines [][]byte) []byte {
	lines = slices.Clone(lines)
	slices.SortFunc(lines, bytes.Compare)
	lines = slices.CompactFunc(lines, bytes.Equal)
	if len(lines) == 0 {
		return nil
	}
	return append(bytes.Join(lines, []byte("\n")), '\n')
}
