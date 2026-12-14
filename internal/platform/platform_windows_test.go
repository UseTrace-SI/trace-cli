//go:build windows

package platform

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestErrorClassificationWindows(t *testing.T) {
	if !IsCrossDevice(&os.LinkError{Op: "rename", Old: "a", New: "b", Err: windows.ERROR_NOT_SAME_DEVICE}) {
		t.Fatal("ERROR_NOT_SAME_DEVICE is not a cross-device error")
	}
	if !IsDirNotEmpty(&os.PathError{Op: "remove", Path: "dir", Err: windows.ERROR_DIR_NOT_EMPTY}) {
		t.Fatal("ERROR_DIR_NOT_EMPTY is not a directory-not-empty error")
	}
	if !LockHeld(windows.ERROR_LOCK_VIOLATION) || LockHeld(windows.ERROR_ACCESS_DENIED) {
		t.Fatal("lock errors are misclassified")
	}
}

// A junction needs no privilege to create, unlike a symbolic link, and is a
// reparse point as well.
func TestOpenFileNoFollowRefusesJunction(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(dir, "junction")
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", junction, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create a junction here: %v: %s", err, out)
	}
	f, err := OpenFileNoFollow(junction, os.O_RDONLY, 0)
	if err == nil {
		f.Close()
		t.Fatal("opened a junction")
	}
	if !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("error %v does not wrap ELOOP", err)
	}
}

func TestProcessStartTime(t *testing.T) {
	own, ok := ProcessStartTime(os.Getpid())
	if !ok || own == 0 {
		t.Fatalf("ProcessStartTime of the test process = %d, %t", own, ok)
	}
	if again, ok := ProcessStartTime(os.Getpid()); !ok || again != own {
		t.Fatalf("ProcessStartTime changed from %d to %d", own, again)
	}
	for _, pid := range []int{0, -1} {
		if _, ok := ProcessStartTime(pid); ok {
			t.Fatalf("ProcessStartTime(%d) succeeded", pid)
		}
	}
	child := helperCommand(context.Background(), "sleep")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	}()
	if start, ok := ProcessStartTime(child.Process.Pid); !ok || start < own {
		t.Fatalf("ProcessStartTime of a child = %d, %t; the parent started at %d", start, ok, own)
	}
}

// The daemon is recognized by its command line, which may hold a
// repository path with spaces.
func TestProcessCommandLine(t *testing.T) {
	args := []string{"--repo", `C:\Users\Some One\my repo`, "daemon"}
	child := helperCommand(context.Background(), "sleep", args...)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	}()
	command, err := ProcessCommandLine(child.Process.Pid)
	if err != nil {
		t.Fatalf("ProcessCommandLine: %v", err)
	}
	got, err := SplitCommandLine(command)
	if err != nil {
		t.Fatalf("SplitCommandLine(%q): %v", command, err)
	}
	if len(got) != len(args)+1 || !slices.Equal(got[1:], args) {
		t.Fatalf("arguments of %q = %q, want the program followed by %q", command, got, args)
	}
	if _, err := ProcessCommandLine(0); err == nil {
		t.Fatal("ProcessCommandLine(0) succeeded")
	}
}

func TestJobKillOnCloseEndsItsProcesses(t *testing.T) {
	job, err := NewJob(true)
	if err != nil {
		t.Fatal(err)
	}
	cmd := helperCommand(context.Background(), "sleep")
	if err := job.Start(cmd); err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := cmd.Process.Pid
	if !ProcessRunning(pid) {
		t.Fatal("the process started in the job is not running")
	}
	if err := job.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Windows does not document the exit status of a process that ends
	// with its job, so only its end is checked.
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the process survived the close of its kill-on-close job")
	}
	waitGone(t, pid)
	if err := job.Terminate(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("Terminate of a closed job = %v, want os.ErrProcessDone", err)
	}
	if err := job.Start(helperCommand(context.Background(), "sleep")); err == nil {
		t.Fatal("started a process in a closed job")
	}
}

func TestJobTerminateReportsAnEmptyJob(t *testing.T) {
	job, err := NewJob(false)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	if err := job.Terminate(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("Terminate of an empty job = %v, want os.ErrProcessDone", err)
	}
	cmd := helperCommand(context.Background(), "exit", "0")
	if err := job.Start(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("a command started suspended in a job did not run: %v", err)
	}
}

