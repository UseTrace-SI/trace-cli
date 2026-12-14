package testpath

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAbsIsAbsoluteAndRoundTripsThroughJSON(t *testing.T) {
	for _, p := range []string{"/repo", "/repo/sub/a.go"} {
		if !filepath.IsAbs(Abs(p)) {
			t.Fatalf("Abs(%q) = %q is not absolute", p, Abs(p))
		}
		var got string
		if err := json.Unmarshal([]byte(JSON(p)), &got); err != nil || got != Abs(p) {
			t.Fatalf("JSON(%q) = %s decodes to %q, %v", p, JSON(p), got, err)
		}
		if err := json.Unmarshal([]byte(Quote(`C:\a "b"\c`)), &got); err != nil || got != `C:\a "b"\c` {
			t.Fatalf("Quote does not round-trip: %q, %v", got, err)
		}
		if filepath.ToSlash(filepath.Dir(Abs(p+"/x"))) != filepath.ToSlash(Abs(p)) {
			t.Fatalf("Abs(%q) does not join like a directory", p)
		}
	}
}

func TestSetHomeMovesUserHomeDir(t *testing.T) {
	dir := t.TempDir()
	SetHome(t, dir)
	if got, err := os.UserHomeDir(); err != nil || got != dir {
		t.Fatalf("UserHomeDir = %q, %v; want %q", got, err, dir)
	}
}
