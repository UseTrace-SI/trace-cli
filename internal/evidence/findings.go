package evidence

import (
	"cmp"
	"slices"
	"strings"
)

// State is what all known versions of one finding add up to.
type State struct {
	Trail string
	ID    string
	Open  bool
	// Shown is the version that describes the finding best.
	Shown Entry
	// Closed lists the closings that stand and that nobody replaced. There is
	// more than one when people closed it without knowing of each other.
	Closed []Entry
	// Disputed is set when the finding is open although somebody closed it:
	// it was reported again by a review that did not know of the closing, or
	// the closing did not know of the review.
	Disputed bool
	// Claims lists closings by keys that this repository does not trust. They
	// change nothing.
	Claims []Entry
	// History lists every version, oldest first.
	History []Entry
}

// Fold works out where a finding stands from its versions, in any order.
//
// Each version names those its author knew, so the versions that nobody
// replaced are the current ones. The finding is closed only when all of those
// closed it: a closing that was made offline does not hide a later report.
// Anybody may report. Only this computer and trusted keys may close.
func Fold(versions []Entry) State {
	var s State
	history := slices.Clone(versions)
	slices.SortFunc(history, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.At, b.At), strings.Compare(a.ID, b.ID), strings.Compare(a.Signer(), b.Signer()))
	})
	s.History = history
	var counted []Entry
	for _, v := range history {
		s.Trail, s.ID = v.Finding.Trail, v.Finding.ID
		if v.Finding.Open() || v.Reliable() {
			counted = append(counted, v)
		} else {
			s.Claims = append(s.Claims, v)
		}
	}
	heads := unreplaced(counted)
	if len(heads) == 0 {
		// Only versions that name each other in a circle leave none.
		heads = counted
	}
	var open []Entry
	for _, v := range heads {
		if v.Finding.Open() {
			open = append(open, v)
		} else {
			s.Closed = append(s.Closed, v)
		}
	}
	s.Open = len(open) > 0
	s.Disputed = s.Open && len(s.Closed) > 0
	switch {
	case len(open) > 0:
		s.Shown = best(open)
	case len(s.Closed) > 0:
		s.Shown = best(s.Closed)
	case len(history) > 0:
		s.Shown = best(history)
	}
	return s
}

// Latest are the IDs of the versions that no other one names, whoever made
// them. Whoever looks at the finding now has seen these.
func (s State) Latest() []string {
	var out []string
	for _, v := range s.History {
		if !slices.Contains(out, v.ID) && !slices.ContainsFunc(s.History, func(w Entry) bool { return slices.Contains(w.Finding.After, v.ID) }) {
			out = append(out, v.ID)
		}
	}
	return out
}

// unreplaced leaves out the versions that a later one names. A stranger's
// version does not replace a trusted one.
func unreplaced(versions []Entry) []Entry {
	var out []Entry
	for _, v := range versions {
		if !slices.ContainsFunc(versions, func(w Entry) bool {
			return slices.Contains(w.Finding.After, v.ID) && (w.Reliable() || !v.Reliable() || w.Key.Equal(v.Key))
		}) {
			out = append(out, v)
		}
	}
	return out
}

// best picks the version to show: a reliable one before a stranger's, then
// the newest.
func best(versions []Entry) Entry {
	return slices.MaxFunc(versions, func(a, b Entry) int {
		return cmp.Or(compareBool(a.Reliable(), b.Reliable()), cmp.Compare(a.At, b.At), strings.Compare(b.ID, a.ID))
	})
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}
