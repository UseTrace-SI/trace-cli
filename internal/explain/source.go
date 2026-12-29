// Package explain answers one question: why is this line here? It joins what
// the recording, Trace notes, Git, Trace Graph and the recorded checks say
// about a line, and names what is missing and why. The command line, the
// terminal UI, the MCP server and the pull request report use it, so they
// give the same answer.
package explain

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

// Source is the history that explains lines: the repository's Trace store or,
// in a clone without one, a temporary store that holds only its Trace notes.
type Source struct {
	Root   string
	Engine *engine.Engine
	// Notes selects the imported notes to consult. TraceNotes is set when the
	// repository has any.
	Notes attribution.Notes
	// NotesOnly is set when there is no local Trace history.
	NotesOnly bool
	// Trust is the set of keys the notes were verified against.
	Trust notesig.Trust
	// SharedProblem says why the evidence that others shared was not read.
	SharedProblem error

	team  func() notesig.Trust
	close func() error
}

func newSource(root string, e *engine.Engine, trust notesig.Trust) *Source {
	return &Source{Root: root, Engine: e, Trust: trust, team: sync.OnceValue(func() notesig.Trust {
		team, _ := notesig.TeamTrust(root)
		return team
	})}
}

// Evidence reads what was said about changes, here and by others. Whose word
// counts depends on the trusted branch and not on Trust.
func (s *Source) Evidence() evidence.Reader {
	return evidence.NewReader(s.Engine.DB, s.team())
}

// RefreshEvidence takes in what others shared, as far as Git has it here.
func (s *Source) RefreshEvidence(ctx context.Context) (evidence.Received, error) {
	return evidence.Refresh(ctx, s.Engine.DB.DB, s.Root, s.team, func(ctx context.Context) (evidence.Rules, error) {
		silence, err := policy.Receiving(ctx, s.Root)
		if err != nil {
			return evidence.Rules{}, err
		}
		return evidence.Rules{ID: silence.ID(), Withhold: evidence.ByFile(silence.Reason)}, nil
	})
}

// Close releases what Open opened.
func (s *Source) Close() error {
	if s.close == nil {
		return nil
	}
	return s.close()
}

// Open opens root's history and takes in its Trace notes and the evidence that
// others shared, as far as Git has them here. A problem with either is
// reported on warn and does not stop a repository with local history from
// answering. With allowEmpty, a checkout that has neither local history nor
// notes opens too, and explains nothing.
func Open(ctx context.Context, root string, trust notesig.Trust, warn io.Writer, allowEmpty bool) (*Source, error) {
	var err error
	s := newSource(root, nil, trust)
	if _, statErr := os.Stat(filepath.Join(root, ".trace", "trace.db")); statErr == nil {
		if s.Engine, err = engine.Open(root); err != nil {
			return nil, err
		}
		s.close = s.Engine.Close
	} else {
		has, err := gitx.HasNotes(root)
		if !allowEmpty && (err != nil || !has) {
			return nil, fmt.Errorf("trace is not initialized in %s; run `trace init` there, or fetch Trace notes: git fetch origin %s:%s",
				root, gitx.NotesRef, gitx.NotesRef)
		}
		if err := s.openNotesOnly(); err != nil {
			return nil, err
		}
	}
	if err := s.readNotes(ctx); err != nil {
		if s.NotesOnly {
			return nil, errors.Join(err, s.Close())
		}
		fmt.Fprintf(warn, "warning: %v\n", err)
	}
	return s, nil
}

// With explains from a history that is open already and stays open. When the
// Trace notes cannot be read, the recorded history answers alone.
func With(ctx context.Context, e *engine.Engine, trust notesig.Trust) (*Source, error) {
	s := newSource(e.Root, e, trust)
	return s, s.readNotes(ctx)
}

func (s *Source) readNotes(ctx context.Context) error {
	_, any, err := interop.RefreshTraceNotesWith(ctx, s.Engine.DB.DB, s.Root, s.Trust)
	switch {
	case err != nil:
		err = fmt.Errorf("reading Trace notes: %w", err)
	case any:
		s.Notes |= attribution.TraceNotes
	}
	if _, s.SharedProblem = s.RefreshEvidence(ctx); s.SharedProblem != nil {
		err = errors.Join(err, fmt.Errorf("reading shared evidence: %w", s.SharedProblem))
	}
	return err
}

