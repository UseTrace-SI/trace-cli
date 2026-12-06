//go:build windows

package acp

import "syscall"

// agentSysProcAttr puts the agent in its own console process group when
// group is set, so Ctrl+C typed at Trace's console reaches it only through
// Trace. startAgent makes the system end the agent if Trace dies.
func agentSysProcAttr(group bool) *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{}
	if group {
		attr.CreationFlags = syscall.CREATE_NEW_PROCESS_GROUP
	}
	return attr
}
