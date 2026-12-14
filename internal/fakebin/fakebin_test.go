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
