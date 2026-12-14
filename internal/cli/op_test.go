package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/spf13/cobra"
)

func runTestCommand(t *testing.T, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	cmd.SetArgs(args)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	return out.String(), err
}

func baselineRepo(t *testing.T) string {
	t.Helper()
	root := competitiveRepo(t)
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	return root
}

func queryInt(t *testing.T, root, query string, args ...any) int {
	t.Helper()
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var n int
	if err := e.DB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTrailCreateUndo(t *testing.T) {
	root := baselineRepo(t)
	jsonOut := false
	if _, err := runTestCommand(t, trailCommand(&root, &jsonOut), "create", "--title", "first", "--goal", "g"); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, root, "SELECT COUNT(*) FROM trails"); n != 1 {
		t.Fatalf("trails = %d", n)
	}
	out, err := runTestCommand(t, opCommand(&root, &jsonOut), "log")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "trail create") || !strings.Contains(out, "[undoable]") {
		t.Fatalf("op log = %q", out)
	}
	out, err = runTestCommand(t, undoCommand(&root, &jsonOut))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Undid") {
		t.Fatalf("undo = %q", out)
	}
	if n := queryInt(t, root, "SELECT COUNT(*) FROM trails"); n != 0 {
		t.Fatalf("trails after undo = %d", n)
	}
	if _, err := runTestCommand(t, undoCommand(&root, &jsonOut)); !errors.Is(err, oplog.ErrNothingToUndo) {
		t.Fatalf("second undo error = %v", err)
	}
}

func TestTrailUpdateUndoRestoresEarlierValues(t *testing.T) {
	root := baselineRepo(t)
	jsonOut := false
	if _, err := runTestCommand(t, trailCommand(&root, &jsonOut), "create", "--title", "first", "--goal", "g"); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var trailID string
	if err := e.DB.QueryRow("SELECT id FROM trails").Scan(&trailID); err != nil {
		t.Fatal(err)
	}
	e.Close()
	if _, err := runTestCommand(t, trailCommand(&root, &jsonOut), "update", trailID, "--title", "second", "--status", "review"); err != nil {
		t.Fatal(err)
	}
	if _, err := runTestCommand(t, undoCommand(&root, &jsonOut)); err != nil {
		t.Fatal(err)
	}
	e, err = engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var title, status string
	if err := e.DB.QueryRow("SELECT title,status FROM trails WHERE id=?", trailID).Scan(&title, &status); err != nil {
		t.Fatal(err)
	}
	if title != "first" || status != "open" {
		t.Fatalf("restored trail = %s/%s", title, status)
	}
}

func TestConfigUndo(t *testing.T) {
	root := competitiveRepo(t)
	jsonOut := false
	if _, err := runTestCommand(t, configCommand(&root, &jsonOut), "set", "commit-trailer", "on"); err != nil {
		t.Fatal(err)
	}
	if !gitx.TrailerEnabled(root) {
		t.Fatal("trailer not enabled")
	}
	if _, err := runTestCommand(t, undoCommand(&root, &jsonOut)); err != nil {
		t.Fatal(err)
	}
	if gitx.TrailerEnabled(root) {
		t.Fatal("trailer not restored to off")
	}
}

func TestImportUndoRemovesImportedHistory(t *testing.T) {
	root := competitiveRepo(t)
	history := "\n# aider chat started at 2026-01-02 03:04:05\n\n> Aider v0.86.1  \n\n#### add retry  \n\nI added retry.\n\n> Applied edit to client.go  \n"
	if err := os.WriteFile(filepath.Join(root, ".aider.chat.history.md"), []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	jsonOut := false
	if _, err := runTestCommand(t, importCommand(&root, &jsonOut), "--from", "aider"); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, root, "SELECT COUNT(*) FROM sessions"); n != 1 {
		t.Fatalf("sessions = %d", n)
	}
	if _, err := runTestCommand(t, undoCommand(&root, &jsonOut)); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"sessions", "turns", "messages"} {
		if n := queryInt(t, root, "SELECT COUNT(*) FROM "+table); n != 0 {
			t.Errorf("%s after undo = %d", table, n)
		}
	}
}

