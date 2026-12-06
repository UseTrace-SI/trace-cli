package repo

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

// LockRestore serializes writes that restore the working tree or collect its
// saved objects. Closing the file releases the lock, including after a crash.
func LockRestore(root string) (*os.File, error) {
	file, err := platform.OpenFileNoFollow(filepath.Join(TraceDir(root), "restore.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("opening restore lock: %w", err)
	}
	if err := platform.TryLockExclusive(file); err != nil {
		file.Close()
		return nil, fmt.Errorf("locking restore and history maintenance: %w", err)
	}
	return file, nil
}
