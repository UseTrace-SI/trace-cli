package checks

import (
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

func TestAnOptionalRunDoesNotReplaceARequiredOne(t *testing.T) {
	evals := []Eval{
		{ID: "1", Name: "test", Status: "fail", ExitCode: 1, Head: "h", Required: true, InputState: "clean"},
		{ID: "2", Name: "test", Status: "pass", Head: "h", InputState: "clean"},
		{ID: "3", Name: "lint", Status: "pass", Head: "h", InputState: "clean"},
	}
	runs := Runs(evals)
	if len(runs) != 2 || runs[0].ID != "1" || runs[1].ID != "3" {
		t.Fatalf("runs = %+v", runs)
	}
	if v := verify.Evaluate([]string{"test"}, runs, "h", verify.Options{CleanInput: true}); v.State != verify.Failed {
		t.Fatalf("the failed required run counts as %s", v.State)
	}
}
