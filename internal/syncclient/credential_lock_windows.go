//go:build windows

package syncclient

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

// lockCredentialFile takes the exclusive lock on the lock file at path,
// creating it without following a symlink, and waits for it until ctx is
// done. The returned function releases the lock.
func lockCredentialFile(ctx context.Context, path string) (func(), error) {
	file, err := platform.OpenFileNoFollow(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("opening credential lock: %w", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			file.Close()
			return nil, fmt.Errorf("waiting for credential lock: %w", err)
		}
		err := platform.TryLockExclusive(file)
		if err == nil {
			return func() { _ = file.Close() }, nil
		}
		if !platform.LockHeld(err) {
			file.Close()
			return nil, fmt.Errorf("locking credentials: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
}
