package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/checks"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
)

const junitPass = `<testsuite name="unit"><testcase classname="tests.test_a" name="test_ok"/><testcase classname="tests.test_a" name="test_no"><skipped/></testcase></testsuite>`

// storedReports returns what the newest eval of the trail kept.
func storedReports(t *testing.T, r *rewriteRepo, trailID string) (checks.Eval, []testreport.Report) {
	t.Helper()
	evals, err := checks.List(t.Context(), r.e.DB, trailID)
	if err != nil || len(evals) == 0 {
		t.Fatalf("%d evals, %v", len(evals), err)
	}
	last := evals[len(evals)-1]
	reports, err := testreport.Unpack(last.Results)
	if err != nil {
		t.Fatal(err)
	}
	return last, reports
}

func TestTrailEvalKeepsTestResults(t *testing.T) {
	r, trailID := evalRepo(t)
	r.write("write.sh", "cat > \"$1\" <<'X'\n"+junitPass+"\nX\n")
	r.write("tests/test_a.py", "def test_ok(): pass\n")
	r.git("add", "-A")
	r.git("commit", "-qm", "tests")

	// The report lies in the working tree and is not ignored. It is no input
	// of the run, so the run still tested exactly the commit.
	out, err := runTrail(t, r.root, true, "eval", trailID, "--name", "unit", "--report", "out/junit.xml", "--", "sh", "-c", "mkdir -p out && sh write.sh out/junit.xml")
	if err != nil {
		t.Fatal(err)
	}
	ev := decodeEval(t, out)
	if ev.Tests == nil || *ev.Tests != (testreport.Counts{Passed: 1, Skipped: 1}) || ev.InputState != "clean" {
		t.Fatalf("recorded %+v with %+v", ev, ev.Tests)
	}
	if _, reports := storedReports(t, r, trailID); len(reports) != 1 || reports[0].Source != "junit.xml" || reports[0].Cases[0].Name != "test_ok" {
		t.Fatalf("kept %+v", reports)
	}
	text, err := runTrail(t, r.root, false, "evals", trailID)
	if err != nil || !strings.Contains(text, "(1 passed, 1 skipped)") {
		t.Errorf("timeline: %q, %v", text, err)
	}

	// The same file again: written anew it counts, left alone it does not.
	if out, err = runTrail(t, r.root, true, "eval", trailID, "--name", "unit", "--report", "out/junit.xml", "--", "sh", "write.sh", "out/junit.xml"); err != nil {
		t.Fatal(err)
	}
	if ev := decodeEval(t, out); ev.Tests == nil || ev.InputState != "clean" {
		t.Errorf("a second run: %+v", ev)
	}
	if out, err = runTrail(t, r.root, true, "eval", trailID, "--name", "unit", "--report", "out/junit.xml", "--", "true"); err != nil {
		t.Fatal(err)
	}
	if ev := decodeEval(t, out); ev.Tests != nil || ev.Status != "pass" || ev.InputState != "clean" {
		t.Errorf("an old report counts for a new run: %+v", ev)
	}

	// Another untracked file is an input like any other.
	r.write("extra.py", "x = 1\n")
	if out, err = runTrail(t, r.root, true, "eval", trailID, "--name", "unit", "--report", "out", "--", "sh", "write.sh", "out/junit.xml"); err != nil {
		t.Fatal(err)
	}
	if ev := decodeEval(t, out); ev.Tests == nil || ev.InputState != "dirty" {
		t.Errorf("with an uncommitted file: %+v", ev)
	}
	r.git("clean", "-qfd", "extra.py")

	// A file that is no report cannot hide a change by being named as one.
	if out, err = runTrail(t, r.root, true, "eval", trailID, "--name", "unit", "--report", "new.py", "--", "sh", "-c", "echo x > new.py"); err != nil {
		t.Fatal(err)
	}
	if ev := decodeEval(t, out); ev.Tests != nil || ev.InputState != "changed" {
		t.Errorf("a source file named as a report: %+v", ev)
	}
	r.git("clean", "-qfd", "new.py")

	// What a damaged report does not say could be a failure.
	if out, err = runTrail(t, r.root, true, "eval", trailID, "--name", "unit", "--report", "out", "--", "sh", "-c", "sh write.sh out/a.xml; printf '<testsuite><testcase name=' > out/b.xml"); err != nil {
		t.Fatal(err)
	}
	if ev := decodeEval(t, out); ev.Tests != nil {
		t.Errorf("a damaged report: %+v", ev)
	}
}

func TestTrailEvalReadsTheCommandsOutput(t *testing.T) {
	r, trailID := evalRepo(t)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	file := filepath.Join(r.root, "a.test.js")
	jest := `{"testResults":[{"name":` + mustJSON(t, file) + `,"status":"failed","assertionResults":[{"ancestorTitles":["pay"],"title":"with ` + secret + `","status":"failed","failureMessages":["expected 1 to be 2"]}]}]}`
	// The shell of Windows changes backslashes in arguments, but not in a file.
	printed := filepath.Join(t.TempDir(), "jest.json")
	if err := os.WriteFile(printed, []byte(jest+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runTrail(t, r.root, true, "eval", trailID, "--name", "unit", "--report", "-", "--", "sh", "-c", "cat \"$1\"; exit 1", "sh", filepath.ToSlash(printed))
	if err == nil {
		t.Fatal("the command's failure must be returned")
	}
	if ev := decodeEval(t, out); ev.Tests == nil || ev.Tests.Failed != 1 || ev.Status != "fail" || ev.InputState != "clean" {
		t.Fatalf("recorded %+v", ev)
	}
	ev, reports := storedReports(t, r, trailID)
	kept, err := json.Marshal(reports)
	if err != nil {
		t.Fatal(err)
	}
	// Neither a secret in a title, nor a test's output, nor a local path.
	for _, unwanted := range []string{secret, "expected 1", r.root} {
		if strings.Contains(string(kept), unwanted) {
			t.Errorf("%q was kept: %s", unwanted, kept)
		}
	}
	if c := reports[0].Cases[0]; c.File != "a.test.js" || !c.InRepo || c.Titles[0] != "pay" {
		t.Errorf("kept %+v", c)
	}
	if len(ev.Results) == 0 {
		t.Error("nothing was stored")
	}
	if out, err = runTrail(t, r.root, true, "eval", trailID, "--name", "unit", "--report", "-", "--", "echo", "ok"); err != nil {
		t.Fatal(err)
	}
	if ev := decodeEval(t, out); ev.Tests != nil {
		t.Errorf("plain output was read as a report: %+v", ev)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
