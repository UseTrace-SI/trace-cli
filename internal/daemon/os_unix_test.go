//go:build unix

package daemon

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestDaemonCommandLineUnix(t *testing.T) {
	for _, tc := range []struct {
		command, root string
		want          bool
	}{
		{"/usr/local/bin/trace --repo /home/u/repo daemon", "/home/u/repo", true},
		{"/usr/local/bin/trace --repo /home/u/my repo daemon", "/home/u/my repo", true},
		{"/usr/local/bin/trace --repo /home/u/other daemon", "/home/u/repo", false},
		{"/usr/local/bin/trace --repo /home/u/repo2 daemon", "/home/u/repo", false},
		{"/usr/local/bin/trace --repo /home/u/repo-other daemon", "/home/u/repo", false},
		{"/usr/local/bin/trace --repo /home/u/repo status", "/home/u/repo", false},
		{"/usr/local/bin/trace --repo /home/u/repo daemon stop", "/home/u/repo", false},
		{"", "/home/u/repo", false},
	} {
		if got := daemonCommandLine(tc.command, tc.root); got != tc.want {
			t.Errorf("daemonCommandLine(%q, %q) = %t, want %t", tc.command, tc.root, got, tc.want)
		}
	}
}

func TestSocketUnavailableUnix(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EPERM, syscall.EACCES, syscall.EINVAL, syscall.ENAMETOOLONG} {
		if !socketUnavailable(&os.SyscallError{Syscall: "bind", Err: errno}) {
			t.Errorf("%v does not make the daemon fall back to the spool", errno)
		}
	}
	for _, err := range []error{syscall.EADDRINUSE, syscall.ENOSPC, errors.New("listen failed")} {
		if socketUnavailable(err) {
			t.Errorf("%v makes the daemon fall back to the spool", err)
		}
	}
}
