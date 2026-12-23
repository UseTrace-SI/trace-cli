package codebuff

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/hookcmd"
)

//go:embed bridge.mjs
var bridge string

const relative = ".trace/integrations/trace_codebuff.mjs"

func managed(data []byte) bool {
	return hookcmd.IsBridge(string(data), bridge, "const TRACE = ", "const ROOT = ")
}

func Install(root string) error {
	p := filepath.Join(root, relative)
	data := hookcmd.Bridge(bridge, hookcmd.Path(), root)
	if b, err := os.ReadFile(p); err == nil && !managed(b) {
		return fmt.Errorf("refusing to replace modified Codebuff bridge at %s", p)
	} else if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("reading Codebuff bridge: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return fmt.Errorf("creating Codebuff integration directory: %w", err)
	}
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		return fmt.Errorf("writing Codebuff bridge: %w", err)
	}
	return nil
}

func Uninstall(root string) error {
	p := filepath.Join(root, relative)
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading Codebuff bridge: %w", err)
	}
	if !managed(b) {
		return fmt.Errorf("refusing to remove modified Codebuff bridge at %s", p)
	}
	if err := os.Remove(p); err != nil {
		return fmt.Errorf("removing Codebuff bridge: %w", err)
	}
	return nil
}
