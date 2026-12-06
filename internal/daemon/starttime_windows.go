//go:build windows

package daemon

import "github.com/UseTrace-SI/trace-cli/internal/platform"

// processStartTime returns the creation time Windows records for pid.
// Together with the PID it identifies a process instance: a recycled PID
// gets a new value.
func processStartTime(pid int) (uint64, bool) { return platform.ProcessStartTime(pid) }
