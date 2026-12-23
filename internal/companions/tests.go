package companions

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"time"
)

// TestPlan is the answer of `trace-graph tests`: changed code and the tests
// that can reach it. That a test can reach code does not say it ran.
type TestPlan struct {
	Protocol int `json:"protocol"`
	// BaseCommit and HeadCommit are empty when the index answered.
	BaseCommit string        `json:"base_commit,omitempty"`
	HeadCommit string        `json:"head_commit,omitempty"`
	Changed    []ChangedCode `json:"changed"`
	Tests      []Test        `json:"tests"`
	Removed    []CodeRef     `json:"removed"`
	// ChangedTests were edited themselves; scope helper is other code of a
	// test file.
	ChangedTests []Test        `json:"changed_tests"`
	Skipped      []SkippedCode `json:"skipped"`
	Truncated    bool          `json:"truncated"`
	Freshness    *struct {
		State string `json:"state"`
	} `json:"freshness,omitempty"`
}

// CodeRef names a declaration.
type CodeRef struct {
	File    string `json:"file"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Line    int    `json:"line"`
	EndLine int    `json:"end_line,omitempty"`
}

// CodeLines are the lines of a range, both included.
type CodeLines struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// CodeLink is a declaration that uses, or is used by, changed code.
type CodeLink struct {
	CodeRef
	Evidence string `json:"evidence"`
	Distance int    `json:"distance"`
	CallLine int    `json:"call_line,omitempty"`
}

// ChangedCode is a changed declaration, or a file's code outside all of them
// (kind module).
type ChangedCode struct {
	CodeRef
	ChangedLines []CodeLines `json:"changed_lines"`
	Language     string      `json:"language"`
	// CallTargets is none when calls of this language are not read.
	CallTargets     string     `json:"call_targets"`
	DeclarationOnly bool       `json:"declaration_only"`
	Callers         []CodeLink `json:"callers"`
	CallerCount     int        `json:"caller_count"`
	Uses            []CodeLink `json:"uses"`
	Tests           []TestLink `json:"tests"`
	TestCount       int        `json:"test_count"`
	// UnknownCalls counts calls of this name whose target is not known.
	UnknownCalls int  `json:"unknown_calls"`
	More         bool `json:"more"`
}

// TestLink says why a test was selected for changed code.
type TestLink struct {
	Test string `json:"test"` // Test.ID
	// Evidence is typed, scip, import, lexical, dynamic, naming or unknown,
	// from the strongest to the weakest.
	Evidence string `json:"evidence"`
	Direct   bool   `json:"direct"`
	Distance int    `json:"distance"`
	// Named is set when the test's file is named after the changed file.
	Named bool   `json:"named"`
	How   string `json:"how"`
}

// Test is what a runner needs to find a test.
type Test struct {
	ID      string `json:"id"`
	Scope   string `json:"scope"` // test, suite, file or helper
	File    string `json:"file"`
	Line    int    `json:"line,omitempty"`
	Name    string `json:"name"`
	Runner  string `json:"runner"` // go, pytest or javascript[:runner]
	Package string `json:"package,omitempty"`
	Class   string `json:"class,omitempty"`
	// Titles are missing when one of them is computed. A pattern has
	// placeholders the runner fills in.
	Titles  []string `json:"titles,omitempty"`
	Pattern bool     `json:"title_pattern,omitempty"`
}

// SkippedCode is a changed file, or a part of one, that was not analyzed.
type SkippedCode struct {
	File   string      `json:"file"`
	Lines  []CodeLines `json:"lines,omitempty"`
	Reason string      `json:"reason"` // unsupported_language, excluded, binary or limit
}

// Why says the reason in words.
func (s SkippedCode) Why() string {
	switch s.Reason {
	case "unsupported_language":
		return "Trace Graph does not read this kind of file"
	case "excluded":
		return "Trace Graph is set not to read it"
	case "binary":
		return "Git treats it as binary"
	}
	return "the change is too large"
}

// Certainty says in words how sure a link is, by its evidence.
func Certainty(evidence string) string {
	switch evidence {
	case "typed":
		return "known from types"
	case "scip":
		return "known from a compiler's index"
	case "import":
		return "known from imports"
	case "lexical":
		return "read from the code's text"
	case "dynamic":
		return "a possible target"
	case "naming":
		return "a guess from file names"
	}
	return "a guess from the name"
}

// GraphError says why trace-graph gave no answer.
type GraphError struct{ Status string }

func (e GraphError) Error() string {
	switch e.Status {
	case "not_installed":
		return "Trace Graph is not installed"
	case "too_old":
		return "this version of Trace Graph cannot list tests; update it with `trace upgrade`"
	case "missing_index":
		return "Trace Graph has no index here; run `trace-graph refresh`"
	case "changed_file":
		return "the file changed since Trace Graph indexed it; run `trace-graph refresh`"
	case "timeout":
		return "Trace Graph did not answer in time"
	case "output_limit":
		return "the change is too large for Trace Graph's answer"
	case "unsupported_protocol", "invalid_response":
		return "Trace Graph's answer could not be read; update it with `trace upgrade`"
	}
	return "Trace Graph failed; run `trace doctor`"
}

const (
	maxTestPlan = 32 << 20
	// trace-graph stops by itself after two minutes.
	testPlanTimeout = 130 * time.Second
	// indexTimeout is for a question the index answers.
	indexTimeout = 20 * time.Second
)

// TestsForChange asks which tests can reach what changed between two commits.
// It reads both from Git and writes nothing.
func TestsForChange(ctx context.Context, root, base, head string) (*TestPlan, error) {
	root, err := canonicalRoot(root)
	if err != nil {
		return nil, err
	}
	plan, err := testPlan(ctx, root, testPlanTimeout, "--base", base, "--rev", head)
	if err == nil && (plan.HeadCommit != head || plan.BaseCommit == "") {
		return nil, GraphError{"invalid_response"}
	}
	return plan, err
}

// CodePlace is some lines of a file.
type CodePlace struct {
	File string
	CodeLines
}

// TestsForLines asks which tests can reach these lines, of a commit or, when
// rev is empty, of the checkout. The index answers for the checkout.
func TestsForLines(ctx context.Context, root, rev string, places ...CodePlace) (*TestPlan, error) {
	root, err := canonicalRoot(root)
	if err != nil {
		return nil, err
	}
	timeout := indexTimeout
	var args []string
	if rev != "" {
		timeout, args = testPlanTimeout, []string{"--rev", rev}
	}
	args = append(args, "--") // a file name may start with a dash
	for _, p := range places {
		args = append(args, p.File+":"+strconv.Itoa(p.Start)+"-"+strconv.Itoa(max(p.Start, p.End)))
	}
	return testPlan(ctx, root, timeout, args...)
}

func testPlan(ctx context.Context, root string, timeout time.Duration, args ...string) (*TestPlan, error) {
	out, errText, state := output(ctx, root, "trace-graph", timeout, maxTestPlan,
		append([]string{"--db", DBPath(root, "graph"), "--repo", root, "tests", "--json"}, args...)...)
	if state.Status == "cancelled" {
		return nil, context.Cause(ctx)
	}
	if state.Status == "failed" {
		for _, known := range [][2]string{{`unknown command "tests"`, "too_old"}, {"changed since", "changed_file"}, {"run trace-graph refresh", "missing_index"}} {
			if bytes.Contains(errText, []byte(known[0])) {
				state.Status = known[1]
				break
			}
		}
	}
	if state.Status != "" {
		return nil, GraphError(state)
	}
	var plan TestPlan
	if err := json.Unmarshal(out, &plan); err != nil {
		return nil, GraphError{"invalid_response"}
	}
	if plan.Protocol != protocol {
		return nil, GraphError{"unsupported_protocol"}
	}
	return &plan, nil
}
