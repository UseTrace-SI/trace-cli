package platform

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as the helper process the tests start: with
// TRACE_PLATFORM_HELPER set it runs one helper instead of the tests.
func TestMain(m *testing.M) {
	if mode := os.Getenv("TRACE_PLATFORM_HELPER"); mode != "" {
		os.Exit(helper(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func helper(mode string, args []string) int {
	switch mode {
	case "exit":
		code, _ := strconv.Atoi(args[0])
		return code
	case "sleep":
		// Runs until it is killed.
		time.Sleep(10 * time.Minute)
		return 0
	case "lock":
		// Holds the lock on a file until standard input is closed.
		f, err := os.OpenFile(args[0], os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		if err := TryLockExclusive(f); err != nil {
			fmt.Println(err)
			return 1
		}
		fmt.Println("locked")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return 0
	case "tree":
		// Starts a child that outlives it, reports both PIDs and waits.
		child := helperCommand(context.Background(), "sleep")
		if err := child.Start(); err != nil {
			fmt.Println(err)
			return 1
		}
		fmt.Printf("%d %d\n", os.Getpid(), child.Process.Pid)
		time.Sleep(10 * time.Minute)
		return 0
	case "detached":
		// Reports its PID in a file and runs until it is killed.
		if err := os.WriteFile(args[0], []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			return 1
		}
		time.Sleep(10 * time.Minute)
		return 0
	}
	return 2
}

func helperCommand(ctx context.Context, mode string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Env = append(os.Environ(), "TRACE_PLATFORM_HELPER="+mode)
	return cmd
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for ProcessRunning(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func openLockFile(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestTryLockExclusiveExcludesAnotherOpenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	first, second := openLockFile(t, path), openLockFile(t, path)
	if err := TryLockExclusive(first); err != nil {
		t.Fatalf("locking a free file: %v", err)
	}
	err := TryLockExclusive(second)
	if err == nil {
		t.Fatal("a second open file took a held lock")
	}
	if !LockHeld(err) {
		t.Fatalf("LockHeld(%v) = false for a held lock", err)
	}
	if err := Unlock(first); err != nil {
		t.Fatalf("unlocking: %v", err)
	}
	if err := TryLockExclusive(second); err != nil {
		t.Fatalf("locking after unlock: %v", err)
	}
	// Closing the holder releases the lock too.
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if err := TryLockExclusive(first); err != nil {
		t.Fatalf("locking after the holder closed: %v", err)
	}
}

func TestLockHeldIsFalseForOtherErrors(t *testing.T) {
	for _, err := range []error{nil, os.ErrNotExist, errors.New("locking failed")} {
		if LockHeld(err) {
			t.Fatalf("LockHeld(%v) = true", err)
		}
	}
	f := openLockFile(t, filepath.Join(t.TempDir(), "lock"))
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := TryLockExclusive(f); err == nil || LockHeld(err) {
		t.Fatalf("locking a closed file: err = %v, LockHeld = %t", err, LockHeld(err))
	}
}

func TestLockExclusiveWaitsForUnlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	first, second := openLockFile(t, path), openLockFile(t, path)
	if err := LockExclusive(first); err != nil {
		t.Fatal(err)
	}
	acquired := make(chan error, 1)
	go func() { acquired <- LockExclusive(second) }()
	select {
	case err := <-acquired:
		t.Fatalf("LockExclusive returned while the lock was held: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := Unlock(first); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatalf("LockExclusive after unlock: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("LockExclusive did not return after unlock")
	}
}

// The spool is locked through one open file while a reporting command reads
// it through another, and a checkpoint copies lock files that are held.
func TestLockDoesNotBlockReadsAndWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spool.jsonl")
	holder := openLockFile(t, path)
	if _, err := holder.WriteString("first\n"); err != nil {
		t.Fatal(err)
	}
	if err := LockExclusive(holder); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "first\n" {
		t.Fatalf("reading a locked file = %q, %v", data, err)
	}
	other, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.WriteString("second\n"); err != nil {
		t.Fatalf("writing a locked file through another open file: %v", err)
	}
	if _, err := holder.WriteString("third\n"); err != nil {
		t.Fatalf("writing a locked file through its holder: %v", err)
	}
	if err := holder.Truncate(0); err != nil {
		t.Fatalf("truncating a locked file through its holder: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("locked file after truncation: %v, %v", info, err)
	}
}

func TestLockExcludesAnotherProcessUntilItExits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	child := helperCommand(context.Background(), "lock", path)
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("helper did not take the lock: %q, %v", line, err)
	}
	f := openLockFile(t, path)
	if err := TryLockExclusive(f); !LockHeld(err) {
		t.Fatalf("lock held by another process: TryLockExclusive = %v", err)
	}
	// The lock ends with the process that holds it.
	_ = stdin.Close()
	if err := child.Wait(); err != nil {
		t.Fatalf("helper: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := TryLockExclusive(f)
		if err == nil {
			break
		}
		if !LockHeld(err) || time.Now().After(deadline) {
			t.Fatalf("lock was not released when its holder exited: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOpenFileNoFollowOpensAndCreatesRegularFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	f, err := OpenFileNoFollow(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatalf("creating: %v", err)
	}
	if _, err := f.WriteString("one"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f, err = OpenFileNoFollow(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatalf("opening for append: %v", err)
	}
	if _, err := f.WriteString("two"); err != nil {
		t.Fatal(err)
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() != 6 {
		t.Fatalf("Stat of an appended file = %v, %v", info, err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f, err = OpenFileNoFollow(path, os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("opening for reading: %v", err)
	}
	defer f.Close()
	if data, err := io.ReadAll(f); err != nil || string(data) != "onetwo" {
		t.Fatalf("content = %q, %v", data, err)
	}
	if _, err := OpenFileNoFollow(filepath.Join(t.TempDir(), "missing"), os.O_RDONLY, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("opening a missing file = %v, want not exist", err)
	}
}

// symlink creates a symbolic link or skips the test: Windows only lets an
// account with the privilege, or in developer mode, create one.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symbolic link here: %v", err)
	}
}

func TestOpenFileNoFollowRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	symlink(t, target, link)
	for _, flag := range []int{os.O_RDONLY, os.O_RDWR, os.O_CREATE | os.O_RDWR, os.O_CREATE | os.O_WRONLY | os.O_APPEND, os.O_WRONLY | os.O_TRUNC} {
		f, err := OpenFileNoFollow(link, flag, 0600)
		if err == nil {
			f.Close()
			t.Fatalf("flag %#x: opened a file through a symbolic link", flag)
		}
		if !errors.Is(err, syscall.ELOOP) {
			t.Fatalf("flag %#x: error %v does not wrap ELOOP", flag, err)
		}
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "secret" {
		t.Fatalf("link target after refused opens = %q, %v", data, err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link after refused opens: %v, %v", info, err)
	}
}

func TestOpenFileNoFollowDoesNotCreateThroughDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	symlink(t, target, link)
	f, err := OpenFileNoFollow(link, os.O_CREATE|os.O_RDWR, 0600)
	if err == nil {
		f.Close()
		t.Fatal("created a file through a dangling symbolic link")
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the link target was created: %v", err)
	}
}

func TestOpenInRootNoFollow(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := OpenInRootNoFollow(root, "file", os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("opening a regular file: %v", err)
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(data) != "content" {
		t.Fatalf("content = %q, %v", data, err)
	}
	f, err = OpenInRootNoFollow(root, "created", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatalf("creating a file: %v", err)
	}
	f.Close()
	if info, err := root.Lstat("created"); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("created file: %v, %v", info, err)
	}

	symlink(t, "file", filepath.Join(dir, "link"))
	before, err := root.Lstat("link")
	if err != nil {
		t.Fatal(err)
	}
	f, err = OpenInRootNoFollow(root, "link", os.O_RDONLY, 0)
	if err != nil {
		return
	}
	// os.Root may resolve a link itself; callers detect that by comparing
	// the opened file with Lstat, which must then differ.
	defer f.Close()
	after, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Fatal("a symbolic link was opened as itself and not refused")
	}
}

func TestFreeDiskSpace(t *testing.T) {
	free, err := FreeDiskSpace(t.TempDir())
	if err != nil {
		t.Fatalf("FreeDiskSpace: %v", err)
	}
	if free == 0 {
		t.Fatal("FreeDiskSpace reported no free space in the temporary directory")
	}
	if _, err := FreeDiskSpace(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("FreeDiskSpace of a missing directory succeeded")
	}
}

func TestIsDirNotEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); !IsDirNotEmpty(err) {
		t.Fatalf("removing a directory with a file: IsDirNotEmpty(%v) = false", err)
	}
	if err := os.Remove(filepath.Join(dir, "missing")); IsDirNotEmpty(err) {
		t.Fatalf("removing a missing file: IsDirNotEmpty(%v) = true", err)
	}
	if IsDirNotEmpty(nil) || IsDirNotEmpty(fs.ErrNotExist) || IsCrossDevice(nil) || IsCrossDevice(fs.ErrNotExist) {
		t.Fatal("an unrelated error was classified")
	}
}

func TestProcessRunning(t *testing.T) {
	if !ProcessRunning(os.Getpid()) {
		t.Fatal("the test process is reported as not running")
	}
	for _, pid := range []int{0, -1} {
		if ProcessRunning(pid) {
			t.Fatalf("ProcessRunning(%d) = true", pid)
		}
	}
	child := helperCommand(context.Background(), "sleep")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	if !ProcessRunning(pid) {
		t.Fatal("a started process is reported as not running")
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	waitGone(t, pid)
}

func TestProcessGroupRunReturnsExitStatusAndOutput(t *testing.T) {
	cmd := helperCommand(context.Background(), "exit", "0")
	if err := NewProcessGroup(cmd).Run(); err != nil {
		t.Fatalf("Run of a successful command: %v", err)
	}
	cmd = helperCommand(context.Background(), "exit", "3")
	err := NewProcessGroup(cmd).Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("Run = %v, want exit status 3", err)
	}
	cmd = exec.Command(filepath.Join(t.TempDir(), "missing-program"))
	if err := NewProcessGroup(cmd).Run(); err == nil {
		t.Fatal("Run of a missing program succeeded")
	}
}

// startTree starts a helper that starts a child of its own, and returns the
// PIDs of both.
func startTree(t *testing.T, ctx context.Context) (*exec.Cmd, *ProcessGroup, int, int) {
	t.Helper()
	cmd := helperCommand(ctx, "tree")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	group := NewProcessGroup(cmd)
	cmd.Cancel = func() error {
		err := group.Kill()
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 5 * time.Second
	if err := group.Start(); err != nil {
		t.Fatal(err)
	}
	var parent, child int
	if _, err := fmt.Fscan(stdout, &parent, &child); err != nil {
		_ = group.Kill()
		t.Fatalf("reading the PIDs of the tree: %v", err)
	}
	t.Cleanup(func() {
		for _, pid := range []int{parent, child} {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
		}
	})
	if parent != cmd.Process.Pid || !ProcessRunning(parent) || !ProcessRunning(child) {
		t.Fatalf("tree %d -> %d is not running as started (%d)", parent, child, cmd.Process.Pid)
	}
	return cmd, group, parent, child
}

func TestProcessGroupKillStopsDescendants(t *testing.T) {
	cmd, group, parent, child := startTree(t, context.Background())
	if err := group.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("a killed command exited successfully")
	}
	waitGone(t, parent)
	waitGone(t, child)
	if err := group.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestProcessGroupCancelStopsDescendants(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd, group, parent, child := startTree(t, ctx)
	defer group.Close()
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("a canceled command exited successfully")
	}
	waitGone(t, parent)
	waitGone(t, child)
}

// A command whose context is already done is not started at all.
func TestProcessGroupRunWithDoneContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := helperCommand(ctx, "sleep")
	group := NewProcessGroup(cmd)
	cmd.Cancel = group.Kill
	if err := group.Run(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run with a done context = %v, want context.Canceled", err)
	}
	// Nothing was started, so there is nothing to kill or to release.
	if err := group.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestDetachedProcessStartsAndRuns(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pid")
	cmd := helperCommand(context.Background(), "detached", marker)
	Detach(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting a detached process: %v", err)
	}
	pid := cmd.Process.Pid
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	deadline := time.Now().Add(30 * time.Second)
	for {
		data, err := os.ReadFile(marker)
		if err == nil && string(data) == strconv.Itoa(pid) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the detached process did not report its PID: %q, %v", data, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ProcessRunning(pid) {
		t.Fatal("the detached process is not running")
	}
}

func TestShellCommand(t *testing.T) {
	out, err := ShellCommand(context.Background(), "echo trace-shell-works").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "trace-shell-works") {
		t.Fatalf("echo = %q, %v", out, err)
	}
	// The line reaches the shell as one command line: operators work.
	out, err = ShellCommand(context.Background(), "echo first&& echo second").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "first") || !strings.Contains(string(out), "second") {
		t.Fatalf("two commands = %q, %v", out, err)
	}
	err = ShellCommand(context.Background(), "exit 3").Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("exit 3 = %v", err)
	}
}

func TestShellCommandInProcessGroup(t *testing.T) {
	var out strings.Builder
	cmd := ShellCommand(context.Background(), "echo grouped")
	cmd.Stdout = &out
	if err := NewProcessGroup(cmd).Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "grouped") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestProgramHelpers(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(self)
	if err != nil {
		t.Fatal(err)
	}
	if !IsProgram(info) {
		t.Fatalf("the test binary %s is not recognized as a program", self)
	}
	data := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(data, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if info, err = os.Stat(data); err != nil || IsProgram(info) {
		t.Fatalf("a text file is recognized as a program: %v", err)
	}
	if !PrivateFile(info) {
		t.Fatal("a file created with mode 0600 is not private")
	}
	// A program file found by its command name is named by that name again.
	if got := ProgramName(ProgramFile("trace-agent-demo")); got != "trace-agent-demo" {
		t.Fatalf("ProgramName(ProgramFile(name)) = %q", got)
	}
	if got := ProgramFile(ProgramFile("trace-policy")); got != ProgramFile("trace-policy") {
		t.Fatalf("ProgramFile added a second extension: %q", got)
	}
}

// A path that starts with a drive letter must not put the drive where a URI
// has its authority: SQLite refuses "file://D:/...".
func TestFileURI(t *testing.T) {
	for _, tc := range []struct{ path, query, want string }{
		{"/home/u/repo/.trace/trace.db", "", "file:///home/u/repo/.trace/trace.db"},
		{"/home/u/repo/.trace/trace.db", "mode=ro", "file:///home/u/repo/.trace/trace.db?mode=ro"},
		{"D:/a/_temp/repo/.trace/trace.db", "_txlock=immediate", "file:///D:/a/_temp/repo/.trace/trace.db?_txlock=immediate"},
		{"c:/Users/A B/x#y?z.db", "", "file:///c:/Users/A%20B/x%23y%3Fz.db"},
		{"/tmp/a b/x#y?z%.db", "", "file:///tmp/a%20b/x%23y%3Fz%25.db"},
	} {
		if got := FileURI(tc.path, tc.query); got != tc.want {
			t.Errorf("FileURI(%q, %q) = %q, want %q", tc.path, tc.query, got, tc.want)
		}
	}
}

func TestReplaceFile(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "state")
	if err := os.WriteFile(to, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(from, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFile(from, to); err != nil {
		t.Fatalf("ReplaceFile over an existing file: %v", err)
	}
	if b, err := os.ReadFile(to); err != nil || string(b) != "new" {
		t.Fatalf("the replaced file holds %q, %v", b, err)
	}
	if _, err := os.Lstat(from); !os.IsNotExist(err) {
		t.Fatalf("the renamed file is still at its old path: %v", err)
	}
	if err := ReplaceFile(filepath.Join(dir, "missing"), to); !os.IsNotExist(err) {
		t.Fatalf("ReplaceFile of a missing file = %v, want a not-exist error", err)
	}
}
