//go:build unix

package platform

import (
	"os"
	"syscall"
)

// OpenFileNoFollow opens path like os.OpenFile, but fails instead of
// following a symbolic link in the last element of path. The error then
// wraps syscall.ELOOP.
func OpenFileNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag|syscall.O_NOFOLLOW, perm)
}

// OpenInRootNoFollow opens name inside root like root.OpenFile, but asks the
// system not to follow a symbolic link in the last element of name. Callers
// that must exclude links compare the opened file with root.Lstat as well:
// os.Root may resolve a link itself.
func OpenInRootNoFollow(root *os.Root, name string, flag int, perm os.FileMode) (*os.File, error) {
	return root.OpenFile(name, flag|syscall.O_NOFOLLOW, perm)
}
