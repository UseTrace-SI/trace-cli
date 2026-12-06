//go:build windows

package daemon

import "github.com/UseTrace-SI/trace-cli/internal/platform"

// processCommandLine asks Windows for the command line of pid, since there
// is neither /proc nor ps.
func processCommandLine(pid int) (string, error) { return platform.ProcessCommandLine(pid) }

// processZombie is always false: ProcessRunning already reports a Windows
// process that has exited but is still referenced as not running.
func processZombie(int) bool { return false }
