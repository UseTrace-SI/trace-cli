package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
)

// OmnibarMode classifies the live grammar prefix currently being typed.
type OmnibarMode int

const (
	OmniPlain OmnibarMode = iota
	OmniSlash
	OmniFile
	OmniStep
	OmniSymbol
	OmniShell
)

// OmnibarItem is one selectable dropdown row across `/cmd`, `@file`, `#step`, and `$symbol`.
type OmnibarItem struct {
	Mode      OmnibarMode
	Primary   string // e.g. "/push", "@internal/tui/app.go", "#42", "$HandleLogin"
	Category  string // e.g. "sync", "file", "claude-code", "func"
	Desc      string
	Badge     string
	Suggested bool
	Spec      *CommandSpec
	StepSeq   int64
	FilePath  string
	SymbolID  string
	SymbolRef string
}

// Omnibar manages the always-available bottom input bar, unified grammar
// completion, and single deduplicated command history.
type Omnibar struct {
	Input      TextInput
	Focused    bool
	DropCursor int
	History    []string
	HistoryIdx int
}

// RecordHistory appends raw to History exactly once (fixing the old double-push bug!),
// deduplicating consecutive identical entries and capping at 60 items.
func (o *Omnibar) RecordHistory(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if len(o.History) > 0 && o.History[len(o.History)-1] == raw {
		o.HistoryIdx = len(o.History)
		return
	}
	o.History = append(o.History, raw)
	if len(o.History) > 60 {
		o.History = o.History[len(o.History)-60:]
	}
	o.HistoryIdx = len(o.History)
}

// RecallPrev cycles backward through command history (Ctrl+R or ↑ on empty input).
func (o *Omnibar) RecallPrev() {
	if len(o.History) == 0 {
		return
	}
	if o.HistoryIdx > 0 {
		o.HistoryIdx--
	} else {
		o.HistoryIdx = len(o.History) - 1
	}
	o.Input.Set(o.History[o.HistoryIdx])
	o.DropCursor = 0
}

// ActiveToken inspects the current omnibar input and determines which grammar
// mode is active along with the query substring and byte start index of the trigger.
func (o *Omnibar) ActiveToken() (mode OmnibarMode, query string, startIdx int) {
	s := o.Input.Value
	if s == "" {
		return OmniPlain, "", -1
	}
	if strings.HasPrefix(s, "!") {
		return OmniShell, strings.TrimSpace(strings.TrimPrefix(s, "!")), 0
	}
	if strings.HasPrefix(s, "/") {
		return OmniSlash, strings.TrimPrefix(s, "/"), 0
	}
	// Check trailing @file, #step, or $symbol token anywhere in the input.
	for _, sigil := range []struct {
		ch   byte
		mode OmnibarMode
	}{
		{'@', OmniFile},
		{'#', OmniStep},
		{'$', OmniSymbol},
	} {
		idx := strings.LastIndexByte(s, sigil.ch)
		if idx < 0 {
			continue
		}
		if idx > 0 && s[idx-1] != ' ' {
			continue
		}
		tail := s[idx+1:]
		if strings.ContainsAny(tail, " \t\n") {
			continue
		}
		return sigil.mode, tail, idx
	}
	return OmniPlain, s, 0
}

