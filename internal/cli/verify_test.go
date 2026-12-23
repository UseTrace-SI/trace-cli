package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

// pullRequest is the review scenario Trace is built around: a line from an
// agent, a test that passed on the commit before it, an unrelated check that
// passed on this one, and an approval that is out of date.
type pullRequest struct {
	*rewriteRepo
	base, a, b string
	badTurn    string
	files      map[string]string
}

const promptCanary = "CANARY-private-prompt"

func newPullRequest(t *testing.T) *pullRequest {
	t.Helper()
	const retry = "package billing\n\nfunc Retry(n int) int {\n\treturn n\n}\n"
	r := newRewriteRepo(t, map[string]string{"billing/go.txt": "billing\n", ".trace-policy": "require-check TestRetryIdempotent\n"})
	p := &pullRequest{rewriteRepo: r, base: r.git("rev-parse", "HEAD"), files: map[string]string{}}
	r.git("checkout", "-q", "-b", "feature")
	r.agentTurnBy("claude-code", promptCanary+" add retry", map[string]string{"billing/retry.go": retry})
	r.agentTurnBy("codex", promptCanary+" test retry", map[string]string{"billing/retry_test.go": "package billing\n\nfunc testRetry() {}\n"})
	r.write("billing/retry.go", retry+"\n// Retry is called by the invoice job.\n")
	r.watch("billing/retry.go")
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "retry")
	p.a = r.git("rev-parse", "HEAD")
	r.agentTurnBy("claude-code", promptCanary+" retry faster", map[string]string{"billing/retry.go": strings.Replace(r.read("billing/retry.go"), "return n", "return n * 2", 1)})
	p.badTurn = r.lastTurn()
	r.git("commit", "-q", "-am", "faster")
	p.b = r.git("rev-parse", "HEAD")
	p.checks(p.a, ghCheck(10, "TestRetryIdempotent", "success", p.a))
	p.checks(p.b, ghCheck(20, "format", "success", p.b))
	p.files["reviews.json"] = `[[{"id":1,"user":{"login":"ann"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + p.a + `","body":"` + promptCanary + `"}]]`
	p.files["threads.json"] = ghThreads(`{"isResolved":false,"path":"billing/retry.go","line":4}`)
	return p
}

func ghCheck(id int, name, conclusion, sha string) string {
	return fmt.Sprintf(`{"id":%d,"name":%q,"head_sha":%q,"status":"completed","conclusion":%q,"html_url":"https://github.com/o/r/runs/%d","check_suite":{"id":1},"app":{"slug":"github-actions"}}`, id, name, sha, conclusion, id)
}

func ghThreads(nodes string) string {
	return `[{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[` + nodes + `]}}}}}]`
}

func (p *pullRequest) checks(sha string, runs ...string) {
	p.files["check-runs-"+sha+".json"] = fmt.Sprintf(`[{"total_count":%d,"check_runs":[%s]}]`, len(runs), strings.Join(runs, ","))
}

func (p *pullRequest) verify(head string) verifyReport {
	p.t.Helper()
	dir := p.t.TempDir()
	for name, body := range p.files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			p.t.Fatal(err)
		}
	}
	run := func(format string) (string, error) {
		var out bytes.Buffer
		jsonOutput := false
		cmd := verifyCommand(&p.root, &jsonOutput)
		cmd.SetArgs([]string{"--rev", p.base + ".." + head, "--github", dir, "--format", format})
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), err
	}
	out, err := run("json")
	var r verifyReport
	if jsonErr := json.Unmarshal([]byte(out), &r); jsonErr != nil {
		p.t.Fatalf("verify: %v\n%s", err, out)
	}
	var notReady verifyExit
	if (r.Readiness == readyToReview) != (err == nil) || (err != nil && !errors.As(err, &notReady)) {
		p.t.Fatalf("readiness %s with error %v", r.Readiness, err)
	}
	text, _ := run("text")
	markdown, _ := run("markdown")
	for _, rendered := range []string{out, text, markdown} {
		if strings.Contains(rendered, promptCanary) {
			p.t.Fatalf("the report leaks private text:\n%s", rendered)
		}
	}
	for _, rendered := range []string{text, markdown} {
		if !strings.Contains(rendered, r.headline()) {
			p.t.Fatalf("missing %q in:\n%s", r.headline(), rendered)
		}
	}
	return r
}

