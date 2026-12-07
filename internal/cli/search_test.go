package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/search"
)

func searchRepo(t *testing.T) string {
	t.Helper()
	root := competitiveRepo(t)
	var err error
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	h, err := (manifest.Manifest{}).Save(e.Blobs)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{"INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s','codex',?,1)", []any{root}},
		{"INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('t','s',1,'fix auth flow',1)", nil},
		{"INSERT INTO keyframes(id,turn_id,seq,manifest_hash,tag,created_at) VALUES('k','t',1,?,'turn',1)", []any{h}},
	} {
		if _, err := e.DB.Exec(stmt.query, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	return root
}

func installSearchCompanions(t *testing.T, root, bin string) {
	t.Helper()
	for _, name := range []string{"brain", "graph"} {
		db := companions.DBPath(root, name)
		if err := os.MkdirAll(filepath.Dir(db), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(db, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	brain := `#!/bin/sh
cat <<'PAYLOAD'
{"protocol":1,"status":"ready","memories":[{"id":"m1","content":"auth retries use backoff","scope":"decision"}]}
PAYLOAD
`
	graph := `#!/bin/sh
echo "auth.go:12: func authenticate"
`
	if err := os.WriteFile(filepath.Join(bin, "trace-brain"), []byte(brain), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "trace-graph"), []byte(graph), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACE_BRAIN_BIN", filepath.Join(bin, "trace-brain"))
	t.Setenv("TRACE_GRAPH_BIN", filepath.Join(bin, "trace-graph"))
}

func runSearch(t *testing.T, root string, jsonOutput bool, args ...string) (string, error) {
	t.Helper()
	cmd := searchCommand(&root, &jsonOutput)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestSearchUnifiedSources(t *testing.T) {
	root := searchRepo(t)
	installSearchCompanions(t, root, t.TempDir())
	out, err := runSearch(t, root, true, "auth")
	if err != nil {
		t.Fatal(err)
	}
	var got search.Output
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON: %s: %v", out, err)
	}
	if got.Query != "auth" || got.Sources.History == nil || got.Sources.Memory == nil || got.Sources.Code == nil {
		t.Fatalf("missing sources: %+v", got)
	}
	if got.Sources.History.Status != search.StatusOK || len(got.Sources.History.Results) != 1 ||
		got.Sources.Memory.Status != search.StatusOK || len(got.Sources.Memory.Results) != 1 ||
		got.Sources.Code.Status != search.StatusOK || len(got.Sources.Code.Results) != 1 {
		t.Fatalf("unexpected sources: %+v", got.Sources)
	}
	if got.Sources.History.Results[0].Step != 1 || got.Sources.Memory.Results[0].ID != "m1" {
		t.Fatalf("unexpected results: %+v", got.Sources)
	}
}

func TestSearchSourceSelectionAndCompact(t *testing.T) {
	root := searchRepo(t)
	installSearchCompanions(t, root, t.TempDir())
	out, err := runSearch(t, root, true, "auth", "--source", "memory")
	if err != nil {
		t.Fatal(err)
	}
	var got search.Output
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Sources.History != nil || got.Sources.Code != nil || got.Sources.Memory == nil {
		t.Fatalf("--source memory returned other sources: %+v", got.Sources)
	}
	out, err = runSearch(t, root, false, "auth", "--source", "history", "--compact")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "history  step 1  turn  fix auth flow") {
		t.Fatalf("compact output = %q", out)
	}
}

func TestSearchUnavailableCompanionsStayGraceful(t *testing.T) {
	root := searchRepo(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("TRACE_BRAIN_BIN", "")
	t.Setenv("TRACE_GRAPH_BIN", "")
	out, err := runSearch(t, root, true, "auth")
	if err != nil {
		t.Fatal(err)
	}
	var got search.Output
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Sources.History.Status != search.StatusOK {
		t.Fatalf("history = %+v", got.Sources.History)
	}
	for _, name := range []string{"memory", "code"} {
		source := got.Get(name)
		if source == nil || source.Status != search.StatusUnavailable || !strings.Contains(source.Reason, "not installed") {
			t.Fatalf("%s = %+v", name, source)
		}
	}
}

func TestSearchHistoryOnlyFlagsRequireHistory(t *testing.T) {
	root := searchRepo(t)
	if _, err := runSearch(t, root, true, "auth", "--source", "memory", "--scope", "turns"); err == nil ||
		!strings.Contains(err.Error(), "requires --source history") {
		t.Fatalf("accepted a history flag without history: %v", err)
	}
}
