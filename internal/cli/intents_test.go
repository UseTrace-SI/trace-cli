package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

// TestSessionIntentsQuery covers the query behind `trace session intents`:
// latest turn per session, active first, and sessions whose latest turn has
// no prompt are skipped by the command.
func TestSessionIntentsQuery(t *testing.T) {
	t.Setenv("TRACE_HOME", t.TempDir())
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err := e.DB.Exec(`INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s-active','claude-code','/tmp/wt',100),('s-ended','codex','/tmp/wt',200),('s-empty','claude-code','/tmp/wt',300)`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec(`UPDATE sessions SET ended_at=400 WHERE id='s-ended'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec(`INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('t1','s-active',1,'Add rate limiting to the public API',110),('t2','s-ended',2,'Fix the retry backoff regression',210),('t3','s-empty',3,'',310)`); err != nil {
		t.Fatal(err)
	}
	rows, err := e.DB.Query(`SELECT s.id, s.agent, s.started_at, s.ended_at IS NULL, COALESCE(t.prompt, '')
		FROM sessions s
		LEFT JOIN turns t ON t.id = (SELECT id FROM turns WHERE session_id = s.id ORDER BY seq DESC LIMIT 1)
		ORDER BY s.ended_at IS NULL DESC, s.started_at DESC LIMIT ?`, 20)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id, agent string
		var started int64
		var active bool
		var prompt string
		if err := rows.Scan(&id, &agent, &started, &active, &prompt); err != nil {
			t.Fatal(err)
		}
		if prompt == "" {
			continue
		}
		got = append(got, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "s-active" || got[1] != "s-ended" {
		t.Fatalf("session intents order = %v, want [s-active s-ended]", got)
	}
}
