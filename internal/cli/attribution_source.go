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
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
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
	// trust is the set of keys notes were verified against.
	trust notesig.Trust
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
	return openAttributionWith(ctx, repoFlag, warn, nil)
}

// openAttributionWith is openAttribution with the trusted keys trustFor
// returns, instead of the working tree's .trace-keys, when it is set.
func openAttributionWith(ctx context.Context, repoFlag string, warn io.Writer, trustFor func(root string) (notesig.Trust, error)) (*attributionSource, error) {
	root, err := rootFromFlag(repoFlag)
	if err != nil {
		return nil, err
	}
	// Problems in the working tree's trust file are reported by `trace
	// notes verify`; the keys that could be read still count.
	trust, _ := notesig.RepositoryTrust(root)
	if trustFor != nil {
		if trust, err = trustFor(root); err != nil {
			return nil, err
		}
	}
	return openSource(ctx, root, trust, warn, false)
}

// openSource opens root's history. With allowEmpty, a checkout that has
// neither local history nor notes opens too, and explains nothing.
func openSource(ctx context.Context, root string, trust notesig.Trust, warn io.Writer, allowEmpty bool) (*attributionSource, error) {
	var err error
	s := &attributionSource{root: root}
	if _, statErr := os.Stat(filepath.Join(root, ".trace", "trace.db")); statErr == nil {
		if s.engine, err = engine.Open(root); err != nil {
			return nil, err
		}
	} else {
		has, err := gitx.HasNotes(root)
		if !allowEmpty && (err != nil || !has) {
			return nil, fmt.Errorf("trace is not initialized: %w (run `trace init`, or fetch Trace notes: git fetch origin %s:%s)",
				statErr, gitx.NotesRef, gitx.NotesRef)
		}
		if err := s.openNotesOnly(); err != nil {
			return nil, err
		}
	}
	s.trust = trust
	_, any, err := interop.RefreshTraceNotesWith(ctx, s.engine.DB.DB, root, trust)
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
	return attribution.Origin{Agent: "unknown", Commit: o.Commit, OriginCommit: o.OriginCommit, Path: o.Path, Rewrites: o.Rewrites,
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
	switch source {
	case interop.SourceTraceNotes:
		return "Trace note"
	case interop.SourceAgentTrace:
		return "Agent Trace record"
	}
	return "Git AI note"
}

// committedTrust returns a trustFor that reads the keys committed at rev and
// reports problems with them on warn.
func committedTrust(rev string, warn io.Writer) func(root string) (notesig.Trust, error) {
	return func(root string) (notesig.Trust, error) {
		sha, err := resolveOne(root, rev)
		if err != nil {
			return notesig.Trust{}, err
		}
		trust, problems := notesig.CommittedTrust(root, sha)
		for _, p := range problems {
			fmt.Fprintf(warn, "warning: %s at %s: %v\n", notesig.TrustFile, shortSHA(sha), p)
		}
		return trust, nil
	}
}
