//go:build unix

package acp

import (
	"os/exec"
	"syscall"
	"time"
)

// startAgent starts the agent process.
func startAgent(cmd *exec.Cmd) error { return cmd.Start() }

// signalAgentGroup sends sig to the agent's whole process group.
func signalAgentGroup(cmd *exec.Cmd, sig syscall.Signal) error {
	return syscall.Kill(-cmd.Process.Pid, sig)
}

// stopAgentGroupAfter does nothing on Unix: reads of the agent's output
// have a deadline once the agent has exited, so a process the agent left
// behind cannot keep the proxy waiting.
func stopAgentGroupAfter(*exec.Cmd, time.Duration) {}

// releaseAgent does nothing on Unix: the agent holds no resource of Trace.
func releaseAgent(*exec.Cmd) {}
