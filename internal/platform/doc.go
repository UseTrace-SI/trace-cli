// Package platform holds the small operating-system abstractions Trace needs
// in more than one package: advisory file locks, opening a file without
// following a symbolic link, free disk space, process groups, background
// processes and a few error classifications.
//
// Each abstraction has a Unix file, which contains the system calls Trace
// has always made on Linux and macOS, and a Windows file. Where Windows
// cannot give the same guarantee, the Windows implementation returns an
// error instead of doing less than its Unix counterpart.
package platform
