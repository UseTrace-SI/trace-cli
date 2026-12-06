//go:build windows

package cli

import "syscall"

// reraise does nothing on Windows, where a process ends with an exit status
// and never with a signal: the caller then exits with the agent's status.
func reraise(syscall.Signal) {}
