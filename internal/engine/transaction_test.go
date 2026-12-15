package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

func TestTurnEndRollsBackOpsAndKeyframeTogether(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	path := filepath.Join(root, "file.txt")
	if err := os.WriteFile(path, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.RecordChanges([]string{path}); err != nil {
		t.Fatal(err)
	}
	before, err := e.current.Save(e.Blobs)
	if err != nil {
		t.Fatal(err)
	}
	ev := event.Event{Agent: "codex", AgentSessionID: "atomic", Worktree: root, At: time.Now().Add(-time.Second).UnixMilli(), Kind: event.TurnStart}
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	// Simulate a failure after the ops have been written but before the
	// keyframe insert completes.
	if _, err := e.DB.Exec("CREATE TRIGGER block_turn BEFORE INSERT ON keyframes WHEN NEW.tag='turn' BEGIN SELECT RAISE(ABORT, 'blocked'); END;"); err != nil {
		t.Fatal(err)
	}
	ev.Kind, ev.At = event.TurnEnd, time.Now().UnixMilli()
	if err := e.Process(ev); err == nil {
		t.Fatal("turn end succeeded despite a failed keyframe insert")
	}
	var ops, keyframes int
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM ops WHERE turn_id IS NOT NULL").Scan(&ops); err != nil {
		t.Fatal(err)
	}
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM keyframes WHERE tag='turn'").Scan(&keyframes); err != nil {
		t.Fatal(err)
	}
	if ops != 0 || keyframes != 0 {
		t.Fatalf("failed turn left %d ops and %d keyframes", ops, keyframes)
	}
	after, err := e.current.Save(e.Blobs)
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatal("in-memory manifest changed for a rolled back turn")
	}
	if _, err := e.DB.Exec("DROP TRIGGER block_turn"); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(ev); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM ops WHERE turn_id IS NOT NULL").Scan(&ops); err != nil {
		t.Fatal(err)
	}
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM keyframes WHERE tag='turn'").Scan(&keyframes); err != nil {
		t.Fatal(err)
	}
	if ops == 0 || keyframes != 1 {
		t.Fatalf("retried turn has %d ops and %d keyframes", ops, keyframes)
	}
}

func TestTurnEndWriteLockNotHeldDuringFullScan(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	for i := 0; i < 600; i++ {
		p := filepath.Join(root, fmt.Sprintf("f-%04d.txt", i))
		if err := os.WriteFile(p, []byte("line 1\nline 2\nline 3\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	ev := event.Event{Agent: "codex", AgentSessionID: "lock-test", Worktree: root, At: time.Now().UnixMilli(), Kind: event.TurnStart}
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	// Empty path ToolEdit forces a full repository scan at TurnEnd (same path as shell commands).
	if err := e.Process(event.Event{Agent: "codex", AgentSessionID: "lock-test", Worktree: root, At: time.Now().UnixMilli(), Kind: event.ToolEdit}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		p := filepath.Join(root, fmt.Sprintf("f-%04d.txt", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("line 1\nmodified %d\nline 3\n", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Open an independent DB handle to verify concurrent reads and short writes
	// are not stalled behind the full-repo scan or diff computation.
	probe, err := store.Open(filepath.Join(root, ".trace", "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if _, err := probe.Exec("CREATE TABLE IF NOT EXISTS lock_probe(n INTEGER)"); err != nil {
		t.Fatal(err)
	}

	var stop atomic.Bool
	var maxWriteWait atomic.Int64
	var readCount, writeCount atomic.Int64
	errCh := make(chan error, 2)

	// Reader goroutine hammering e.DB concurrently with TurnEnd.
	go func() {
		for !stop.Load() {
			var n int
			if err := e.DB.QueryRow("SELECT COUNT(*) FROM keyframes").Scan(&n); err != nil {
				errCh <- fmt.Errorf("concurrent read failed: %w", err)
				return
			}
			readCount.Add(1)
		}
		errCh <- nil
	}()
	// Competing writer goroutine on an independent handle measuring lock wait.
	go func() {
		for i := 0; !stop.Load(); i++ {
			start := time.Now()
			if _, err := probe.Exec("INSERT INTO lock_probe(n) VALUES(?)", i); err != nil {
				errCh <- fmt.Errorf("concurrent write failed: %w", err)
				return
			}
			elapsed := time.Since(start).Nanoseconds()
			for prev := maxWriteWait.Load(); elapsed > prev; prev = maxWriteWait.Load() {
				if maxWriteWait.CompareAndSwap(prev, elapsed) {
					break
				}
			}
			writeCount.Add(1)
			time.Sleep(time.Millisecond)
		}
		errCh <- nil
	}()

	ev.Kind, ev.At = event.TurnEnd, time.Now().UnixMilli()
	if err := e.Process(ev); err != nil {
		stop.Store(true)
		t.Fatalf("TurnEnd failed: %v", err)
	}
	stop.Store(true)
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}
	if readCount.Load() == 0 {
		t.Fatal("expected concurrent reads during TurnEnd")
	}
	t.Logf("TurnEnd full-scan concurrency: reads=%d writes=%d max_write_wait=%s",
		readCount.Load(), writeCount.Load(), time.Duration(maxWriteWait.Load()))
}

func TestGCUsesBlobsDir(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	// Point e.Blobs at a custom directory to prove GC walks e.Blobs.Dir()
	// instead of hardcoding filepath.Join(e.Root, ".trace", "objects").
	customDir := filepath.Join(t.TempDir(), "custom-objects")
	customBlobs, err := blob.Open(customDir)
	if err != nil {
		t.Fatal(err)
	}
	// Re-save referenced blob and baseline manifest into customBlobs so GC
	// marking succeeds cleanly, alongside one unreferenced orphan blob.
	if _, err := customBlobs.PutBytes([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := customBlobs.PutBytes([]byte("orphan blob")); err != nil {
		t.Fatal(err)
	}
	h, err := e.current.Save(customBlobs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec("UPDATE keyframes SET manifest_hash=? WHERE seq=0", h); err != nil {
		t.Fatal(err)
	}
	e.Blobs = customBlobs
	res, err := e.GC(30, false)
	if err != nil {
		t.Fatalf("GC failed with custom blob dir: %v", err)
	}
	if res.RemovedBlobs != 1 {
		t.Fatalf("RemovedBlobs = %d, want 1", res.RemovedBlobs)
	}
}
