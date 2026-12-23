package relevant

import (
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

const (
	commitA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	commitB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// ran makes a run whose tests ended as given: "TestA", "!TestA" for a
// failure and "-TestA" for a skipped one. A name without a test is the
// package's own result.
func ran(name, commit string, tests ...string) Run {
	r := testreport.Report{Format: testreport.Go}
	for _, test := range tests {
		c := testreport.Case{Suite: "example.com/shop/pay", Status: testreport.Passed}
		switch test[0] {
		case '!':
			c.Status, test = testreport.Failed, test[1:]
		case '-':
			c.Status, test = testreport.Skipped, test[1:]
		}
		if test != "package" {
			c.Name = test
		}
		r.Cases = append(r.Cases, c)
	}
	return Run{Name: name, Revision: commit, Input: verify.InputClean, Reports: []testreport.Report{r}}
}

func link(test, evidence string) companions.TestLink {
	return companions.TestLink{Test: test, Evidence: evidence, Direct: true, Distance: 1, How: "calls it"}
}

func function(name string, links ...companions.TestLink) companions.ChangedCode {
	return companions.ChangedCode{CodeRef: companions.CodeRef{File: "pay/pay.go", Name: name, Kind: "func", Line: 3, EndLine: 5}, Language: "go", CallTargets: "types", Tests: links, TestCount: len(links)}
}

func planOf(codes ...companions.ChangedCode) *companions.TestPlan {
	plan := &companions.TestPlan{Changed: codes}
	for _, code := range codes {
		for _, l := range code.Tests {
			test := goTest(l.Test)
			if strings.HasSuffix(l.Test, ".go") {
				test.Scope, test.File = "file", l.Test
			}
			if !slices.ContainsFunc(plan.Tests, func(known companions.Test) bool { return known.ID == test.ID }) {
				plan.Tests = append(plan.Tests, test)
			}
		}
	}
	return plan
}

func TestJudgeChangedCode(t *testing.T) {
	named := link("TestRetry", "dynamic")
	named.Named = true
	retry := function("Retry", link("TestRetry", "typed"))
	dirty, changed, old := ran("unit", commitB, "TestRetry"), ran("unit", commitB, "TestRetry"), ran("unit", commitB, "TestRetry")
	dirty.Input, changed.Input, old.Input = verify.InputDirty, verify.InputChanged, verify.InputUnknown
	ruby := companions.ChangedCode{CodeRef: companions.CodeRef{File: "lib/tool.rb", Kind: "module", Line: 1}, Language: "ruby", CallTargets: "none"}
	structure := function("Order")
	structure.Kind, structure.DeclarationOnly = "type", true
	unknownCalls := function("Retry")
	unknownCalls.UnknownCalls = 2
	module := function("", link("pay/pay_test.go", "import"))
	module.Kind = "module"
	limit := function("limit", link("pay/pay_test.go", "import"))
	limit.Kind = "var"
	for name, c := range map[string]struct {
		code   companions.ChangedCode
		runs   []Run
		state  State
		reason string
		action string
	}{
		"its test passed":                  {retry, []Run{ran("unit", commitB, "TestRetry")}, Passed, "TestRetry passed", ""},
		"its test failed":                  {retry, []Run{ran("unit", commitB, "!TestRetry")}, Failed, "TestRetry failed", "fix TestRetry (pay_test.go), which fails on bbbbbbbb"},
		"only another test passed":         {retry, []Run{ran("unit", commitB, "TestOther", "package")}, NotRun, "TestRetry has no result for this commit", "run TestRetry (pay_test.go) on bbbbbbbb and record its report"},
		"nothing ran":                      {retry, nil, NotRun, "TestRetry has no result for this commit", "run TestRetry (pay_test.go) on bbbbbbbb and record its report"},
		"it was skipped":                   {retry, []Run{ran("unit", commitB, "-TestRetry")}, NotRun, "TestRetry was skipped", "run TestRetry (pay_test.go) on bbbbbbbb; it was skipped"},
		"it passed before the last commit": {retry, []Run{ran("unit", commitA, "TestRetry"), ran("format", commitB, "TestFormat")}, NotRun, "TestRetry passed on aaaaaaaa, not on this commit", "run TestRetry (pay_test.go) on bbbbbbbb and record its report"},
		"only the package has a result":    {retry, []Run{ran("unit", commitB, "package")}, NotRun, "TestRetry has no result of its own: only its package was reported, as passed", "report single tests with their files, so that the result of TestRetry (pay_test.go) is known"},
		"it ran with unsaved changes":      {retry, []Run{dirty}, NotRun, "TestRetry passed, but it ran with uncommitted changes, which are not in this commit", "run TestRetry (pay_test.go) on bbbbbbbb and record its report"},
		"files changed during the run":     {retry, []Run{changed}, NotRun, "TestRetry passed, but files changed while it ran", "run TestRetry (pay_test.go) on bbbbbbbb and record its report"},
		"an old record":                    {retry, []Run{old}, NotRun, "TestRetry passed, but Trace did not record whether the files matched the commit", "run TestRetry (pay_test.go) on bbbbbbbb and record its report"},
		"the commit is not known":          {retry, []Run{ran("unit", "", "TestRetry")}, NotRun, "TestRetry passed, but the commit it ran on is not known", "run TestRetry (pay_test.go) on bbbbbbbb and record its report"},
		"a second run fixed it":            {retry, []Run{ran("unit", commitB, "!TestRetry"), ran("unit", commitB, "TestRetry")}, Passed, "TestRetry passed", ""},
		"a second run had other tests":     {retry, []Run{ran("unit", commitB, "TestRetry"), ran("unit", commitB, "TestOther")}, Passed, "TestRetry passed", ""},
		"a second run skipped it":          {retry, []Run{ran("unit", commitB, "TestRetry"), ran("unit", commitB, "-TestRetry")}, Passed, "TestRetry passed", ""},
		"a second run left no report":      {retry, []Run{ran("unit", commitB, "TestRetry"), {Name: "unit", Revision: commitB, Input: verify.InputClean}}, NotRun, "TestRetry passed, but a later run of unit failed and left no test report", "run TestRetry (pay_test.go) on bbbbbbbb and record its report"},
		"another check left no report":     {retry, []Run{ran("unit", commitB, "TestRetry"), {Name: "lint", Revision: commitB, Input: verify.InputClean}}, Passed, "TestRetry passed", ""},
		"it left no report, then passed":   {retry, []Run{{Name: "unit", Revision: commitB, Input: verify.InputClean}, ran("unit", commitB, "TestRetry")}, Passed, "TestRetry passed", ""},
		"a second run broke it":            {retry, []Run{ran("unit", commitB, "TestRetry"), ran("unit", commitB, "!TestRetry")}, Failed, "TestRetry failed", "fix TestRetry (pay_test.go), which fails on bbbbbbbb"},
		"one system fails":                 {retry, []Run{ran("linux", commitB, "TestRetry"), ran("macos", commitB, "!TestRetry")}, Failed, "TestRetry failed", "fix TestRetry (pay_test.go), which fails on bbbbbbbb"},
		"one of two tests failed":          {function("Retry", link("TestA", "typed"), link("TestB", "import")), []Run{ran("unit", commitB, "TestA", "!TestB")}, Failed, "TestB failed", "fix TestB (pay_test.go), which fails on bbbbbbbb"},
		"two tests passed":                 {function("Retry", link("TestA", "typed"), link("TestB", "import"), link("TestC", "typed")), []Run{ran("unit", commitB, "TestA", "TestB")}, Passed, "TestA passed, and so did 1 other test", ""},
		"a possible target":                {function("Retry", link("TestRetry", "dynamic")), []Run{ran("unit", commitB, "TestRetry")}, Possible, "TestRetry (pay_test.go): calls it", "add a test that uses Retry (pay/pay.go)"},
		"a possible target, named alike":   {function("Retry", named), []Run{ran("unit", commitB, "TestRetry")}, Passed, "TestRetry passed", ""},
		"only the file's name":             {function("Retry", link("pay/pay_test.go", "naming")), []Run{ran("unit", commitB, "TestRetry")}, Possible, "the tests of pay/pay_test.go: calls it", "add a test that uses Retry (pay/pay.go)"},
		"only an equal name":               {function("Retry", link("TestRetry", "unknown")), []Run{ran("unit", commitB, "TestRetry")}, Possible, "TestRetry (pay_test.go): calls it", "add a test that uses Retry (pay/pay.go)"},
		"imported, no call seen":           {function("Retry", link("pay/pay_test.go", "import")), []Run{ran("unit", commitB, "TestRetry")}, Possible, "the tests of pay/pay_test.go: calls it", "add a test that uses Retry (pay/pay.go)"},
		"code outside functions":           {module, []Run{ran("unit", commitB, "TestRetry")}, Passed, "pay/pay_test.go passed", ""},
		"a variable nothing uses":          {limit, []Run{ran("unit", commitB, "TestRetry")}, Possible, "the tests of pay/pay_test.go: calls it", "add a test that uses limit (pay/pay.go)"},
		"no test":                          {function("Retry"), []Run{ran("unit", commitB, "TestOther")}, NoTest, "no test was found that uses it", "add a test that uses Retry (pay/pay.go)"},
		"no test, open calls":              {unknownCalls, nil, NoTest, "no test was found that uses it; 2 calls of this name could not be followed", "add a test that uses Retry (pay/pay.go)"},
		"a language without calls":         {ruby, []Run{ran("unit", commitB, "TestOther")}, Unknown, "Trace Graph does not read calls in ruby files, so its tests are not known", "check the tests of lib/tool.rb yourself"},
		"a type":                           {structure, nil, NoCode, "a type has no code to run", ""},
	} {
		got := Judge(planOf(c.code), c.runs, commitB, []string{"pay/pay.go", "pay/pay_test.go"})
		if code := got.Code[0]; code.State != c.state || code.Reason != c.reason || code.Action != c.action {
			t.Errorf("%s: %s, %q, %q\nwant %s, %q, %q", name, code.State, code.Reason, code.Action, c.state, c.reason, c.action)
		}
		if got.Counts[c.state] != 1 || c.state.Proven() != (c.action == "") {
			t.Errorf("%s: counts %v", name, got.Counts)
		}
	}
}

func TestJudgeKeepsWhatItSaw(t *testing.T) {
	var links []companions.TestLink
	var results []string
	for _, r := range "abcdefghijklmnop" {
		links = append(links, link("Test_"+string(r), "typed"))
		results = append(results, "Test_"+string(r))
	}
	results[14] = "!" + results[14]
	plan := planOf(function("Retry", links...))
	edited := goTest("Test_b")
	helper := goTest("helper")
	helper.Scope = "helper"
	unrun := goTest("Test_new")
	plan.ChangedTests = []companions.Test{edited, helper, unrun}
	plan.Skipped = []companions.SkippedCode{{File: "README.md", Reason: "unsupported_language"}}
	merged := ran("ci", commitB, results...)
	merged.Merged = commitA
	got := Judge(plan, []Run{ran("ci", commitA, "Test_a"), merged}, commitB, nil)

	code := got.Code[0]
	if len(code.Tests) != maxTests || code.TestCount != 16 || code.Tests[0].Name != "Test_o" || code.Tests[0].Outcome != TestFailed || code.Tests[1].Name != "Test_a" {
		t.Errorf("the failure must come first of %d tests: %+v", code.TestCount, code.Tests)
	}
	// Editing a test does not run it.
	if len(got.Edited) != 2 || got.Edited[0].Outcome != TestPassed || got.Edited[1].Outcome != TestNotReported {
		t.Errorf("edited tests: %+v", got.Edited)
	}
	if len(got.NotAnalyzed) != 1 || len(got.Runs) != 2 || got.Runs[0].Current || got.Runs[0].Problem != "it ran on aaaaaaaa, not on this commit" || !got.Runs[1].Current || got.Runs[1].Merged != commitA {
		t.Errorf("runs: %+v, not analyzed: %+v", got.Runs, got.NotAnalyzed)
	}
	if want := (testreport.Counts{Passed: 15, Failed: 1}); got.Runs[1].Counts != want {
		t.Errorf("counted %+v", got.Runs[1].Counts)
	}
}