// Closing a job that is not kill-on-close leaves its processes running: a
// command may start a program meant to outlive it.
func TestProcessGroupCloseLeavesProcessesRunning(t *testing.T) {
	cmd := helperCommand(context.Background(), "sleep")
	group := NewProcessGroup(cmd)
	if err := group.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	if err := group.Close(); err != nil {
		t.Fatal(err)
	}
	if !ProcessRunning(pid) {
		t.Fatal("closing the group ended its process")
	}
	if err := group.Kill(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("Kill of a closed group = %v, want os.ErrProcessDone", err)
	}
}

func TestProcessAttributesWindows(t *testing.T) {
	cmd := ShellCommand(context.Background(), `echo "a b"`)
	line := cmd.SysProcAttr.CmdLine
	NewProcessGroup(cmd)
	if cmd.SysProcAttr.CmdLine != line || cmd.SysProcAttr.CreationFlags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatalf("process group attributes = %+v, want the shell command line kept and a new group", cmd.SysProcAttr)
	}
	cmd = helperCommand(context.Background(), "sleep")
	Detach(cmd)
	if flags := cmd.SysProcAttr.CreationFlags; flags&windows.CREATE_NO_WINDOW == 0 || flags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatalf("detached creation flags = %#x", flags)
	}
}

func TestProgramHelpersWindows(t *testing.T) {
	for file, want := range map[string]string{"trace-demo.exe": "trace-demo", "trace-demo.EXE": "trace-demo", "trace-demo.com": "trace-demo", "trace-demo.bat": "trace-demo.bat", "trace-demo": "trace-demo"} {
		if got := ProgramName(file); got != want {
			t.Errorf("ProgramName(%q) = %q, want %q", file, got, want)
		}
	}
	if got := ProgramFile("trace-policy"); got != "trace-policy.exe" {
		t.Fatalf("ProgramFile = %q", got)
	}
	script := filepath.Join(t.TempDir(), "trace-demo.bat")
	if err := os.WriteFile(script, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(script); err != nil || IsProgram(info) {
		t.Fatalf("a batch file is recognized as a program: %v", err)
	}
}

func TestFileURIWindows(t *testing.T) {
	if got, want := FileURI(`C:\Users\A B\repo\.trace\trace.db`, "mode=ro"), "file:///C:/Users/A%20B/repo/.trace/trace.db?mode=ro"; got != want {
		t.Fatalf("FileURI = %q, want %q", got, want)
	}
}

// A state file is replaced while hooks and the daemon read it. Windows
// refuses the rename for as long as a reader has the file open.
func TestReplaceFileWaitsForAReader(t *testing.T) {
	dir := t.TempDir()
	to := filepath.Join(dir, "state")
	if err := os.WriteFile(to, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		time.Sleep(100 * time.Millisecond)
		reader.Close()
		close(closed)
	}()
	from := filepath.Join(dir, "new")
	if err := os.WriteFile(from, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFile(from, to); err != nil {
		t.Fatalf("ReplaceFile while a reader held the file: %v", err)
	}
	<-closed
	if b, err := os.ReadFile(to); err != nil || string(b) != "new" {
		t.Fatalf("the replaced file holds %q, %v", b, err)
	}
}

// A refusal that does not end is returned, after the bounded wait.
func TestReplaceFileGivesUp(t *testing.T) {
	dir := t.TempDir()
	to := filepath.Join(dir, "state")
	if err := os.WriteFile(to, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	from := filepath.Join(dir, "new")
	if err := os.WriteFile(from, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	begun := time.Now()
	if err := ReplaceFile(from, to); !replaceBlocked(err) {
		t.Fatalf("ReplaceFile over a file held open = %v, want a sharing refusal", err)
	}
	if waited := time.Since(begun); waited < replaceRetryFor || waited > 10*replaceRetryFor {
		t.Fatalf("ReplaceFile gave up after %v, want about %v", waited, replaceRetryFor)
	}
}

func TestIsSharingViolationWhileAFileIsHeldUnshared(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	// Share mode 0: no other open is allowed until the handle closes.
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = os.Open(path)
	windows.CloseHandle(h)
	if err == nil || !IsSharingViolation(err) {
		t.Fatalf("open of an unshared file: %v; want a sharing violation", err)
	}
	if IsSharingViolation(os.ErrNotExist) {
		t.Fatal("ErrNotExist is not a sharing violation")
	}
}
