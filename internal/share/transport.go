package share

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
)

// Sent says what a push changed on the remote.
type Sent struct {
	Added int `json:"added"`
	// Removed counts statements that expired, were taken back or may no
	// longer be shared.
	Removed int `json:"removed"`
	// Received is what others had shared in the meantime, and the push itself.
	Received evidence.Received `json:"received"`
}

// Push shares the evidence about a change with everybody who can read remote.
// When it fails, nothing counts as shared.
func Push(ctx context.Context, src *explain.Source, remote string, o Options) (*Bundle, Sent, error) {
	var sent Sent
	b, err := Collect(ctx, src, o)
	if err != nil {
		return nil, sent, err
	}
	silence, err := policy.Receiving(ctx, src.Root)
	if err != nil {
		return nil, sent, err
	}
	now := time.Now().UnixMilli()
	if _, err := gitx.PushEvidence(ctx, src.Root, remote, func(there gitx.EvidenceLines) gitx.EvidenceLines {
		want := combine(there, b.Statements, func(s evidence.Signed) string {
			if s.Revision != "" && gitx.CommitExists(src.Root, s.Revision) {
				return s.Revision
			}
			return o.Head
		}, silence.Reason, now, o.Again)
		sent.Added, sent.Removed = missing(want, there), missing(there, want)
		return want
	}); err != nil {
		return nil, sent, err
	}
	sent.Received, err = src.RefreshEvidence(ctx)
	return b, sent, err
}

// combine adds statements to the notes that are there and leaves out what
// has no place in them any more. Lines that cannot be read stay: a newer
// Trace may have written them.
func combine(there gitx.EvidenceLines, add []evidence.Signed, place func(evidence.Signed) string, withhold func(file string) string, now int64, again bool) gitx.EvidenceLines {
	type noted struct {
		evidence.Signed
		commit string
	}
	key := func(s evidence.Signed, id string) string { return s.Signer() + " " + id }
	want := gitx.EvidenceLines{}
	found := map[string]noted{}
	for _, commit := range slices.Sorted(maps.Keys(there)) {
		for _, line := range there[commit] {
			s, err := evidence.Parse(line)
			if err != nil {
				want[commit] = append(want[commit], line)
				continue
			}
			if old, ok := found[key(s, s.ID)]; !ok || evidence.Fuller(s, old.Signed) {
				found[key(s, s.ID)] = noted{s, commit}
			}
		}
	}
	for _, s := range add {
		old, ok := found[key(s, s.ID)]
		if ok && !again && !evidence.Fuller(s, old.Signed) {
			continue
		}
		found[key(s, s.ID)] = noted{s, place(s)}
	}
	takenBack := map[string]bool{}
	for _, s := range found {
		if s.Withdrawal != nil {
			for _, id := range s.Withdrawal.IDs {
				takenBack[key(s.Signed, id)] = true
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(found)) {
		s := found[k]
		if s.ExpiresAt > 0 && s.ExpiresAt <= now || takenBack[k] && s.Withdrawal == nil || s.Finding != nil && withhold(s.Finding.File) != "" {
			continue
		}
		want[s.commit] = append(want[s.commit], s.Line)
	}
	return want
}

// missing counts the lines of a that b does not have.
func missing(a, b gitx.EvidenceLines) int {
	n := 0
	for commit, lines := range a {
		for _, line := range lines {
			if !slices.ContainsFunc(b[commit], func(other []byte) bool { return bytes.Equal(line, other) }) {
				n++
			}
		}
	}
	return n
}

// Fetch takes in what others shared through remote.
func Fetch(ctx context.Context, src *explain.Source, remote string) (gitx.FetchStatus, evidence.Received, error) {
	status, err := gitx.FetchEvidence(ctx, src.Root, remote)
	if err != nil {
		return status, evidence.Received{}, err
	}
	got, err := src.RefreshEvidence(ctx)
	return status, got, err
}

// MaxFile bounds a file of statements.
const MaxFile = 64 << 20

// Import takes in a file of statements.
func Import(ctx context.Context, src *explain.Source, r io.Reader) (evidence.Received, error) {
	var got evidence.Received
	data, err := io.ReadAll(io.LimitReader(r, MaxFile+1))
	if err != nil {
		return got, err
	}
	if len(data) > MaxFile {
		return got, fmt.Errorf("the file is larger than %d MiB", MaxFile>>20)
	}
	var lines [][]byte
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if line = bytes.TrimSpace(line); len(line) > 0 {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return got, errors.New("the file holds no statements")
	}
	silence, err := policy.Receiving(ctx, src.Root)
	if err != nil {
		return got, err
	}
	belongs, err := belongs(ctx, src.Root)
	if err != nil {
		return got, err
	}
	tx, err := src.Engine.DB.BeginTx(ctx, nil)
	if err != nil {
		return got, err
	}
	defer tx.Rollback()
	got, err = evidence.Receive(ctx, tx, src.Evidence(), "file", lines, evidence.Rules{Belongs: belongs, Withhold: evidence.ByFile(silence.Reason)})
	if err != nil {
		return got, err
	}
	return got, tx.Commit()
}

// belongs accepts a statement that names this repository or one of its
// commits. A withdrawal concerns only what its signer said.
func belongs(ctx context.Context, root string) (func(evidence.Statement) bool, error) {
	remotes, err := gitx.Remotes(ctx, root)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, r := range remotes {
		for _, url := range r.URLs {
			if host, name, ok := explain.RemoteRepository(url); ok {
				names = append(names, host+"/"+name)
			}
		}
	}
	return func(s evidence.Statement) bool {
		return s.Withdrawal != nil || slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, s.Repository) }) ||
			gitx.CommitExists(root, s.Revision)
	}, nil
}
