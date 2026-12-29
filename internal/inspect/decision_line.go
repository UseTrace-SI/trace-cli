package inspect

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// DecisionLine describes a shared recorded turn. It cannot establish what
// the author intended, whether a proposal was adopted or where it was merged.
type DecisionLine struct {
	Status string `json:"status"`
	Side   string `json:"side,omitempty"`
	Path   string `json:"path,omitempty"`
	Number int    `json:"number,omitempty"`
	Step   int64  `json:"step,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// The native window owns these values. No memory ID comes from the renderer.
type DecisionCheck struct {
	Pair                MemoryPair
	FileScope           bool
	Days, Offset, Index int
}

type lineOrigin struct {
	Step   int64
	Commit string
}

// Decode only the identifiers needed for the join. The redacted memory
// content, request, reply and rest of the brief stay out of the view model.
type memorySource struct {
	ID      string `json:"id"`
	Scope   string `json:"scope"`
	Source  string `json:"source"`
	Session string `json:"session_id"`
	Turn    string `json:"turn_id"`
}
type savedTurn struct {
	ID          string   `json:"turn_id"`
	Step        int64    `json:"step"`
	Paths       []string `json:"paths"`
	Interrupted bool     `json:"interrupted"`
}
type savedSession struct {
	ID    string      `json:"session_id"`
	Turns []savedTurn `json:"turns"`
}

var errDecisionChanged = errors.New("the decision changed. Refresh memory review and try again")

func (m memorySource) linked() bool {
	return m.Source == "trace-import" && m.Turn != "" && m.Session != ""
}

// Brain indexes Trace turn memories in the turns collection. Their
// extracted decisions have project scope. The refreshed preview has already
// checked the source database and turn mapping for that collection.
func (m memorySource) inScope(scope string) bool {
	if m.Scope == "turns" && m.Source == "trace-import" {
		return scope == "project" && m.linked()
	}
	return m.Scope == scope
}

func decisionMatch(orig lineOrigin, path string, line int, report savedSession, sources [2]memorySource) DecisionLine {
	missing := DecisionLine{Status: "no-match"}
	var selected *savedTurn
	for i := range report.Turns {
		if report.Turns[i].Step == orig.Step {
			if selected != nil {
				return missing
			}
			selected = &report.Turns[i]
		}
	}
	if selected == nil || selected.Interrupted || !slices.Contains(selected.Paths, path) {
		return missing
	}
	side := ""
	for i, memory := range sources {
		if memory.linked() && memory.Turn == selected.ID && memory.Session == report.ID {
			if side != "" {
				return missing
			}
			side = [2]string{"earlier", "later"}[i]
		}
	}
	if side == "" {
		return missing
	}
	// The head saved when the turn began may precede its changes. Only
	// expose a commit attributed to the selected line itself.
	commit := orig.Commit
	if !commitID.MatchString(commit) || strings.Trim(commit, "0") == "" {
		commit = ""
	}
	return DecisionLine{Status: "match", Side: side, Path: path, Number: line, Step: orig.Step, Commit: commit}
}

func (s *Session) CheckDecision(v *View, line int, check DecisionCheck) (DecisionLine, error) {
	if s.project.Review {
		return DecisionLine{}, errReview
	}
	if v == nil || v.owner != s || !v.lines[line] || check.Index < 0 || check.Index >= memoryPageSize {
		return DecisionLine{}, errScope
	}
	orig, ok := v.origins[line]
	if !ok {
		return DecisionLine{Status: "no-line"}, nil
	}
	var scope *View
	if check.FileScope {
		scope = v
	}
	// Revalidate the exact pair against Brain's current scope, fact quotes
	// and import mappings. A new or removed item can shift a page.
	fresh, err := s.ReviewMemory(scope, check.Days, check.Offset)
	if err != nil {
		return DecisionLine{}, err
	}
	if check.Index >= len(fresh.Items) || fresh.Items[check.Index] != check.Pair {
		return DecisionLine{}, errDecisionChanged
	}
	db, _, err := s.brainPaths()
	if err != nil {
		return DecisionLine{}, err
	}
	var sources [2]memorySource
	for i, ev := range [2]MemoryEvidence{check.Pair.Earlier, check.Pair.Later} {
		if ev.Origin != "extracted" || ev.FactID == "" || ev.Caution {
			continue
		}
		if err := s.query("trace-brain", &sources[i], "--db", db, "get", "--metadata-only", "--", ev.MemoryID); err != nil {
			return DecisionLine{}, err
		}
		if sources[i].ID != ev.MemoryID || !sources[i].inScope(fresh.Scope) {
			return DecisionLine{}, errDecisionChanged
		}
	}
	if !sources[0].linked() && !sources[1].linked() {
		return DecisionLine{Status: "no-source"}, nil
	}
	var response struct {
		Brief savedSession `json:"brief"`
	}
	if err := s.read("brief", url.Values{"step": {strconv.FormatInt(orig.Step, 10)}}, &response); err != nil {
		return DecisionLine{}, err
	}
	// The source text may be unchanged after a commit or a rewrite. Recheck
	// the attribution as well as the file version before showing a match.
	_, current, err := s.Read(v.path, line)
	if err != nil {
		return DecisionLine{}, err
	}
	if current.version != v.version || current.origins[line] != orig {
		return DecisionLine{}, errStale
	}
	return decisionMatch(orig, v.path, line, response.Brief, sources), nil
}