func TestOpRestoreSpecificEntry(t *testing.T) {
	root := baselineRepo(t)
	jsonOut := false
	if _, err := runTestCommand(t, trailCommand(&root, &jsonOut), "create", "--title", "first"); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var trailID string
	if err := e.DB.QueryRow("SELECT id FROM trails").Scan(&trailID); err != nil {
		t.Fatal(err)
	}
	e.Close()
	if _, err := runTestCommand(t, trailCommand(&root, &jsonOut), "update", trailID, "--title", "second"); err != nil {
		t.Fatal(err)
	}
	e, err = engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := oplog.List(context.Background(), e.DB.DB, 1)
	e.Close()
	if err != nil {
		t.Fatal(err)
	}
	updateID := entries[0].ID
	out, err := runTestCommand(t, opCommand(&root, &jsonOut), "restore", updateID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Restored") {
		t.Fatalf("restore = %q", out)
	}
	e, err = engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var title string
	if err := e.DB.QueryRow("SELECT title FROM trails WHERE id=?", trailID).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "first" {
		t.Fatalf("title = %q", title)
	}
	if _, err := runTestCommand(t, opCommand(&root, &jsonOut), "restore", updateID); err == nil || !strings.Contains(err.Error(), "already undone") {
		t.Fatalf("second restore error = %v", err)
	}
}

func TestUndoSkipsIrreversibleEntries(t *testing.T) {
	root := competitiveRepo(t)
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oplog.Record(context.Background(), e.DB.DB, oplog.Input{Command: "init", Kind: "init", Summary: "initialized"}); err != nil {
		t.Fatal(err)
	}
	e.Close()
	jsonOut := false
	if _, err := runTestCommand(t, undoCommand(&root, &jsonOut)); !errors.Is(err, oplog.ErrNothingToUndo) {
		t.Fatalf("undo error = %v", err)
	}
}

func TestRewindUndoThroughOplog(t *testing.T) {
	root, db, bs := initTestRepoWithTrace(t)
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\n// v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h1, err := bs.PutBytes([]byte("package app\n// v1\n"))
	if err != nil {
		t.Fatal(err)
	}
	mh1, err := (manifest.Manifest{"app.go": {Hash: h1, Mode: 0600}}).Save(bs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO keyframes(id,seq,manifest_hash,tag,created_at) VALUES('k1',1,?,'turn',10)", mh1); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	jsonOut := false
	if _, err := runTestCommand(t, rewindCommand(&root, &jsonOut), "1"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "app.go"))
	if err != nil || string(got) != "package app\n// v1\n" {
		t.Fatalf("after rewind = %q, %v", got, err)
	}
	out, err := runTestCommand(t, opCommand(&root, &jsonOut), "log")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "rewind") || !strings.Contains(out, "[undoable]") {
		t.Fatalf("op log = %q", out)
	}
	if _, err := runTestCommand(t, undoCommand(&root, &jsonOut)); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(filepath.Join(root, "app.go"))
	if err != nil || string(got) != "package app\n// v2\n" {
		t.Fatalf("after undo = %q, %v", got, err)
	}
}

func TestTrailEvalUndo(t *testing.T) {
	root := baselineRepo(t)
	jsonOut := false
	if _, err := runTestCommand(t, trailCommand(&root, &jsonOut), "create", "--title", "evals"); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var trailID string
	if err := e.DB.QueryRow("SELECT id FROM trails").Scan(&trailID); err != nil {
		t.Fatal(err)
	}
	e.Close()
	if _, err := runTestCommand(t, trailCommand(&root, &jsonOut), "eval", trailID, "--name", "check", "--", "true"); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, root, "SELECT COUNT(*) FROM trail_evals"); n != 1 {
		t.Fatalf("evals = %d", n)
	}
	if _, err := runTestCommand(t, undoCommand(&root, &jsonOut)); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, root, "SELECT COUNT(*) FROM trail_evals"); n != 0 {
		t.Fatalf("evals after undo = %d", n)
	}
}

func TestSyncAutoToggleUndo(t *testing.T) {
	root := competitiveRepo(t)
	cfg := syncclient.Config{Endpoint: "https://example.com", Remote: "a/b", Mode: "personal"}
	if err := writeSyncConfig(loginPath(root), cfg); err != nil {
		t.Fatal(err)
	}
	jsonOut := false
	sync := syncCommand(&root, &jsonOut)
	if _, err := runTestCommand(t, sync, "enable-auto"); err != nil {
		t.Fatal(err)
	}
	read, err := readSyncConfig(root)
	if err != nil || !read.AutoSync {
		t.Fatalf("auto sync = %v, %v", read.AutoSync, err)
	}
	if _, err := runTestCommand(t, undoCommand(&root, &jsonOut)); err != nil {
		t.Fatal(err)
	}
	read, err = readSyncConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if read.AutoSync {
		t.Fatal("auto sync was not restored")
	}
}
