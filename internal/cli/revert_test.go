package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/fakebin"
)

func (p *pullRequest) revert(args ...string) (revertReport, string, error) {
	p.t.Helper()
	run := func(jsonOutput bool) (string, error) {
		var out bytes.Buffer
		cmd := revertCommand(&p.root, &jsonOutput)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs(args)
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), err
	}
	out, err := run(true)
	var r revertReport
	if jsonErr := json.Unmarshal([]byte(out), &r); jsonErr != nil {
		return r, out, err
	}
	if !r.Applied {
		out, _ = run(false)
	}
	return r, out, err
}

func TestRevertCommand(t *testing.T) {
	p := newPullRequest(t)
	const file = "billing/retry.go"
	bad := p.read(file)
	good := strings.Replace(bad, "return n * 2", "return n", 1)
	p.write("notes.txt", "not committed\n")
	status, head := p.git("status", "--porcelain"), p.git("rev-parse", "HEAD")
	unchanged := func(what string) {
		t.Helper()
		if p.read(file) != bad || p.git("rev-parse", "HEAD") != head || p.git("status", "--porcelain") != status {
			t.Fatalf("%s changed the repository", what)
		}
	}

	objects := objectCount(t, p.root)
	preview, text, err := p.revert(p.badTurn)
	if err != nil {
		t.Fatal(err)
	}
	unchanged("a preview")
	if got := objectCount(t, p.root); got != objects {
		t.Fatalf("preview captured a draft: %d objects became %d", objects, got)
	}
	if preview.Status != "clean" || preview.TurnID != p.badTurn || len(preview.Files) != 1 || preview.Files[0].Path != file || preview.Applied {
		t.Fatalf("preview = %+v", preview)
	}
	for _, want := range []string{"-\treturn n * 2\n+\treturn n\n", "--expect-plan " + preview.ID, "trace://turn/" + p.badTurn, "nothing was changed"} {
		if !strings.Contains(text, want) {
			t.Errorf("preview lacks %q:\n%s", want, text)
		}
	}
	apply := exec.Command("git", "-C", p.root, "apply", "--check", "-")
	apply.Stdin = strings.NewReader(preview.Patch)
	if out, err := apply.CombinedOutput(); err != nil {
		t.Fatalf("git does not accept the patch: %v %s\n%s", err, out, preview.Patch)
	}

	// The change can be tested on its own, with the files that are not committed.
	tried, _, err := p.revert(p.badTurn, "--worktree")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tried.Worktree) })
	unchanged("--worktree")
	for name, want := range map[string]string{file: good, "notes.txt": "not committed\n"} {
		if b, err := os.ReadFile(filepath.Join(tried.Worktree, filepath.FromSlash(name))); err != nil || string(b) != want {
			t.Fatalf("%s in the worktree = %q %v", name, b, err)
		}
	}
	if tried.ID != preview.ID {
		t.Fatalf("the worktree names plan %s, the preview %s", tried.ID, preview.ID)
	}
	if _, _, err := p.revert(p.badTurn, "--worktree"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("an existing worktree: %v", err)
	}
	p.git("worktree", "remove", "--force", tried.Worktree)

	// A branch for a pull request holds the committed files only.
	branch, _, err := p.revert(p.badTurn, "--branch", "undo-faster-retry")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(branch.Worktree) })
	unchanged("--branch")
	if got := p.git("diff", "--name-only", "HEAD", "undo-faster-retry"); got != file {
		t.Fatalf("the branch changes %q", got)
	}
	if got := p.git("show", "undo-faster-retry:"+file) + "\n"; got != good {
		t.Fatalf("%s on the branch = %q", file, got)
	}
	if message := p.git("log", "-1", "--format=%B", "undo-faster-retry"); !strings.Contains(message, branch.Turn) || strings.Contains(message, promptCanary) {
		t.Fatalf("message = %q", message)
	}
	if _, _, err := p.revert(p.badTurn, "--branch", "undo-faster-retry"); err == nil {
		t.Fatal("an existing branch was accepted")
	}
	p.git("worktree", "remove", "--force", branch.Worktree)

	// Applying needs the preview's plan, and can be undone.
	if _, _, err := p.revert(p.badTurn, "--apply"); err == nil || !strings.Contains(err.Error(), "--expect-plan") {
		t.Fatalf("--apply without a plan: %v", err)
	}
	unchanged("--apply without a plan")
	applied, _, err := p.revert("--turn", "trace://turn/"+p.badTurn, "--apply", "--expect-plan", preview.ID)
	if err != nil || !applied.Applied || p.read(file) != good {
		t.Fatalf("apply: %+v %v, %s = %q", applied, err, file, p.read(file))
	}
	jsonOutput := false
	undo := undoCommand(&p.root, &jsonOutput)
	undo.SetOut(&bytes.Buffer{})
	undo.SetArgs(nil)
	if err := undo.Execute(); err != nil {
		t.Fatal(err)
	}
	unchanged("trace undo")

	// A commit from before the change, and one after a later edit of the line.
	if r, _, err := p.revert(p.badTurn, "--rev", p.a); err != nil || r.Status != "nothing" || r.Target != p.a {
		t.Fatalf("at an earlier commit: %+v %v", r, err)
	}
	p.agentTurnBy("codex", "retry thrice", map[string]string{file: strings.Replace(bad, "n * 2", "n * 3", 1)})
	refused, text, err := p.revert(p.badTurn)
	var exit revertExit
	if !errors.As(err, &exit) || exitCode(err) != 2 || refused.Status != "conflict" || refused.Patch != "" {
		t.Fatalf("overlap: %+v %v", refused, err)
	}
	if !strings.Contains(text, file+", line 4: a later edit changed these lines") || !strings.Contains(text, "edited later by codex, trace://turn/"+p.lastTurn()) {
		t.Fatalf("explanation:\n%s", text)
	}
	if r, _, err := p.revert(p.badTurn, "--rev", "HEAD"); err != nil || r.Status != "clean" || r.ID != "" {
		t.Fatalf("at the commit before the later edit: %+v %v", r, err)
	}
}

