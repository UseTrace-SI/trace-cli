package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/fakebin"
	"github.com/UseTrace-SI/trace-cli/internal/relevant"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

// retryPlan is what trace-graph says about a change to Retry: one test calls
// it, and the change also edited TestNew.
const retryPlan = `{"protocol":1,"base_commit":"BASE","head_commit":"HEAD","changed":[{"file":"billing/retry.go","name":"Retry","kind":"func","line":3,"end_line":5,
"changed_lines":[{"start":4,"end":4}],"language":"go","call_targets":"types","tests":[{"test":"t1","evidence":"typed","direct":true,"distance":1,"how":"calls it"}],"test_count":1}],
"tests":[{"id":"t1","scope":"test","file":"billing/retry_test.go","line":5,"name":"TestRetry","runner":"go","package":"example.com/shop/billing"}],"removed":[],
"changed_tests":[{"id":"t2","scope":"test","file":"billing/retry_test.go","line":9,"name":"TestNew","runner":"go","package":"example.com/shop/billing"}],
"skipped":[{"file":"README.md","reason":"unsupported_language"}]}`

// retryChange is a repository whose feature branch keeps changing Retry.
type retryChange struct {
	*rewriteRepo
	trail, base string
	calls       string // written when trace-graph was asked
}

func newRetryChange(t *testing.T, policyText string) *retryChange {
	t.Helper()
	r := newRewriteRepo(t, map[string]string{".trace-policy": policyText, "billing/retry.go": "package billing\n\nfunc Retry(n int) int {\n\treturn n\n}\n", "billing/retry_test.go": "package billing\n"})
	c := &retryChange{rewriteRepo: r, base: r.git("rev-parse", "HEAD"), calls: filepath.Join(t.TempDir(), "calls")}
	r.git("checkout", "-q", "-b", "feature")
	out, err := runTrail(t, r.root, true, "create", "--title", "Retry", "--goal", "Retry")
	if err != nil {
		t.Fatal(err)
	}
	var trail trailRecord
	if err := json.Unmarshal([]byte(out), &trail); err != nil {
		t.Fatal(err)
	}
	c.trail = trail.ID
	plan := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(plan, []byte(retryPlan), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACE_GRAPH_BIN", fakebin.Script(t, t.TempDir(), "trace-graph", `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in --base) base=$2 ;; --rev) head=$2 ;; esac
  shift
done
echo asked >> '`+filepath.ToSlash(c.calls)+`'
sed -e "s/BASE/$base/" -e "s/HEAD/$head/" '`+filepath.ToSlash(plan)+"'\n"))
	return c
}

func (c *retryChange) commit(result string) string {
	c.t.Helper()
	c.write("billing/retry.go", "package billing\n\nfunc Retry(n int) int {\n\treturn "+result+"\n}\n")
	c.git("commit", "-q", "-am", "return "+result)
	return c.git("rev-parse", "HEAD")
}

// goResults is `go test -json` output; see ran in internal/relevant for the
// notation. Every test prints something private.
func goResults(tests ...string) string {
	var b strings.Builder
	for _, test := range tests {
		action := "pass"
		switch test[0] {
		case '!':
			action, test = "fail", test[1:]
		case '-':
			action, test = "skip", test[1:]
		}
		fmt.Fprintf(&b, `{"Action":"output","Package":"example.com/shop/billing","Test":%q,"Output":%q}`+"\n", test, promptCanary)
		fmt.Fprintf(&b, `{"Action":%q,"Package":"example.com/shop/billing","Test":%q,"Elapsed":0.01}`+"\n", action, test)
	}
	return b.String()
}

// ran records an eval whose output says how these tests ended.
func (c *retryChange) ran(name string, tests ...string) {
	c.t.Helper()
	report := filepath.Join(c.t.TempDir(), "report.json")
	if err := os.WriteFile(report, []byte(goResults(tests...)), 0o600); err != nil {
		c.t.Fatal(err)
	}
	command, failed := `cat "$1"`, false
	for _, test := range tests {
		failed = failed || test[0] == '!'
	}
	if failed {
		command += "; exit 1"
	}
	out, err := runTrail(c.t, c.root, true, "eval", c.trail, "--name", name, "--report", "-", "--", "sh", "-c", command, "sh", filepath.ToSlash(report))
	if ev := decodeEval(c.t, out); ev.Tests == nil || failed != (err != nil) {
		c.t.Fatalf("recorded %+v, %v", ev, err)
	}
}

// verify returns the report, and it as text.
func (c *retryChange) verify(args ...string) (verifyReport, string) {
	c.t.Helper()
	var rendered [3]string
	var r verifyReport
	for i, format := range []string{"json", "text", "markdown"} {
		var out bytes.Buffer
		jsonOutput := false
		cmd := verifyCommand(&c.root, &jsonOutput)
		cmd.SetArgs(append([]string{"--rev", c.base + "..HEAD", "--format", format}, args...))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		if format == "json" {
			if jsonErr := json.Unmarshal(out.Bytes(), &r); jsonErr != nil {
				c.t.Fatalf("verify: %v\n%s", err, out.String())
			}
			if (r.Readiness == readyToReview) != (err == nil) {
				c.t.Fatalf("%s with %v", r.Readiness, err)
			}
		}
		rendered[i] = out.String()
		if strings.Contains(rendered[i], promptCanary) || strings.Contains(rendered[i], c.root) {
			c.t.Fatalf("the report leaks a test's output or a local path:\n%s", rendered[i])
		}
	}
	for _, text := range rendered[1:] {
		if r.Tests != nil && (!strings.Contains(text, "Tests of the changed code:") || !strings.Contains(text, ranOnly)) {
			c.t.Fatalf("the tests are missing in:\n%s", text)
		}
	}
	return r, rendered[1] + rendered[2]
}

func (c *retryChange) state(r verifyReport) relevant.State {
	c.t.Helper()
	if r.Tests == nil || len(r.Tests.Code) != 1 {
		c.t.Fatalf("tests: %+v (%s)", r.Tests, r.TestsProblem)
	}
	return r.Tests.Code[0].State
}

func TestVerifyAsksForTheTestsOfTheChangedCode(t *testing.T) {
	c := newRetryChange(t, "require-relevant-tests billing/**\n")
	a := c.commit("n + 0")
	c.ran("unit", "TestRetry", "TestNew")
	r, text := c.verify()
	if r.Readiness != readyToReview || !r.Verified || c.state(r) != relevant.Passed || len(r.NextActions) != 0 {
		t.Fatalf("after its test passed: %s, %+v, %q", r.Readiness, r.Tests, r.NextActions)
	}
	if want := "TestRetry (billing/retry_test.go:5) calls it; known from types"; !strings.Contains(text, want) {
		t.Errorf("nothing says why the test was selected:\n%s", text)
	}

	// The change under review: the test passed before it, and only an
	// unrelated one passed on it.
	b := c.commit("n * 2")
	c.ran("format", "TestFormat")
	r, text = c.verify()
	if r.Readiness != reviewPending || r.Verified || r.PolicyStatus != "failed" || c.state(r) != relevant.NotRun {
		t.Fatalf("an unrelated test passed: %s, %+v", r.Readiness, r.Tests)
	}
	if want := []string{"run TestRetry (retry_test.go) on " + b[:8] + " and record its report"}; strings.Join(r.NextActions, "|") != want[0] {
		t.Errorf("next: %q", r.NextActions)
	}
	for _, want := range []string{"TestRetry passed on " + a[:8] + ", not on this commit", "format: 1 passed", "edited, without a result here: TestNew", "not read by Trace Graph: README.md", "1 changed place without a passing test"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}

	c.ran("unit", "!TestRetry")
	if r, _ = c.verify(); r.Readiness != reviewBlocked || c.state(r) != relevant.Failed || r.NextActions[0] != "fix TestRetry (retry_test.go), which fails on "+b[:8] {
		t.Fatalf("after its test failed: %s, %q", r.Readiness, r.NextActions)
	}
	c.ran("unit", "-TestRetry")
	c.commit("n")
	c.ran("unit", "-TestRetry")
	if r, _ = c.verify(); r.Readiness != reviewPending || r.Tests.Code[0].Reason != "TestRetry was skipped" {
		t.Fatalf("after its test was skipped: %s, %+v", r.Readiness, r.Tests.Code)
	}
	c.ran("unit", "TestRetry")
	if r, _ = c.verify(); r.Readiness != readyToReview {
		t.Fatalf("after the fix: %s, %q", r.Readiness, r.NextActions)
	}

	// `trace policy check` reads the same evidence.
	check := func() (string, error) {
		var out bytes.Buffer
		jsonOutput := false
		cmd := policyCommand(&c.root, &jsonOutput)
		cmd.SetArgs([]string{"check", "--rev", c.base + "..HEAD"})
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), err
	}
	if out, err := check(); err != nil {
		t.Fatalf("policy check: %v\n%s", err, out)
	}
	c.commit("n + 1")
	out, err := check()
	var broken policyGateExit
	if !errors.As(err, &broken) || !strings.Contains(out, "FAIL require-relevant-tests billing/**: billing/retry.go:4-4") || !strings.Contains(out, "  next: run TestRetry") {
		t.Errorf("policy check on an untested commit: %v\n%s", err, out)
	}

	// Without Trace Graph nothing is claimed.
	t.Setenv("TRACE_GRAPH_BIN", filepath.Join(t.TempDir(), "missing"))
	r, _ = c.verify()
	if r.Readiness != reviewPending || r.Verified || r.Tests != nil || r.TestsProblem != "Trace Graph is not installed" || !strings.Contains(strings.Join(r.NextActions, "|"), r.TestsProblem) {
		t.Errorf("without Trace Graph: %s, %q, %q", r.Readiness, r.TestsProblem, r.NextActions)
	}
}

