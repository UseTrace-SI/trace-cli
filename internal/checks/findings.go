package checks

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// Finding is an open review finding, from a local trail or from a teammate.
// Its text stays out, because reports that name findings can be public.
type Finding struct {
	TrailID  string `json:"trail_id"`
	ID       string `json:"finding_id"`
	Severity string `json:"severity"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	// Revision is the commit that was reviewed. It is empty when the review
	// was of changes that nobody had committed yet.
	Revision string `json:"revision,omitempty"`
	// By names the teammate who reported it as .trace-keys does, or else the
	// key, and Trusted is set when the repository lists the key.
	By      string `json:"by,omitempty"`
	Trusted bool   `json:"trusted,omitempty"`
	// Disputed is set when somebody closed it without knowing this report.
	Disputed bool `json:"disputed,omitempty"`
}

// OpenFindings lists the open findings of a change, the most severe first:
// those of a review of one of its commits, or of a commit that Git rewrote
// into one. A review of changes that were not committed names no commit, so
// its findings belong to the change when they are in files, the files that it
// touches.
//
// Elsewhere are the other open findings in these files. They can be about an
// earlier version of the change, about code from before it or about another
// branch; nothing here tells which.
func OpenFindings(ctx context.Context, r evidence.Reader, root, base, head string, files []string) (open, elsewhere []Finding, err error) {
	change, err := NewChange(ctx, r, root, base, head)
	if err != nil {
		return nil, nil, err
	}
	states, err := change.Findings(ctx, r, files)
	if err != nil {
		return nil, nil, err
	}
	open, elsewhere = sortFindings(change, r, states, files)
	return open, elsewhere, nil
}

// OpenInFile lists the open findings in a file as it was at head, or before.
func OpenInFile(ctx context.Context, r evidence.Reader, root, head, file string) ([]Finding, error) {
	change, err := NewChange(ctx, r, root, "", head)
	if err != nil {
		return nil, err
	}
	states, err := r.About(ctx, nil, []string{file})
	if err != nil {
		return nil, err
	}
	open, _ := sortFindings(change, r, states, []string{file})
	return slices.DeleteFunc(open, func(f Finding) bool { return f.File != file }), nil
}

func sortFindings(change *Change, r evidence.Reader, states []evidence.State, files []string) (open, elsewhere []Finding) {
	open = []Finding{}
	for _, s := range states {
		if !s.Open {
			continue
		}
		shown := s.Shown
		f := Finding{TrailID: s.Trail, ID: s.ID, Severity: shown.Finding.Severity, File: shown.Finding.File, Line: shown.Finding.Line,
			Revision: shown.Revision, Disputed: s.Disputed}
		if !shown.Own {
			f.By, f.Trusted = textutil.Printable(r.Trust.Name(shown.Key)), shown.Trusted
		}
		here := slices.Contains(files, f.File)
		switch {
		case f.Revision == "" && here, change.Has(f.Revision):
			open = append(open, f)
		case here:
			elsewhere = append(elsewhere, f)
		}
	}
	for _, list := range [][]Finding{open, elsewhere} {
		slices.SortFunc(list, func(a, b Finding) int {
			return cmp.Or(review.CompareSeverity(a.Severity, b.Severity), strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line),
				strings.Compare(a.ID, b.ID), strings.Compare(a.TrailID, b.TrailID))
		})
	}
	return open, elsewhere
}
