//go:build !windows

package inspect

import "os/exec"

func hideConsole(*exec.Cmd) {}
