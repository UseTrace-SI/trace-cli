// Package textutil provides small, allocation-light string helpers shared by
// the CLI and MCP surfaces.
package textutil

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// LazyMatcher compiles a fixed validation expression on first use. Each
// hook runs in a new process and should not compile every command's rules.
// Only pass constant expressions covered by tests, as with regexp.MustCompile.
func LazyMatcher(expr string) func(string) bool {
	rx := sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
	return func(s string) bool { return rx().MatchString(s) }
}

// Truncate returns the first maxRunes runes of s. It never splits a UTF-8
// sequence.
func Truncate(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

// TruncateBytes returns at most maxBytes of s, trimming a partial trailing
// rune when the cut would otherwise produce invalid UTF-8.
func TruncateBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s[:maxBytes])
	for len(b) > 0 {
		r, size := utf8.DecodeLastRune(b)
		if r != utf8.RuneError || size > 1 {
			break
		}
		b = b[:len(b)-1]
	}
	return string(b)
}

// IntentRunes caps Intent.
const IntentRunes = 100

// Intent returns a one-line summary of a prompt: the first sentence of its
// first paragraph, with whitespace collapsed and control characters
// removed, cut to IntentRunes runes (ending in "…" when cut). A sentence
// ends at ".", "?" or "!" followed by a space once at least 20 characters
// precede it, so a short opener such as "Hi." and names such as main.go
// are kept. The prompt is expected to be redacted already. For one written by
// `trace resume`, the summary is what the work was started for.
func Intent(prompt string) string {
	text := strings.TrimSpace(strings.ReplaceAll(prompt, "\r\n", "\n"))
	if h, ok := ParseHandoff(text); ok {
		text = fmt.Sprintf("Continue from step %d", h.Step)
		if h.Goal != "" {
			text += ": " + h.Goal
		}
	}
	if i := strings.Index(text, "\n\n"); i >= 0 {
		text = text[:i]
	}
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	n := 0
	for i, r := range text {
		if n >= 20 && (r == '.' || r == '?' || r == '!') && i+1 < len(text) && text[i+1] == ' ' {
			text = text[:i+1]
			break
		}
		n++
	}
	if utf8.RuneCountInString(text) > IntentRunes {
		text = strings.TrimRight(Truncate(text, IntentRunes-1), " ") + "…"
	}
	return text
}

// terminalControl matches ANSI escape sequences (CSI and OSC) and the
// characters that can rewrite or reorder a terminal line: C0 controls other
// than tab and newline, DEL, C1 controls and bidirectional overrides.
var terminalControl = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|[\x00-\x08\x0b-\x1f\x7f\u0080-\u009f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]")

// Printable removes terminal control sequences from text that somebody
// else wrote, before it is printed.
func Printable(s string) string {
	return terminalControl.ReplaceAllString(s, "")
}

// Styled is Printable for text that Trace has colored: color and style
// sequences stay, every other control sequence goes.
func Styled(s string) string {
	return terminalControl.ReplaceAllStringFunc(s, func(seq string) string {
		if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
			return seq
		}
		return ""
	})
}
