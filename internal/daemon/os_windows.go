//go:build windows

package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

// daemonStartPolls is how many times, 20 ms apart, EnsureRunning checks
// whether the daemon it started accepts events. Starting a process takes
// longer on Windows, where a new executable is often scanned first.
const daemonStartPolls = 500

// processStarted is, closely enough, when this process began: no stop
// request meant for it can be older.
var processStarted = time.Now()

// stopPollInterval is how often the daemon looks for a stop request.
const stopPollInterval = 200 * time.Millisecond

// detachDaemon makes the daemon outlive the process that starts it.
//
// Windows does not let a directory be renamed or removed while it is the
// working directory of a process. The daemon would inherit whichever
// directory the hook that started it ran in, so it is started in the
// repository's state directory instead, where it keeps files open anyway.
func detachDaemon(cmd *exec.Cmd, root string) {
	platform.Detach(cmd)
	cmd.Dir = filepath.Join(root, ".trace")
}

// daemonCommandLine reports whether command is the command line of the
// daemon that serves root: "<trace> --repo <root> daemon". Windows keeps a
// command line as one string in which an argument with a space is quoted,
// so the arguments are split before they are compared.
func daemonCommandLine(command, root string) bool {
	args, err := platform.SplitCommandLine(command)
	n := len(args)
	if err != nil || n < 4 {
		return false
	}
	return args[n-1] == "daemon" && args[n-3] == "--repo" && sameDirectory(args[n-2], root)
}

// sameDirectory reports whether a and b name one directory. Git prints a
// repository root with forward slashes, and Windows paths differ in case
// and between short and long names.
func sameDirectory(a, b string) bool {
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	first, err := os.Stat(a)
	if err != nil {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}

// socketUnavailable reports whether err, returned by listening on the
// daemon socket, means that a socket cannot be bound here. The daemon then
// serves the spool alone.
//
// On Windows every failure counts. Unix sockets exist only since Windows 10
// version 1803, their paths are limited to 108 bytes, and some file systems
// refuse them; hooks deliver through the spool whenever a current daemon
// runs, so the socket is never required.
func socketUnavailable(error) bool { return true }

// restrictSocket does nothing on Windows, where a file mode cannot limit
// access: the socket has the access control list it inherits from the
// repository's state directory.
func restrictSocket(string) error { return nil }

// RequestStop asks the daemon process p to shut down. The caller has
// confirmed with CheckTraceDaemon that p is the daemon serving root.
//
// A Windows process cannot be sent SIGTERM, and the daemon has no console
// to receive Ctrl+Break on, so the request is a marker file the daemon
// looks for.
func RequestStop(root string, p *os.Process) error {
	return writeStopRequest(filepath.Join(root, ".trace"), p.Pid)
}

// WatchStopRequests calls stop when RequestStop asks this process, the
// daemon serving the state directory dir, to shut down. It returns at once
// and watches until ctx is done.
func WatchStopRequests(ctx context.Context, dir string, stop func()) {
	watchStopMarker(ctx, dir, os.Getpid(), processStarted, stopPollInterval, stop)
}
