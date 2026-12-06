//go:build unix

package platform

import (
	"os"
	"syscall"
	"testing"
)

func TestErrorClassificationUnix(t *testing.T) {
	if !IsCrossDevice(&os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.EXDEV}) {
		t.Fatal("EXDEV is not a cross-device error")
	}
	for _, errno := range []syscall.Errno{syscall.ENOTEMPTY, syscall.EEXIST} {
		if !IsDirNotEmpty(&os.PathError{Op: "remove", Path: "dir", Err: errno}) {
			t.Fatalf("%v is not a directory-not-empty error", errno)
		}
	}
	if !LockHeld(syscall.EWOULDBLOCK) || !LockHeld(syscall.EAGAIN) || LockHeld(syscall.EINTR) {
		t.Fatal("lock errors are misclassified")
	}
}

// NewProcessGroup and Detach set exactly the attributes Trace has always
// used on Unix.
func TestProcessAttributesUnix(t *testing.T) {
	cmd := helperCommand(t.Context(), "sleep")
	NewProcessGroup(cmd)
	if attr := cmd.SysProcAttr; attr == nil || !attr.Setpgid || attr.Setsid {
		t.Fatalf("process group attributes = %+v, want Setpgid only", attr)
	}
	cmd = helperCommand(t.Context(), "sleep")
	Detach(cmd)
	if attr := cmd.SysProcAttr; attr == nil || !attr.Setsid || attr.Setpgid {
		t.Fatalf("detached attributes = %+v, want Setsid only", attr)
	}
	if got := ShellCommand(t.Context(), "true").Args; len(got) != 3 || got[0] != "sh" || got[1] != "-c" || got[2] != "true" {
		t.Fatalf("shell command = %q, want sh -c true", got)
	}
}

func TestProgramHelpersUnix(t *testing.T) {
	path := t.TempDir() + "/file"
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if IsProgram(info) || PrivateFile(info) {
		t.Fatalf("mode %v: IsProgram = %t, PrivateFile = %t", info.Mode(), IsProgram(info), PrivateFile(info))
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if info, err = os.Stat(path); err != nil || !IsProgram(info) || !PrivateFile(info) {
		t.Fatalf("mode 0700 is not a private program: %v", err)
	}
	if ProgramName("trace-demo.exe") != "trace-demo.exe" || ProgramFile("trace-demo") != "trace-demo" {
		t.Fatal("program names are changed on Unix")
	}
}
