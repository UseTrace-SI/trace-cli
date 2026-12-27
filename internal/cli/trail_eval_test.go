package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/checks"
)

// evalRepo creates a repository with a baseline keyframe, a trail, and one
// commit so that evals have a head to link to.
func evalRepo(t *testing.T) (*rewriteRepo, string) {
	t.Helper()
	r := newRewriteRepo(t, map[string]string{"a.go": "package a\n"})
	out, err := runTrail(t, r.root, true, "create", "--title", "Eval trail", "--goal", "Measure")
	if err != nil {
		t.Fatalf("creating trail: %v", err)
	}
	var trail trailRecord
	if err := json.Unmarshal([]byte(out), &trail); err != nil {
		t.Fatal(err)
	}
	r.write("a.go", "package a\n\nfunc A() {}\n")
	r.git("commit", "-qam", "feature")
	return r, trail.ID
}

func decodeEval(t *testing.T, out string) checks.Eval {
	t.Helper()
	var ev checks.Eval
	if err := json.Unmarshal([]byte(out), &ev); err != nil {
		t.Fatalf("decoding eval %q: %v", out, err)
	}
	return ev
}

func TestTrailEvalRecordsPassAndFail(t *testing.T) {
	r, trailID := evalRepo(t)
	head := r.git("rev-parse", "HEAD")

	out, err := runTrail(t, r.root, true, "eval", trailID, "--name", "build", "--", "sh", "-c", "exit 0")
	if err != nil {
		t.Fatalf("passing eval: %v", err)
	}
	passed := decodeEval(t, out)
	if passed.Status != "pass" || passed.ExitCode != 0 || passed.Head != head || !passed.Required || passed.TrailID != trailID {
		t.Fatalf("passing eval record = %+v", passed)
	}

	out, err = runTrail(t, r.root, true, "eval", trailID, "--name", "build", "--", "sh", "-c", "exit 7")
	var agentErr agentExit
	if !errors.As(err, &agentErr) || agentErr.code != 7 {
		t.Fatalf("failing eval error = %v, want exit 7", err)
	}
	failed := decodeEval(t, out)
	if failed.Status != "fail" || failed.ExitCode != 7 || failed.ID == passed.ID {
		t.Fatalf("failing eval record = %+v", failed)
	}

	out, err = runTrail(t, r.root, true, "evals", trailID)
	if err != nil {
		t.Fatal(err)
	}
	var timeline []checks.Eval
	if err := json.Unmarshal([]byte(out), &timeline); err != nil || len(timeline) != 2 {
		t.Fatalf("timeline = %v, %s", err, out)
	}
	if timeline[0].ID != passed.ID || timeline[1].ID != failed.ID {
		t.Fatalf("timeline is not append-only oldest first: %+v", timeline)
	}
}

func TestTrailEvalRequiresNameAndCommand(t *testing.T) {
	r, trailID := evalRepo(t)
	if _, err := runTrail(t, r.root, false, "eval", trailID, "--", "true"); err == nil || !strings.Contains(err.Error(), "--name is required") {
		t.Fatalf("missing name error = %v", err)
	}
	if _, err := runTrail(t, r.root, false, "eval", trailID, "--name", "build"); err == nil {
		t.Fatal("eval without a command must fail")
	}
	if _, err := runTrail(t, r.root, false, "eval", "missing", "--name", "build", "--", "true"); err == nil || !strings.Contains(err.Error(), "trail not found") {
		t.Fatalf("missing trail error = %v", err)
	}
}

