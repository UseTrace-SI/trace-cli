package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPHardeningVersionTimelineAndCompanions(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(root, ".traceignore"), []byte("secret_notes.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret_notes.txt"), []byte("classified\n"), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{"INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s1','codex',?,1),('s2','claude-code',?,2)", []any{root, root}},
		{"INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('t1','s1',1,'p1',1),('t2','s2',2,'p2',2)", nil},
		{"INSERT INTO ops(id,turn_id,session_id,path,kind,source,at) VALUES('o1','t1','s1','a.go','modify','tool',10),('o2','t2','s2','b.go','modify','tool',20),('o3','t1','s1','a.go','modify','tool',30)", nil},
	} {
		if _, err := e.DB.Exec(stmt.q, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := NewWithVersion(e, "1.2.3-test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	if got := cs.InitializeResult().ServerInfo.Version; got != "1.2.3-test" {
		t.Fatalf("server version = %q, want 1.2.3-test", got)
	}

	// why_line rejects .traceignore paths
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "why_line", Arguments: map[string]any{"path": "secret_notes.txt", "line": 1}})
	if err != nil || !res.IsError {
		t.Fatalf("why_line accepted .traceignore file: %v %+v", err, res)
	}

	// get_timeline honors session, path, and cursor
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_timeline", Arguments: map[string]any{"session": "s1", "path": "a.go", "cursor": 10}})
	if err != nil || res.IsError {
		t.Fatalf("get_timeline failed: %v %+v", err, res)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var tl ListOutput
	if err := json.Unmarshal(b, &tl); err != nil {
		t.Fatal(err)
	}
	if len(tl.Steps) != 1 || tl.Steps[0].Step != 30 || tl.Cursor != 30 {
		t.Fatalf("get_timeline filtered = %+v", tl)
	}

	// graph_impact rejects invalid direction and depth
	for _, bad := range []map[string]any{
		{"symbol": "Main", "direction": "sideways"},
		{"symbol": "Main", "depth": 21},
		{"symbol": "Main", "depth": -1},
	} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "graph_impact", Arguments: bad})
		if err != nil || !res.IsError {
			t.Fatalf("graph_impact accepted %v: %v %+v", bad, err, res)
		}
	}

	// Symlinked companion database reports invalid_database instead of missing_index
	outside := filepath.Join(t.TempDir(), "outside.db")
	if err := os.WriteFile(outside, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	graphDB := companions.DBPath(root, "graph")
	if err := os.MkdirAll(filepath.Dir(graphDB), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, graphDB); err != nil {
		t.Fatal(err)
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "graph_report", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("graph_report failed: %v %+v", err, res)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if !strings.Contains(string(raw), `"invalid_database"`) {
		t.Fatalf("expected invalid_database for symlinked graph DB, got %s", raw)
	}
}
