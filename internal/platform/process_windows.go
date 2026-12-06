//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ProcessRunning reports whether pid still exists.
func ProcessRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// A process of another user exists even though it cannot be opened.
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(process)
	// A process that has exited stays openable while any handle to it is
	// open; its handle is then signaled.
	event, err := windows.WaitForSingleObject(process, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

// ProcessStartTime returns the creation time of pid in 100-nanosecond
// intervals since 1601. Together with the PID it identifies one process
// instance: a recycled PID has another creation time.
func ProcessStartTime(pid int) (uint64, bool) {
	if pid <= 0 {
		return 0, false
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(process)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &creation, &exit, &kernel, &user); err != nil {
		return 0, false
	}
	start := uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime)
	return start, start != 0
}

// ProcessCommandLine returns the command line pid was started with, as the
// single string Windows keeps. SplitCommandLine separates its arguments.
func ProcessCommandLine(pid int) (string, error) {
	if pid <= 0 {
		return "", errors.New("invalid process ID")
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", fmt.Errorf("opening process: %w", err)
	}
	defer windows.CloseHandle(process)
	// The reply is a UNICODE_STRING followed by the characters it points at.
	// Its size is unknown until asked for; a command line is at most 32767
	// characters, so the loop ends.
	size := uint32(1024)
	for range 8 {
		// uint64 elements keep the UNICODE_STRING header aligned.
		buffer := make([]uint64, (size+7)/8)
		var needed uint32
		err := windows.NtQueryInformationProcess(process, windows.ProcessCommandLineInformation, unsafe.Pointer(&buffer[0]), uint32(len(buffer)*8), &needed)
		if err == nil {
			command := (*windows.NTUnicodeString)(unsafe.Pointer(&buffer[0])).String()
			runtime.KeepAlive(buffer)
			return command, nil
		}
		if !errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) && !errors.Is(err, windows.STATUS_BUFFER_TOO_SMALL) && !errors.Is(err, windows.STATUS_BUFFER_OVERFLOW) {
			return "", fmt.Errorf("reading process command line: %w", err)
		}
		if needed > size {
			size = needed
		} else {
			size *= 2
		}
	}
	return "", errors.New("reading process command line: reply size kept changing")
}

// SplitCommandLine separates a Windows command line into its arguments, by
// the rules programs started by CreateProcess use.
func SplitCommandLine(command string) ([]string, error) {
	return windows.DecomposeCommandLine(command)
}

// Detach makes cmd, once started, independent of the caller's console and
// of Ctrl+C typed there, so it keeps running after the caller and its
// terminal are gone.
//
// The process gets a console of its own that has no window, rather than no
// console at all (DETACHED_PROCESS): console programs it starts, such as
// git, then share that hidden console instead of each opening a window.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}
