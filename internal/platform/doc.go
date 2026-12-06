// Package platform holds the small operating-system abstractions Trace needs
// in more than one package: advisory file locks, opening a file without
// following a symbolic link, free disk space, process groups, background
// processes and a few error classifications.
//
// Each abstraction has a Unix file, which contains the system calls Trace
// has always made on Linux and macOS, and a Windows file. Where Windows
// cannot give the same guarantee, the Windows implementation returns an
// error instead of doing less than its Unix counterpart.
//
// Checks of who may access a file are the exception. On Unix they read the
// permission bits; on Windows access is decided by access control lists,
// which Trace does not read, so these checks are not made there and the
// files rely on the list they inherit from their directory:
//
//   - PrivateFile accepts every file (ChecksFileAccess is false);
//   - the daemon package does not restrict its socket to the user
//     (restrictSocket), and treats every failure to bind the socket as a
//     reason to serve the spool alone (socketUnavailable).
package platform
