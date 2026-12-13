package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

// attributionSource is the history `why` and `blame` read: the repository's
// Trace store, or, in a clone without one, a temporary store holding only the
// repository's Trace notes.
type attributionSource struct {
	root   string
	engine *engine.Engine
	// notes selects the imported notes to consult; TraceNotes is set when
	// refs/notes/trace holds any hints.
	notes attribution.Notes
	// notesOnly is true when no local Trace history exists.
	notesOnly bool
	cleanup   func() error
}

func (s *attributionSource) Close() error {
	err := s.engine.Close()
	if s.cleanup != nil {
		err = errors.Join(err, s.cleanup())
	}
	return err
}

// openAttribution opens the history for repoFlag's repository and refreshes
// hints from its Trace notes. A notes problem is reported on warn and does
// not stop a repository with local history from answering.
func openAttribution(ctx context.Context, repoFlag string, warn io.Writer) (*attributionSource, error) {
	root, err := rootFromFlag(repoFlag)
	if err != nil {
		return nil, err
	}
	s := &attributionSource{root: root}
	if _, statErr := os.Stat(filepath.Join(root, ".trace", "trace.db")); statErr == nil {
		if s.engine, err = engine.Open(root); err != nil {
			return nil, err
		}
	} else {
		has, err := gitx.HasNotes(root)
		if err != nil || !has {
			return nil, fmt.Errorf("trace is not initialized: %w (run `trace init`, or fetch Trace notes: git fetch origin %s:%s)",
				statErr, gitx.NotesRef, gitx.NotesRef)
		}
		if err := s.openNotesOnly(); err != nil {
			return nil, err
		}
	}
	_, any, err := interop.RefreshTraceNotes(ctx, s.engine.DB.DB, root)
	if err != nil {
		if s.notesOnly {
			return nil, errors.Join(fmt.Errorf("reading Trace notes: %w", err), s.Close())
		}
		fmt.Fprintf(warn, "warning: Trace notes were not read: %v\n", err)
	} else if any {
		s.notes |= attribution.TraceNotes
	}
	return s, nil
}

func (s *attributionSource) openNotesOnly() error {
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
	s.engine, s.notesOnly, s.cleanup = &engine.Engine{Root: s.root, DB: db, Blobs: blobs}, true, remove
	return nil
}

// origin adjusts an answer for a clone without local history. Its empty store
// cannot tell a line present before recording began from one Trace never saw,
// so only a note can explain a line there.
func (s *attributionSource) origin(o attribution.Origin) attribution.Origin {
	if !s.notesOnly {
		return o
	}
	message := "no Trace note covers this line"
	if o.Imported != nil {
		message = "from a " + importedSourceName(o.Imported.Source) + "; this clone has no local Trace history"
	}
	return attribution.Origin{Agent: "unknown", Commit: o.Commit, OriginCommit: o.OriginCommit, Rewrites: o.Rewrites,
		Confidence: attribution.Uncertain, Message: message, Imported: o.Imported}
}

// signatureLabel describes a Trace note's signature for people.
func signatureLabel(h *attribution.ImportedOrigin) string {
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

// importedSourceName names a note source for people.
func importedSourceName(source string) string {
	if source == interop.SourceTraceNotes {
		return "Trace note"
	}
	return "Git AI note"
}
