package syncclient

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/userstate"
)

// lockPersonalConnection serializes renewal and logout of a single saved
// connection, including account syncs running in different repositories.
func lockPersonalConnection(ctx context.Context, cfg Config) (func(), error) {
	key := sha256.Sum256([]byte(cfg.CredentialKey()))
	return credentialLock(ctx, fmt.Sprintf("connection-%x.lock", key))
}

func credentialLock(ctx context.Context, name string) (func(), error) {
	path, err := userstate.Path(name)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("creating credential directory: %w", err)
	}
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