func TestRevertPreviewPreservesUnsavedWork(t *testing.T) {
	p := newPullRequest(t)
	const file = "billing/retry.go"
	draft := p.read(file) + "\n// Unrelated change still in progress.\n"
	p.write(file, draft)
	p.write("large-draft.txt", strings.Repeat("unsaved\n", 20000))
	objects := objectCount(t, p.root)
	preview, _, err := p.revert(p.badTurn, "--preview")
	if err != nil || preview.Status != "clean" || preview.ID == "" || !strings.Contains(preview.Patch, "return n * 2") {
		t.Fatalf("preview: %v, %+v", err, preview)
	}
	if _, _, err := p.revert(p.badTurn, "--rev", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if got := objectCount(t, p.root); got != objects || p.read(file) != draft {
		t.Fatalf("preview changed the draft or object count: %d to %d", objects, got)
	}
	applied, _, err := p.revert(p.badTurn, "--apply", "--expect-plan", preview.ID)
	if err != nil || !applied.Applied || applied.SafetyStep == 0 || applied.Patch != preview.Patch || applied.ID != preview.ID {
		t.Fatalf("apply did not match preview: %v, %+v", err, applied)
	}
	if got := p.read(file); got != strings.Replace(draft, "return n * 2", "return n", 1) {
		t.Fatalf("unrelated changes lost: %s", got)
	}
}

// The preview names the code that changes, who uses it and the tests to run,
// as they are where the change would be made.
func TestRevertNamesTheUsersOfTheCode(t *testing.T) {
	p := newPullRequest(t)
	log := filepath.Join(t.TempDir(), "args")
	answer := func(body string) {
		t.Helper()
		t.Setenv("TRACE_GRAPH_BIN", fakebin.Script(t, t.TempDir(), "trace-graph", "#!/bin/sh\necho \"$*\" >> '"+filepath.ToSlash(log)+"'\n"+body+"\n"))
	}
	asked := func() []string {
		t.Helper()
		b, err := os.ReadFile(log)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.RemoveAll(log); err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(b))
	}
	answer(`cat <<'X'
{"protocol":1,"changed":[{"file":"billing/retry.go","name":"Retry","kind":"func","line":3,"changed_lines":[{"start":4,"end":4}],"language":"go","call_targets":"types",
"callers":[{"file":"billing/charge.go","name":"Charge","kind":"func","line":9,"evidence":"typed","distance":1},{"file":"api/pay.go","name":"Pay","kind":"func","line":2,"evidence":"typed","distance":2}],"caller_count":2,
"tests":[{"test":"t1","evidence":"typed","distance":2,"how":"reaches it through Charge"}],"test_count":5}],
"tests":[{"id":"t1","scope":"test","file":"billing/charge_test.go","line":7,"name":"TestCharge","runner":"go"}],"skipped":[{"file":"notes.md","reason":"unsupported_language"}]}
X`)
	r, text, err := p.revert(p.badTurn)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Affected) != 1 || r.Affected[0].CallerCount != 2 || len(r.Affected[0].Tests) != 1 || r.Files[0].Lines[0].Start != 4 {
		t.Fatalf("affected: %+v, files %+v", r.Affected, r.Files)
	}
	for _, want := range []string{"Retry (billing/retry.go:3), used by Charge (billing/charge.go:9) and 1 more\n", "TestCharge (billing/charge_test.go:7) reaches it through Charge; known from types\n", "and 4 more tests\n", "Not read by Trace Graph: notes.md\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the preview lacks %q:\n%s", want, text)
		}
	}
	if args := asked(); len(args) < 2 || args[len(args)-1] != "billing/retry.go:4-4" || slices.Contains(args, "--rev") {
		t.Errorf("asked %q", args)
	}

	// On a branch the lines are those of the commit it starts from.
	branch, _, err := p.revert(p.badTurn, "--branch", "undo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(branch.Worktree) })
	if args := asked(); len(branch.Affected) != 1 || !strings.Contains(strings.Join(args, " "), "--rev "+p.b+" -- billing/retry.go:4-4") {
		t.Errorf("asked %q", args)
	}

	// An old index must not look like code that nobody uses.
	answer(`echo 'Error: billing/retry.go changed since it was indexed' >&2; exit 1`)
	r, text, err = p.revert(p.badTurn)
	if err != nil || r.Affected != nil || r.AffectedProblem == "" || !strings.Contains(text, "Who uses this code and which tests to run is not known: the file changed since Trace Graph indexed it") {
		t.Errorf("with an old index: %v %+v\n%s", err, r, text)
	}
	asked()
	if r, _, err = p.revert(p.badTurn, "--apply", "--expect-plan", r.ID); err != nil || !r.Applied || len(asked()) > 0 {
		t.Errorf("--apply: %+v %v", r, err)
	}
}
