package tui

import (
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// TextInput is a value-typed, cursor-aware single-line editor supporting full
// cursor navigation, word deletion, kill-to-start, delete-forward, and safe
// bracketed paste without any external third-party input library.
type TextInput struct {
	Value string
	Pos   int // rune index in [0, len([]rune(Value))]
}

// Set replaces Value and places the cursor at the end.
func (t *TextInput) Set(v string) {
	t.Value = sanitizeSingleLine(v)
	t.Pos = len([]rune(t.Value))
}

// Clear empties Value and resets cursor to 0.
func (t *TextInput) Clear() {
	t.Value = ""
	t.Pos = 0
}

// Clamp ensures Pos stays within [0, runeLen].
func (t *TextInput) Clamp() {
	n := len([]rune(t.Value))
	if t.Pos < 0 {
		t.Pos = 0
	}
	if t.Pos > n {
		t.Pos = n
	}
}

// Insert inserts sanitized text at the current cursor position.
func (t *TextInput) Insert(s string) {
	clean := sanitizeSingleLine(s)
	if clean == "" {
		return
	}
	runes := []rune(t.Value)
	t.Clamp()
	ins := []rune(clean)
	out := make([]rune, 0, len(runes)+len(ins))
	out = append(out, runes[:t.Pos]...)
	out = append(out, ins...)
	out = append(out, runes[t.Pos:]...)
	t.Value = string(out)
	t.Pos += len(ins)
}

// HandleKey processes cursor movement, editing, and character/paste insertion.
// Returns changed=true if Value changed and handled=true if the key was consumed.
func (t *TextInput) HandleKey(msg tea.KeyMsg) (changed bool, handled bool) {
	t.Clamp()
	runes := []rune(t.Value)

	switch msg.Type {
	case tea.KeyLeft, tea.KeyCtrlB:
		if t.Pos > 0 {
			t.Pos--
		}
		return false, true
	case tea.KeyRight, tea.KeyCtrlF:
		if t.Pos < len(runes) {
			t.Pos++
		}
		return false, true
	case tea.KeyHome, tea.KeyCtrlA:
		t.Pos = 0
		return false, true
	case tea.KeyEnd, tea.KeyCtrlE:
		t.Pos = len(runes)
		return false, true
	case tea.KeyBackspace:
		if t.Pos > 0 {
			out := append(runes[:t.Pos-1], runes[t.Pos:]...)
			t.Value = string(out)
			t.Pos--
			return true, true
		}
		return false, true
	case tea.KeyDelete, tea.KeyCtrlD:
		if t.Pos < len(runes) {
			out := append(runes[:t.Pos], runes[t.Pos+1:]...)
			t.Value = string(out)
			return true, true
		}
		return false, true
	case tea.KeyCtrlW:
		if t.Pos == 0 {
			return false, true
		}
		i := t.Pos
		for i > 0 && unicode.IsSpace(runes[i-1]) {
			i--
		}
		for i > 0 && !unicode.IsSpace(runes[i-1]) {
			i--
		}
		out := append(runes[:i], runes[t.Pos:]...)
		t.Value = string(out)
		t.Pos = i
		return true, true
	case tea.KeyCtrlU:
		if t.Pos > 0 {
			t.Value = string(runes[t.Pos:])
			t.Pos = 0
			return true, true
		}
		return false, true
	case tea.KeySpace:
		t.Insert(" ")
		return true, true
	case tea.KeyRunes:
		if len(msg.Runes) > 0 {
			t.Insert(string(msg.Runes))
			return true, true
		}
		return false, false
	default:
		return false, false
	}
}

// Render displays the input with a visible cursor block (when focused) windowed
// cleanly to maxWidth runes so long queries never overflow box borders.
func (t TextInput) Render(th Theme, placeholder string, maxWidth int, focused bool) string {
	if maxWidth < 6 {
		maxWidth = 6
	}
	if t.Value == "" {
		if !focused {
			return th.Dim.Render(Truncate(placeholder, maxWidth))
		}
		if placeholder != "" {
			return th.CursorBlock.Render(" ") + th.Dim.Render(Truncate(placeholder, maxWidth-1))
		}
		return "█"
	}
	runes := []rune(t.Value)
	pos := t.Pos
	if pos < 0 {
		pos = 0
	}
	if pos > len(runes) {
		pos = len(runes)
	}
	if !focused {
		return Truncate(t.Value, maxWidth)
	}

	// Window horizontally around cursor so cursor is always visible.
	viewW := maxWidth - 1
	if viewW < 4 {
		viewW = 4
	}
	start := 0
	if pos > viewW {
		start = pos - viewW
	}
	end := start + viewW
	if end > len(runes) {
		end = len(runes)
	}
	visPos := pos - start
	vis := runes[start:end]

	if visPos >= len(vis) {
		return string(vis) + "█"
	}
	before := string(vis[:visPos])
	ch := string(vis[visPos : visPos+1])
	after := string(vis[visPos+1:])
	return before + th.CursorBlock.Render(ch) + after
}

func sanitizeSingleLine(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\r':
			continue
		case '\n', '\t':
			b.WriteByte(' ')
		default:
			if r >= 0x20 && r != 0x7f {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}
