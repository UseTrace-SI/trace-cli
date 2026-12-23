package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

func rootFromFlag(flag string) (string, error) {
	if flag != "" {
		return repo.FindRoot(flag)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return repo.FindRoot(cwd)
}

// Hooks receive the absolute repository root from their installed command.
// Avoid a git subprocess on every agent event.
func hookRootFromFlag(flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return repo.FindWorktreeRoot(cwd)
}

func initializedRoot(flag string) (string, error) {
	root, err := rootFromFlag(flag)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(root, ".trace", "trace.db")); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("trace is not initialized in %s; run `trace init` there", root)
		}
		return "", fmt.Errorf("reading Trace's history: %w", err)
	}
	return root, nil
}

// currentDir is where a relative file name starts, or "" when that is not
// known.
func currentDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}
