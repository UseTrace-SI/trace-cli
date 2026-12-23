// Package relevant joins the tests that can reach changed code, as Trace
// Graph finds them, with test reports. It says which changed code has a test
// that ran and passed on a commit, and what connects the two.
//
// A test that passed was run. Which lines it ran is known only to a coverage
// report, so nothing here claims it.
package relevant

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

// State is what the reports prove about one piece of changed code.
type State string

const (
	// Passed means that a test that uses the code passed, and none failed.
	Passed State = "passed"
	Failed State = "failed"
	// NotRun means that tests use the code and none has a result here.
	NotRun State = "not_run"
	// Possible means that only tests were found that may not belong to it.
	Possible State = "possible"
	NoTest   State = "no_test"
	// Unknown means that its tests cannot be found, so nothing is known.
	Unknown State = "unknown"
	// NoCode marks a type without code of its own.
	NoCode State = "no_code"
)

// States lists them, the ones that need attention first.
var States = []State{Failed, NotRun, NoTest, Possible, Unknown, Passed, NoCode}

// Proven reports that nothing is missing.
func (s State) Proven() bool { return s == Passed || s == NoCode }

// Words are for people.
func (s State) Words() string {
	switch s {
	case NotRun:
		return "not run"
	case NoTest:
		return "no test"
	case Possible:
		return "unsure"
	case NoCode:
		return "nothing to run"
	}
	return string(s)
}

// Outcome is how one test ended, as far as the reports say.
type Outcome string

const (
	TestPassed  Outcome = "passed"
	TestFailed  Outcome = "failed"
	TestSkipped Outcome = "skipped"
	// TestSuiteOnly means that only the package or file has a result.
	TestSuiteOnly Outcome = "suite_only"
	// TestUnclear means that a result may belong to another test.
	TestUnclear Outcome = "unclear"
	// TestStale means that it ran on other files than this commit's.
	TestStale       Outcome = "stale"
	TestNotReported Outcome = "not_reported"
)

// outcomes orders them by how much they decide.
var outcomes = []Outcome{TestFailed, TestPassed, TestStale, TestSuiteOnly, TestUnclear, TestSkipped, TestNotReported}

// Run is one run of tests and the reports it wrote.
type Run struct {
	Name     string       `json:"name"`
	Revision string       `json:"revision,omitempty"`
	Input    verify.Input `json:"input_state,omitempty"`
	// Merged is the commit a pull request's head was merged with for the
	// run, as CI providers do.
	Merged string            `json:"merged_with,omitempty"`
	At     int64             `json:"at,omitempty"`
	Counts testreport.Counts `json:"counts"`
	// Counts for this commit, or why not.
	Current bool                `json:"current"`
	Problem string              `json:"problem,omitempty"`
	Reports []testreport.Report `json:"-"`
}

