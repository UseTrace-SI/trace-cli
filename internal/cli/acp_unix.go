//go:build unix

package cli

import (
	"os"
	"os/signal"
	"syscall"
	"time"
)

// reraise ends Trace with the signal that terminated the agent, so the
// editor sees the same termination. Signals that would dump core, and any
// that do not end the process, fall back to exit status 128 + N.
func reraise(sig syscall.Signal) {
	switch sig {
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGKILL, syscall.SIGPIPE:
	default:
		return
	}
	signal.Reset(sig)
	_ = syscall.Kill(os.Getpid(), sig)
	time.Sleep(100 * time.Millisecond)
}
