package fakebin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	Main()
	os.Exit(m.Run())
}

func TestStandInRecordsArgumentAndInput(t *testing.T) {
	log := filepath.Join(t.TempDir(), "events")
	for _, body := range []string{`{"n":1}`, `{"n":2}`} {
		cmd := exec.Command(Path(t), "--repo", "/r", "hook", "agent", "turn_end")
		cmd.Env = append(os.Environ(), Env(log, 5)...)
		cmd.Stdin = strings.NewReader(body)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stand-in: %v: %s", err, out)
		}
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if want := "turn_end {\"n\":1}\nturn_end {\"n\":2}\n"; string(b) != want {
		t.Fatalf("log = %q, want %q", b, want)
	}
}

func TestStandInRejectsAMissingArgument(t *testing.T) {
	if code := record(filepath.Join(t.TempDir(), "events"), "3", []string{"trace", "hook"}, strings.NewReader("")); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
}

func TestScriptRunsWithItsArgumentsInputAndExitCode(t *testing.T) {
	dir := t.TempDir()
	Script(t, dir, "agent", "exit 1\n")
	Script(t, dir, "agent", "#!/bin/sh\nprintf '<%s>' \"$@\"\n/bin/cat\nexit 7\n")
	t.Setenv("PATH", dir)
	args := []string{"a b", "*", `C:\x "y"`, "it's", "/repo", "", "two\nlines"}
	cmd := exec.Command("agent", args...)
	cmd.Stdin = strings.NewReader("input")
	out, err := cmd.Output()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 7 {
		t.Fatalf("exit: %v", err)
	}
	if want := "<" + strings.Join(args, "><") + ">input"; string(out) != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}

func TestGitPathFindsGitAndTheFakes(t *testing.T) {
	dir := t.TempDir()
	Script(t, dir, "agent", "exit 0\n")
	t.Setenv("PATH", GitPath(t, dir))
	if out, err := exec.Command("git", "--version").CombinedOutput(); err != nil {
		t.Fatalf("git: %v: %s", err, out)
	}
	if err := exec.Command("agent").Run(); err != nil {
		t.Fatal(err)
	}
}
