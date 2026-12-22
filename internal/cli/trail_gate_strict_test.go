package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

func strictGate(t *testing.T, r *rewriteRepo, trailID string, args ...string) trailGateReport {
	t.Helper()
	out, err := runTrail(t, r.root, true, append([]string{"gate", trailID, "--strict"}, args...)...)
	var report trailGateReport
	if decodeErr := json.Unmarshal([]byte(out), &report); decodeErr != nil {
		t.Fatalf("decoding gate %q: %v (%v)", out, decodeErr, err)
	}
	var gateErr trailGateExit
	if report.Passed != (err == nil) || (err != nil && !errors.As(err, &gateErr)) {
		t.Fatalf("passed = %t with error %v", report.Passed, err)
	}
	if text, _ := runTrail(t, r.root, false, append([]string{"gate", trailID, "--strict"}, args...)...); strings.Contains(text, "NOT VERIFIED") == report.Passed {
		t.Fatalf("text disagrees with JSON %+v:\n%s", report, text)
	}
	return report
}

func TestStrictGateNeedsProof(t *testing.T) {
	r, trailID := evalRepo(t)
	eval := func(script string, flags ...string) {
		t.Helper()
		args := append([]string{"eval", trailID, "--name", "test"}, flags...)
		_, _ = runTrail(t, r.root, false, append(args, "--", "sh", "-c", script)...)
	}
	expect := func(what string, want verify.State) trailGateReport {
		t.Helper()
		report := strictGate(t, r, trailID)
		if report.State != want {
			t.Fatalf("%s: state = %s, want %s: %+v", what, report.State, want, report.Checks)
		}
		return report
	}

	expect("nothing required", verify.Unconfigured)
	eval("exit 0")
	expect("clean pass", verify.Passed)

	r.write("a.go", "package a\n\nfunc Edited() {}\n")
	eval("exit 0")
	if report := expect("pass with uncommitted changes", verify.Unverifiable); !strings.Contains(report.Checks[0].Reason, "uncommitted") {
		t.Fatalf("reason = %q", report.Checks[0].Reason)
	}
	eval("test ! -s a.go || ! grep -q Edited a.go", "--isolated")
	expect("isolated run sees the commit, not the edit", verify.Passed)
	if b, err := os.ReadFile(filepath.Join(r.root, "a.go")); err != nil || !strings.Contains(string(b), "Edited") {
		t.Fatalf("--isolated touched the working tree: %q, %v", b, err)
	}

	r.git("checkout", "-q", "--", "a.go")
	eval("echo '// late' >> a.go")
	expect("the run edited a file", verify.Unverifiable)
	r.git("checkout", "-q", "--", "a.go")

	eval("exit 3")
	expect("failure", verify.Failed)
	eval("exit 0")
	report := expect("newer pass", verify.Passed)
	if c := report.Checks[0]; c.Attempt != 6 || len(c.Earlier) != 5 {
		t.Fatalf("attempt history = %d with %d earlier", c.Attempt, len(c.Earlier))
	}

	r.write("a.go", "package a\n\nfunc Next() {}\n")
	r.git("commit", "-qam", "next")
	if report := expect("pass on an older commit", verify.Stale); report.Checks[0].Action == "" {
		t.Fatal("a stale check needs a next action")
	}
}

func TestStrictGateReadsRequiredChecksFromTheBase(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"a.go": "package a\n", ".trace-policy": "require-check unit tests\n"})
	out, err := runTrail(t, r.root, true, "create", "--title", "T", "--goal", "G")
	if err != nil {
		t.Fatal(err)
	}
	var trail trailRecord
	if err := json.Unmarshal([]byte(out), &trail); err != nil {
		t.Fatal(err)
	}
	base := r.git("rev-parse", "HEAD")
	r.git("update-ref", "refs/remotes/origin/main", base)
	// The branch deletes the rule that covers it.
	r.git("rm", "-q", ".trace-policy")
	r.git("commit", "-qm", "drop the policy")

	report := strictGate(t, r, trail.ID)
	if report.State != verify.Missing || len(report.Checks) != 1 || report.Checks[0].Name != "unit tests" ||
		report.PolicyRevision != base || report.PolicyBase != "origin/main" {
		t.Fatalf("report = %+v", report)
	}
	// An optional failure never gates, and does not count as the required check.
	_, _ = runTrail(t, r.root, false, "eval", trail.ID, "--name", "lint", "--optional", "--", "sh", "-c", "exit 1")
	if report := strictGate(t, r, trail.ID); report.State != verify.Missing || len(report.Checks) != 1 {
		t.Fatalf("after an optional failure = %+v", report)
	}
	if _, err := runTrail(t, r.root, false, "eval", trail.ID, "--name", "unit tests", "--", "sh", "-c", "exit 0"); err != nil {
		t.Fatal(err)
	}
	if report := strictGate(t, r, trail.ID); !report.Passed {
		t.Fatalf("after the required check passed = %+v", report)
	}
	if report := strictGate(t, r, trail.ID, "--policy-rev", "HEAD"); !report.Passed || report.PolicyBase != "" {
		t.Fatalf("with --policy-rev = %+v", report)
	}
}

func TestGateSaysWhenNothingWasVerified(t *testing.T) {
	r, trailID := evalRepo(t)
	out, err := runTrail(t, r.root, false, "gate", trailID)
	if err != nil || !strings.Contains(out, "nothing was verified") {
		t.Fatalf("gate = %q, %v", out, err)
	}
	out, err = runTrail(t, r.root, true, "gate", trailID)
	if err != nil || !strings.Contains(out, `"passed":true`) || !strings.Contains(out, `"state":"unconfigured"`) {
		t.Fatalf("gate JSON = %q, %v", out, err)
	}
}