func (s *Source) openNotesOnly() error {
	dir, err := os.MkdirTemp("", "trace-notes-")
	if err != nil {
		return err
	}
	remove := func() error { return os.RemoveAll(dir) }
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		return errors.Join(err, remove())
	}
	blobs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		return errors.Join(err, db.Close(), remove())
	}
	s.Engine, s.NotesOnly = &engine.Engine{Root: s.Root, DB: db, Blobs: blobs}, true
	s.close = func() error { return errors.Join(s.Engine.Close(), remove()) }
	return nil
}

// OpenNoteReview reads only the locally available Trace notes. It snapshots
// them into a private temporary store, even if a recorder starts during
// review. No local conversations or shared evaluation records are opened.
func OpenNoteReview(ctx context.Context, root string, trust notesig.Trust) (*Source, interop.Report, error) {
	s := newSource(root, nil, trust)
	if err := s.openNotesOnly(); err != nil {
		return nil, interop.Report{}, err
	}
	report, _, err := interop.RefreshTraceNotesWith(ctx, s.Engine.DB.DB, root, trust)
	if err != nil {
		return nil, report, errors.Join(err, s.Close())
	}
	s.Notes = attribution.TraceNotes
	return s, report, nil
}

// Commit explains 1-based lines of a file as committed in sha.
func (s *Source) Commit(sha, file string, lines []int) ([]attribution.Origin, error) {
	origins, err := attribution.ExplainCommitLinesFrom(s.Engine.DB, s.Engine.Blobs, s.Root, sha, file, lines, s.Notes)
	if err != nil {
		return nil, err
	}
	for i := range origins {
		origins[i] = s.origin(origins[i])
	}
	return origins, nil
}

// Working explains 1-based lines of a file whose content is text now. With
// all, each line also lists the earlier edits that only changed its format.
func (s *Source) Working(file, text string, lines []int, all bool) ([][]attribution.Origin, error) {
	found, err := attribution.ExplainLinesFrom(s.Engine.DB, s.Engine.Blobs, s.Root, file, text, lines, all, s.Notes)
	if err != nil {
		return nil, err
	}
	for _, origins := range found {
		for i := range origins {
			origins[i] = s.origin(origins[i])
		}
	}
	return found, nil
}

// At explains one line, the newest edit last. With all, the earlier edits
// that only changed its format come first.
func (s *Source) At(p Place, all bool) ([]attribution.Origin, error) {
	if p.Revision != "" {
		return s.Commit(p.Revision, p.File, []int{p.Line})
	}
	found, err := s.Working(p.File, p.Text, []int{p.Line}, all)
	if err != nil {
		return nil, err
	}
	return found[0], nil
}

// origin adjusts an answer for a clone without local history. Its empty store
// cannot tell a line present before recording began from one Trace never saw,
// so only a note can explain a line there.
func (s *Source) origin(o attribution.Origin) attribution.Origin {
	if !s.NotesOnly {
		return o
	}
	message := "no Trace note covers this line"
	if o.Imported != nil {
		message = fromNote(o.Imported.Source) + "; this clone has no local Trace history"
	}
	return attribution.Origin{Agent: "unknown", Commit: o.Commit, OriginCommit: o.OriginCommit, Path: o.Path, Rewrites: o.Rewrites,
		Confidence: attribution.Uncertain, Message: message, Imported: o.Imported}
}

// Signature describes a Trace note's signature for people.
func Signature(h *attribution.ImportedOrigin) string {
	switch h.Signature {
	case "valid":
		return "signed by trusted key " + h.Signer
	case "unknown-key":
		return "signed by untrusted key " + h.Signer
	case "unsigned":
		return "unsigned"
	}
	return ""
}

// SourceName names a note source for people.
func SourceName(source string) string {
	switch source {
	case interop.SourceTraceNotes:
		return "Trace note"
	case interop.SourceAgentTrace:
		return "Agent Trace record"
	}
	return "Git AI note"
}

func fromNote(source string) string {
	if source == interop.SourceAgentTrace {
		return "from an " + SourceName(source)
	}
	return "from a " + SourceName(source)
}
