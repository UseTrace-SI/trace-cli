package textutil

import (
	"regexp"
	"strconv"
	"strings"
)

// Headings of the text that `trace resume` gives an agent. It becomes the
// first prompt of the new session, where Trace has to recognize it again.
const (
	HandoffTitle = "# Trace handoff"
	HandoffGoal  = "## Original goal"
)

// Handoff is what a prompt written by `trace resume` says about the work it
// continues.
type Handoff struct {
	Step    int64
	Session string // the Trace session ID, or ""
	Agent   string // of that session, or ""
	Goal    string // what the first of the sessions was asked for, or ""
}

var (
	handoffStep    = regexp.MustCompile(`Trace step (\d+)`)
	handoffAgent   = regexp.MustCompile(` in an? ([a-z0-9-]+) session`)
	handoffSession = regexp.MustCompile(`(?m)^Source session: ([0-9A-Z]{26})$`)
)

// ParseHandoff reads a prompt that `trace resume` wrote.
func ParseHandoff(prompt string) (Handoff, bool) {
	text := strings.ReplaceAll(strings.TrimSpace(prompt), "\r\n", "\n")
	if !strings.HasPrefix(text, HandoffTitle+"\n") {
		return Handoff{}, false
	}
	head, goal, _ := strings.Cut(text, "\n"+HandoffGoal+"\n")
	step := handoffStep.FindStringSubmatch(head)
	if step == nil {
		return Handoff{}, false
	}
	var h Handoff
	h.Step, _ = strconv.ParseInt(step[1], 10, 64)
	if m := handoffSession.FindStringSubmatch(head); m != nil {
		h.Session = m[1]
	}
	if m := handoffAgent.FindStringSubmatch(head); m != nil {
		h.Agent = m[1]
	}
	h.Goal, _, _ = strings.Cut(strings.TrimSpace(goal), "\n")
	return h, true
}
