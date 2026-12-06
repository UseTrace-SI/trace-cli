package syncclient

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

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
	return lockCredentialFile(ctx, path)
}
