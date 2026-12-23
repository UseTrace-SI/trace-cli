package crewai

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestBridgeOfAMovedBinary(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, relative)
	os.MkdirAll(filepath.Dir(p), 0700)
	data := strings.ReplaceAll(bridge, "__TRACE_BIN__", strconv.Quote("/opt/homebrew/bin/trace"))
	data = strings.ReplaceAll(data, "__TRACE_ROOT__", strconv.Quote(root))
	os.WriteFile(p, []byte(data), 0600)
	if err := Install(root); err != nil {
		t.Errorf("install: %v", err)
	}
	if err := Uninstall(root); err != nil {
		t.Errorf("uninstall: %v", err)
	}
}
