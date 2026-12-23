package revert

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func text(lines ...string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func TestInvert(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		before, after, current string
		later                  []string
		want                   string
		reason                 string
		adjacent               bool
	}{
		{name: "untouched since", before: text("a", "b"), after: text("a", "x", "b"), current: text("a", "x", "b"), want: text("a", "b")},
		{name: "later edit elsewhere", before: text("a", "b", "c", "d"), after: text("a", "x", "c", "d"), current: text("a", "x", "c", "human"), want: text("a", "b", "c", "human")},
		{name: "later edit above moves the lines", before: text("a", "b", "c"), after: text("a", "x", "c"), current: text("new", "new2", "a", "x", "c"), want: text("new", "new2", "a", "b", "c")},
		{name: "later edit right after an added block", before: text("a"), after: text("a", "x", "y"), current: text("a", "x", "y", "human"), want: text("a", "human"), adjacent: true},
		{name: "function appended after the turn's function", before: text("func a() {", "}"), after: text("func a() {", "}", "", "func b() {", "}"),
			current: text("func a() {", "}", "", "func b() {", "}", "", "func c() {", "}"), want: text("func a() {", "}", "", "func c() {", "}"), adjacent: true},
		{name: "later edit changed the same line", before: text("a", "b", "c"), after: text("a", "x", "c"), current: text("a", "x2", "c"), reason: ReasonOverlap},
		{name: "later edit inside the block", before: text("a", "z"), after: text("a", "x", "y", "z"), current: text("a", "x", "human", "y", "z"), reason: ReasonOverlap},
		{name: "part of the block was removed", before: text("a", "z"), after: text("a", "x", "y", "z"), current: text("a", "x", "z"), reason: ReasonOverlap},
		{name: "added lines already removed", before: text("a", "z"), after: text("a", "x", "z"), current: text("a", "z", "human"), want: text("a", "z", "human")},
		{name: "deleted lines come back", before: text("a", "b", "c", "d"), after: text("a", "d"), current: text("a", "d", "human"), want: text("a", "b", "c", "d", "human")},
		{name: "text added where lines were deleted", before: text("a", "b", "c"), after: text("a", "c"), current: text("a", "human", "c"), reason: ReasonInserted},
		{name: "neighbour of deleted lines changed", before: text("a", "b", "c"), after: text("a", "c"), current: text("a2", "c"), reason: ReasonOverlap},
		{name: "two blocks, one conflicts", before: text("a", "b", "c", "d", "e"), after: text("x", "b", "c", "d", "y"), current: text("x", "b", "c", "d", "human"), reason: ReasonOverlap},
		{name: "a copy with other text between", before: text("a"), after: text("a", "dup"), current: text("a", "dup", "human", "dup"), reason: ReasonAmbiguous},
		{name: "a copy right next to it", before: text("a", "b"), after: text("a", "dup", "b"), current: text("a", "dup", "dup", "b"), want: text("a", "dup", "b"), adjacent: true},
		{name: "history places a repeated line", before: text("a"), after: text("a", "dup"),
			later: []string{text("a", "dup", "human")}, current: text("a", "dup", "human", "dup"), want: text("a", "human", "dup"), adjacent: true},
		{name: "windows line endings", before: "a\r\nb\r\nc\r\n", after: "a\r\nx\r\nc\r\n", current: "a\r\nx\r\nc\r\nhuman\r\n", want: "a\r\nb\r\nc\r\nhuman\r\n"},
		{name: "no newline at the end", before: "a\nb", after: "a\nx", current: "human\na\nx", want: "human\na\nb"},
		{name: "text after an old last line without newline", before: "a\nb", after: "a\nx\n", current: "a\nx\nhuman\n", reason: ReasonOverlap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, conflicts := Invert(tc.before, tc.after, tc.later, tc.current)
			if tc.reason != "" {
				if len(conflicts) == 0 || conflicts[0].Reason != tc.reason {
					t.Fatalf("got %q, conflicts %+v; want %q", got.Text, conflicts, tc.reason)
				}
				return
			}
			if len(conflicts) > 0 || got.Text != tc.want || got.Adjacent != tc.adjacent {
				t.Fatalf("got %q (adjacent %t), conflicts %+v; want %q", got.Text, got.Adjacent, conflicts, tc.want)
			}
			checkLines(t, tc.current, got)
		})
	}
}

// checkLines checks that got.Lines are the lines of current that are gone from
// the result, and the places where lines came back.
func checkLines(t *testing.T, current string, got Result) {
	t.Helper()
	cur, out := splitLines(current), splitLines(got.Text)
	kept, removed, at := []string{}, 0, 0
	for _, l := range got.Lines {
		if l.Start <= at || l.End < l.Start-1 || l.End > len(cur) {
			t.Fatalf("lines %+v of %d", got.Lines, len(cur))
		}
		kept = append(kept, cur[at:l.Start-1]...)
		removed, at = removed+l.End-l.Start+1, max(at, l.End)
	}
	kept = append(kept, cur[at:]...)
	if removed != got.Removed || len(out) != len(kept)+got.Restored {
		t.Fatalf("lines %+v remove %d of %q, want %d removed and %d restored in %q", got.Lines, removed, current, got.Removed, got.Restored, got.Text)
	}
	for _, line := range out {
		if len(kept) > 0 && line == kept[0] {
			kept = kept[1:]
		}
	}
	if len(kept) > 0 {
		t.Fatalf("lines %+v of %q leave %q, which is not in %q", got.Lines, current, kept, got.Text)
	}
}

// Random changes with a known answer: whenever a result is given, it is the
// text with the later edit and without the turn.
func TestInvertNeverReturnsAWrongText(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	solved := 0
	for n := range 4000 {
		vocabulary := 1000 // distinct lines
		if n%2 == 0 {
			vocabulary = 4 // mostly repeated lines
		}
		line := func() string { return fmt.Sprint("line ", r.IntN(vocabulary)) }
		base := make([]string, 4+r.IntN(12))
		for i := range base {
			base[i] = line()
		}
		edit := func(from, to int) (int, int, []string) {
			start := from + r.IntN(to-from+1)
			end := start + r.IntN(min(3, to-start+1))
			added := make([]string, r.IntN(3))
			for i := range added {
				added[i] = line()
			}
			return start, end, added
		}
		half := len(base) / 2
		s1, e1, add1 := edit(0, half-1)
		s2, e2, add2 := edit(half+1, len(base))
		if n%4 >= 2 { // the turn may also be the edit further down
			s1, e1, add1, s2, e2, add2 = s2, e2, add2, s1, e1, add1
		}
		build := func(turn, human bool) string {
			var out []string
			for i := 0; i <= len(base); i++ {
				if turn && i == s1 {
					out = append(out, add1...)
				}
				if human && i == s2 {
					out = append(out, add2...)
				}
				if i < len(base) && !(turn && i >= s1 && i < e1) && !(human && i >= s2 && i < e2) {
					out = append(out, base[i])
				}
			}
			return text(out...)
		}
		got, conflicts := Invert(build(false, false), build(true, false), nil, build(true, true))
		if len(conflicts) > 0 {
			continue
		}
		solved++
		if want := build(false, true); got.Text != want {
			t.Fatalf("case %d:\nbase %q\nturn %q\nnow  %q\ngot  %q\nwant %q", n, build(false, false), build(true, false), build(true, true), got.Text, want)
		}
		checkLines(t, build(true, true), got)
	}
	if solved < 3900 {
		t.Fatalf("only %d of 4000 separate edits could be taken apart", solved)
	}
}
