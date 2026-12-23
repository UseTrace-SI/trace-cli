package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

// Installed Git hooks run the current executable as `<bin> hook git <event>`.
// Under test that is this binary: build the hook's events exactly as
// `trace hook` does and process them in-process, as the daemon would.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		runTestHook(os.Args[2:])
		os.Exit(0)
	}
	if len(os.Args) > 2 && os.Args[1] == "trailer-hook" {
		source := ""
		if len(os.Args) > 3 {
			source = os.Args[3]
		}
		_ = addCommitTrailers("", os.Args[2], source)
		os.Exit(0)
	}
	if len(os.Args) > 3 && os.Args[1] == "--repo" && os.Args[3] == "init" {
		os.Exit(runTestInit(os.Args[2]))
	}
	if len(os.Args) > 3 && os.Args[1] == "--repo" && os.Args[3] == "evidence" {
		var repo string
		var jsonOutput bool
		if err := newRootCommand(&repo, &jsonOutput, "test", "", "").Execute(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runTestInit is `trace --repo ROOT init …`, which prepares a fork. It finds a
// recorder that seems to run already and starts none.
func runTestInit(root string) int {
	dir := filepath.Join(root, ".trace")
	err := os.MkdirAll(dir, 0700)
	for name, text := range map[string]string{"spool.ready": "1", "daemon.pid": fmt.Sprint(os.Getppid())} {
		err = errors.Join(err, os.WriteFile(filepath.Join(dir, name), []byte(text), 0600))
	}
	if err == nil {
		var repo string
		var jsonOutput bool
		cmd := newRootCommand(&repo, &jsonOutput, "test", "", "")
		cmd.SetArgs(os.Args[1:])
		err = cmd.Execute()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func runTestHook(args []string) {
	if len(args) != 2 || args[0] != "git" {
		return
	}
	root, err := rootFromFlag("")
	if err != nil {
		return
	}
	input, _ := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
	report := func(err error) {
		f, openErr := os.OpenFile(filepath.Join(root, ".trace", "test-hook-errors"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if openErr == nil {
			fmt.Fprintln(f, err)
			f.Close()
		}
	}
	if os.Getenv("TRACE_TEST_SPOOL") != "" {
		if err := daemon.SendBatch(filepath.Join(root, ".trace"), adapters.GitHookEvents(args[1], input, root)); err != nil {
			report(err)
		}
		return
	}
	e, err := engine.Open(root)
	if err != nil {
		report(err)
		return
	}
	defer e.Close()
	for _, ev := range adapters.GitHookEvents(args[1], input, root) {
		if err := e.Process(ev); err != nil {
			report(err)
		}
	}
}
