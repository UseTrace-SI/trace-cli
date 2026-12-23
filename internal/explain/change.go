package explain

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/UseTrace-SI/trace-cli/internal/why"
)

// Change is the edit that put the line there.
type Change struct {
	// By is turn (as recorded), commit, or uncommitted (compared with HEAD).
	By   string `json:"by"`
	File string `json:"file"`
	// StartLine is where Added begins in the file after the change.
	StartLine int      `json:"start_line"`
	Removed   []string `json:"removed"`
	Added     []string `json:"added"`
	// Omitted counts lines of a long change that were left out.
	Omitted int `json:"omitted_lines,omitempty"`
}

const (
	maxRemoved = 8
	maxAdded   = 14
	maxLine    = 500
)

// changeAt returns the part of a change that added a line, or nil when the
// line was there before.
func changeAt(before, after string, line int) *Change {
	a, b := splitLines(before), splitLines(after)
	if line < 1 || line > len(b) {
		return nil
	}
	aligned, ok := why.Align(a, b, false)
	if !ok || aligned[line-1] >= 0 {
		return nil
	}
	first, last := line-1, line-1
	for first > 0 && aligned[first-1] < 0 {
		first--
	}
	for last+1 < len(b) && aligned[last+1] < 0 {
		last++
	}
	from, to := 0, len(a)
	if first > 0 {
		from = aligned[first-1] + 1
	}
	if last+1 < len(b) {
		to = aligned[last+1]
	}
	a, b = shown(before), shown(after)
	c := &Change{StartLine: first + 1, Removed: slices.Clone(a[from:max(from, to)]), Added: slices.Clone(b[first : last+1])}
	if n := len(c.Removed); n > maxRemoved {
		c.Removed, c.Omitted = c.Removed[:maxRemoved], n-maxRemoved
	}
	if n := len(c.Added); n > maxAdded {
		skip := min(max(0, line-1-first-maxAdded/2), n-maxAdded)
		c.Added, c.StartLine, c.Omitted = c.Added[skip:skip+maxAdded], c.StartLine+skip, c.Omitted+n-maxAdded
	}
	return c
}

// shown is a file as the answer may show it: without secrets, which can span
// lines, and with the rest of a very long line left out.
func shown(text string) []string {
	lines := splitLines(redact.Redactor{}.LineText(text))
	for i, line := range lines {
		lines[i] = clip(line, maxLine)
	}
	return lines
}

func clip(s string, n int) string {
	if short := textutil.Truncate(s, n); short != s {
		return short + "…"
	}
	return s
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
}

// addChange looks for the edit of the turn first. It shows what this author
// did; a commit can hold the work of several.
func (a *Answer) addChange(ctx context.Context, s *Source, p Place, o attribution.Origin, at gitx.BlameLine) error {
	if id := a.Origin.TurnID; id != "" && !s.NotesOnly {
		path := p.File
		if o.Path != "" {
			path = o.Path
		} else if at.Path != "" {
			path = at.Path
		}
		edit, err := attribution.TurnEdit(s.Engine.DB, s.Engine.Blobs, s.Root, id, path, p.Code())
		if err != nil {
			return err
		}
		if edit != nil {
			if a.Change = changeAt(edit.Before, edit.After, edit.Line); a.Change != nil {
				a.Change.By, a.Change.File = "turn", edit.Path
				return nil
			}
		}
	}
	var err error
	if at.Commit != "" {
		a.Change, err = commitChange(ctx, s.Root, at)
	} else if a.Checkout.Head != "" {
		var before string
		if before, err = fileAt(ctx, s.Root, a.Checkout.Head, p.File); err == nil {
			if a.Change = changeAt(before, p.Text, p.Line); a.Change != nil {
				a.Change.By, a.Change.File = "uncommitted", p.File
			}
		}
	}
	if err != nil {
		return err
	}
	if a.Change == nil {
		a.miss("change", "no recorded edit or commit shows how this line came in", "")
	}
	return nil
}

// commitChange compares a commit with its first parent where the line came in.
func commitChange(ctx context.Context, root string, at gitx.BlameLine) (*Change, error) {
	commit, err := gitx.ReadCommit(root, at.Commit)
	if err != nil {
		return nil, err
	}
	after, err := fileAt(ctx, root, at.Commit, at.Path)
	if err != nil {
		return nil, err
	}
	var before string
	if len(commit.Parents) > 0 {
		former := at.Path
		if len(commit.Parents) == 1 {
			changed, err := gitx.ChangedPaths(root, at.Commit)
			if err != nil {
				return nil, err
			}
			for _, c := range changed {
				if c.Path == at.Path && c.OldPath != "" {
					former = c.OldPath
				}
			}
		}
		if before, err = fileAt(ctx, root, commit.Parents[0], former); err != nil {
			return nil, err
		}
	}
	c := changeAt(before, after, at.Line)
	if c != nil {
		c.By, c.File = "commit", at.Path
	}
	return c, nil
}

// fileAt reads a file of a commit, "" when it has none.
func fileAt(ctx context.Context, root, sha, path string) (string, error) {
	b, truncated, err := gitx.RegularFile(ctx, root, sha, path, attribution.MaxTextBytes)
	if errors.Is(err, gitx.ErrNoFile) {
		return "", nil
	}
	if err == nil && truncated {
		err = errors.New("the file is too large to compare")
	}
	return string(b), err
}
