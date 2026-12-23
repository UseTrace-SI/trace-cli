package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

// usedCode is a piece of code with what Trace Graph knows about its users.
type usedCode struct {
	companions.CodeRef
	Callers     []companions.CodeLink `json:"callers"`
	CallerCount int                   `json:"caller_count"`
	Tests       []testOfCode          `json:"tests"`
	TestCount   int                   `json:"test_count"`
}

// testOfCode is a test that can reach the code. That it ran is not claimed.
type testOfCode struct {
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`
	Name     string `json:"name"`
	Scope    string `json:"scope"`
	Evidence string `json:"evidence"`
	How      string `json:"how"`
}

const (
	maxUsedCode    = 100
	maxCodeCallers = 5
	maxCodeTests   = 10
	// shownCode and shownTests bound what people read.
	shownCode  = 10
	shownTests = 3
)

// codeUsers asks who uses the code at these places and which tests reach it,
// in a commit or, when rev is empty, in the checkout. unread are files that
// Trace Graph has nothing to say about.
func codeUsers(ctx context.Context, root, rev string, places []companions.CodePlace) (code []usedCode, unread []string, err error) {
	plan, err := companions.TestsForLines(ctx, root, rev, places...)
	if err != nil {
		return nil, nil, err
	}
	tests := map[string]companions.Test{}
	for _, test := range plan.Tests {
		tests[test.ID] = test
	}
	for _, c := range plan.Changed[:min(len(plan.Changed), maxUsedCode)] {
		used := usedCode{CodeRef: c.CodeRef, Callers: c.Callers[:min(len(c.Callers), maxCodeCallers)], CallerCount: c.CallerCount, Tests: []testOfCode{}, TestCount: c.TestCount}
		if used.Callers == nil {
			used.Callers = []companions.CodeLink{}
		}
		for _, link := range c.Tests {
			if test, ok := tests[link.Test]; ok && len(used.Tests) < maxCodeTests {
				used.Tests = append(used.Tests, testOfCode{File: test.File, Line: test.Line, Name: test.Name, Scope: test.Scope, Evidence: link.Evidence, How: link.How})
			}
		}
		code = append(code, used)
	}
	for _, s := range plan.Skipped {
		if !slices.Contains(unread, s.File) {
			unread = append(unread, s.File)
		}
	}
	return code, unread, nil
}

// revertedPlaces are the lines of the current files that a reversal changes.
// Where lines are only put back, their neighbours say which code it is.
func revertedPlaces(plan *engine.RevertPlan) []companions.CodePlace {
	var places []companions.CodePlace
	for _, f := range plan.Files {
		file := f.Path
		if f.From != "" {
			file = f.From
		}
		for _, l := range f.Lines {
			if l.End < l.Start {
				l.Start, l.End = max(1, l.Start-1), max(1, l.Start-1)
			}
			places = append(places, companions.CodePlace{File: file, CodeLines: companions.CodeLines(l)})
		}
	}
	return places
}

// addAffected notes the code that the reversal changes, as it was in rev or,
// when that is empty, in the checkout before the reversal.
func (r *revertReport) addAffected(ctx context.Context, root, rev string) error {
	places := revertedPlaces(r.RevertPlan)
	if len(places) == 0 {
		return nil
	}
	var err error
	r.Affected, r.NotAnalyzed, err = codeUsers(ctx, root, rev, places)
	var unanswered companions.GraphError
	if errors.As(err, &unanswered) {
		r.AffectedProblem = unanswered.Error()
		return nil
	}
	return err
}

func (r *revertReport) renderAffected(w io.Writer) {
	if r.AffectedProblem != "" {
		fmt.Fprintf(w, "\nWho uses this code and which tests to run is not known: %s\n", r.AffectedProblem)
		return
	}
	if len(r.Affected) > 0 {
		fmt.Fprint(w, "\nThe code this changes, who uses it and which tests to run:\n")
	}
	for _, c := range r.Affected[:min(len(r.Affected), shownCode)] {
		name := c.Name
		if name == "" {
			name = "code outside functions"
		}
		fmt.Fprintf(w, "  %s (%s:%d)", name, c.File, c.Line)
		if len(c.Callers) > 0 {
			fmt.Fprintf(w, ", used by %s (%s:%d)", c.Callers[0].Name, c.Callers[0].File, c.Callers[0].Line)
			if more := c.CallerCount - 1; more > 0 {
				fmt.Fprintf(w, " and %d more", more)
			}
		}
		fmt.Fprintln(w)
		for _, t := range c.Tests[:min(len(c.Tests), shownTests)] {
			fmt.Fprintf(w, "    %s\n", testReason(t.Name, t.Scope, t.File, t.Line, t.How, t.Evidence))
		}
		switch more := c.TestCount - min(len(c.Tests), shownTests); {
		case len(c.Tests) == 0:
			fmt.Fprint(w, "    no test was found that uses it\n")
		case more > 0:
			fmt.Fprintf(w, "    and %s\n", count(more, "more test"))
		}
	}
	if more := len(r.Affected) - shownCode; more > 0 {
		fmt.Fprintf(w, "  and %s, see --json\n", count(more, "more place"))
	}
	if len(r.NotAnalyzed) > 0 {
		fmt.Fprintf(w, "Not read by Trace Graph: %s\n", strings.Join(firstNames(r.NotAnalyzed), ", "))
	}
}

// testReason says which test it is and why it belongs to the code.
func testReason(name, scope, file string, line int, how, evidence string) string {
	if scope != "file" {
		name += fmt.Sprintf(" (%s:%d)", file, line)
	}
	return name + " " + how + "; " + companions.Certainty(evidence)
}

// firstNames shortens a list for people.
func firstNames(names []string) []string {
	const most = 3
	if len(names) > most {
		return append(slices.Clone(names[:most]), fmt.Sprintf("%d more", len(names)-most))
	}
	return names
}
