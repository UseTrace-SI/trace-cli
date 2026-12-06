//go:build !linux && !windows

package daemon

func processCommandLine(pid int) (string, error) { return psCommandLine(pid) }

func processZombie(int) bool { return false }
