//go:build windows

package platform

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// Windows byte-range locks are mandatory: while a range is locked, reads and
// writes of it through any other handle fail. Trace's locks are advisory (a
// lock file may be listed, copied or, for the spool, read by a command that
// only reports on it), so the lock covers one byte far beyond the end of any
// file Trace writes. Such a range can be locked, and it never overlaps data.
const (
	lockOffsetHigh = 0x40000000 // byte 2^62
	lockLength     = 1
)

func lockRange() *windows.Overlapped {
	return &windows.Overlapped{Offset: 0, OffsetHigh: lockOffsetHigh}
}

// LockExclusive waits until it holds the exclusive lock on f. Closing f
// releases the lock, as does the end of the process.
//
// Unlike flock, a second lock call on a handle that already holds the lock
// does not succeed: callers lock a handle once.
func LockExclusive(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, lockLength, 0, lockRange())
}

// TryLockExclusive takes the exclusive lock on f without waiting. When
// another handle holds the lock, the error satisfies LockHeld.
func TryLockExclusive(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, lockLength, 0, lockRange())
}

// Unlock releases the lock taken on f.
func Unlock(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, lockLength, 0, lockRange())
}

// LockHeld reports whether err, returned by TryLockExclusive, means that
// the lock is held elsewhere rather than that locking failed.
func LockHeld(err error) bool {
	return errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
