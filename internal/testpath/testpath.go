// Package testpath gives tests absolute paths that are absolute on the
// platform running them. Fixtures written with Unix paths such as /repo/a.go
// are not absolute on Windows, where code that joins relative paths onto an
// absolute working directory then rightly leaves them alone.
package testpath

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Abs returns slash, an absolute slash-separated path such as /repo/a.go,
// unchanged on Unix and as C:\repo\a.go on Windows.
func Abs(slash string) string {
	if runtime.GOOS == "windows" {
		return `C:` + filepath.FromSlash(slash)
	}
	return slash
}

// JSON returns Abs(slash) as a JSON string literal, quotes included, for
// building fixtures.
func JSON(slash string) string { return Quote(Abs(slash)) }

// Quote returns s as a JSON string literal, quotes included. Use it to put a
// real path, such as one under t.TempDir(), into a JSON fixture: a Windows
// path's backslashes are not valid JSON unescaped.
func Quote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// ShellAbs returns Abs(slash) as hook commands write an executable path for a
// POSIX shell: bare on Unix, and in single quotes on Windows, where the
// backslashes would otherwise be interpreted. slash must not hold a quote.
func ShellAbs(slash string) string {
	if runtime.GOOS == "windows" {
		return "'" + Abs(slash) + "'"
	}
	return slash
}

// SetHome points os.UserHomeDir at dir for the rest of the test: it sets HOME
// and, on Windows, where os.UserHomeDir reads it instead, USERPROFILE.
func SetHome(t testing.TB, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", dir)
	}
}

// Perm returns the permission bits a file created with mode reports: mode on
// Unix, and on Windows, which keeps only whether a file can be written, 0666
// or 0444.
func Perm(mode os.FileMode) os.FileMode {
	if runtime.GOOS != "windows" {
		return mode
	}
	if mode&0200 != 0 {
		return 0666
	}
	return 0444
}
