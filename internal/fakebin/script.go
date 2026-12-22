package fakebin

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// startEnv is the environment before any test narrows PATH or moves HOME.
var startEnv = os.Environ()

// startPath is PATH from startEnv.
var startPath = os.Getenv("PATH")

// Script installs a program called name in dir that runs script, a POSIX shell
// script with or without its #! line, and returns the program's path. Calling
// it again replaces the script. On Windows, where a script is not a program, it
// installs name.exe, which runs the script with the shell Git brings along.
func Script(t testing.TB, dir, name, script string) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		if !strings.HasPrefix(script, "#!") {
			script = "#!/bin/sh\n" + script
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tools, err := windowsTools()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(struct{ Shell, Script string }{tools.shell, script})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".fake"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".exe")
	if _, err := os.Stat(path); err == nil {
		return path
	}
	if err := os.WriteFile(path, tools.shim, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// GitPath returns a PATH that finds git and the programs in dir, and nothing
// else a test would mistake for an installed agent.
func GitPath(t testing.TB, dir string) string {
	t.Helper()
	git, err := lookStartPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// Git finds its other programs from its own location, so a link to it
		// elsewhere does not work.
		return dir + string(os.PathListSeparator) + filepath.Dir(git)
	}
	if err := os.Symlink(git, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	return dir
}

type tools struct {
	shell string // sh.exe of Git for Windows
	shim  []byte // the compiled shim program
}

var windowsTools = sync.OnceValues(func() (tools, error) {
	git, err := lookStartPath("git")
	if err != nil {
		return tools{}, err
	}
	command := exec.Command(git, "--exec-path")
	command.Env = startEnv
	out, err := command.Output()
	if err != nil {
		return tools{}, fmt.Errorf("git --exec-path: %w", err)
	}
	// <Git>/mingw64/libexec/git-core, and the shell in <Git>/usr/bin.
	shell := filepath.Join(filepath.FromSlash(strings.TrimSpace(string(out))), "..", "..", "..", "usr", "bin", "sh.exe")
	if _, err := os.Stat(shell); err != nil {
		return tools{}, err
	}
	goTool, err := lookStartPath("go")
	if err != nil {
		return tools{}, err
	}
	dir, err := os.MkdirTemp("", "fakebin-shim-")
	if err != nil {
		return tools{}, err
	}
	defer os.RemoveAll(dir)
	exe := filepath.Join(dir, "shim.exe")
	command = exec.Command(goTool, "build", "-o", exe, "github.com/UseTrace-SI/trace-cli/internal/fakebin/shim")
	command.Env = append(startEnv, "CGO_ENABLED=0")
	if out, err := command.CombinedOutput(); err != nil {
		return tools{}, fmt.Errorf("building the shim: %w: %s", err, out)
	}
	shim, err := os.ReadFile(exe)
	return tools{shell: shell, shim: shim}, err
})

// lookStartPath finds a program on the PATH the test binary started with.
func lookStartPath(name string) (string, error) {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range filepath.SplitList(startPath) {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && !info.IsDir() && filepath.IsAbs(path) {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s is not on PATH", name)
}
