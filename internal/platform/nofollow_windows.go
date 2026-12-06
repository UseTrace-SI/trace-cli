//go:build windows

package platform

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// OpenFileNoFollow opens path like os.OpenFile, but fails instead of
// following a symbolic link in the last element of path. The error then
// wraps syscall.ELOOP.
//
// Windows has no O_NOFOLLOW. The file is opened with
// FILE_FLAG_OPEN_REPARSE_POINT, which opens a link itself rather than its
// target, and the opened handle is then refused if it is a reparse point: a
// symbolic link, a junction or any other kind. Checking the handle rather
// than the path leaves no window in which the path can be replaced. A file
// is truncated only after that check; os.O_TRUNC cannot be combined with
// os.O_APPEND here.
func OpenFileNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag&^os.O_TRUNC|syscall.FILE_FLAG_OPEN_REPARSE_POINT, perm)
	if err != nil {
		return nil, err
	}
	if err := refuseReparsePoint(f); err != nil {
		f.Close()
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if flag&os.O_TRUNC != 0 {
		if err := f.Truncate(0); err != nil {
			f.Close()
			return nil, err
		}
	}
	return f, nil
}

// OpenInRootNoFollow opens name inside root like root.OpenFile, but never
// returns a file that is itself a reparse point. Callers that must exclude
// links compare the opened file with root.Lstat as well: os.Root may
// resolve a link inside the root itself, as it does on Unix. A file is
// truncated only after it has been checked, as in OpenFileNoFollow.
func OpenInRootNoFollow(root *os.Root, name string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := root.OpenFile(name, flag&^os.O_TRUNC|syscall.FILE_FLAG_OPEN_REPARSE_POINT, perm)
	if err != nil {
		return nil, err
	}
	if err := refuseReparsePoint(f); err != nil {
		f.Close()
		return nil, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	if flag&os.O_TRUNC != 0 {
		if err := f.Truncate(0); err != nil {
			f.Close()
			return nil, err
		}
	}
	return f, nil
}

// refuseReparsePoint returns syscall.ELOOP when f is a reparse point, and
// the error of the query when the attributes of f cannot be read: a file
// that cannot be checked is not opened.
func refuseReparsePoint(f *os.File) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return syscall.ELOOP
	}
	return nil
}
