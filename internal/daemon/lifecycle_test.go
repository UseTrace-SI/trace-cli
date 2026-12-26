package daemon

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDaemonLockSerializesStartup(t *testing.T) {
	dir := t.TempDir()
	lock, acquired, err := TryAcquireDaemonLock(dir)
	if err != nil || !acquired {
		t.Fatalf("first lock: acquired=%t err=%v", acquired, err)
	}
	if _, again, err := TryAcquireDaemonLock(dir); err != nil || again {
		t.Fatalf("second lock should be contended: acquired=%t err=%v", again, err)
	}
	if !daemonLockHeld(dir) {
		t.Fatal("held lock was not detected")
	}
	ReleaseDaemonLock(lock)
	if daemonLockHeld(dir) {
		t.Fatal("released lock still appears held")
	}
	lock, acquired, err = TryAcquireDaemonLock(dir)
	if err != nil || !acquired {
		t.Fatalf("lock after release: acquired=%t err=%v", acquired, err)
	}
	ReleaseDaemonLock(lock)
}

func TestDaemonIdentityAndStartTime(t *testing.T) {
	dir := t.TempDir()
	if err := WriteDaemonIdentity(dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, daemonPIDName))
	if err != nil || string(b) != strconv.Itoa(os.Getpid()) {
		t.Fatalf("pid identity = %q, %v", b, err)
	}
	// The marker must be present and match the platform's process identity
	// whenever a start-time source is available (Linux /proc, macOS ps).
	start, available := processStartTime(os.Getpid())
	marker := filepath.Join(dir, daemonStartTime)
	if available {
		recorded, err := os.ReadFile(marker)
		if err != nil {
			t.Fatalf("start time was not recorded: %v", err)
		}
		got, err := strconv.ParseUint(strings.TrimSpace(string(recorded)), 10, 64)
		if err != nil || got != start {
			t.Fatalf("recorded start time = %q, want %d: %v", recorded, start, err)
		}
	} else if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("start time was recorded without a source: %v", err)
	}
	RemoveDaemonIdentity(dir)
	for _, name := range []string{daemonPIDName, daemonStartTime} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s was not removed: %v", name, err)
		}
	}
}

func TestIsRunningRecognizesDurableDeliveryWhenSocketIsUnreachable(t *testing.T) {
	dir := t.TempDir()
	if err := WriteDaemonIdentity(dir); err != nil {
		t.Fatal(err)
	}
	cleanup := markBatchReady(dir)
	defer cleanup()
	if IsRunning(dir) {
		t.Fatal("a durable marker and an unlocked daemon are insufficient")
	}
	lock, acquired, err := TryAcquireDaemonLock(dir)
	if err != nil || !acquired {
		t.Fatalf("taking daemon lock: acquired=%t err=%v", acquired, err)
	}
	defer ReleaseDaemonLock(lock)
	if !IsRunning(dir) {
		t.Fatal("durable recorder with a live identity and lock reported down")
	}
	if err := WriteStateFile(filepath.Join(dir, "durable.ready"), []byte("0")); err != nil {
		t.Fatal(err)
	}
	if IsRunning(dir) {
		t.Fatal("accepted a different recorder's readiness marker")
	}
}

func TestSpoolReadyRejectsRecycledPID(t *testing.T) {
	if _, ok := processStartTime(os.Getpid()); !ok {
		t.Skip("process start time is unavailable on this platform")
	}
	dir := t.TempDir()
	for name, data := range map[string]string{
		"spool.ready":   "1\n",
		daemonPIDName:   strconv.Itoa(os.Getpid()),
		daemonStartTime: "1", // deliberately wrong: simulates a reused PID
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if SpoolReady(dir) {
		t.Fatal("a mismatched process start time was accepted")
	}
	start, _ := processStartTime(os.Getpid())
	if err := os.WriteFile(filepath.Join(dir, daemonStartTime), []byte(strconv.FormatUint(start, 10)), 0600); err != nil {
		t.Fatal(err)
	}
	if !SpoolReady(dir) {
		t.Fatal("a live daemon identity was rejected")
	}
}

func TestProcessIsTraceDaemonChecksStartTime(t *testing.T) {
	if _, ok := processStartTime(os.Getpid()); !ok {
		t.Skip("process start time is unavailable on this platform")
	}
	root := t.TempDir()
	traceDir := filepath.Join(root, ".trace")
	if err := os.MkdirAll(traceDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(traceDir, daemonStartTime), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	if ProcessIsTraceDaemon(os.Getpid(), root) {
		t.Fatal("a stale process start time was accepted")
	}
}

func TestSpoolReadyWaitsForNewRecorder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "spool.ready")
	if err := WriteStateFile(path, []byte("1\n")); err != nil {
		t.Fatal(err)
	}
	lock, acquired, err := TryAcquireDaemonLock(dir)
	if err != nil || !acquired {
		t.Fatalf("taking lock: acquired=%t err=%v", acquired, err)
	}
	defer ReleaseDaemonLock(lock)
	if SpoolReady(dir) || IsRunning(dir) {
		t.Error("startup lock and stale marker were accepted before a PID was published")
	}
	if err := WriteDaemonIdentity(dir); err != nil {
		t.Fatal(err)
	}
	if SpoolReady(dir) || IsRunning(dir) {
		t.Error("new recorder inherited the old spool marker")
	}
	if err := WriteStateFile(path, []byte("1\n")); err != nil {
		t.Fatal(err)
	}
	if !SpoolReady(dir) || !IsRunning(dir) {
		t.Fatal("new recorder published readiness but still appears down")
	}
}

func TestStartupDoesNotMistakeItsOwnLockForASpoolDaemon(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".trace")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "spool.ready"), []byte("1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	starts := 0
	start := func(path string) error {
		starts++
		if path != root || !daemonLockHeld(dir) {
			t.Fatal("daemon must be started under the repository lock")
		}
		return os.ErrPermission
	}
	// The recorder crashed before it could remove the marker. A failed
	// start must surface its error and leave another hook free to retry.
	if err := startIfNeeded(root, start); err != os.ErrPermission || starts != 1 || daemonLockHeld(dir) {
		t.Fatalf("stale marker: starts=%d err=%v", starts, err)
	}
	// A live identity still protects older spool-only daemons without a lock.
	if err := WriteDaemonIdentity(dir); err != nil {
		t.Fatal(err)
	}
	if err := WriteStateFile(filepath.Join(dir, "spool.ready"), []byte("1\n")); err != nil {
		t.Fatal(err)
	}
	if err := startIfNeeded(root, start); err != nil || starts != 1 {
		t.Fatalf("live identity: starts=%d err=%v", starts, err)
	}
	RemoveDaemonIdentity(dir)
	lock, acquired, err := TryAcquireDaemonLock(dir)
	if err != nil || !acquired {
		t.Fatalf("taking lock: acquired=%t err=%v", acquired, err)
	}
	defer ReleaseDaemonLock(lock)
	if err := startIfNeeded(root, start); err != nil || starts != 1 {
		t.Fatalf("concurrent startup: starts=%d err=%v", starts, err)
	}
}
