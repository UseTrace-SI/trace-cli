//go:build unix

package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

// daemonStartPolls is how many times, 20 ms apart, EnsureRunning checks
// whether the daemon it started accepts events.
const daemonStartPolls = 100

// detachDaemon makes the daemon outlive the process that starts it.
func detachDaemon(cmd *exec.Cmd, _ string) { platform.Detach(cmd) }

// daemonCommandLine reports whether command is the command line of the
// daemon that serves root.
func daemonCommandLine(command, root string) bool {
	return strings.HasSuffix(command, " --repo "+root+" daemon") || command == "--repo "+root+" daemon"
}

// socketUnavailable reports whether err, returned by listening on the
// daemon socket, means that a socket cannot be bound here. The daemon then
// serves the spool alone.
func socketUnavailable(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENAMETOOLONG)
}

// restrictSocket limits the daemon socket to its owner.
func restrictSocket(sock string) error { return os.Chmod(sock, 0600) }

// RequestStop asks the daemon process p to shut down. The caller has
// confirmed with CheckTraceDaemon that p is the daemon serving root.
func RequestStop(_ string, p *os.Process) error { return p.Signal(syscall.SIGTERM) }

// WatchStopRequests does nothing on Unix, where RequestStop sends SIGTERM.
func WatchStopRequests(context.Context, string, func()) {}
