//go:build unix

package platform

import "io/fs"

// IsProgram reports whether the file info describes can be run as a
// program: on Unix, whether any execute permission is set.
func IsProgram(info fs.FileInfo) bool { return info.Mode()&0111 != 0 }

// ProgramName returns the command name of the program file named file. On
// Unix that is the file name itself.
func ProgramName(file string) string { return file }

// ProgramFile returns the file name of the program with the command name
// name. On Unix that is the name itself.
func ProgramFile(name string) string { return name }

// ChecksFileAccess is true on Unix: PrivateFile reads the permission bits
// that decide who may read a file.
const ChecksFileAccess = true

// PrivateFile reports whether the file info describes is accessible to its
// owner alone: on Unix, whether no permission is set for group or others.
func PrivateFile(info fs.FileInfo) bool { return info.Mode().Perm()&0077 == 0 }
