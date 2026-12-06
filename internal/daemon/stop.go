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

// stopMarkerSlack is how much older than the process a stop request may
// look and still be meant for it. A file's modification time can lag the
// clock: some file systems round it down, FAT to two seconds.
const stopMarkerSlack = 2 * time.Second

// staleStopRequest reports whether the stop marker in dir names pid but was
// written before the process pid, which began at started, existed. Such a
// marker was meant for an earlier process that had the same PID.
func staleStopRequest(dir string, pid int, started time.Time) bool {
	if !stopRequested(dir, pid) {
		return false
	}
	info, err := os.Lstat(filepath.Join(dir, daemonStopName))
	return err == nil && info.ModTime().Before(started.Add(-stopMarkerSlack))
}

// watchStopMarker calls stop once the stop marker in dir names pid, checking
// every interval until ctx is done. The process pid began at started.
//
// A request can arrive before the watch begins, while the daemon is still
// opening its database, so a marker that is already there and names pid is
// honoured at the first check. Only one written before started is removed:
// it was left for an earlier process with the same PID. A marker that names
// another PID never stops this daemon and is left alone.
func watchStopMarker(ctx context.Context, dir string, pid int, started time.Time, interval time.Duration, stop func()) {
	marker := filepath.Join(dir, daemonStopName)
	if staleStopRequest(dir, pid, started) {
		_ = os.Remove(marker)
	}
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