// Test is a test that can reach changed code.
type Test struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
	Name string `json:"name"`
	// Scope is test, suite or file.
	Scope string `json:"scope"`
	// Evidence says how the graph connects it: typed, scip, import, lexical,
	// dynamic, naming or unknown. Direct is set when the test itself uses
	// the code, and How says it in words.
	Evidence string `json:"evidence"`
	Direct   bool   `json:"direct"`
	How      string `json:"how"`
	// Uses is false for a link that is only a possibility. Such a test
	// proves nothing about the code.
	Uses    bool    `json:"uses_code"`
	Outcome Outcome `json:"outcome"`
	// Run and Revision say where the outcome comes from, and Detail what is
	// special about it.
	Run      string `json:"run,omitempty"`
	Revision string `json:"revision,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// Code is a changed declaration, or code outside all of them (kind module).
type Code struct {
	companions.CodeRef
	ChangedLines []companions.CodeLines `json:"changed_lines"`
	State        State                  `json:"state"`
	Reason       string                 `json:"reason"`
	// Action says what would prove it, "" when nothing is missing.
	Action      string `json:"action,omitempty"`
	CallerCount int    `json:"caller_count"`
	// Tests are the ones that decided first, at most maxTests.
	Tests     []Test `json:"tests"`
	TestCount int    `json:"test_count"`
}

// Title names the code for people.
func (c Code) Title() string {
	if c.Name == "" {
		return "code outside functions"
	}
	return c.Name
}

// EditedTest is a test that the change itself touched. Editing a test does
// not run it.
type EditedTest struct {
	File    string  `json:"file"`
	Line    int     `json:"line,omitempty"`
	Name    string  `json:"name"`
	Outcome Outcome `json:"outcome"`
	Detail  string  `json:"detail,omitempty"`
}

// Report is the answer for one change.
type Report struct {
	Head string `json:"head"`
	Runs []Run  `json:"runs"`
	// Counts are the pieces of changed code in each state.
	Counts map[State]int `json:"counts"`
	Code   []Code        `json:"code"`
	Edited []EditedTest  `json:"edited_tests"`
	// NotAnalyzed files changed too, and Trace Graph does not read them.
	NotAnalyzed []companions.SkippedCode `json:"not_analyzed"`
}

const (
	maxTests = 10
	// maxStaleRuns bounds how far back results are looked for.
	maxStaleRuns = 20
)

// Judge compares the plan for a change with the runs, oldest first. files
// are the paths of the commit head.
func Judge(plan *companions.TestPlan, runs []Run, head string, files []string) *Report {
	j := judge{head: head, tree: newTree(files), current: map[string][]*Run{}, indexes: map[*Run]*index{}, tests: map[string]companions.Test{}, seen: map[string]Test{}}
	out := &Report{Head: head, Runs: []Run{}, Counts: map[State]int{}, Code: []Code{}, Edited: []EditedTest{}, NotAnalyzed: plan.Skipped}
	if out.NotAnalyzed == nil {
		out.NotAnalyzed = []companions.SkippedCode{}
	}
	for i := range runs {
		run := &runs[i]
		run.Current, run.Problem = false, ""
		switch {
		case run.Revision != head:
			run.Problem = "it ran on " + short(run.Revision) + ", not on this commit"
			if run.Revision == "" {
				run.Problem = "the commit it ran on is not known"
			}
		case run.Input == verify.InputDirty:
			run.Problem = "it ran with uncommitted changes, which are not in this commit"
		case run.Input == verify.InputChanged:
			run.Problem = "files changed while it ran"
		case run.Input != verify.InputClean:
			run.Problem = "Trace did not record whether the files matched the commit"
		case len(run.Reports) == 0:
			// Nobody knows which tests failed, so the passes before prove
			// nothing any more.
			run.Problem = "it failed and left no test report"
			for k := range runs[:i] {
				if earlier := &runs[k]; earlier.Current && earlier.Name == run.Name {
					earlier.Current, earlier.Problem = false, "a later run of "+run.Name+" failed and left no test report"
				}
			}
		default:
			run.Current = true
		}
		run.Counts = testreport.Count(run.Reports)
	}
	for i := len(runs) - 1; i >= 0; i-- {
		run := &runs[i]
		if run.Current {
			j.current[run.Name] = append(j.current[run.Name], run)
		} else if len(run.Reports) > 0 && len(j.older) < maxStaleRuns {
			j.older = append(j.older, run)
		}
	}
	for _, test := range plan.Tests {
		j.tests[test.ID] = test
	}
	for _, code := range plan.Changed {
		c := j.code(code)
		out.Counts[c.State]++
		out.Code = append(out.Code, c)
	}
	for _, test := range plan.ChangedTests {
		if test.Scope == "test" {
			result := j.outcome(test)
			out.Edited = append(out.Edited, EditedTest{File: test.File, Line: test.Line, Name: test.Name, Outcome: result.Outcome, Detail: result.Detail})
		}
	}
	for i := len(runs) - 1; i >= 0; i-- {
		if runs[i].Current || len(out.Runs) < maxStaleRuns {
			out.Runs = append(out.Runs, runs[i])
		}
	}
	slices.Reverse(out.Runs)
	return out
}

type judge struct {
	head    string
	tree    *tree
	current map[string][]*Run // the runs on this commit by name, the newest first
	older   []*Run            // the others, the newest first
	indexes map[*Run]*index
	tests   map[string]companions.Test
	seen    map[string]Test
}

func (j *judge) index(run *Run) *index {
	if j.indexes[run] == nil {
		j.indexes[run] = newIndex(run.Reports, j.tree)
	}
	return j.indexes[run]
}

// stronger reports that a decides more than b.
func stronger(a, b Outcome) bool { return slices.Index(outcomes, a) < slices.Index(outcomes, b) }

// latest finds how a test ended when these runs, the newest first, last ran
// it. A run that skipped it or did not have it changes nothing.
func (j *judge) latest(test companions.Test, runs []*Run) Test {
	best := Test{Outcome: TestNotReported}
	for _, run := range runs {
		outcome, detail := j.index(run).look(test)
		found := Test{Outcome: outcome, Detail: detail, Run: run.Name, Revision: run.Revision}
		if outcome == TestPassed || outcome == TestFailed {
			return found
		}
		if stronger(outcome, best.Outcome) {
			best = found
		}
	}
	return best
}

// outcome finds how a test ended on this commit, or where it last ran. When
// runs of different names disagree, as those of two systems can, the failure
// counts.
func (j *judge) outcome(test companions.Test) Test {
	if known, ok := j.seen[test.ID]; ok {
		return known
	}
	best := Test{Outcome: TestNotReported}
	for _, name := range slices.Sorted(maps.Keys(j.current)) {
		if found := j.latest(test, j.current[name]); stronger(found.Outcome, best.Outcome) {
			best = found
		}
	}
	if best.Outcome == TestNotReported {
		for _, run := range j.older {
			outcome, _ := j.index(run).look(test)
			if outcome != TestPassed && outcome != TestFailed {
				continue
			}
			best = Test{Outcome: TestStale, Run: run.Name, Revision: run.Revision, Detail: string(outcome) + ", but " + run.Problem}
			if run.Revision != j.head && run.Revision != "" {
				best.Detail = string(outcome) + " on " + short(run.Revision) + ", not on this commit"
			}
			break
		}
	}
	j.seen[test.ID] = best
	return best
}

// uses reports that a link shows a use of the code. An interface call may
// lead elsewhere, unless the names of the files agree as well. A file that
// only loads the code runs what is outside its functions, such as a class
// body, and nothing more.
func uses(code companions.ChangedCode, test companions.Test, link companions.TestLink) bool {
	switch link.Evidence {
	case "typed", "scip", "import", "lexical":
		return test.Scope != "file" || code.Kind == "module" || code.Kind == "type"
	case "dynamic":
		return link.Named && test.Scope != "file"
	}
	return false
}

func (j *judge) code(code companions.ChangedCode) Code {
	c := Code{CodeRef: code.CodeRef, ChangedLines: code.ChangedLines, CallerCount: code.CallerCount, Tests: []Test{}, TestCount: code.TestCount}
	links := 0
	count := map[Outcome]int{}
	for _, link := range code.Tests {
		candidate, ok := j.tests[link.Test]
		if !ok {
			continue
		}
		t := j.outcome(candidate)
		t.File, t.Line, t.Name, t.Scope = candidate.File, candidate.Line, candidate.Name, candidate.Scope
		t.Evidence, t.Direct, t.How, t.Uses = link.Evidence, link.Direct, link.How, uses(code, candidate, link)
		if t.Uses {
			links++
			count[t.Outcome]++
		}
		c.Tests = append(c.Tests, t)
	}
	slices.SortStableFunc(c.Tests, func(a, b Test) int {
		if a.Uses != b.Uses {
			if a.Uses {
				return -1
			}
			return 1
		}
		return cmp.Compare(slices.Index(outcomes, a.Outcome), slices.Index(outcomes, b.Outcome))
	})
	at := short(j.head)
	switch {
	case count[TestFailed] > 0:
		c.State = Failed
		c.Reason = c.Tests[0].describe()
		c.Action = fmt.Sprintf("fix %s, which fails on %s", c.Tests[0].name(), at)
	case count[TestPassed] > 0:
		c.State = Passed
		c.Reason = c.Tests[0].describe()
		if n := count[TestPassed]; n > 1 {
			c.Reason = fmt.Sprintf("%s, and so did %s", c.Reason, plural(n-1, "other test"))
		}
	case links > 0:
		c.State = NotRun
		c.Reason = c.Tests[0].describe()
		switch c.Tests[0].Outcome {
		case TestSuiteOnly, TestUnclear:
			c.Action = fmt.Sprintf("report single tests with their files, so that the result of %s is known", c.Tests[0].name())
		case TestSkipped:
			c.Action = fmt.Sprintf("run %s on %s; it was skipped", c.Tests[0].name(), at)
		default:
			c.Action = fmt.Sprintf("run %s on %s and record its report", c.Tests[0].name(), at)
		}
	case code.DeclarationOnly:
		c.State, c.Reason = NoCode, "a type has no code to run"
	case code.CallTargets == "none":
		c.State = Unknown
		c.Reason = "Trace Graph does not read calls in " + language(code) + " files, so its tests are not known"
		c.Action = "check the tests of " + c.File + " yourself"
	case len(c.Tests) > 0:
		c.State = Possible
		c.Reason = fmt.Sprintf("%s: %s", c.Tests[0].name(), c.Tests[0].How)
		c.Action = "add a test that uses " + c.what()
	default:
		c.State, c.Reason = NoTest, "no test was found that uses it"
		if n := code.UnknownCalls; n > 0 {
			c.Reason += fmt.Sprintf("; %s of this name could not be followed", plural(n, "call"))
		}
		c.Action = "add a test that uses " + c.what()
	}
	c.Tests = c.Tests[:min(len(c.Tests), maxTests)]
	return c
}

func (c Code) what() string {
	if c.Name == "" {
		return c.File
	}
	return c.Name + " (" + c.File + ")"
}

func (t Test) name() string {
	if t.Scope == "file" {
		return "the tests of " + t.File
	}
	return t.Name + " (" + path.Base(t.File) + ")"
}

// describe says how the test ended, in one phrase.
func (t Test) describe() string {
	s := t.Name + " "
	switch t.Outcome {
	case TestPassed, TestFailed:
		s += string(t.Outcome)
		if t.Detail != "" {
			s += " (" + t.Detail + ")"
		}
		return s
	case TestSkipped:
		s += "was skipped"
	case TestStale:
		return s + t.Detail
	case TestNotReported:
		return s + "has no result for this commit"
	default:
		return s + "has no result of its own: " + t.Detail
	}
	if t.Detail != "" {
		s += " (" + t.Detail + ")"
	}
	return s
}

func language(code companions.ChangedCode) string {
	if code.Language != "" {
		return code.Language
	}
	return strings.TrimPrefix(path.Ext(code.File), ".")
}

func times(n, of int) string { return fmt.Sprintf("%d of %d times", n, of) }

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// short keeps commit IDs readable.
func short(sha string) string {
	if sha == "" {
		return "an unknown commit"
	}
	return sha[:min(8, len(sha))]
}
