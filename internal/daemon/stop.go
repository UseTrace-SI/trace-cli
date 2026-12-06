package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// daemonStopName is the marker that asks the daemon to shut down where it
// cannot be sent a signal. It holds the PID of the daemon it is meant for,
// so a marker left behind never stops a later daemon.
const daemonStopName = "daemon.stop"

// writeStopRequest asks the daemon process pid serving dir to shut down.
func writeStopRequest(dir string, pid int) error {
	return WriteStateFile(filepath.Join(dir, daemonStopName), []byte(strconv.Itoa(pid)))
}

// stopRequested reports whether the stop marker in dir names pid.
func stopRequested(dir string, pid int) bool {
	b, err := readStateFile(filepath.Join(dir, daemonStopName))
	if err != nil {
		return false
	}
	requested, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return err == nil && requested == pid
}

// watchStopMarker calls stop once the stop marker in dir names pid, checking
// every interval until ctx is done. A marker found before the first check
// was written for an earlier daemon and is removed.
func watchStopMarker(ctx context.Context, dir string, pid int, interval time.Duration, stop func()) {
	marker := filepath.Join(dir, daemonStopName)
	_ = os.Remove(marker)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if stopRequested(dir, pid) {
					_ = os.Remove(marker)
					stop()
					return
				}
			}
		}
	}()
}
