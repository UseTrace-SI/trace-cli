//go:build unix

package platform

import (
	"context"
	"os/exec"
)

// ShellCommand returns a command that runs line in the system shell.
func ShellCommand(ctx context.Context, line string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", line)
}
