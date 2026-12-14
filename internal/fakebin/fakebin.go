// Package fakebin lets a test binary stand in for the trace executable, for
// tests of agent plugins that start trace. A shell-script stand-in does not
// run on Windows; the test binary runs everywhere.
//
// A test package calls Main first in its TestMain, points the plugin at
// Path, and gives the plugin's process the entries from Env. Each call of the
// stand-in then appends one line to the log: the chosen argument, a space and
// everything the plugin wrote to its standard input.
package fakebin

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"testing"
)

const (
	logEnv = "TRACE_FAKEBIN_LOG"
	argEnv = "TRACE_FAKEBIN_ARG"
)

// Main makes the process act as the stand-in, and exit, when Env's entries
// are in its environment. Otherwise it returns at once.
func Main() {
	if log := os.Getenv(logEnv); log != "" {
		os.Exit(record(log, os.Getenv(argEnv), os.Args, os.Stdin))
	}
}

func record(log, arg string, args []string, stdin io.Reader) int {
	n, err := strconv.Atoi(arg)
	if err != nil || n < 1 || n >= len(args) {
		fmt.Fprintf(os.Stderr, "fakebin: no argument %q in %q\n", arg, args)
		return 2
	}
	in, err := io.ReadAll(stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakebin: reading stdin:", err)
		return 1
	}
	f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakebin:", err)
		return 1
	}
	// One write per call, so a reader never sees half a line.
	_, err = f.WriteString(args[n] + " " + string(in) + "\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakebin:", err)
		return 1
	}
	return 0
}

// Path returns the stand-in executable: the running test binary.
func Path(t testing.TB) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// Env returns the environment entries that make Path append to log, starting
// each line with the argument at position arg, counted as in os.Args (as $arg
// in a shell script).
func Env(log string, arg int) []string {
	return []string{logEnv + "=" + log, argEnv + "=" + strconv.Itoa(arg)}
}