func TestVerifyTellsAReviewerWhatIsNotProven(t *testing.T) {
	p := newPullRequest(t)
	r := p.verify(p.b)
	if r.Readiness != reviewPending || r.Verified || r.State != verify.Stale {
		t.Fatalf("readiness = %s, state = %s", r.Readiness, r.State)
	}
	if want := "passed on " + p.a[:8] + "; no result for " + p.b[:8]; r.Checks[0].Reason != want {
		t.Fatalf("reason = %q, want %q", r.Checks[0].Reason, want)
	}
	if len(r.OtherChecks) != 1 || r.OtherChecks[0].Name != "format" || r.OtherChecks[0].Required {
		t.Fatalf("other checks = %+v", r.OtherChecks)
	}
	if r.Approval.State != verify.ApprovalStale || len(r.Threads.Unresolved) != 1 {
		t.Fatalf("approval = %+v, threads = %+v", r.Approval, r.Threads)
	}
	if len(r.NextActions) != 3 || !strings.Contains(r.NextActions[0], "run TestRetryIdempotent on "+p.b[:8]) || !strings.Contains(r.NextActions[2], "ask ann to review") {
		t.Fatalf("next actions = %q", r.NextActions)
	}
	// The line that changed names the agent and the exact turn.
	i := slices.IndexFunc(r.Authorship, func(a verifyLineRange) bool {
		return a.Path == "billing/retry.go" && a.StartLine <= 4 && a.EndLine >= 4
	})
	if i < 0 || r.Authorship[i].Agent != "claude-code" || r.Authorship[i].TurnID != p.badTurn || r.Authorship[i].Evidence != "recorded" || r.Authorship[i].Match != "exact" {
		t.Fatalf("authorship of the changed line = %+v, want turn %s", r.Authorship, p.badTurn)
	}
	authors := map[string]bool{}
	for _, a := range r.Authorship {
		authors[a.Author+"/"+a.Agent] = true
	}
	if !authors["ai/claude-code"] || !authors["ai/codex"] || !authors["human/"] {
		t.Fatalf("authors = %v", authors)
	}
}

func TestVerifyFollowsReruns(t *testing.T) {
	p := newPullRequest(t)
	format := ghCheck(20, "format", "success", p.b)
	p.checks(p.b, format, ghCheck(30, "TestRetryIdempotent", "failure", p.b))
	if r := p.verify(p.b); r.Readiness != reviewBlocked || r.State != verify.Failed {
		t.Fatalf("after a failure: %s, %s", r.Readiness, r.State)
	}
	p.checks(p.b, format, ghCheck(31, "TestRetryIdempotent", "success", p.b), ghCheck(30, "TestRetryIdempotent", "failure", p.b))
	r := p.verify(p.b)
	if r.Readiness != reviewPending || !r.Verified || r.Checks[0].Attempt != 2 || len(r.Checks[0].Earlier) != 1 || r.Checks[0].Earlier[0].Result != verify.Failed {
		t.Fatalf("after a rerun: %s, %+v", r.Readiness, r.Checks)
	}
	p.files["threads.json"] = ghThreads(`{"isResolved":true,"path":"billing/retry.go","line":4}`)
	p.files["reviews.json"] = `[[{"id":2,"user":{"login":"ann"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + p.b + `"}]]`
	if r := p.verify(p.b); r.Readiness != readyToReview || len(r.NextActions) != 0 {
		t.Fatalf("after a renewed approval: %s, %q", r.Readiness, r.NextActions)
	}

	// A push makes both the result and the approval old, and removing the
	// policy in the change does not remove the check.
	p.git("rm", "-q", ".trace-policy")
	p.git("commit", "-q", "-m", "drop the policy")
	c := p.git("rev-parse", "HEAD")
	p.checks(c)
	if r := p.verify(c); r.Readiness != reviewPending || r.State != verify.Stale || r.Approval.State != verify.ApprovalStale || r.PolicyStatus != "failed" {
		t.Fatalf("after a push: %s, %s, %s, policy %s", r.Readiness, r.State, r.Approval.State, r.PolicyStatus)
	}
	// Without GitHub's answer nothing is claimed.
	delete(p.files, "check-runs-"+c+".json")
	if r := p.verify(c); r.State != verify.Unverifiable || r.Verified || len(r.Notes) == 0 {
		t.Fatalf("without check results: %s, notes %q", r.State, r.Notes)
	}
}