func TestVerifyTestsWithoutTheRule(t *testing.T) {
	c := newRetryChange(t, "require-check unit\n")
	c.commit("n + 0")
	if _, err := runTrail(t, c.root, true, "eval", c.trail, "--name", "unit", "--", "true"); err != nil {
		t.Fatal(err)
	}
	r, _ := c.verify()
	if r.Readiness != readyToReview || r.Tests != nil {
		t.Fatalf("without a report: %s, %+v", r.Readiness, r.Tests)
	}
	if _, err := os.Stat(c.calls); !errors.Is(err, os.ErrNotExist) {
		t.Error("trace-graph was asked although nothing needs its answer")
	}
	// What is missing is shown and required by nobody.
	c.ran("unit", "TestOther")
	if r, _ := c.verify(); r.Readiness != readyToReview || !r.Verified || c.state(r) != relevant.NotRun {
		t.Fatalf("with a report of another test: %s, %+v", r.Readiness, r.Tests)
	}
	// A test of the changed code that fails is a problem in any check.
	c.ran("extra", "!TestRetry")
	if r, _ := c.verify(); r.Readiness != reviewBlocked || c.state(r) != relevant.Failed {
		t.Fatalf("its test failed in another check: %s, %+v", r.Readiness, r.Tests)
	}
}

