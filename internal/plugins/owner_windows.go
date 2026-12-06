//go:build windows

package plugins

import (
	"errors"
	"os"
)

// errUnsupported is returned by every plugin operation on Windows.
var errUnsupported = errors.New("managed plugins are not supported on Windows: Trace cannot yet verify there that plugin files are private to and owned by the current user")

// supported reports whether managed plugins can be used on this system. The
// plugin manager only runs a file that it has verified to be owned by the
// current user and inaccessible to others. On Windows that is decided by
// access control lists, which Trace does not read, so nothing is installed,
// listed or run.
func supported() error { return errUnsupported }

// owned never confirms ownership on Windows; see supported.
func owned(os.FileInfo) bool { return false }
