package explain

import (
	"fmt"
	"strings"
	"testing"
)

func TestChangeAt(t *testing.T) {
	const before = "one\ntwo\nthree\nfour\n"
	numbered := func(prefix string, n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "%s%d\n", prefix, i+1)
		}
		return b.String()
	}
	for _, tc := range []struct {
		name          string
		before, after string
		line          int
		want          string
	}{
		{"replaced", before, "one\nTWO\nthree\nfour\n", 2, "2 -two +TWO"},
		{"added", before, "one\ntwo\nnew\nthree\nfour\n", 3, "3 +new"},
		{"at the start", before, "new\none\ntwo\nthree\nfour\n", 1, "1 +new"},
		{"at the end", before, before + "five\nsix\n", 6, "5 +five +six"},
		{"the whole block", before, "one\nA\nB\nfour\n", 3, "2 -two -three +A +B"},
		{"a new file", "", "a\nb\n", 2, "1 +a +b"},
		{"only its part of the change", before, "ONE\ntwo\nthree\nFOUR\n", 4, "4 -four +FOUR"},
		{"other line endings", "one\r\ntwo\r\n", "one\r\nTWO\r\n", 2, "2 -two +TWO"},
		{"not changed", before, "one\nTWO\nthree\nfour\n", 3, ""},
		{"outside", before, before, 9, ""},
		{"a long one keeps the line in view", "", numbered("l", 60), 40, "33 +l33 +l34 +l35 +l36 +l37 +l38 +l39 +l40 +l41 +l42 +l43 +l44 +l45 +l46 46 more"},
		{"the start of a long one", "", numbered("l", 60), 2, "1 +l1 +l2 +l3 +l4 +l5 +l6 +l7 +l8 +l9 +l10 +l11 +l12 +l13 +l14 46 more"},
		{"the end of a long one", "", numbered("l", 60), 60, "47 +l47 +l48 +l49 +l50 +l51 +l52 +l53 +l54 +l55 +l56 +l57 +l58 +l59 +l60 46 more"},
		{"much removed", numbered("l", 20) + "end\n", "new\nend\n", 1, "1 -l1 -l2 -l3 -l4 -l5 -l6 -l7 -l8 +new 12 more"},
	} {
		got := ""
		if c := changeAt(tc.before, tc.after, tc.line); c != nil {
			got = fmt.Sprint(c.StartLine)
			for _, l := range c.Removed {
				got += " -" + l
			}
			for _, l := range c.Added {
				got += " +" + l
			}
			if c.Omitted > 0 {
				got += fmt.Sprintf(" %d more", c.Omitted)
			}
		}
		if got != tc.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

// Secrets stay out of the lines that are shown, also when they span several,
// and a line of a generated file does not fill the screen.
func TestShownLines(t *testing.T) {
	const key = "AKIAABCDEFGHIJKLMNOP"
	body := strings.Repeat("MIIEvQIBADANBgkqhkiG9w0BAQEFAASC", 2)
	text := "id = \"" + key + "\"\n-----BEGIN PRIVATE KEY-----\n" + body + "\n-----END PRIVATE KEY-----\n" + strings.Repeat("é", maxLine+1) + "\nlast\n"
	got := shown(text)
	if len(got) != 6 || got[5] != "last" {
		t.Fatalf("the lines moved: %q", got)
	}
	if all := strings.Join(got, "\n"); strings.Contains(all, key) || strings.Contains(all, body[:20]) {
		t.Errorf("a secret is shown:\n%s", all)
	}
	if got[4] != strings.Repeat("é", maxLine)+"…" {
		t.Errorf("a long line: %d bytes", len(got[4]))
	}
	c := changeAt("a\n", "a\n"+text, 2)
	if c == nil || strings.Contains(strings.Join(c.Added, "\n"), body[:20]) || strings.Contains(strings.Join(c.Added, "\n"), key) {
		t.Errorf("a secret is in the change: %+v", c)
	}
}
