package poolside

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemovalKeepsLinesApart(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, ".config", "poolside", "settings.yaml")
	os.MkdirAll(filepath.Dir(p), 0700)
	os.WriteFile(p, []byte("model: fast"), 0600)
	if err := Setup(home, false); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("theme: dark\n")
	f.Close()
	if err := Setup(home, true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "model: fast\ntheme: dark\n" {
		t.Errorf("settings after remove: %q", b)
	}
}
