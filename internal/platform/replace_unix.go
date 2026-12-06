//go:build unix

package platform

import "os"

// ReplaceFile renames oldpath to newpath, replacing a file that is there.
func ReplaceFile(oldpath, newpath string) error { return os.Rename(oldpath, newpath) }