func TestVerifyWithoutRequiredChecksIsNotAPass(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"a.go": "package a\n"})
	base := r.git("rev-parse", "HEAD")
	r.git("commit", "-q", "--allow-empty", "-m", "next")
	p := &pullRequest{rewriteRepo: r, base: base, files: map[string]string{"reviews.json": "[]", "threads.json": ghThreads("")}}
	head := r.git("rev-parse", "HEAD")
	p.checks(head, ghCheck(1, "format", "success", head))
	if got := p.verify(head); got.Readiness != reviewUnproven || got.State != verify.Unconfigured || got.Verified {
		t.Fatalf("report = %+v", got)
	}
}

// What GitHub did not answer can be a request for changes, so nothing is ready.
func TestVerifyIsNotReadyWithoutAllAnswers(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"a.go": "package a\n", ".trace-policy": "require-check test\n"})
	base := r.git("rev-parse", "HEAD")
	r.git("commit", "-q", "--allow-empty", "-m", "next")
	head := r.git("rev-parse", "HEAD")
	p := &pullRequest{rewriteRepo: r, base: base, files: map[string]string{"reviews.json": "[]", "threads.json": ghThreads("")}}
	p.checks(head, ghCheck(1, "test", "success", head))
	if got := p.verify(head); got.Readiness != readyToReview {
		t.Fatalf("with every answer: %s %q", got.Readiness, got.NextActions)
	}
	for _, name := range []string{"reviews.json", "threads.json"} {
		answer := p.files[name]
		delete(p.files, name)
		if got := p.verify(head); got.Readiness != reviewPending || len(got.Missing) != 1 || len(got.NextActions) == 0 {
			t.Errorf("without %s: %s %q", name, got.Readiness, got.NextActions)
		}
		p.files[name] = answer
	}
}

func TestVerifyEscapesNamesFromThePullRequest(t *testing.T) {
	p := newPullRequest(t)
	p.checks(p.b, ghCheck(20, "[x](https://evil.example) @everyone | <img src=x>", "success", p.b))
	dir := t.TempDir()
	for name, body := range p.files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := buildVerifyReport(t.Context(), p.root, p.base+".."+p.b, dir, "", false, savedReports{}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"[x](", "@everyone", "<img", "https://evil"} {
		if strings.Contains(r.markdown(), bad) {
			t.Fatalf("markdown has %q:\n%s", bad, r.markdown())
		}
	}
	// The command to copy names a real line, unless a shell could read the
	// file's name as another command.
	if want := "\n```\ntrace explain billing/retry.go:"; !strings.Contains(r.markdown(), want) || !strings.Contains(r.markdown(), " --rev "+p.b+" --fetch\n```\n") {
		t.Errorf("no command to explain a line:\n%s", r.markdown())
	}
	for i := range r.Authorship {
		r.Authorship[i].Path = "a$(touch x)`id`.go"
	}
	if md := r.markdown(); !strings.Contains(md, "\ntrace explain FILE:LINE --rev "+p.b+" --fetch\n") || !strings.Contains(r.text(), "trace explain FILE:LINE --rev "+p.b[:8]+"\n") {
		t.Errorf("a command with a hostile name:\n%s", md)
	}
}

func TestVerifyRequireReviewNeedsACurrentApproval(t *testing.T) {
	p := newPullRequest(t)
	p.git("checkout", "-q", "main")
	p.git("commit", "-q", "--allow-empty", "-m", "unrelated")
	p.write(".trace-policy", "require-review billing/**\n")
	p.git("commit", "-q", "-am", "require review")
	p.base = p.git("rev-parse", "HEAD")
	p.git("checkout", "-q", "feature")
	p.files["threads.json"] = ghThreads("")
	if r := p.verify(p.b); r.Readiness != reviewPending || r.PolicyStatus != "failed" {
		t.Fatalf("with an old approval: %s, policy %s", r.Readiness, r.PolicyStatus)
	}
	p.files["reviews.json"] = `[[{"id":2,"user":{"login":"ann"},"author_association":"OWNER","state":"APPROVED","commit_id":"` + p.b + `"}]]`
	if r := p.verify(p.b); r.PolicyStatus != "passed" || r.Readiness != reviewUnproven {
		t.Fatalf("with a current approval: %s, policy %s", r.Readiness, r.PolicyStatus)
	}
}
