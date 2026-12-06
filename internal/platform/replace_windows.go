//go:build windows

package platform

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// replaceRetryFor bounds how long ReplaceFile waits for a reader to close
// the file it replaces.
const replaceRetryFor = time.Second

// ReplaceFile renames oldpath to newpath, replacing a file that is there.
//
// Windows refuses to replace a file while a handle to it is open without
// FILE_SHARE_DELETE, which is how Go opens files: a state file that another
// process is reading at that moment cannot be renamed over. The refusal ends
// when the reader closes the file, so the rename is repeated for up to
// replaceRetryFor. A refusal that lasts longer, such as one made by the
// file's access control list, is returned.
func ReplaceFile(oldpath, newpath string) error {
	deadline := time.Now().Add(replaceRetryFor)
	delay := time.Millisecond
	for {
		err := os.Rename(oldpath, newpath)
		if err == nil || !replaceBlocked(err) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(delay)
		if delay < 32*time.Millisecond {
			delay *= 2
		}
	}
}

// replaceBlocked reports whether err is how Windows refuses to replace a
// file that is open elsewhere.
func replaceBlocked(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
