//go:build unix

package plugins

import (
	"os"
	"syscall"
)

// supported reports whether managed plugins can be used on this system.
func supported() error { return nil }

func owned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid())
}
