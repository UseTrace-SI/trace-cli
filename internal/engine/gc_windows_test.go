package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Windows cannot remove a file another process has open. GC keeps such an
// unreferenced object for the next collection instead of failing.
func TestGCKeepsAnUnusedBlobAnotherProcessHasOpen(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	unused, err := e.Blobs.PutBytes([]byte("read by a concurrent restore\n"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".trace", "objects", string(unused)[:2], string(unused)[2:])
	held, err := os.Open(path) // no FILE_SHARE_DELETE, as any Go reader
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.GC(30, false)
	if err != nil {
		_ = held.Close()
		t.Fatalf("GC with an open blob: %v", err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if res.BusyBlobs != 1 {
		t.Fatalf("busy blobs = %d, want 1 (%+v)", res.BusyBlobs, res)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("open blob: %v", err)
	}
	if res, err = e.GC(30, false); err != nil || res.BusyBlobs != 0 {
		t.Fatalf("second GC = %+v, %v", res, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("blob kept after it was closed: %v", err)
	}
}
