package tui

import "strings"

// DiffView holds colorized unified diff lines and the line indices of @@ hunks
// for fast n / N hunk navigation.
type DiffView struct {
	Lines     []string
	HunkLines []int
}

// BuildDiffView colorizes a unified diff using th and records hunk positions.
func BuildDiffView(raw string, th Theme) DiffView {
	if strings.TrimSpace(raw) == "" {
		return DiffView{}
	}
	rawLines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	var hunks []int
	for i, line := range rawLines {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			lines = append(lines, th.Title.Render(line))
		case strings.HasPrefix(line, "@@"):
			hunks = append(hunks, i)
			lines = append(lines, th.Hunk.Render(line))
		case strings.HasPrefix(line, "+"):
			lines = append(lines, th.Add.Render(line))
		case strings.HasPrefix(line, "-"):
			lines = append(lines, th.Del.Render(line))
		default:
			lines = append(lines, line)
		}
	}
	return DiffView{Lines: lines, HunkLines: hunks}
}

// BuildWrappedDiffView colorizes a unified diff wrapped to width display columns
// so HunkLines map 1:1 to wrapped viewport scroll offsets for n / N navigation.
func BuildWrappedDiffView(raw string, th Theme, width int) DiffView {
	dv := BuildDiffView(raw, th)
	if len(dv.Lines) == 0 {
		return dv
	}
	if width < 4 {
		width = 4
	}
	hunkSet := make(map[int]bool, len(dv.HunkLines))
	for _, idx := range dv.HunkLines {
		hunkSet[idx] = true
	}
	wrapped := make([]string, 0, len(dv.Lines))
	wrappedHunks := make([]int, 0, len(dv.HunkLines))
	for i, line := range dv.Lines {
		if hunkSet[i] {
			wrappedHunks = append(wrappedHunks, len(wrapped))
		}
		wrapped = append(wrapped, WrapLine(line, width)...)
	}
	return DiffView{Lines: wrapped, HunkLines: wrappedHunks}
}

// ColorizeDiff returns a single newline-joined colorized unified diff string.
func ColorizeDiff(raw string, th Theme) string {
	dv := BuildDiffView(raw, th)
	return strings.Join(dv.Lines, "\n")
}

// NextHunk returns the line offset of the next @@ hunk strictly after currentOffset,
// wrapping to the first hunk if none remains.
func (d DiffView) NextHunk(currentOffset int) int {
	if len(d.HunkLines) == 0 {
		return currentOffset
	}
	for _, line := range d.HunkLines {
		if line > currentOffset {
			return line
		}
	}
	return d.HunkLines[0]
}

// PrevHunk returns the line offset of the previous @@ hunk strictly before currentOffset,
// wrapping to the last hunk if already at or before the first.
func (d DiffView) PrevHunk(currentOffset int) int {
	if len(d.HunkLines) == 0 {
		return currentOffset
	}
	for i := len(d.HunkLines) - 1; i >= 0; i-- {
		if d.HunkLines[i] < currentOffset {
			return d.HunkLines[i]
		}
	}
	return d.HunkLines[len(d.HunkLines)-1]
}