func TestVerifyReadsSavedReports(t *testing.T) {
	c := newRetryChange(t, "require-relevant-tests\n")
	a := c.commit("n + 0")
	b := c.commit("n + 1")
	dir := t.TempDir()
	save := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save("linux/go.json", goResults("TestRetry"))
	if r, _ := c.verify("--tests", dir, "--tests-commit", b); r.Readiness != readyToReview || c.state(r) != relevant.Passed || r.Tests.Runs[0].Merged != "" {
		t.Fatalf("a report of this commit: %s, %+v", r.Readiness, r.Tests)
	}
	if r, text := c.verify("--tests", dir, "--tests-commit", a); r.Readiness != reviewPending || c.state(r) != relevant.NotRun || !strings.Contains(text, "saved reports: not used, it ran on "+a[:8]+", not on this commit") {
		t.Fatalf("a report of the commit before: %s, %+v\n%s", r.Readiness, r.Tests, text)
	}

	// The checkout of a pull request's job is a merge of its head with the base.
	tree := c.git("rev-parse", b+"^{tree}")
	merge := c.git("commit-tree", tree, "-p", c.base, "-p", b, "-m", "merge")
	r, text := c.verify("--tests", dir, "--tests-commit", merge)
	if r.Readiness != readyToReview || r.Tests.Runs[0].Merged != c.base || !strings.Contains(text, "on a temporary merge with "+c.base[:8]+" of the base") {
		t.Fatalf("a report of the merge: %s, %+v\n%s", r.Readiness, r.Tests.Runs, text)
	}
	other := c.git("commit-tree", tree, "-m", "elsewhere")
	for name, commit := range map[string]string{
		"a merge with other work": c.git("commit-tree", tree, "-p", other, "-p", b, "-m", "merge"),
		"a merge of another head": c.git("commit-tree", tree, "-p", c.base, "-p", a, "-m", "merge"),
		"a later commit":          c.git("commit-tree", tree, "-p", b, "-m", "later"),
	} {
		if r, _ := c.verify("--tests", dir, "--tests-commit", commit); r.Readiness != reviewPending || c.state(r) != relevant.NotRun {
			t.Errorf("%s counts for this commit: %+v", name, r.Tests.Runs)
		}
	}

	// It failed on one of two systems.
	save("macos/go.json", goResults("!TestRetry"))
	if r, _ := c.verify("--tests", dir, "--tests-commit", b); r.Readiness != reviewBlocked || r.Tests.Code[0].Reason != "TestRetry failed (failed 1 of 2 times)" {
		t.Errorf("failed on one system: %s, %+v", r.Readiness, r.Tests.Code)
	}
	// What a damaged report does not say could be a failure.
	save("macos/go.json", goResults("TestRetry")+`{"Action":"pa`)
	if r, _ := c.verify("--tests", dir, "--tests-commit", b); r.Readiness != reviewPending || r.Tests != nil || !strings.Contains(r.TestsProblem, "macos/go.json") {
		t.Errorf("a damaged report: %s, %q", r.Readiness, r.TestsProblem)
	}
	if r, _ := c.verify("--tests", filepath.Join(dir, "none"), "--tests-commit", b); r.Readiness != reviewPending || len(r.Notes) != 1 || r.Notes[0] != "there is no test report in none" {
		t.Errorf("a missing report: %s, %q", r.Readiness, r.Notes)
	}

	for want, args := range map[string][]string{
		"--tests needs --tests-commit": {"--tests", dir},
		"--tests-commit needs --tests": {"--tests-commit", b},
		"fetch it first":               {"--tests", dir, "--tests-commit", strings.Repeat("d", 40)},
	} {
		jsonOutput := false
		cmd := verifyCommand(&c.root, &jsonOutput)
		cmd.SetArgs(append([]string{"--rev", c.base + "..HEAD"}, args...))
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		var notReady verifyExit
		if err := cmd.Execute(); err == nil || errors.As(err, &notReady) || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if r, _ := c.verify(); r.State != verify.Unconfigured {
		t.Errorf("no check is required, but the state is %s", r.State)
	}
}

// The pull request action reads the reports that another job of the workflow
// saved, for the merge that job had checked out.
func TestPullRequestActionReadsTestReports(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script check.sh runs on Linux/macOS runners")
	}
	for _, bin := range []string{"sh", "jq"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed", bin)
		}
	}
	script, err := filepath.Abs("../../actions/pull-request/check.sh")
	if err != nil {
		t.Fatal(err)
	}
	c := newRetryChange(t, "require-relevant-tests\n")
	a := c.commit("n + 0")
	b := c.commit("n + 1")
	merge := c.git("commit-tree", b+"^{tree}", "-p", c.base, "-p", b, "-m", "merge")
	bin := t.TempDir()
	trace := filepath.Join(bin, "trace")
	if out, err := exec.Command("go", "build", "-o", trace, "../../cmd/trace").CombinedOutput(); err != nil {
		t.Fatalf("go build trace: %v\n%s", err, out)
	}
	answers := func(reviews string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, "threads.json"), []byte(ghThreads("")), 0o600); err != nil {
			t.Fatal(err)
		}
		fakebin.Script(t, bin, "gh", `case "$*" in
*graphql*) cat '`+filepath.Join(bin, "threads.json")+`' ;;
*check-runs*) echo '{"total_count":0,"check_runs":[]}' ;;
*/reviews*) `+reviews+` ;;
*) exit 1 ;;
esac`)
	}
	answers("echo '[[]]'")
	if err := os.MkdirAll(filepath.Join(c.root, "test reports", "linux"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.root, "test reports", "linux", "go.json"), []byte(goResults("TestRetry")), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(tested string) (verifyReport, string, error) {
		t.Helper()
		if err := os.RemoveAll(c.calls); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		cmd := exec.Command("sh", script)
		cmd.Dir = c.root
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TRACE="+trace, "PR_BASE="+c.base, "PR_HEAD="+b, "PR_NUMBER=1",
			"GITHUB_REPOSITORY=o/r", "GITHUB_OUTPUT=", "GITHUB_STEP_SUMMARY=", "PR_OUTPUT_DIR="+dir, "PR_COMMENT=false", "PR_TESTS=test reports\nnone\n", "PR_TESTS_COMMIT="+tested)
		out, runErr := cmd.CombinedOutput()
		var r verifyReport
		data, err := os.ReadFile(filepath.Join(dir, "trace-verify.json"))
		if err == nil {
			err = json.Unmarshal(data, &r)
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for name, want := range map[string]string{"trace-report.md": "**Tests of the changed code:**", "trace-policy.sarif": "trace-policy/require-relevant-tests"} {
			if text, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !strings.Contains(string(text), want) {
				t.Errorf("%s: %v\n%s", name, err, text)
			}
		}
		if calls, err := os.ReadFile(c.calls); err != nil || string(calls) != "asked\n" {
			t.Errorf("trace-graph must be asked once for all formats: %q, %v", calls, err)
		}
		return r, string(out), runErr
	}
	r, out, err := check(merge)
	if err != nil || r.Readiness != readyToReview || r.Tests.Runs[0].Merged != c.base || !strings.Contains(out, "there is no test report in none") {
		t.Fatalf("with a report of the merge: %v, %s\n%s", err, r.Readiness, out)
	}
	answers("exit 1")
	if r, out, err := check(merge); err != nil || r.Readiness != reviewPending || !strings.Contains(out, "could not read reviews.json") {
		t.Errorf("when GitHub does not list the reviews: %v, %s\n%s", err, r.Readiness, out)
	}
	answers("echo '[[]]'")
	if r, out, err := check(a); err == nil || r.Readiness != reviewPending || !strings.Contains(out, "breaks .trace-policy") {
		t.Errorf("with a report of an older commit: %v, %s\n%s", err, r.Readiness, out)
	}
	if r, out, err := check(strings.Repeat("d", 40)); err == nil || r.Readiness != reviewPending || !strings.Contains(out, "its test reports are left out") {
		t.Errorf("with a commit that is not there: %v, %s\n%s", err, r.Readiness, out)
	}
}
