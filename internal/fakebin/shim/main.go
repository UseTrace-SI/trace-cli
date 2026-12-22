// Command shim is what fakebin.Script installs on Windows, where a shell
// script is not a program: a copy named codex.exe runs the script described in
// codex.fake beside it with the arguments it was given.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	code, err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakebin shim:", err)
		code = 125
	}
	os.Exit(code)
}

func run() (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(strings.TrimSuffix(exe, filepath.Ext(exe)) + ".fake")
	if err != nil {
		return 0, err
	}
	var fake struct{ Shell, Script string }
	if err := json.Unmarshal(data, &fake); err != nil {
		return 0, err
	}
	// The arguments go into the file, not on the command line, where the MSYS
	// shell would expand wildcards and rewrite what looks like a path.
	var body strings.Builder
	body.WriteString("set --")
	for _, arg := range os.Args[1:] {
		body.WriteString(" '" + strings.ReplaceAll(arg, "'", `'\''`) + "'")
	}
	body.WriteString("\n" + fake.Script)
	file, err := os.CreateTemp("", "fakebin-*.sh")
	if err != nil {
		return 0, err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(body.String())
	if err := errors.Join(err, file.Close()); err != nil {
		return 0, err
	}
	cmd := exec.Command(fake.Shell, filepath.ToSlash(file.Name()))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Tests may leave only the fakes on PATH; the scripts still use cat and tr.
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(fake.Shell)+string(os.PathListSeparator)+os.Getenv("PATH"))
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 0, err
}
