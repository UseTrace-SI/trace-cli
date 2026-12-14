//go:build unix

package platform

import (
	"errors"
	"syscall"
)

// IsDirNotEmpty reports whether err says that a directory was not removed
// because it still has entries.
func IsDirNotEmpty(err error) bool {
	return errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST)
}

// IsCrossDevice reports whether err says that a rename failed because its
// source and destination are on different file systems.
func IsCrossDevice(err error) bool {
	return errors.Is(err, syscall.EXDEV)
}

// IsSharingViolation reports whether err is a Windows sharing violation;
// Unix has none.
func IsSharingViolation(error) bool { return false }
