package policy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/relevant"
	"github.com/UseTrace-SI/trace-cli/internal/report"
)

func changedCode(file, name string, state relevant.State) relevant.Code {
	return relevant.Code{CodeRef: companions.CodeRef{File: file, Name: name, Line: 3, EndLine: 9}, ChangedLines: []companions.CodeLines{{Start: 4, End: 5}}, State: state, Reason: "why", Action: "do this"}
}

func TestRequireRelevantTests(t *testing.T) {
	rules, err := Parse([]byte("require-relevant-tests src/**\n"))
	if err != nil {
		t.Fatal(err)
	}
	tests := &relevant.Report{Code: []relevant.Code{
		changedCode("src/a.go", "Passed", relevant.Passed), changedCode("src/a.go", "Type", relevant.NoCode),
		changedCode("src/a.go", "NotRun", relevant.NotRun), changedCode("tools/b.go", "Elsewhere", relevant.NoTest),
	}, NotAnalyzed: []companions.SkippedCode{
		{File: "src/README.md", Reason: "unsupported_language"}, {File: "src/App.kt", Reason: "unsupported_language"}, {File: "src/vendor.go", Reason: "excluded", Lines: []companions.CodeLines{{Start: 1, End: 2}}},
		{File: "src/odd.go", Reason: "binary"}, {File: "tools/huge.go", Reason: "limit"},
	}}
	// An approval, an AI-only view and a changed test file, which satisfy
	// other rules, are not a test result.
	in := Input{Tests: tests, Approved: true, Tip: "head", Lines: []report.Line{{Path: "src/a_test.go", Line: 1, Class: report.AI}}}
	res, err := Check(rules, in)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range res.Violations {
		got = append(got, v.Path+" "+v.Message)
		if v.Action == "" || v.Commit != "head" {
			t.Errorf("incomplete: %+v", v)
		}
	}
	want := []string{"src/a.go NotRun is not tested on this commit: why", "src/App.kt its tests are not known: " + companions.SkippedCode{Reason: "unsupported_language"}.Why(), "src/vendor.go its tests are not known: Trace Graph is set not to read it", "src/odd.go its tests are not known: Git treats it as binary"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") || res.Passed {
		t.Errorf("violations:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if v := res.Violations[0]; v.StartLine != 4 || v.EndLine != 5 {
		t.Errorf("a violation must be at the changed lines: %+v", v)
	}

	// Every state but a pass and a type without code is missing proof.
	for _, state := range relevant.States {
		res, err := Check(rules, Input{Tests: &relevant.Report{Code: []relevant.Code{changedCode("src/a.go", "F", state)}}})
		if err != nil || res.Passed != (state == relevant.Passed || state == relevant.NoCode) {
			t.Errorf("%s: %+v, %v", state, res, err)
		}
	}
	// Without an answer nothing is proven.
	res, err = Check(rules, Input{TestsProblem: "Trace Graph is not installed"})
	if err != nil || res.Passed || len(res.Violations) != 1 || !strings.HasSuffix(res.Violations[0].Message, "is not known: Trace Graph is not installed") {
		t.Errorf("without an answer: %+v, %v", res, err)
	}
	if _, err := Parse([]byte("require-relevant-tests a b\n")); err == nil {
		t.Error("two paths were accepted")
	}
}

// Every rule that Parse accepts is described in SARIF under its own name.
func TestSARIFDescribesEveryRule(t *testing.T) {
	rules, err := Parse([]byte(`require-signed-notes
max-ai-share 0%
forbid-agent codex
forbid-model gpt-*
require-review **
max-unreviewed-ai-callers 0
require-tests-on-ai-impact
protect-agent-configs
require-check unit
require-relevant-tests
`))
	if err != nil {
		t.Fatal(err)
	}
	var res Result
	for _, rule := range rules {
		res.Violations = append(res.Violations, Violation{Rule: rule.String(), Message: "broken"})
	}
	b, err := SARIF(res)
	if err != nil {
		t.Fatal(err)
	}
	var log struct {
		Runs []struct {
			Tool struct {
				Driver struct {
					Rules []struct {
						ID               string `json:"id"`
						ShortDescription struct{ Text string }
					}
				}
			}
			Results []struct {
				RuleID    string
				RuleIndex int
			}
		}
	}
	if err := json.Unmarshal(b, &log); err != nil {
		t.Fatal(err)
	}
	described := log.Runs[0].Tool.Driver.Rules
	if len(described) != len(rules) {
		t.Errorf("%d rules described, %d exist", len(described), len(rules))
	}
	for i, result := range log.Runs[0].Results {
		rule := described[result.RuleIndex]
		if rule.ID != result.RuleID || rule.ID != "trace-policy/"+rules[i].Kind || rule.ShortDescription.Text == "" {
			t.Errorf("%s is described as %+v", result.RuleID, rule)
		}
	}
}
