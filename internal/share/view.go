package share

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/checks"
	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// View is what this computer and others said about a change.
type View struct {
	Base string `json:"base,omitempty"`
	Head string `json:"head"`
	// All is set when the view is not limited to the change.
	All        bool         `json:"all,omitempty"`
	Findings   []Finding    `json:"findings"`
	Checks     []Check      `json:"checks"`
	Decisions  []Decision   `json:"decisions"`
	Authorship []Authorship `json:"authorship"`
	// Unread counts statements in the notes of these commits that this version
	// of Trace does not take, by the reason.
	Unread map[string]int `json:"unread,omitempty"`
}

// By says whose word something is.
type By struct {
	// Name is "you", what .trace-keys calls the key, or the key's ID.
	Name  string `json:"name"`
	KeyID string `json:"key_id,omitempty"`
	You   bool   `json:"you,omitempty"`
	// Trusted is set when the key is in the repository's list.
	Trusted bool `json:"trusted,omitempty"`
}

// Finding is where a review finding stands and how it got there.
type Finding struct {
	Trail    string `json:"trail_id"`
	ID       string `json:"finding_id"`
	Status   string `json:"status"`
	Severity string `json:"severity"`
	Title    string `json:"title,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Reviewer string `json:"reviewer,omitempty"`
	// Disputed is set when somebody closed it without knowing the report that
	// keeps it open.
	Disputed bool `json:"disputed,omitempty"`
	// History lists its versions, oldest first.
	History []Version `json:"history"`
}

// Version is one step in the history of a finding.
type Version struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// Revision is the commit that was reviewed or, once it is closed, the one
	// at which it was closed. It can be empty.
	Revision string `json:"revision,omitempty"`
	Reason   string `json:"reason,omitempty"`
	At       int64  `json:"at"`
	By       By     `json:"by"`
	// Counts is unset for a closing by a key that the repository does not
	// list.
	Counts bool `json:"counts"`
}

// Check is the last run of a check that one person or job reported.
type Check struct {
	Name     string `json:"name"`
	Result   string `json:"result"`
	Revision string `json:"revision"`
	// Current is set when it ran on exactly the last commit of the change and
	// on nothing else.
	Current     bool                `json:"current"`
	InputState  string              `json:"input_state,omitempty"`
	Tests       *evidence.TestCount `json:"tests,omitempty"`
	FailedTests []string            `json:"failed_tests,omitempty"`
	At          int64               `json:"at"`
	By          By                  `json:"by"`
}

// Decision is what somebody decided last.
type Decision struct {
	ID       string `json:"id"`
	Verdict  string `json:"verdict"`
	Reason   string `json:"reason,omitempty"`
	Revision string `json:"revision"`
	Current  bool   `json:"current"`
	At       int64  `json:"at"`
	By       By     `json:"by"`
}

// Authorship is somebody's count of who wrote the change.
type Authorship struct {
	Revision string `json:"revision"`
	Current  bool   `json:"current"`
	By       By     `json:"by"`
	// Partly is set when the count leaves out files that may not be shared.
	Partly bool `json:"partly,omitempty"`
	evidence.AuthorshipSummary
}

// Known gathers what was said about a change, judged by the keys of r. With
// all, the change does not matter and head only tells what is current.
func Known(ctx context.Context, src *explain.Source, r evidence.Reader, base, head string, all bool) (*View, error) {
	v := &View{Base: base, Head: head, All: all, Findings: []Finding{}, Checks: []Check{}, Decisions: []Decision{}, Authorship: []Authorship{}}
	change, err := checks.NewChange(ctx, r, src.Root, base, head)
	if err != nil {
		return nil, err
	}
	var paths []string
	if base != "" {
		if paths, err = gitx.DiffPaths(ctx, src.Root, base, head); err != nil {
			return nil, err
		}
	}
	var states []evidence.State
	if all {
		states, err = r.Findings(ctx, "")
	} else {
		states, err = change.Findings(ctx, r, paths)
	}
	if err != nil {
		return nil, err
	}
	for _, s := range states {
		if all || concerns(change, paths, s) {
			v.Findings = append(v.Findings, NewFinding(s, r.Trust))
		}
	}
	here, err := v.addChecks(ctx, src)
	if err != nil {
		return nil, err
	}
	entries, err := r.List(ctx, "", "")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		by := whose(e, r.Trust)
		current := e.Revision == head
		switch {
		case e.Check != nil && e.Own && here[e.ID]: // it came back
		case e.Check != nil:
			c := e.Check
			var failed []string
			for _, name := range c.FailedTests {
				failed = append(failed, textutil.Printable(name))
			}
			v.Checks = append(v.Checks, Check{Name: textutil.Printable(c.Name), Result: c.Result, Revision: e.Revision, Current: current && exact(c.InputState),
				InputState: c.InputState, Tests: c.Tests, FailedTests: failed, At: e.At, By: by})
		case e.Decision != nil:
			v.Decisions = append(v.Decisions, Decision{ID: e.ID, Verdict: e.Decision.Verdict, Reason: textutil.Printable(e.Decision.Reason),
				Revision: e.Revision, Current: current, At: e.At, By: by})
		case e.Authorship != nil:
			v.Authorship = append(v.Authorship, Authorship{Revision: e.Revision, Current: current, By: by, Partly: slices.Contains(e.Withheld, someFiles), AuthorshipSummary: *e.Authorship})
		}
	}
	in := func(revision string) bool { return all || change.Has(revision) }
	v.Checks = slices.DeleteFunc(v.Checks, func(c Check) bool { return !in(c.Revision) })
	v.Decisions = slices.DeleteFunc(v.Decisions, func(d Decision) bool { return !in(d.Revision) })
	v.Authorship = slices.DeleteFunc(v.Authorship, func(a Authorship) bool { return !in(a.Revision) })
	v.latest()
	if src.SharedProblem != nil {
		return v, nil // the notes cannot be read
	}
	notes, err := gitx.ReadEvidence(ctx, src.Root)
	if err != nil {
		return nil, err
	}
	for commit, lines := range notes {
		if in(commit) {
			v.countUnread(lines)
		}
	}
	return v, nil
}

func (v *View) countUnread(lines [][]byte) {
	for _, line := range lines {
		var problem evidence.Problem
		if _, err := evidence.Parse(line); errors.As(err, &problem) {
			if v.Unread == nil {
				v.Unread = map[string]int{}
			}
			v.Unread[problem.Error()]++
		}
	}
}

// exact reports whether a check read exactly the files of its commit, as far
// as it says.
func exact(input string) bool { return input == "" || input == "clean" }

func whose(e evidence.Entry, trust notesig.Trust) By {
	if e.Own {
		return By{Name: "you", KeyID: e.KeyID(), You: true, Trusted: e.Trusted}
	}
	return By{Name: textutil.Printable(trust.Name(e.Key)), KeyID: e.KeyID(), Trusted: e.Trusted}
}

// NewFinding describes where a finding stands.
func NewFinding(s evidence.State, trust notesig.Trust) Finding {
	shown := s.Shown.Finding
	f := Finding{Trail: s.Trail, ID: s.ID, Status: shown.Status, Severity: shown.Severity, Title: textutil.Printable(shown.Title), File: textutil.Printable(shown.File),
		Line: shown.Line, Reviewer: textutil.Printable(shown.Reviewer), Disputed: s.Disputed}
	for _, e := range s.History {
		if shown.Title == "" && e.Finding.Title != "" {
			f.Title = textutil.Printable(e.Finding.Title) // somebody answered a copy without it
		}
		version := Version{ID: e.ID, Status: e.Finding.Status, Revision: e.Revision, Reason: textutil.Printable(e.Finding.Reason), At: e.At, By: whose(e, trust),
			Counts: e.Finding.Open() || e.Reliable()}
		if !e.Finding.Open() {
			version.Revision = e.Finding.ClosedRevision
		}
		f.History = append(f.History, version)
	}
	return f
}

// addChecks adds the checks that ran here and returns their IDs.
func (v *View) addChecks(ctx context.Context, src *explain.Source) (map[string]bool, error) {
	evals, err := checks.List(ctx, src.Engine.DB, "")
	if err != nil {
		return nil, err
	}
	here := map[string]bool{}
	for _, ev := range evals {
		here[ev.ID] = true
		c := Check{Name: ev.Name, Result: "failed", Revision: ev.Head, Current: ev.Head == v.Head && exact(ev.InputState), InputState: ev.InputState, At: ev.CreatedAt, By: By{Name: "you", You: true}}
		if ev.Status == "pass" {
			c.Result = "passed"
		}
		if reports, err := testreport.Unpack(ev.Results); ev.Results != "" && err == nil {
			n := testreport.Count(reports)
			c.Tests = &evidence.TestCount{Passed: n.Passed, Failed: n.Failed, Skipped: n.Skipped}
		}
		v.Checks = append(v.Checks, c)
	}
	return here, nil
}

// latest keeps, of each person or job, the last run of each check, the last
// decision and the count for the latest commit that leaves the least open.
func (v *View) latest() {
	slices.SortStableFunc(v.Checks, func(a, b Check) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(person(a.By), person(b.By)), later(a.Current, b.Current, a.At, b.At))
	})
	v.Checks = slices.CompactFunc(v.Checks, func(a, b Check) bool { return a.Name == b.Name && person(a.By) == person(b.By) })
	slices.SortStableFunc(v.Decisions, func(a, b Decision) int {
		return cmp.Or(strings.Compare(person(a.By), person(b.By)), cmp.Compare(b.At, a.At), strings.Compare(b.ID, a.ID))
	})
	v.Decisions = slices.CompactFunc(v.Decisions, func(a, b Decision) bool { return person(a.By) == person(b.By) })
	slices.SortStableFunc(v.Authorship, func(a, b Authorship) int {
		return cmp.Or(later(a.Current, b.Current, 0, 0), cmp.Compare(a.Unknown, b.Unknown), strings.Compare(a.By.KeyID, b.By.KeyID))
	})
	v.Authorship = v.Authorship[:min(1, len(v.Authorship))]
}

// person is the same for all statements of this computer, signed or not.
func person(b By) string {
	if b.You {
		return ""
	}
	return b.KeyID
}

// later sorts what is about the last commit first, then the newest.
func later(aCurrent, bCurrent bool, aAt, bAt int64) int {
	switch {
	case aCurrent == bCurrent:
		return cmp.Compare(bAt, aAt)
	case aCurrent:
		return -1
	}
	return 1
}
