//go:build unix

package platform

import (
	"errors"
	"os"
	"syscall"
)

// LockExclusive waits until it holds the exclusive advisory lock on f.
// Closing f releases the lock, as does the end of the process.
func LockExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
}

// TryLockExclusive takes the exclusive advisory lock on f without waiting.
// When another open file holds the lock, the error satisfies LockHeld.
func TryLockExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// Unlock releases the lock taken on f.
func Unlock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

// LockHeld reports whether err, returned by TryLockExclusive, means that
// the lock is held elsewhere rather than that locking failed.
func LockHeld(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}
