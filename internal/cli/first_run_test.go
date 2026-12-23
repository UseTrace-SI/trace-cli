package cli

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

// What a new user sees must say what to do next, not how it failed inside.
func TestErrorsOfAFirstRunSayWhatToDo(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		var repoPath string
		var jsonOutput bool
		cmd := newRootCommand(&repoPath, &jsonOutput, "test", "", "")
		cmd.SetArgs(append([]string{"--repo", root}, args...))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), err
	}
	fails := func(want string, args ...string) {
		t.Helper()
		_, err := run(args...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("trace %s: %v, want %q", strings.Join(args, " "), err, want)
			return
		}
		for _, internal := range []string{"sql:", "exit status", "no such file", "device.json"} {
			if strings.Contains(err.Error(), internal) {
				t.Errorf("trace %s shows %q: %v", strings.Join(args, " "), internal, err)
			}
		}
	}
	fails("not inside a git repository", "log")
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	fails("run `trace init`", "log")

	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	e.Close()
	for _, args := range [][]string{{"show", "9"}, {"rewind", "9"}, {"fork", "9", "--no-launch"}, {"anchor", "9"}, {"revert", "9"}, {"checkpoint", "tokens", "9"}} {
		fails("step 9 not found; list steps with `trace log`", args...)
	}
	fails("run `trace login` first", "sync")
	if out, err := run("sessions"); err != nil || out != "No sessions recorded yet.\n" {
		t.Errorf("sessions: %v, %q", err, out)
	}
	if out, err := run("sessions", "--json"); err != nil || strings.Contains(out, "No sessions") {
		t.Errorf("sessions --json: %v, %q", err, out)
	}
}
