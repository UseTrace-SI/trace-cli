//go:build unix

package platform

import "syscall"

// FreeDiskSpace returns the bytes available to the current user on the file
// system that holds the directory path.
func FreeDiskSpace(path string) (uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}
