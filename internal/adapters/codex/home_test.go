package codex

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigHome(t *testing.T) {
	home := t.TempDir()
	// A relative CODEX_HOME is resolved against the working directory. Work
	// in a temporary one so the relative path never crosses a drive, as from
	// the checkout on D: to the temporary directory on C: on Windows CI.
	base := t.TempDir()
	t.Chdir(base)
	selected := filepath.Join(base, "selected")
	if err := os.Mkdir(selected, 0700); err != nil {
		t.Fatal(err)
	}
	relative := "selected"
	// ConfigHome resolves against os.Getwd, which may name base through a
	// symlink resolved (/private/var on macOS).
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	resolved := filepath.Join(cwd, relative)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, value, want string
		fails             bool
	}{
		{"default", "", filepath.Join(home, ".codex"), false},
		{"selected", selected, selected, false},
		{"relative selected", relative, resolved, false},
		{"relative missing", "trace-nonexistent-codex-home", "", true},
		{"missing", filepath.Join(home, "missing"), "", true},
		{"file", file, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CODEX_HOME", tc.value)
			got, err := ConfigHome(home)
			if (err != nil) != tc.fails || (!tc.fails && got != tc.want) {
				t.Fatalf("ConfigHome() = %q, %v", got, err)
			}
		})
	}
}
