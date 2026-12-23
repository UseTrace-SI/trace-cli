package engine

import (
	"os"
	"syscall"
	"time"
)

// renameSetsChangeTime: moving a file updates the time changeTime returns.
const renameSetsChangeTime = true

// changeTime is when a file was last written, moved or given new permissions.
// Unlike the modification time, programs cannot set it.
func changeTime(info os.FileInfo) time.Time {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(stat.Ctimespec.Unix())
	}
	return info.ModTime()
}
