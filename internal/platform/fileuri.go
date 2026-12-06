package platform

import (
	"net/url"
	"path/filepath"
	"strings"
)

// FileURI returns the "file:" URI SQLite opens the file at the absolute
// path with, followed by rawQuery when that is not empty.
//
// A URI path starts with a slash. A Windows path that starts with a drive
// letter does not, and written as "file://D:/dir/db" the drive would be
// read as the URI's authority, which SQLite refuses. Such a path is written
// "file:///D:/dir/db", the form SQLite documents for Windows. A Unix path
// is not changed.
func FileURI(path, rawQuery string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: rawQuery}).String()
}