// DropdownItems returns the live completion candidates for the active grammar token.
func (a *App) DropdownItems() []OmnibarItem {
	if !a.Omnibar.Focused {
		return nil
	}
	mode, q, _ := a.Omnibar.ActiveToken()
	switch mode {
	case OmniSlash:
		suggested, matches := a.Registry.Match(q, a.contextState())
		items := make([]OmnibarItem, 0, len(suggested)+len(matches))
		for i := range suggested {
			sp := suggested[i]
			items = append(items, OmnibarItem{
				Mode:      OmniSlash,
				Primary:   sp.Usage,
				Category:  sp.Category,
				Desc:      sp.Desc,
				Badge:     sp.Badge,
				Suggested: true,
				Spec:      &sp,
			})
		}
		for i := range matches {
			sp := matches[i]
			items = append(items, OmnibarItem{
				Mode:     OmniSlash,
				Primary:  sp.Usage,
				Category: sp.Category,
				Desc:     sp.Desc,
				Badge:    sp.Badge,
				Spec:     &sp,
			})
		}
		return items

	case OmniFile:
		needle := strings.ToLower(strings.TrimSpace(q))
		var out []OmnibarItem
		for _, f := range exactFirst(a.RepoFiles, func(f string) bool { return strings.ToLower(f) == needle }) {
			if needle == "" || strings.Contains(strings.ToLower(f), needle) || fuzzySubseq(needle, strings.ToLower(f)) {
				out = append(out, OmnibarItem{
					Mode:     OmniFile,
					Primary:  "@" + f,
					Category: "file",
					Desc:     "Inspect history, blame, Brain & Graph for file",
					FilePath: f,
				})
				if len(out) >= 12 {
					break
				}
			}
		}
		return out

	case OmniStep:
		needle := strings.ToLower(strings.TrimSpace(q))
		var out []OmnibarItem
		for _, st := range exactFirst(a.Steps, func(st Step) bool { return strconv.FormatInt(st.Seq, 10) == needle }) {
			seqStr := fmt.Sprintf("%d", st.Seq)
			if needle == "" || strings.HasPrefix(seqStr, needle) ||
				strings.Contains(strings.ToLower(st.Prompt), needle) ||
				strings.Contains(strings.ToLower(st.Agent), needle) {
				out = append(out, OmnibarItem{
					Mode:     OmniStep,
					Primary:  "#" + seqStr,
					Category: NonEmpty(st.Agent, "agent"),
					Desc:     strings.ReplaceAll(st.Prompt, "\n", " "),
					StepSeq:  st.Seq,
				})
				if len(out) >= 12 {
					break
				}
			}
		}
		return out

	case OmniSymbol:
		needle := strings.ToLower(strings.TrimSpace(q))
		var out []OmnibarItem
		for _, sym := range exactFirst(a.GraphCtx.Symbols, func(sym companions.Symbol) bool { return strings.ToLower(sym.Name) == needle }) {
			if needle == "" || strings.Contains(strings.ToLower(sym.Name), needle) ||
				strings.Contains(strings.ToLower(sym.File), needle) ||
				fuzzySubseq(needle, strings.ToLower(sym.Name)) {
				out = append(out, OmnibarItem{
					Mode:      OmniSymbol,
					Primary:   "$" + sym.Name,
					Category:  NonEmpty(sym.Kind, "sym"),
					Desc:      fmt.Sprintf("%s:%d", sym.File, sym.Line),
					SymbolID:  sym.ID,
					SymbolRef: sym.Name,
				})
				if len(out) >= 12 {
					break
				}
			}
		}
		return out
	}
	return nil
}

// RenderOmnibar renders the bottom input box plus any active autocomplete dropdown.
// All columns are padded on PLAIN text BEFORE styling so ANSI escape sequences
// never misalign columns!
func (a *App) RenderOmnibar(width int) string {
	th := a.Theme
	innerW := max(24, width-2)
	contentW := max(16, innerW-4)

	var popup string
	if a.Omnibar.Focused {
		_, h := a.effectiveSize()
		maxShown := min(8, max(2, h-16))
		mode, q, _ := a.Omnibar.ActiveToken()
		items := a.DropdownItems()
		if mode == OmniSlash {
			popup = renderOmnibarDropdownBounded(items, a.Omnibar.DropCursor, q, mode, innerW, contentW, maxShown, th)
		} else if len(items) > 0 {
			popup = renderOmnibarDropdownBounded(items, a.Omnibar.DropCursor, q, mode, innerW, contentW, maxShown, th)
		} else if mode == OmniFile || mode == OmniStep || mode == OmniSymbol {
			hint := map[OmnibarMode]string{
				OmniFile:   "  No matching repository files",
				OmniStep:   "  No matching recorded steps",
				OmniSymbol: "  No indexed symbols loaded yet (open 5 Graph or run /refresh)",
			}[mode]
			popup = th.Dim.Render(Truncate(hint, contentW)) + "\n"
		}
	}

	mode, _, _ := a.Omnibar.ActiveToken()
	prefix := th.Accent.Render("> ")
	boxStyle := th.Bar
	if a.Omnibar.Focused {
		boxStyle = th.BarActive
	}
	if mode == OmniShell {
		prefix = th.Warn.Render("! ")
		boxStyle = th.BarShell
	}

	var line string
	if a.Omnibar.Focused {
		placeholder := "Ask about your history, or type / for commands"
		if a.Workspace != WsHub && a.Omnibar.Input.Value == "" {
			placeholder = "Search, or type / for commands"
		}
		// Render input value (when mode is shell, show text without duplicating '!')
		in := a.Omnibar.Input
		if mode == OmniShell && strings.HasPrefix(in.Value, "!") {
			trimmed := TextInput{Value: strings.TrimPrefix(in.Value, "!"), Pos: max(0, in.Pos-1)}
			line = prefix + trimmed.Render(th, "shell command…", max(10, contentW-3), true)
		} else {
			line = prefix + in.Render(th, placeholder, max(10, contentW-3), true)
		}
	} else {
		hint := Truncate("Press / for commands", max(12, contentW-3))
		line = prefix + th.Dim.Render(hint)
	}

	status := ""
	if a.Workspace == WsHub {
		status = a.renderPromptStatus(width) + "\n"
	}
	return popup + status + boxStyle.Width(innerW).Render(line)
}

