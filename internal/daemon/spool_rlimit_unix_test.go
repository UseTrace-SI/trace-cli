//go:build unix

package daemon

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// TestLimitedSpoolWriteHelper runs in a child process for
// TestShortSpoolWriteKeepsNextFrame: it lowers RLIMIT_FSIZE and sends one
// frame that cannot fit, exiting 0 when the send fails as expected.
func TestLimitedSpoolWriteHelper(t *testing.T) {
	spec := os.Getenv("TRACE_TEST_LIMITED_SPOOL")
	if spec == "" {
		t.Skip("helper process only")
	}
	i := strings.LastIndexByte(spec, ':')
	dir := spec[:i]
	limit, err := strconv.ParseUint(spec[i+1:], 10, 64)
	if err != nil {
		os.Exit(2)
	}
	var rlimit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &rlimit); err != nil {
		os.Exit(2)
	}
	rlimit.Cur = limit
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &rlimit); err != nil {
		fmt.Println(err)
		os.Exit(limitedWriteSkipped)
	}
	if err := Send(dir, event.Event{Kind: event.TurnContext, Agent: "test", At: 2, Text: strings.Repeat("context ", 50)}); err == nil {
		os.Exit(limitedWriteSucceeded)
	}
	fmt.Println("limited write failed as expected")
	os.Exit(0)
}
