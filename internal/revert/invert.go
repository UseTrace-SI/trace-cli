// Package revert takes one recorded change back out of a text that was edited
// again afterwards. It refuses rather than guesses: the lines the change wrote
// must still be there, together, and there must be one way to remove them.
package revert

import (
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/why"
)

// Reasons a change cannot be taken out.
const (
	ReasonOverlap   = "a later edit changed these lines"
	ReasonInserted  = "a later edit added lines where these were deleted, so their place is not known"
	ReasonAmbiguous = "identical lines nearby make it unclear which ones belong to this turn"
	ReasonTooLarge  = "the text changed too much since to match its lines reliably"
)

// Conflict is a part of the change that later edits reach.
type Conflict struct {
	// Start and End are lines of the text as the change left it. End is
	// before Start when the change only deleted lines there.
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Reason string `json:"reason"`
}

// Lines is a part of the current text, both ends included. End is before
// Start where lines are only put back.
type Lines struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Result is a text without the change.
type Result struct {
	Text string
	// Lines are the parts of the current text that change.
	Lines []Lines
	// Removed and Restored count the lines taken out and put back.
	Removed, Restored int
	// Adjacent is true when a later edit is directly next to the change.
	Adjacent bool
}

type block struct{ beforeStart, beforeEnd, afterStart, afterEnd int }

// Invert removes the change before→after from current. later holds the
// recorded states between after and current, oldest first; following them one
// by one places repeated lines better than comparing the two ends.
func Invert(before, after string, later []string, current string) (Result, []Conflict) {
	if current == after {
		b, a := splitLines(before), splitLines(after)
		pairs, ok := why.Align(b, a, false)
		if !ok {
			return Result{Text: before, Lines: []Lines{{1, len(a)}}, Removed: len(a), Restored: len(b)}, nil
		}
		r := Result{Text: before}
		for _, bl := range blocks(pairs, len(b)) {
			r.Lines = append(r.Lines, Lines{bl.afterStart + 1, bl.afterEnd})
			r.Removed += bl.afterEnd - bl.afterStart
			r.Restored += bl.beforeEnd - bl.beforeStart
		}
		return r, nil
	}
	states := append(append([]string{after}, later...), current)
	var results []Result
	var conflicts []Conflict
	aligned := false
	for _, turnFromEnd := range []bool{false, true} {
		for _, laterFromEnd := range []bool{false, true} {
			r, c, ok := invertAligned(before, states, turnFromEnd, laterFromEnd)
			if !ok {
				continue
			}
			aligned = true
			if len(c) > 0 {
				if conflicts == nil {
					conflicts = c
				}
				continue
			}
			if !slices.ContainsFunc(results, func(o Result) bool { return o.Text == r.Text }) {
				results = append(results, r)
			}
		}
	}
	switch {
	case !aligned:
		return Result{}, []Conflict{{Start: 1, End: len(splitLines(after)), Reason: ReasonTooLarge}}
	case len(results) == 1:
		return results[0], nil
	case len(results) == 0:
		return Result{}, conflicts
	}
	return Result{}, ambiguous(before, after)
}

func ambiguous(before, after string) []Conflict {
	b, a := splitLines(before), splitLines(after)
	pairs, _ := why.Align(b, a, false)
	var out []Conflict
	for _, bl := range blocks(pairs, len(b)) {
		out = append(out, Conflict{Start: bl.afterStart + 1, End: bl.afterEnd, Reason: ReasonAmbiguous})
	}
	return out
}

