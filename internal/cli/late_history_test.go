package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
)

func TestImportedBundleIsUploaded(t *testing.T) {
	const older, newer = "01A000000000000000000000AA", "01B000000000000000000000AA"
	history := func(root, session string) {
		t.Helper()
		e, err := engine.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		if err := e.Baseline(); err != nil {
			t.Fatal(err)
		}
		if _, err := e.DB.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES(?,'codex','/x',1)", session); err != nil {
			t.Fatal(err)
		}
	}
	src, dst := competitiveRepo(t), competitiveRepo(t)
	history(src, older)
	history(dst, newer)
	archive := filepath.Join(t.TempDir(), "b.tgz")
	if err := writeBundle(src, archive); err != nil {
		t.Fatal(err)
	}

	got := map[string]bool{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v struct{ Rows []syncclient.Row }
		_ = json.NewDecoder(r.Body).Decode(&v)
		for _, row := range v.Rows {
			got[row.ID] = true
		}
		_, _ = io.WriteString(w, "{}")
	}))
	defer server.Close()
	cfg := syncclient.Config{Endpoint: server.URL, Remote: "o/r", Mode: "team"}
	upload := func() (pending int64) {
		t.Helper()
		e, err := engine.Open(dst)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		if pending, err = pendingRows(t.Context(), e, cfg); err != nil {
			t.Fatal(err)
		}
		c := &syncclient.Client{HTTP: server.Client(), Config: cfg, Token: "t", TraceDir: filepath.Join(dst, ".trace"), DB: e.DB.DB, Blobs: e.Blobs}
		if _, _, err := c.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
		return pending
	}
	upload()
	if err := readBundle(dst, archive); err != nil {
		t.Fatal(err)
	}
	if pending := upload(); pending == 0 || !got[older] {
		t.Fatalf("%d rows were pending; the imported session was uploaded: %v", pending, got[older])
	}
	if pending := upload(); pending != 0 {
		t.Fatalf("%d rows are still pending", pending)
	}
}

func TestWorktreeGCKeepsCommitsNothingElseHolds(t *testing.T) {
	root, _ := notesRepo(t)
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	exclude := git(root, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err := os.WriteFile(exclude, []byte(".trace/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fork := func(name string) string {
		t.Helper()
		parent, err := filepath.EvalSymlinks(t.TempDir()) // as Git lists it
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(parent, name)
		git(root, "worktree", "add", "-q", "--detach", dir, "HEAD")
		if err := os.MkdirAll(filepath.Join(dir, ".trace"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".trace", "forked-from"), []byte("s:1\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	unused, work := fork("unused"), fork("work")
	if err := os.WriteFile(filepath.Join(work, "agent.txt"), []byte("hours of work\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(work, "add", "agent.txt")
	git(work, "commit", "-qm", "agent work")
	sha := git(work, "rev-parse", "HEAD")

	if out := mustRunRoot(t, root, "worktree", "gc", "--dry-run"); !strings.Contains(out, "would remove: "+unused) || !strings.Contains(out, "kept: "+work) || strings.Contains(out, "would remove: "+work) {
		t.Fatalf("dry run:\n%s", out)
	}
	if out := mustRunRoot(t, root, "worktree", "gc"); !strings.Contains(out, "removed: "+unused) || !strings.Contains(out, "kept: "+work) || !strings.Contains(out, sha[:7]) {
		t.Fatalf("gc:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(work, "agent.txt")); err != nil {
		t.Fatal(err)
	}
	git(root, "branch", "keep", sha)
	if out := mustRunRoot(t, root, "worktree", "gc"); !strings.Contains(out, "removed: "+work) {
		t.Fatalf("gc once a branch has the commit:\n%s", out)
	}
}
