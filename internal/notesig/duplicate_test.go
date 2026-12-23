package notesig

import (
	"strings"
	"testing"
)

func TestDecodeRejectsANameGivenTwice(t *testing.T) {
	for note, ok := range map[string]bool{
		`{"a":1,"b":{"a":1},"c":[{"a":1},{"a":2}],"A":1}`: true,
		`{"a":1,"a":1}`:              false,
		`{"a":1,"\u0061":2}`:         false,
		`{"b":{"a":1,"c":[],"a":2}}`: false,
		`{"b":[1,{"a":1,"a":2}]}`:    false,
	} {
		_, err := decode([]byte(note))
		if (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "twice") {
			t.Errorf("%s: %v", note, err)
		}
	}
}