func TestTrailGateChecksRequiredPassAndStaleness(t *testing.T) {
	r, trailID := evalRepo(t)
	gate := func() (trailGateReport, error) {
		t.Helper()
		out, err := runTrail(t, r.root, true, "gate", trailID)
		var report trailGateReport
		if out != "" {
			if decodeErr := json.Unmarshal([]byte(out), &report); decodeErr != nil {
				t.Fatalf("decoding gate %q: %v", out, decodeErr)
			}
		}
		return report, err
	}

	if report, err := gate(); err != nil || !report.Passed {
		t.Fatalf("empty gate = %+v, %v", report, err)
	}
	if _, err := runTrail(t, r.root, false, "eval", trailID, "--name", "build", "--", "sh", "-c", "exit 0"); err != nil {
		t.Fatal(err)
	}
	if report, err := gate(); err != nil || !report.Passed {
		t.Fatalf("passing gate = %+v, %v", report, err)
	}

	// A failing required result closes the gate, and a later pass reopens it.
	if _, err := runTrail(t, r.root, false, "eval", trailID, "--name", "build", "--", "sh", "-c", "exit 3"); err == nil {
		t.Fatal("a failing eval must report its status")
	}
	report, err := gate()
	var gateErr trailGateExit
	if !errors.As(err, &gateErr) || report.Passed || len(report.Evals) != 1 || !report.Evals[0].Failing {
		t.Fatalf("failing gate = %+v, %v", report, err)
	}
	if _, err := runTrail(t, r.root, false, "eval", trailID, "--name", "build", "--", "sh", "-c", "exit 0"); err != nil {
		t.Fatal(err)
	}
	if report, err := gate(); err != nil || !report.Passed {
		t.Fatalf("reopened gate = %+v, %v", report, err)
	}

	// A new commit makes the evidence stale even though it passed.
	r.write("a.go", "package a\n\nfunc B() {}\n")
	r.git("commit", "-qam", "next")
	report, err = gate()
	if !errors.As(err, &gateErr) || report.Passed || !report.Evals[0].Stale {
		t.Fatalf("stale gate = %+v, %v", report, err)
	}
}

func TestTrailGateIgnoresOptionalEvals(t *testing.T) {
	r, trailID := evalRepo(t)
	if _, err := runTrail(t, r.root, false, "eval", trailID, "--name", "lint", "--optional", "--", "sh", "-c", "exit 1"); err == nil {
		t.Fatal("a failing optional eval still reports its status")
	}
	out, err := runTrail(t, r.root, true, "gate", trailID)
	var report trailGateReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if err != nil || !report.Passed || len(report.Evals) != 0 {
		t.Fatalf("optional eval gated the trail: %+v, %v", report, err)
	}
}

func TestTrailGateTextReportsReason(t *testing.T) {
	r, trailID := evalRepo(t)
	if _, err := runTrail(t, r.root, false, "eval", trailID, "--name", "build", "--", "sh", "-c", "exit 4"); err == nil {
		t.Fatal("a failing eval must report its status")
	}
	out, err := runTrail(t, r.root, false, "gate", trailID)
	var gateErr trailGateExit
	if !errors.As(err, &gateErr) || !strings.Contains(out, "gate: FAIL") || !strings.Contains(out, "failing (exit 4)") {
		t.Fatalf("gate text = %q, %v", out, err)
	}
}

func TestTrailEvalNamesAnUncommittedFileOnlyInLocalText(t *testing.T) {
	r, trailID := evalRepo(t)
	r.write(".mcp.json", "{}")
	args := []string{"eval", trailID, "--name", "unit", "--", "sh", "-c", "exit 0"}
	text, err := runTrail(t, r.root, false, args...)
	if err != nil || !strings.Contains(text, `".mcp.json"`) || !strings.Contains(text, "--isolated") {
		t.Fatalf("missing diagnostic: %q, %v", text, err)
	}
	out, err := runTrail(t, r.root, true, args...)
	if err != nil || strings.Contains(out, ".mcp.json") || decodeEval(t, out).InputState != "dirty" {
		t.Fatalf("unexpected JSON: %q, %v", out, err)
	}
	r.write(".env", "")
	text, err = runTrail(t, r.root, false, args...)
	if err != nil || strings.Contains(text, ".env") || !strings.Contains(text, "uncommitted changes") {
		t.Fatalf("secret path in diagnostic: %q, %v", text, err)
	}
}
