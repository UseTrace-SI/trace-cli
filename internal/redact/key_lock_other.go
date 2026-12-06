//go:build !unix && !windows

package redact

// lockMarkerKey is a no-op where advisory file locks are unavailable. Trace
// supports macOS, Linux and Windows, which have a lock of their own; other
// platforms do not build today, since internal/platform has no file for
// them.
func lockMarkerKey(string) (func(), error) { return func() {}, nil }