func invertAligned(before string, states []string, turnFromEnd, laterFromEnd bool) (r Result, conflicts []Conflict, ok bool) {
	b, a, cur := splitLines(before), splitLines(states[0]), splitLines(states[len(states)-1])
	pairs, ok := why.Align(b, a, turnFromEnd)
	if !ok {
		return r, nil, false
	}
	// at[i] is where line i of the changed text is now, or -1.
	at := make([]int, len(a))
	for i := range at {
		at[i] = i
	}
	for i := 1; i < len(states); i++ {
		next, ok := why.Align(splitLines(states[i-1]), splitLines(states[i]), laterFromEnd)
		if !ok {
			return r, nil, false
		}
		moved := map[int]int{}
		for to, from := range next {
			if from >= 0 {
				moved[from] = to
			}
		}
		for line, old := range at {
			if to, found := moved[old]; found {
				at[line] = to
			} else {
				at[line] = -1
			}
		}
	}
	var out strings.Builder
	done := 0
	for _, bl := range blocks(pairs, len(b)) {
		start, end, reason := locate(bl, at, len(cur))
		if reason != "" {
			conflicts = append(conflicts, Conflict{Start: bl.afterStart + 1, End: bl.afterEnd, Reason: reason})
			continue
		}
		if start < 0 { // a later edit already took these lines out
			continue
		}
		if start < done {
			conflicts = append(conflicts, Conflict{Start: bl.afterStart + 1, End: bl.afterEnd, Reason: ReasonOverlap})
			continue
		}
		left, right := position(bl.afterStart-1, at, len(cur)), position(bl.afterEnd, at, len(cur))
		r.Adjacent = r.Adjacent || left != start-1 || right != end
		out.WriteString(strings.Join(cur[done:start], ""))
		out.WriteString(strings.Join(b[bl.beforeStart:bl.beforeEnd], ""))
		done = end
		r.Lines = append(r.Lines, Lines{start + 1, end})
		r.Removed += end - start
		r.Restored += bl.beforeEnd - bl.beforeStart
	}
	out.WriteString(strings.Join(cur[done:], ""))
	r.Text = out.String()
	if len(conflicts) == 0 && !joinsLines(r.Text, b, cur) {
		conflicts = append(conflicts, Conflict{Start: len(a), End: len(a), Reason: ReasonOverlap})
	}
	return r, conflicts, true
}

// position is where line i of the changed text is now. The ends of the file
// count as lines just outside it.
func position(i int, at []int, currentLines int) int {
	switch {
	case i < 0:
		return -1
	case i >= len(at):
		return currentLines
	case at[i] < 0:
		return -2
	}
	return at[i]
}

// locate finds a block in the current text. start is negative when the block
// only added lines and all of them are already gone.
func locate(bl block, at []int, currentLines int) (start, end int, reason string) {
	if bl.afterStart == bl.afterEnd {
		left, right := position(bl.afterStart-1, at, currentLines), position(bl.afterStart, at, currentLines)
		if left == -2 || right == -2 {
			return 0, 0, ReasonOverlap
		}
		if right != left+1 {
			return 0, 0, ReasonInserted
		}
		return right, right, ""
	}
	missing := 0
	for i := bl.afterStart; i < bl.afterEnd; i++ {
		if at[i] < 0 {
			missing++
		} else if missing == 0 && at[i] != at[bl.afterStart]+i-bl.afterStart {
			return 0, 0, ReasonOverlap
		}
	}
	if missing == bl.afterEnd-bl.afterStart && bl.beforeStart == bl.beforeEnd {
		return -1, -1, ""
	}
	if missing > 0 {
		return 0, 0, ReasonOverlap
	}
	return at[bl.afterStart], at[bl.afterStart] + bl.afterEnd - bl.afterStart, ""
}

// joinsLines reports whether every line of text is a whole line of one of its
// sources. A line without a final newline can otherwise end up in the middle
// and run into the next one.
func joinsLines(text string, sources ...[]string) bool {
	known := map[string]bool{}
	for _, lines := range sources {
		for _, line := range lines {
			known[line] = true
		}
	}
	for _, line := range splitLines(text) {
		if !known[line] {
			return false
		}
	}
	return true
}

// blocks lists the differing parts, given for each line of the changed text
// the line it came from.
func blocks(pairs []int, beforeLines int) []block {
	var out []block
	b, a := 0, 0
	add := func(beforeEnd, afterEnd int) {
		if beforeEnd > b || afterEnd > a {
			out = append(out, block{b, beforeEnd, a, afterEnd})
		}
	}
	for i, from := range pairs {
		if from >= 0 {
			add(from, i)
			b, a = from+1, i+1
		}
	}
	add(beforeLines, len(pairs))
	return out
}

func splitLines(s string) []string {
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// Similar reports whether two texts share at least half of their lines, which
// is how a file that was moved and edited in one turn is recognised.
func Similar(a, b string) bool {
	x, y := splitLines(a), splitLines(b)
	if len(x) == 0 || len(y) == 0 {
		return false
	}
	pairs, ok := why.Align(x, y, false)
	if !ok {
		return false
	}
	same := 0
	for _, from := range pairs {
		if from >= 0 {
			same++
		}
	}
	return 2*same >= max(len(x), len(y))
}
