package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
)

// NonEmpty returns v when it contains non-whitespace characters, else fallback.
func NonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

// Truncate clips s to at most maxCols display columns (adding an ellipsis when clipped)
// on plain unstyled text BEFORE applying ANSI styles so escape sequences are never sliced.
func Truncate(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if maxCols == 1 {
		if lipgloss.Width(s) <= 1 {
			return s
		}
		return "…"
	}
	if lipgloss.Width(s) <= maxCols {
		return s
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if w+rw > maxCols-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	b.WriteRune('…')
	return b.String()
}

// TruncateANSI clips text that may contain ANSI SGR escape sequences to at most
// maxCols display columns without slicing escape codes or leaking open styles.
func TruncateANSI(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxCols {
		return s
	}
	if maxCols == 1 {
		return "…"
	}
	var out strings.Builder
	col := 0
	hasSGR := false
	limit := maxCols - 1
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !((s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= 'a' && s[j] <= 'z')) {
				j++
			}
			if j < len(s) {
				seq := s[i : j+1]
				out.WriteString(seq)
				if s[j] == 'm' {
					hasSGR = seq != "\x1b[0m" && seq != "\x1b[m"
				}
				i = j + 1
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := lipgloss.Width(string(r))
		if col+rw > limit {
			break
		}
		out.WriteRune(r)
		col += rw
		i += size
	}
	out.WriteRune('…')
	if hasSGR {
		out.WriteString("\x1b[0m")
	}
	return out.String()
}

// PadRight pads plain text s on the right with spaces to width display columns
// (truncating cleanly if wider). Always call BEFORE applying lipgloss styling
// so columns stay perfectly aligned without ANSI escape width inflation!
func PadRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = Truncate(s, width)
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// WrapLine splits a single line into display-width-bounded lines without breaking
// borders. ANSI-styled lines are clipped safely if they contain escape codes;
// plain lines are word-wrapped cleanly.
func WrapLine(line string, width int) []string {
	if width < 4 {
		width = 4
	}
	if line == "" {
		return []string{""}
	}
	if lipgloss.Width(line) <= width {
		return []string{line}
	}
	// If the line already contains ANSI escapes (e.g., colorized diff), preserve
	// escape integrity by soft-wrapping plain segments or keeping within width.
	if strings.ContainsRune(line, '\x1b') {
		return wrapANSILine(line, width)
	}
	var out []string
	rem := line
	for lipgloss.Width(rem) > width {
		cut := findWrapCut(rem, width)
		out = append(out, strings.TrimRight(rem[:cut], " "))
		rem = strings.TrimLeft(rem[cut:], " ")
		if rem == "" {
			break
		}
	}
	if rem != "" || len(out) == 0 {
		out = append(out, rem)
	}
	return out
}

func findWrapCut(s string, width int) int {
	w := 0
	lastSpace := -1
	lastFit := 0
	for i, r := range s {
		rw := lipgloss.Width(string(r))
		if w+rw > width {
			if lastSpace > 0 {
				return lastSpace
			}
			if lastFit > 0 {
				return lastFit
			}
			_, size := utf8.DecodeRuneInString(s[i:])
			return i + size
		}
		w += rw
		_, size := utf8.DecodeRuneInString(s[i:])
		lastFit = i + size
		if r == ' ' || r == '\t' {
			lastSpace = i + size
		}
	}
	return len(s)
}

// wrapANSILine wraps text that may include SGR escape sequences while tracking
// active style codes so wrapped continuations never leak or corrupt escapes.
func wrapANSILine(s string, width int) []string {
	var out []string
	var cur strings.Builder
	var activeSGR string
	col := 0

	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !((s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= 'a' && s[j] <= 'z')) {
				j++
			}
			if j < len(s) {
				seq := s[i : j+1]
				cur.WriteString(seq)
				if seq == "\x1b[0m" || seq == "\x1b[m" {
					activeSGR = ""
				} else if s[j] == 'm' {
					activeSGR += seq
				}
				i = j + 1
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := lipgloss.Width(string(r))
		if col+rw > width && col > 0 {
			if activeSGR != "" {
				cur.WriteString("\x1b[0m")
			}
			out = append(out, cur.String())
			cur.Reset()
			if activeSGR != "" {
				cur.WriteString(activeSGR)
			}
			col = 0
		}
		cur.WriteRune(r)
		col += rw
		i += size
	}
	if cur.Len() > 0 || len(out) == 0 {
		out = append(out, cur.String())
	}
	return out
}

// WrapText wraps a multi-line string to maxWidth columns per line.
func WrapText(text string, maxWidth int) []string {
	if maxWidth < 4 {
		maxWidth = 4
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		out = append(out, WrapLine(line, maxWidth)...)
	}
	return out
}

// MaxScroll returns the maximum valid top-line offset for totalLines inside viewHeight.
func MaxScroll(totalLines, viewHeight int) int {
	if viewHeight < 1 {
		viewHeight = 1
	}
	if totalLines <= viewHeight {
		return 0
	}
	return totalLines - viewHeight
}

// ClampScroll clamps offset into [0, MaxScroll(totalLines, viewHeight)] so pressing
// G or wheeling past the bottom never builds "scroll debt".
func ClampScroll(offset, totalLines, viewHeight int) int {
	if offset < 0 {
		return 0
	}
	maxOff := MaxScroll(totalLines, viewHeight)
	if offset > maxOff {
		return maxOff
	}
	return offset
}

// RenderWrappedViewport wraps text to width, clamps scroll offset cleanly, and
// returns the visible slice plus the clamped scroll offset and total wrapped lines.
func RenderWrappedViewport(text string, offset, width, height int) (rendered string, clamped int, total int) {
	if height < 1 {
		height = 1
	}
	lines := WrapText(text, width)
	total = len(lines)
	clamped = ClampScroll(offset, total, height)
	end := clamped + height
	if end > total {
		end = total
	}
	return strings.Join(lines[clamped:end], "\n"), clamped, total
}

// ListWindow computes the visible [start, end) slice of a scrollable list so that
// cursor is always visible inside maxRows.
func ListWindow(cursor, total, maxRows int) (start, end int) {
	if maxRows < 1 {
		maxRows = 1
	}
	if total <= 0 {
		return 0, 0
	}
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= total {
		cursor = total - 1
	}
	if cursor >= maxRows {
		start = cursor - maxRows + 1
	}
	end = start + maxRows
	if end > total {
		end = total
	}
	return start, end
}

// ClickedRow translates a terminal Y coordinate inside a scrolled list into the
// true underlying slice index: rowIdx = start + (clickY - listTop).
// Returns (index, true) when inside bounds, or (-1, false) otherwise.
func ClickedRow(clickY, listTop, start, total, maxRows int) (int, bool) {
	rel := clickY - listTop
	if rel < 0 || rel >= maxRows {
		return -1, false
	}
	idx := start + rel
	if idx < 0 || idx >= total {
		return -1, false
	}
	return idx, true
}

// SplitWidths computes balanced left and right inner panel widths for split workspaces.
func SplitWidths(totalW, leftPct, minLeft int) (leftW, rightW int) {
	leftW = totalW * leftPct / 100
	if leftW < minLeft {
		leftW = minLeft
	}
	if leftW > totalW-28 {
		leftW = max(20, totalW/2-3)
	}
	rightW = totalW - leftW - 6
	if rightW < 20 {
		rightW = 20
	}
	return leftW, rightW
}

// ShortAge renders a compact relative age from a Unix millisecond timestamp.
func ShortAge(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	d := time.Since(time.UnixMilli(ms))
	if d < 0 {
		return "now"
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// FormatBytes formats a byte count using binary IEC units.
func FormatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatSearchMeta(histN, memN, codeN int, elapsedMs int64) string {
	return fmt.Sprintf("%d history · %d brain · %d graph · %dms", histN, memN, codeN, elapsedMs)
}
