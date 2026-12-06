//go:build windows

package daemon

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonCommandLineWindows(t *testing.T) {
	root := t.TempDir()
	quoted := `"C:\Program Files\Trace\trace.exe" --repo "` + root + `" daemon`
	if !daemonCommandLine(quoted, root) {
		t.Fatalf("daemonCommandLine(%q, %q) = false", quoted, root)
	}
	// Git reports a repository root with forward slashes, and paths compare
	// without regard to case.
	if !daemonCommandLine(quoted, filepath.ToSlash(root)) || !daemonCommandLine(quoted, strings.ToUpper(root)) {
		t.Fatal("the same root spelled differently was not recognized")
	}
	for _, command := range []string{
		`trace.exe --repo "` + filepath.Join(root, "other") + `" daemon`,
		`trace.exe --repo "` + root + `" status`,
		`trace.exe --repo "` + root + `" daemon stop`,
		`trace.exe daemon`,
		``,
	} {
		if daemonCommandLine(command, root) {
			t.Errorf("daemonCommandLine(%q, %q) = true", command, root)
		}
	}
}
