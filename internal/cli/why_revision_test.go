package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestWhyAtRevisionUsesCommittedLineAndExclusions(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{
		"app.go": baseGo, ".traceignore": "private.txt\n", "private.txt": "private\n",
	})
	content := baseGo + "\nfunc Recorded() {}\n"
	r.agentTurn("add the recorded function", map[string]string{"app.go": content})
	r.git("add", "app.go")
	r.git("commit", "-qm", "record the change")
	revision := r.git("rev-parse", "HEAD")
	line := 1 + strings.Count(strings.TrimSuffix(content, "\n"), "\n")
	r.agentTurn("replace the recorded function", map[string]string{"app.go": baseGo + "\nfunc Different() {}\n"})
	r.git("add", "app.go")
	r.git("commit", "-qm", "substitute a different change")
	r.git("replace", revision, r.git("rev-parse", "HEAD"))
	if !strings.Contains(r.git("show", revision+":app.go"), "func Different") {
		t.Fatal("the test needs a Git replacement that changes ordinary lookups")
	}

	// The historic file can be absent from the current checkout or shadowed
	// by a live symlink. Only the committed blob supplies line coordinates.
	r.write(".traceignore", "")
	if err := os.Remove(filepath.Join(r.root, "app.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), filepath.Join(r.root, "app.go")); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) ([]byte, error) {
		t.Helper()
		jsonOutput := true
		cmd := whyCommand(&r.root, &jsonOutput)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(append([]string{"--rev", revision}, args...))
		err := cmd.Execute()
		return out.Bytes(), err
	}
	out, err := run("--", "app.go:"+strconv.Itoa(line))
	var got []whyResult
	if err != nil || json.Unmarshal(out, &got) != nil || len(got) != 1 {
		t.Fatalf("committed why failed: %v %s", err, out)
	}
	if got[0].Revision != revision || got[0].Step < 1 || got[0].Agent != "codex" ||
		got[0].Confidence != "exact" || got[0].Prompt != "add the recorded function" {
		t.Fatalf("wrong committed origin: %s", out)
	}
	for _, c := range []struct{ arg, errorText string }{
		{"private.txt:1", "excluded from Trace"},
		{"../file:1", "repository-relative"},
		{"app.go:999", "outside the file"},
		{"missing:1", "does not contain a regular file"},
	} {
		if _, err := run("--", c.arg); err == nil || !strings.Contains(err.Error(), c.errorText) {
			t.Errorf("why %s error = %v, wanted %q", c.arg, err, c.errorText)
		}
	}
}
