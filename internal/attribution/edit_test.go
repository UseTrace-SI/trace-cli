package attribution

import "testing"

// TurnEdit finds the recorded change that brought a line in. It gives no
// answer when it would have to guess.
func TestTurnEdit(t *testing.T) {
	const (
		start  = "a\nb\nc\n"
		one    = "a\nb\nretry(3)\nc\n"
		two    = "a\nb\nretry(5)\nc\n"
		person = "a\nb\nretry(5)\nc\nd\n"
		three  = "x\na\nb\nretry(5)\nc\nd\nlog()\n"
	)
	db, blobs := historyFixture(t, map[string]string{"f.go": start}, []recordedOp{
		{"t1", start, one, 10},
		{"t1", one, two, 11},
		{"", two, person, 12},
		{"t2", person, three, 13},
		{"t3", three, three + "log()\nend\nlog()\n", 14},
	})
	for _, tc := range []struct {
		name, turn, path, text string
		after                  string // the file right after the change, "" for no answer
		line                   int
	}{
		{"the newest of two edits", "t1", "f.go", "retry(5)", two, 3},
		{"a line that the same turn replaced", "t1", "f.go", "retry(3)", one, 3},
		{"the same but for its indentation", "t1", "f.go", "    retry( 5 )", two, 3},
		{"another turn", "t2", "f.go", "retry(5)", "", 0},
		{"its own line", "t2", "f.go", "x", three, 1},
		{"a line that was there before", "t1", "f.go", "b", "", 0},
		{"a line of a person", "t1", "f.go", "d", "", 0},
		{"a line nobody wrote", "t1", "f.go", "nothing like it", "", 0},
		{"another file", "t1", "g.go", "retry(5)", "", 0},
		{"no such turn", "t9", "f.go", "retry(5)", "", 0},
		{"twice in one added block", "t3", "f.go", "log()", three + "log()\nend\nlog()\n", 8},
	} {
		got, err := TurnEdit(db, blobs, "", tc.turn, tc.path, tc.text)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got == nil {
			got = &Edit{}
		}
		if got.After != tc.after || got.Line != tc.line {
			t.Errorf("%s: line %d of %q; want line %d of %q", tc.name, got.Line, got.After, tc.line, tc.after)
		}
	}

	// The same line in two separate places of one change.
	db, blobs = historyFixture(t, map[string]string{"f.go": start}, []recordedOp{{"t1", start, "log()\na\nb\nlog()\nc\n", 10}})
	if got, err := TurnEdit(db, blobs, "", "t1", "f.go", "log()"); err != nil || got != nil {
		t.Errorf("two places fit, and one was chosen: %+v %v", got, err)
	}
}
