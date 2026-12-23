package share

import (
	"context"
	"fmt"
	"slices"

	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

// Own finds the shared statements of this computer that names say: an ID, or
// TRAIL/FINDING for all versions of a finding. Without names it finds all.
// Those that were taken back already are left out.
func Own(ctx context.Context, src *explain.Source, names []string) ([]string, error) {
	r := src.Evidence()
	entries, err := r.List(ctx, "", "")
	if err != nil {
		return nil, err
	}
	notes, err := gitx.ReadEvidence(ctx, src.Root)
	if err != nil {
		return nil, err
	}
	shared := map[string]bool{}
	var mine []evidence.Statement
	for _, lines := range notes {
		for _, s := range evidence.SignedBy(r.Key, lines) {
			shared[s.ID] = true
			mine = append(mine, s.Statement)
		}
	}
	gone := map[string]bool{}
	for _, e := range entries {
		if !e.Own {
			continue
		}
		mine = append(mine, e.Statement)
		if e.Withdrawal != nil {
			for _, id := range e.Withdrawal.IDs {
				gone[id] = true
			}
		}
	}
	var ids []string
	take := func(s evidence.Statement) {
		if s.Withdrawal == nil && !gone[s.ID] && !slices.Contains(ids, s.ID) {
			ids = append(ids, s.ID)
		}
	}
	if len(names) == 0 {
		for _, s := range mine {
			if shared[s.ID] {
				take(s)
			}
		}
		slices.Sort(ids)
		return ids, nil
	}
	for _, name := range names {
		found := false
		for _, s := range mine {
			if s.ID == name || s.Finding != nil && evidence.Subject(s.Finding.Trail, s.Finding.ID) == name {
				found = true
				take(s)
			}
		}
		if !found {
			return nil, fmt.Errorf("%s is no statement of yours; `trace evidence list --json` shows their IDs", name)
		}
	}
	return ids, nil
}
