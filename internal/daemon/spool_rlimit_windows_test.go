//go:build windows

package daemon

import (
	"fmt"
	"os"
	"testing"
)

// TestLimitedSpoolWriteHelper runs in a child process for
// TestShortSpoolWriteKeepsNextFrame. Windows cannot limit the size of the
// files a process writes, so the helper reports that the case is skipped.
func TestLimitedSpoolWriteHelper(t *testing.T) {
	if os.Getenv("TRACE_TEST_LIMITED_SPOOL") == "" {
		t.Skip("helper process only")
	}
	fmt.Println("Windows has no per-process file size limit")
	os.Exit(limitedWriteSkipped)
}