func renderOmnibarDropdown(items []OmnibarItem, cursor int, query string, mode OmnibarMode, innerW, contentW int, th Theme) string {
	return renderOmnibarDropdownBounded(items, cursor, query, mode, innerW, contentW, 8, th)
}

func renderOmnibarDropdownBounded(items []OmnibarItem, cursor int, query string, mode OmnibarMode, innerW, contentW, maxShown int, th Theme) string {
	var pb strings.Builder
	if len(items) == 0 {
		clean := strings.TrimSpace(query)
		if clean == "" {
			pb.WriteString(th.Dim.Render("  Type a command name"))
		} else {
			pb.WriteString(th.Dim.Render(Truncate("  Run custom command: trace "+clean, contentW)))
		}
		return pb.String() + "\n"
	}

	if maxShown < 1 {
		maxShown = 1
	}
	if cursor >= len(items) {
		cursor = len(items) - 1
	}
	if cursor < 0 {
		cursor = 0
	}
	start, end := ListWindow(cursor, len(items), maxShown)

	// Column widths computed on plain text before any ANSI styling!
	colPrimary := min(26, max(16, contentW*34/100))
	colCat := 9
	if mode == OmniSlash {
		colCat = 0 // the description already says what a command is about
	}
	colDesc := max(12, contentW-colPrimary-colCat-6)

	shownSuggestedHeader := false
	shownAllHeader := false

	for i := start; i < end; i++ {
		it := items[i]
		if mode == OmniSlash && strings.TrimSpace(query) == "" {
			if it.Suggested && !shownSuggestedHeader {
				pb.WriteString(th.BadgeCat.Render("  Suggested") + "\n")
				shownSuggestedHeader = true
			} else if !it.Suggested && shownSuggestedHeader && !shownAllHeader {
				pb.WriteString(th.Subtle.Render("  All commands") + "\n")
				shownAllHeader = true
			}
		}

		marker := "  "
		if i == cursor {
			marker = "› "
		}
		primaryPlain := PadRight(it.Primary, colPrimary)
		catPlain := PadRight(it.Category, colCat)
		descText := it.Desc
		if it.Badge != "" {
			descText = it.Badge + " " + descText
		}
		descPlain := PadRight(Truncate(descText, colDesc), colDesc)
		middle := " "
		if colCat > 0 {
			middle = " " + catPlain + " "
		}

		if i == cursor {
			pb.WriteString(th.Accent.Render(marker+primaryPlain) + th.Title.Render(middle+descPlain) + "\n")
		} else {
			styled := marker + th.Key.Render(primaryPlain) + th.BadgeCat.Render(middle) + th.Dim.Render(descPlain)
			pb.WriteString(styled + "\n")
		}
	}

	if len(items) > maxShown {
		footer := fmt.Sprintf("  %d of %d", cursor+1, len(items))
		pb.WriteString(th.Subtle.Render(Truncate(footer, contentW)))
	}
	return strings.TrimRight(pb.String(), "\n") + "\n"
}

// exactFirst puts the entries that are exactly what was typed before the ones
// that only contain it: Enter takes the first.
func exactFirst[T any](items []T, exact func(T) bool) []T {
	var first, rest []T
	for _, item := range items {
		if exact(item) {
			first = append(first, item)
		} else {
			rest = append(rest, item)
		}
	}
	return append(first, rest...)
}
