package inspect

import (
	"errors"
	"path/filepath"
	"strconv"
	"time"
)

// Only a bounded pair of short excerpts crosses the bridge. The review
// never asks for a transcript, a queue update or a model invocation.
type MemoryEvidence struct {
	MemoryID   string `json:"memory_id"`
	FactID     string `json:"fact_id,omitempty"`
	Origin     string `json:"origin"`
	Subject    string `json:"subject,omitempty"`
	Predicate  string `json:"predicate,omitempty"`
	Object     string `json:"object,omitempty"`
	ValidFrom  int64  `json:"valid_from"`
	RecordedAt int64  `json:"recorded_at"`
	Quote      string `json:"quote"`
	Requested  bool   `json:"requested,omitempty"`
	Clipped    bool   `json:"clipped,omitempty"`
	Caution    bool   `json:"caution,omitempty"`
}

type MemoryPair struct {
	Kind    string         `json:"kind"`
	Reason  string         `json:"reason"`
	Earlier MemoryEvidence `json:"earlier"`
	Later   MemoryEvidence `json:"later"`
}

type MemoryReview struct {
	ReviewID       int          `json:"review_id,omitempty"` // Assigned by Desktop to the active result page.
	Protocol       int          `json:"protocol"`
	Scope          string       `json:"scope"`
	AsOf           int64        `json:"as_of"`
	Since          int64        `json:"since"`
	Items          []MemoryPair `json:"items"`
	Total          int          `json:"total"`
	Offset         int          `json:"offset"`
	More           bool         `json:"more"`
	Truncated      bool         `json:"truncated"`
	StaleOmitted   int          `json:"stale_omitted"`
	Notes          int          `json:"notes"`
	Facts          int          `json:"facts"`
	LocalOnly      bool         `json:"local_only"`
	ReadOnly       bool         `json:"read_only"`
	SourceVerified bool         `json:"source_verified"`
}

const memoryPageSize = 12

func (s *Session) brainPaths() (string, string, error) {
	if s.project.Review {
		return "", "", errReview
	}
	db, err := s.database("brain", "memory.db")
	if err != nil {
		return "", "", err
	}
	history := filepath.Join(s.root, ".trace", "trace.db")
	if !regularIndex(history) {
		return "", "", errRead
	}
	return db, history, nil
}

// A nil view is the exact project scope. The only other allowed scope is
// the path from the active page, never a path provided by the webview.
func (s *Session) ReviewMemory(view *View, days, offset int) (MemoryReview, error) {
	if s.project.Review {
		return MemoryReview{}, errReview
	}
	if (days != 0 && days != 7 && days != 30) || offset < 0 || offset > 30000 || offset%memoryPageSize != 0 {
		return MemoryReview{}, errors.New("choose an available review period and page")
	}
	scope := "project"
	if view != nil {
		if view.owner != s || !validPath(view.path) {
			return MemoryReview{}, errScope
		}
		scope = view.path
	}
	db, history, err := s.brainPaths()
	if err != nil {
		return MemoryReview{}, err
	}
	args := []string{"--db", db, "consolidate", "preview", "--json", "--scope=" + scope, "--trace-db", history,
		"--limit=" + strconv.Itoa(memoryPageSize), "--offset=" + strconv.Itoa(offset)}
	var since int64
	if days > 0 {
		start := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
		since = start.UnixMilli()
		args = append(args, "--since="+start.Format(time.RFC3339Nano))
	}
	var out MemoryReview
	if err := s.query("trace-brain", &out, args...); err != nil {
		return MemoryReview{}, err
	}
	if !out.valid(scope, offset, since) {
		return MemoryReview{}, errFormat
	}
	return out, nil
}

func (r MemoryReview) valid(scope string, offset int, since int64) bool {
	if r.Protocol != 1 || r.Scope != scope || !r.LocalOnly || !r.ReadOnly || r.SourceVerified ||
		r.Offset != offset || r.Since != since || r.AsOf <= 0 || r.AsOf < since ||
		r.Items == nil || len(r.Items) != min(memoryPageSize, max(0, r.Total-offset)) ||
		r.Total < 0 || r.Total > 30000 || r.More != (offset+len(r.Items) < r.Total) ||
		r.StaleOmitted < 0 || r.Facts < 0 || r.Notes < 0 {
		return false
	}
	for _, p := range r.Items {
		switch p.Kind {
		case "change", "changed", "conflict", "exception", "uncertain", "duplicate":
		default:
			return false
		}
		// Requests never supply the premise of a later comparison.
		if p.Earlier.Requested || p.Later.Requested && (p.Later.Origin != "suggested" ||
			(p.Kind != "change" && p.Kind != "uncertain" && p.Kind != "exception") ||
			p.Later.Predicate != "uses" || p.Earlier.Predicate != "uses" ||
			p.Later.Subject == "" || p.Earlier.Subject != p.Later.Subject ||
			p.Earlier.Object == "" || p.Later.Object == "" || p.Earlier.Object == p.Later.Object) {
			return false
		}
		if p.Reason == "" || p.Earlier.MemoryID == p.Later.MemoryID || p.Earlier.ValidFrom > p.Later.ValidFrom ||
			max(p.Earlier.RecordedAt, p.Later.RecordedAt) < since {
			return false
		}
		for _, e := range []MemoryEvidence{p.Earlier, p.Later} {
			if e.MemoryID == "" || len(e.MemoryID) > 1024 || e.Quote == "" || len(e.Quote) > 2048 ||
				e.RecordedAt < 0 || e.RecordedAt > r.AsOf || e.ValidFrom < 0 || e.ValidFrom > r.AsOf {
				return false
			}
			switch e.Origin {
			case "manual", "extracted":
				if e.FactID == "" {
					return false
				}
			case "note", "suggested":
				if e.FactID != "" {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}
