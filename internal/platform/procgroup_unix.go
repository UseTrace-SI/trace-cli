//go:build unix

package platform

import (
	"os/exec"
	"syscall"
)

// ProcessGroup runs a command at the head of its own process group, so the
// command and the processes it starts can be stopped together.
type ProcessGroup struct {
	cmd *exec.Cmd
}

// NewProcessGroup prepares cmd, which must not have been started, to lead a
// new process group. Start the command with Start or Run, not with the
// methods of cmd.
func NewProcessGroup(cmd *exec.Cmd) *ProcessGroup {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &ProcessGroup{cmd: cmd}
}

// Start starts the command like cmd.Start.
func (g *ProcessGroup) Start() error { return g.cmd.Start() }

// Run starts the command and waits for it like cmd.Run.
func (g *ProcessGroup) Run() error { return g.cmd.Run() }

// Kill forcibly stops every process in the group. It must only be called
// after the command has started. The error is syscall.ESRCH when no process
// of the group is left.
func (g *ProcessGroup) Kill() error {
	return syscall.Kill(-g.cmd.Process.Pid, syscall.SIGKILL)
}

// Close releases the resources of the group without stopping its processes.
func (g *ProcessGroup) Close() error { return nil }
