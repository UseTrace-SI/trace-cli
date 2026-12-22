// Package textutil provides small, allocation-light string helpers shared by
// the CLI and MCP surfaces.
package textutil

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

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
