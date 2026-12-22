package verify

import (
	"strings"
	"testing"
)

const (
	revA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	revB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func TestEvaluate(t *testing.T) {
	run := func(name string, result State, rev string, order int64) Run {
		return Run{Name: name, Result: result, Revision: rev, Order: order, Input: InputClean}
	}
	with := func(r Run, change func(*Run)) Run { change(&r); return r }
	tests := []struct {
		name     string
		required []string
		runs     []Run
		revision string
		want     State
		reason   string
	}{
		{"nothing required", nil, []Run{run("lint", Passed, revB, 1)}, revB, Unconfigured, ""},
		{"never executed", []string{"test"}, nil, revB, Missing, "no result was ever recorded"},
		{"unrelated check passed", []string{"test"}, []Run{run("format", Passed, revB, 1)}, revB, Missing, "no result"},
		{"passed here", []string{"test"}, []Run{run("test", Passed, revB, 1)}, revB, Passed, "passed on bbbbbbbb"},
		{"failed here", []string{"test"}, []Run{run("test", Failed, revB, 1)}, revB, Failed, "failed on bbbbbbbb"},
		{"passed on an older commit", []string{"test"}, []Run{run("test", Passed, revA, 1)}, revB, Stale, "passed on aaaaaaaa; no result for bbbbbbbb"},
		{"an old pass does not hide a failure here", []string{"test"}, []Run{run("test", Failed, revB, 1), run("test", Passed, revA, 2)}, revB, Failed, "failed"},
		{"skipped", []string{"test"}, []Run{run("test", Skipped, revB, 1)}, revB, Skipped, "proves nothing"},
		{"cancelled", []string{"test"}, []Run{run("test", Cancelled, revB, 1)}, revB, Cancelled, "cancelled"},
		{"running", []string{"test"}, []Run{run("test", Running, revB, 1)}, revB, Running, "still running"},
		{"a rerun in progress is not the old pass", []string{"test"}, []Run{run("test", Passed, revB, 1), run("test", Running, revB, 2)}, revB, Running, "attempt 2"},
		{"newer failure wins", []string{"test"}, []Run{run("test", Passed, revB, 1), run("test", Failed, revB, 2)}, revB, Failed, "attempt 2"},
		{"newer pass wins", []string{"test"}, []Run{run("test", Failed, revB, 1), run("test", Passed, revB, 2)}, revB, Passed, "attempt 2"},
		{"order decides, not position", []string{"test"}, []Run{run("test", Passed, revB, 2), run("test", Failed, revB, 1)}, revB, Passed, "attempt 2"},
		{"modified working tree", []string{"test"}, []Run{with(run("test", Passed, revB, 1), func(r *Run) { r.Input = InputDirty })}, revB, Unverifiable, "uncommitted changes"},
		{"files changed during the run", []string{"test"}, []Run{with(run("test", Passed, revB, 1), func(r *Run) { r.Input = InputChanged })}, revB, Unverifiable, "changed while it ran"},
		{"record without an input state", []string{"test"}, []Run{with(run("test", Passed, revB, 1), func(r *Run) { r.Input = InputUnknown })}, revB, Unverifiable, "did not record"},
		{"a failure counts even from a modified tree", []string{"test"}, []Run{with(run("test", Failed, revB, 1), func(r *Run) { r.Input = InputDirty })}, revB, Failed, "failed"},
		{"no commit", []string{"test"}, []Run{run("test", Passed, "", 1)}, "", Unverifiable, "no commit"},
		{"unknown result", []string{"test"}, []Run{run("test", "sideways", revB, 1)}, revB, Unverifiable, "unknown result"},
		{"same name in two workflows, one fails", []string{"test"}, []Run{
			with(run("test", Failed, revB, 1), func(r *Run) { r.Source = "ci" }), with(run("test", Passed, revB, 2), func(r *Run) { r.Source = "nightly" })}, revB, Failed, "failed"},
		{"the worst check decides", []string{"lint", "test"}, []Run{run("lint", Passed, revB, 1)}, revB, Missing, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := Evaluate(tt.required, tt.runs, tt.revision, Options{CleanInput: true})
			if v.State != tt.want || v.Verified != (tt.want == Passed) {
				t.Fatalf("verdict = %+v, want %s", v, tt.want)
			}
			if tt.reason != "" && !strings.Contains(v.Checks[0].Reason, tt.reason) {
				t.Fatalf("reason = %q, want %q", v.Checks[0].Reason, tt.reason)
			}
			for _, c := range v.Checks {
				if (c.State == Passed) != (c.Action == "") {
					t.Fatalf("%s is %s with next action %q", c.Name, c.State, c.Action)
				}
			}
		})
	}
}

func TestEvaluateKeepsAttemptHistory(t *testing.T) {
	v := Evaluate([]string{"test", "test"}, []Run{
		{ID: "1", Name: "test", Result: Failed, Revision: revB, Order: 1},
		{ID: "2", Name: "test", Result: Passed, Revision: revB, Order: 2},
	}, revB, Options{})
	if len(v.Checks) != 1 || v.Checks[0].Attempt != 2 || v.Checks[0].Run.ID != "2" || len(v.Checks[0].Earlier) != 1 || v.Checks[0].Earlier[0].ID != "1" {
		t.Fatalf("checks = %+v", v.Checks)
	}
}

func TestObservedNeverRequired(t *testing.T) {
	got := Observed([]string{"test"}, []Run{
		{Name: "test", Result: Passed, Revision: revB}, {Name: "lint", Result: Failed, Revision: revB}, {Name: "old", Result: Passed, Revision: revA},
	}, revB, Options{})
	if len(got) != 1 || got[0].Name != "lint" || got[0].Required || got[0].State != Failed {
		t.Fatalf("observed = %+v", got)
	}
}
