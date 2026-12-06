//go:build windows

package acp

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

// agentJobs holds the job each running agent was started in.
var agentJobs sync.Map // *exec.Cmd -> *platform.Job

// startAgent starts the agent process in a job of its own. The job contains
// the agent and every process it starts, and the system terminates them all
// when Trace ends, however it ends.
func startAgent(cmd *exec.Cmd) error {
	job, err := platform.NewJob(true)
	if err != nil {
		return err
	}
	if err := job.Start(cmd); err != nil {
		job.Close()
		return err
	}
	agentJobs.Store(cmd, job)
	return nil
}

func agentJob(cmd *exec.Cmd) (*platform.Job, bool) {
	job, ok := agentJobs.Load(cmd)
	if !ok {
		return nil, false
	}
	return job.(*platform.Job), true
}

// signalAgentGroup delivers sig to the agent and the processes it started.
// Windows has two ways to do so: SIGKILL terminates the agent's job, and
// any other signal becomes Ctrl+Break in the agent's console process group,
// which only reaches processes that share Trace's console. The error is
// non-nil when nothing was delivered.
func signalAgentGroup(cmd *exec.Cmd, sig syscall.Signal) error {
	if sig == syscall.SIGKILL {
		job, ok := agentJob(cmd)
		if !ok {
			return os.ErrProcessDone
		}
		return job.Terminate()
	}
	return platform.InterruptProcessGroup(cmd.Process.Pid)
}

// stopAgentGroupAfter terminates what is left of the agent's job once delay
// has passed. Reads of a Windows pipe have no deadline, so a process the
// agent left behind with its output open would otherwise keep the proxy
// waiting for that output to end.
func stopAgentGroupAfter(cmd *exec.Cmd, delay time.Duration) {
	if job, ok := agentJob(cmd); ok {
		time.AfterFunc(delay, func() { _ = job.Terminate() })
	}
}

// releaseAgent closes the agent's job, which ends any process still in it.
func releaseAgent(cmd *exec.Cmd) {
	if job, ok := agentJobs.LoadAndDelete(cmd); ok {
		_ = job.(*platform.Job).Close()
	}
}
