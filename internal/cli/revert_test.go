package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

	preview, text, err := p.revert(p.badTurn)
	if err != nil {
		t.Fatal(err)
	}
	unchanged("a preview")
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
