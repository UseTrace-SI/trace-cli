package daemon

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

const (
	daemonLockName  = "daemon.lock"
	daemonPIDName   = "daemon.pid"
	daemonStartTime = "daemon.start"
)

func socketReady(dir string) bool {
	conn, err := dialDaemon(dir, 5*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func openDaemonLock(dir string) (*os.File, error) {
	if err := ensureStateDir(dir); err != nil {
		return nil, fmt.Errorf("creating trace directory: %w", err)
	}
	f, err := openStateFile(filepath.Join(dir, daemonLockName), os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, fmt.Errorf("opening daemon lock: %w", err)
	}
	return f, nil
}

// TryAcquireDaemonLock takes the single lock shared by daemon startup and the
// daemon process itself. A false result means another process already holds it
// (a daemon is running or starting), never that startup failed.
func TryAcquireDaemonLock(dir string) (*os.File, bool, error) {
	f, err := openDaemonLock(dir)
	if err != nil {
		return nil, false, err
	}
	err = platform.TryLockExclusive(f)
	if err == nil {
		return f, true, nil
	}
	f.Close()
	if platform.LockHeld(err) {
		return nil, false, nil
	}
	return nil, false, fmt.Errorf("locking daemon: %w", err)
}

func ReleaseDaemonLock(f *os.File) {
	if f == nil {
		return
	}
	_ = platform.Unlock(f)
	_ = f.Close()
}

// daemonLockHeld reports whether some live process holds the daemon lock.
// Trying the nonblocking lock avoids trusting a PID that may have been reused.
func daemonLockHeld(dir string) bool {
	f, err := openDaemonLock(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	err = platform.TryLockExclusive(f)
	if err == nil {
		_ = platform.Unlock(f)
		return false
	}
	return platform.LockHeld(err)
}

func startProcess(root string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locating trace executable: %w", err)
	}
	cmd := exec.Command(exe, "--repo", root, "daemon")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	detachDaemon(cmd, root)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting daemon: %w", err)
	}
	if err := cmd.Process.Release(); err != nil {
		return fmt.Errorf("releasing daemon: %w", err)
	}
	return nil
}

// WriteDaemonIdentity records the PID and, where available, the process start
// time so a stale pid file cannot be mistaken for a live daemon after PID reuse.
func WriteDaemonIdentity(dir string) error { return WriteDaemonIdentityFor(dir, os.Getpid()) }

// WriteDaemonIdentityFor records pid (and, where available, its process
// start time) as the daemon identity for dir. Tests use it to publish a
// sacrificial helper process instead of the test process itself.
func WriteDaemonIdentityFor(dir string, pid int) error {
	if err := checkStateDir(dir); err != nil {
		return err
	}
	ready := filepath.Join(dir, "spool.ready")
	if info, err := os.Lstat(ready); err == nil && info.Mode().IsRegular() {
		if err := os.Remove(ready); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("clearing stale spool marker: %w", err)
		}
	} else if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("checking stale spool marker: %w", err)
	}
	if err := WriteStateFile(filepath.Join(dir, daemonPIDName), []byte(strconv.Itoa(pid))); err != nil {
		return fmt.Errorf("writing pid file: %w", err)
	}
	if start, ok := processStartTime(pid); ok {
		if err := WriteStateFile(filepath.Join(dir, daemonStartTime), []byte(strconv.FormatUint(start, 10))); err != nil {
			return fmt.Errorf("writing daemon start time: %w", err)
		}
	}
	return nil
}

func RemoveDaemonIdentity(dir string) {
	_ = os.Remove(filepath.Join(dir, daemonPIDName))
	_ = os.Remove(filepath.Join(dir, daemonStartTime))
}

func readDaemonStartTime(dir string) uint64 {
	b, err := readStateFile(filepath.Join(dir, daemonStartTime))
	if err != nil {
		return 0
	}
	start, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0
	}
	return start
}

// PersonalSyncReady identifies support in the running daemon, rather than
// assuming a newly installed CLI has replaced an older resident process.
func PersonalSyncReady(dir string) bool {
	capability, err := readStateFile(filepath.Join(dir, "personal-sync.ready"))
	if err != nil || len(capability) == 0 {
		return false
	}
	pid, err := readStateFile(filepath.Join(dir, daemonPIDName))
	return err == nil && string(pid) == string(capability)
}

