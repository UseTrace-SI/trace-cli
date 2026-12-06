//go:build unix

package platform

import (
	"os/exec"
	"syscall"
)

// ProcessRunning reports whether pid still exists.
func ProcessRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// Detach makes cmd, once started, the leader of a new session, so it keeps
// running after the caller and its terminal are gone.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
