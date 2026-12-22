package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

// gapWindow is how far back trace status and trace doctor look for gaps in
// the recording.
const gapWindow = 7 * 24 * time.Hour

const noPrompt = "(prompt not recorded)"

func recentGaps(e *engine.Engine) (engine.Gaps, error) {
	return e.Gaps(time.Now().Add(-gapWindow).UnixMilli())
}

// lostEvents says how many events were not recorded because of an error.
func lostEvents(spool daemon.SpoolHealth) string {
	text := fmt.Sprintf("%s could not be recorded, the last on %s", count(int(spool.Failed), "event"), spool.LastFailure.Format("2006-01-02 15:04"))
	if spool.LastError != "" {
		text += ": " + spool.LastError
	}
	return text
}

// unstoredText names files whose content is not recorded.
func unstoredText(files []engine.Unstored) string {
	const most = 10
	var names []string
	for i, file := range files {
		if i == most {
			names = append(names, fmt.Sprintf("%d more", len(files)-most))
			break
		}
		names = append(names, file.String())
	}
	return strings.Join(names, ", ")
}

// gapText lists what a recording is missing, or is empty when nothing is.
func gapText(g engine.Gaps) string {
	var parts []string
	for _, gap := range []struct {
		n          int
		noun, what string
	}{
		{g.Prompts, "turn", "without a prompt"},
		{g.Unwatched, "file", "changed while Trace was not running"},
		{g.Unreported, "file", "changed during a turn without a matching tool call"},
		{g.Contested, "file", "changed by either of two sessions"},
		{g.Unstored, "file", "too large or not readable"},
	} {
		if gap.n > 0 {
			parts = append(parts, count(gap.n, gap.noun)+" "+gap.what)
		}
	}
	return strings.Join(parts, "; ")
}
