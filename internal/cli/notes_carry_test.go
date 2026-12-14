package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
)

func TestNotesCarryOntoASquashCommit(t *testing.T) {
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
	t.Setenv("TRACE_HOME", t.TempDir())
	root := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git(root, "init", "-q", "-b", "main")
	write("f.txt", "header\n")
	git(root, "add", "f.txt")
	git(root, "commit", "-q", "-m", "base")
	git(root, "checkout", "-q", "-b", "pr")
	write("f.txt", "header\nagent line\n")
	git(root, "commit", "-q", "-am", "agent")
	pr := git(root, "rev-parse", "HEAD")
	note := `{"version":"0.1","id":"x","timestamp":"2026-12-14T00:00:00Z","vcs":{"type":"git","revision":"` + pr + `"},` +
		`"files":[{"path":"f.txt","conversations":[{"url":"trace://turn/t1","contributor":{"type":"ai","model_id":"anthropic/claude-opus-5-5"},` +
		`"ranges":[{"start_line":2,"end_line":2}]}]}],"metadata":{"dev.usetrace":{"schema":"trace.notes/v1","scope":"commit",` +
		`"turns":{"trace://turn/t1":{"agent":"claude-code","step":1}}}}}` + "\n"
	key, err := notesig.LoadOrCreateKey()
	if err != nil {
		t.Fatal(err)
	}
	signed, _, err := notesig.Sign([]byte(note), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := gitx.WriteNote(root, pr, signed, false); err != nil {
		t.Fatal(err)
	}
	git(root, "checkout", "-q", "main")
	write("other.txt", "moved on\n")
	git(root, "add", "other.txt")
	git(root, "commit", "-q", "-m", "main moves")
	git(root, "merge", "-q", "--squash", "pr")
	git(root, "commit", "-q", "-m", "squash (#1)")
	squash := git(root, "rev-parse", "HEAD")

	jsonOut := false
	for _, bad := range [][]string{{"carry"}, {"carry", "--from", "..pr"}, {"carry", "--from", "pr.."}, {"carry", "--from", "pr", "--to", "nope"}} {
		if _, err := runTestCommand(t, notesCommand(&root, &jsonOut), bad...); err == nil {
			t.Errorf("%v: accepted", bad)
		}
	}
	out, err := runTestCommand(t, notesCommand(&root, &jsonOut), "carry", "--from", "pr", "--dry-run")
	if err != nil || !strings.Contains(out, "would-write 1 lines from 1 commits signed ed25519:") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	jsonOut = true
	out, err = runTestCommand(t, notesCommand(&root, &jsonOut), "carry", "--from", "main~2..pr")
	if err != nil {
		t.Fatalf("carry: %v\n%s", err, out)
	}
	var res struct {
		Base    string `json:"base"`
		Commits []struct {
			Commit, Status string
			Sources        []string
		} `json:"commits"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || len(res.Commits) != 1 || res.Commits[0].Commit != squash ||
		res.Commits[0].Status != "written" || len(res.Commits[0].Sources) != 1 || res.Commits[0].Sources[0] != pr {
		t.Fatalf("carry result: %v\n%s", err, out)
	}
	jsonOut = false
	trustLine, err := runTestCommand(t, keysCommand(&jsonOut), "export")
	if err != nil {
		t.Fatal(err)
	}

	// A reviewer without history reads the squash commit's carried note.
	reviewer := filepath.Join(t.TempDir(), "reviewer")
	git(filepath.Dir(reviewer), "clone", "-q", "-b", "main", root, reviewer)
	git(reviewer, "fetch", "-q", "origin", gitx.NotesRef+":"+gitx.NotesRef)
	t.Setenv("TRACE_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(reviewer, notesig.TrustFile), []byte(trustLine), 0600); err != nil {
		t.Fatal(err)
	}
	out, err = runTestCommand(t, blameCommand(&reviewer, &jsonOut), "f.txt")
	if err != nil || !strings.Contains(strings.Split(strings.TrimSpace(out), "\n")[1], "carried") {
		t.Fatalf("blame: %v\n%s", err, out)
	}
	out, err = runTestCommand(t, whyCommand(&reviewer, &jsonOut), "f.txt:2")
	if err != nil || !strings.Contains(out, "carried from "+pr[:12]+" (inferred)") || !strings.Contains(out, "signed by trusted key") {
		t.Fatalf("why: %v\n%s", err, out)
	}
	if _, err := runTestCommand(t, notesCommand(&reviewer, &jsonOut), "verify", "--rev", "main~2..main", "--strict"); err != nil {
		t.Fatalf("strict verify after the carry: %v", err)
	}
}
