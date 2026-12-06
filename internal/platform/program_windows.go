//go:build windows

package platform

import (
	"io/fs"
	"path/filepath"
	"strings"
)

// programExtension reports whether ext, with its leading dot, marks a file
// Windows starts directly as a program. Batch files and scripts need an
// interpreter and are not counted.
func programExtension(ext string) bool {
	return strings.EqualFold(ext, ".exe") || strings.EqualFold(ext, ".com")
}

// IsProgram reports whether the file info describes can be run as a
// program. Windows has no execute permission: a program is known by its
// file name extension.
func IsProgram(info fs.FileInfo) bool {
	return !info.IsDir() && programExtension(filepath.Ext(info.Name()))
}

// ProgramName returns the command name of the program file named file: the
// file name without its program extension.
func ProgramName(file string) string {
	if ext := filepath.Ext(file); programExtension(ext) {
		return strings.TrimSuffix(file, ext)
	}
	return file
}

// ProgramFile returns the file name of the program with the command name
// name: the name with ".exe" added unless it has a program extension.
func ProgramFile(name string) string {
	if programExtension(filepath.Ext(name)) {
		return name
	}
	return name + ".exe"
}

// ChecksFileAccess is false on Windows: PrivateFile cannot tell who may
// read a file there.
const ChecksFileAccess = false

// PrivateFile reports whether the file info describes is accessible to its
// owner alone. The mode Windows reports says nothing about that: access is
// decided by the access control list the file inherits from its directory,
// which Trace does not read. Every file therefore counts as private on
// Windows. This check is not made there; it does not fail closed. A caller
// that reports the result to a user consults ChecksFileAccess and says that
// access was not verified.
func PrivateFile(fs.FileInfo) bool { return true }