// EnsureRunning starts the daemon and waits until it is accepting events. The
// decision to start is made while holding the daemon lock, so two callers
// cannot both spawn a process.
func EnsureRunning(root string) error {
	dir := filepath.Join(root, ".trace")
	if SpoolReady(dir) || socketReady(dir) {
		return nil
	}
	// Report a refused state directory here rather than as a start timeout.
	if err := CheckTraceDir(root); err != nil {
		return err
	}
	if err := startIfNeeded(root, startProcess); err != nil {
		return err
	}
	for i := 0; i < daemonStartPolls; i++ {
		if SpoolReady(dir) || socketReady(dir) {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("daemon did not start")
}

// StartAsync launches the daemon without waiting for it to become ready. Hooks
// use it on SessionStart so an idle-exited or crashed daemon recovers without
// blocking the agent. If another starter holds the lock, it does nothing.
func StartAsync(root string) {
	_ = startIfNeeded(root, startProcess)
}

// The resident daemon holds its lock for its lifetime. On that common
// path a hook can return without opening an empty socket connection.
// When we own the lock, check older daemons that may not hold it. Never
// count our own lock as evidence that a stale spool marker is live.
func startIfNeeded(root string, start func(string) error) error {
	dir := filepath.Join(root, ".trace")
	lock, acquired, err := TryAcquireDaemonLock(dir)
	if err != nil || !acquired {
		return err
	}
	defer ReleaseDaemonLock(lock)
	if SpoolReady(dir) || socketReady(dir) {
		return nil
	}
	return start(root)
}

// IsRunning reports whether a daemon is currently accepting events for dir.
func IsRunning(dir string) bool {
	if checkStateDir(dir) != nil {
		return false
	}
	if SpoolReady(dir) || socketReady(dir) {
		return true
	}
	// Current daemons ingest the durable spool even when a busy socket
	// misses the short probe. Require the matching marker, a live process
	// and the lifetime lock. A marker left over after a crash isn't enough.
	return markerMatches(dir, "durable.ready") && liveDaemonIdentity(dir) && daemonLockHeld(dir)
}

func SpoolReady(dir string) bool {
	// A starter can hold the same lock as a serving daemon. Check that
	// the marker still exists after checking the identity, so a concurrent
	// restart cannot pair an old marker with a new PID.
	path := filepath.Join(dir, "spool.ready")
	if _, err := os.Lstat(path); err != nil || !liveDaemonIdentity(dir) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func liveDaemonIdentity(dir string) bool {
	b, err := readStateFile(filepath.Join(dir, daemonPIDName))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return false
	}
	if expected := readDaemonStartTime(dir); expected > 0 {
		actual, ok := processStartTime(pid)
		return ok && actual == expected
	}
	// Fallback for daemons started before start-time markers existed.
	return ProcessRunning(pid)
}

// ProcessRunning reports whether pid still exists.
func ProcessRunning(pid int) bool { return platform.ProcessRunning(pid) }

// DaemonIdentity is the result of checking whether a PID belongs to this
// repository's Trace daemon.
type DaemonIdentity int

const (
	// DaemonAbsent: the process is gone, or it is provably another process.
	DaemonAbsent DaemonIdentity = iota
	// DaemonConfirmed: the process is this repository's daemon.
	DaemonConfirmed
	// DaemonUnknown: the process exists but could not be identified, for
	// example because ps is not installed. Callers must neither signal it nor
	// treat the pid file as stale.
	DaemonUnknown
)

// readCommandLine is replaced in tests.
var readCommandLine = processCommandLine

// CheckTraceDaemon guards against signalling a recycled PID from a stale
// daemon.pid file. A recorded process start time identifies the exact process
// instance; the command-line check remains as a fallback for older daemons.
func CheckTraceDaemon(pid int, root string) DaemonIdentity {
	if !ProcessRunning(pid) || processZombie(pid) {
		return DaemonAbsent
	}
	if expected := readDaemonStartTime(filepath.Join(root, ".trace")); expected > 0 {
		actual, ok := processStartTime(pid)
		if !ok {
			return DaemonUnknown
		}
		if actual != expected {
			return DaemonAbsent
		}
		// A matching start time identifies the exact process instance;
		// no command-line check is needed (or possible for a process
		// whose argv does not look like a daemon invocation).
		return DaemonConfirmed
	}
	command, err := readCommandLine(pid)
	if err != nil {
		if !ProcessRunning(pid) {
			return DaemonAbsent
		}
		return DaemonUnknown
	}
	if daemonCommandLine(command, root) {
		return DaemonConfirmed
	}
	return DaemonAbsent
}

// ProcessIsTraceDaemon reports whether pid is confirmed to be this
// repository's daemon. An unidentifiable process is not confirmed.
func ProcessIsTraceDaemon(pid int, root string) bool {
	return CheckTraceDaemon(pid, root) == DaemonConfirmed
}

// psCommandLine asks ps for a process' command line. It fails when ps is not
// installed, which is common in slim containers.
func psCommandLine(pid int) (string, error) {
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return "", fmt.Errorf("running ps: %w", err)
	}
	command := strings.TrimSpace(string(out))
	if command == "" {
		return "", errors.New("ps returned no command line")
	}
	return command, nil
}
