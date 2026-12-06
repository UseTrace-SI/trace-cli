//go:build windows

package platform

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// ShellCommand returns a command that runs line in the system shell, which
// on Windows is the command interpreter named by ComSpec (cmd.exe).
//
// cmd.exe does not split its command line the way other programs do, so the
// line is passed verbatim: /s makes cmd remove only the outer quotes, and
// /d skips AutoRun commands from the registry.
func ShellCommand(ctx context.Context, line string) *exec.Cmd {
	shell := os.Getenv("ComSpec")
	if shell == "" {
		shell = "cmd.exe"
	}
	cmd := exec.CommandContext(ctx, shell)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + shell + `" /d /s /c "` + line + `"`}
	return cmd
}
