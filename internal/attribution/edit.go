package attribution

import (
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/why"
)

// Edit is one recorded change of a file.
type Edit struct {
	Path          string
	Before, After string
	// Line is where the line stood right after the change.
	Line int
	At   int64
}

// TurnEdit finds the change by which a turn added a line with this text to a
// file. It returns nil when no recorded change shows it, and when two places
// of the change fit, because then nothing says which one it was.
func TurnEdit(db Querier, blobs *blob.Store, root, turnID, path, text string) (*Edit, error) {
	w := newWalker(db, blobs, root)
	changes, err := w.fileChanges(path)
	if err != nil {
		return nil, err
	}
	var last change
	for _, ch := range changes { // the newest first
		if ch.turnID != turnID || ch.before == last.before && ch.after == last.after {
			continue
		}
		last = ch
		before, err := w.text(ch.before)
		if err != nil {
			return nil, err
		}
		after, err := w.text(ch.after)
		if err != nil {
			return nil, err
		}
		if before.truncated || after.truncated {
			return nil, nil
		}
		if line, places := addedLine(before.text, after.text, text); places == 1 {
			return &Edit{Path: path, Before: before.text, After: after.text, Line: line, At: ch.at}, nil
		} else if places > 1 {
			return nil, nil
		}
	}
	return nil, nil
}

// addedLine looks for a line among those that after has and before does not.
// places counts the separate parts of the change that have one.
func addedLine(before, after, text string) (line, places int) {
	mapped, current := why.MapLines(before, after), splitLines(after)
	for _, same := range []func(a, b string) bool{
		func(a, b string) bool { return strings.TrimSuffix(a, "\r") == b },
		func(a, b string) bool { return withoutSpace(a) == withoutSpace(b) },
	} {
		for i, counted := 0, false; i < len(current) && i < len(mapped); i++ {
			if mapped[i].Line != 0 {
				counted = false // the next added line starts another part
				continue
			}
			if !counted && same(current[i], text) {
				counted = true
				line, places = i+1, places+1
			}
		}
		if places > 0 {
			break
		}
	}
	return line, places
}

func withoutSpace(s string) string { return strings.Join(strings.Fields(s), "") }
