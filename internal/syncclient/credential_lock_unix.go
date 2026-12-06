//go:build unix

package syncclient

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"
)

// lockCredentialFile takes the exclusive lock on the lock file at path,
// creating it without following a symlink, and waits for it until ctx is
// done. The returned function releases the lock.
func lockCredentialFile(ctx context.Context, path string) (func(), error) {
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, fmt.Errorf("opening credential lock: %w", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			syscall.Close(fd)
			return nil, fmt.Errorf("waiting for credential lock: %w", err)
		}
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Close(fd) }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			syscall.Close(fd)
			return nil, fmt.Errorf("locking credentials: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
}
