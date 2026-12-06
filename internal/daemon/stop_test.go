package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStopRequestNamesOneDaemon(t *testing.T) {
	dir := t.TempDir()
	if stopRequested(dir, 42) {
		t.Fatal("a stop was requested before any marker was written")
	}
	if err := writeStopRequest(dir, 42); err != nil {
		t.Fatalf("writeStopRequest: %v", err)
	}
	if !stopRequested(dir, 42) {
		t.Fatal("the stop request was not seen by the daemon it names")
	}
	if stopRequested(dir, 43) {
		t.Fatal("a stop request for another daemon was accepted")
	}
	for _, content := range []string{"", "not a pid", "42 43", "-"} {
		if err := os.WriteFile(filepath.Join(dir, daemonStopName), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if stopRequested(dir, 42) {
			t.Fatalf("marker %q was accepted as a stop request", content)
		}
	}
}

func TestWatchStopMarkerStopsOnRequest(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	watchStopMarker(ctx, dir, 42, time.Now(), 5*time.Millisecond, func() { close(stopped) })
	// A request for another daemon is ignored and left in place.
	if err := writeStopRequest(dir, 43); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
		t.Fatal("the daemon stopped on a request for another daemon")
	case <-time.After(50 * time.Millisecond):
	}
	if err := writeStopRequest(dir, 42); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the daemon did not stop on request")
	}
	if _, err := os.Lstat(filepath.Join(dir, daemonStopName)); !os.IsNotExist(err) {
		t.Fatalf("the stop marker was left behind: %v", err)
	}
}

// A marker left by an earlier daemon that had this PID must not stop the
// daemon that starts now.
func TestWatchStopMarkerRemovesStaleRequest(t *testing.T) {
	dir := t.TempDir()
	if err := writeStopRequest(dir, 42); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	written := started.Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, daemonStopName), written, written); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	watchStopMarker(ctx, dir, 42, started, 5*time.Millisecond, func() { close(stopped) })
	if _, err := os.Lstat(filepath.Join(dir, daemonStopName)); !os.IsNotExist(err) {
		t.Fatalf("the stale stop marker was not removed: %v", err)
	}
	select {
	case <-stopped:
		t.Fatal("the daemon stopped on a stale request")
	case <-time.After(50 * time.Millisecond):
	}
}

// A request made after the daemon started, but before it began to watch,
// must not be lost.
func TestWatchStopMarkerHonoursRequestMadeBeforeWatching(t *testing.T) {
	dir := t.TempDir()
	started := time.Now()
	if err := writeStopRequest(dir, 42); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	watchStopMarker(ctx, dir, 42, started, 5*time.Millisecond, func() { close(stopped) })
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the daemon ignored a stop request made before it began to watch")
	}
	if _, err := os.Lstat(filepath.Join(dir, daemonStopName)); !os.IsNotExist(err) {
		t.Fatalf("the stop marker was left behind: %v", err)
	}
}

// A marker for another daemon is neither honoured nor removed when the
// watch begins, however old it is.
func TestWatchStopMarkerLeavesRequestForAnotherDaemon(t *testing.T) {
	dir := t.TempDir()
	if err := writeStopRequest(dir, 43); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	written := started.Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, daemonStopName), written, written); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	watchStopMarker(ctx, dir, 42, started, 5*time.Millisecond, func() { close(stopped) })
	select {
	case <-stopped:
		t.Fatal("the daemon stopped on a request for another daemon")
	case <-time.After(50 * time.Millisecond):
	}
	if !stopRequested(dir, 43) {
		t.Fatal("the request for another daemon was removed")
	}
}

func TestWatchStopMarkerEndsWithContext(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	watchStopMarker(ctx, dir, 42, time.Now(), 5*time.Millisecond, func() { close(stopped) })
	cancel()
	time.Sleep(30 * time.Millisecond)
	if err := writeStopRequest(dir, 42); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
		t.Fatal("the watcher kept running after its context was done")
	case <-time.After(50 * time.Millisecond):
	}
}
