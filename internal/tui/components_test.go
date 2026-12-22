package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestTextInputFullCursorEditingAndPaste(t *testing.T) {
	t.Parallel()

	var ti TextInput
	ti.Insert("hello world")
	if ti.Value != "hello world" || ti.Pos != 11 {
		t.Fatalf("initial insert: %+v", ti)
	}

	// Home / Ctrl+A -> Right -> Insert
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyHome})
	if ti.Pos != 0 {
		t.Fatalf("Home pos = %d, want 0", ti.Pos)
	}
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyRight})
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("X")})
	if ti.Value != "hXello world" || ti.Pos != 2 {
		t.Fatalf("mid-insert = %q pos=%d", ti.Value, ti.Pos)
	}

	// Delete removes 'e' right of cursor
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyDelete})
	if ti.Value != "hXllo world" {
		t.Fatalf("after Delete = %q", ti.Value)
	}

	// End / Ctrl+E then Ctrl+W deletes last word
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyCtrlE})
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyCtrlW})
	if ti.Value != "hXllo " {
		t.Fatalf("after Ctrl+W = %q", ti.Value)
	}

	// Ctrl+U kills everything before cursor
	ti.Insert("keep")
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyLeft})
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyLeft})
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyCtrlU})
	if ti.Value != "ep" || ti.Pos != 0 {
		t.Fatalf("after Ctrl+U = %q pos=%d", ti.Value, ti.Pos)
	}

	// Bracketed paste sanitizes newlines and control chars safely.
	ti.Clear()
	ti.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("line1\r\nline2\t\x07ok"), Paste: true})
	if ti.Value != "line1 line2 ok" {
		t.Fatalf("sanitized paste = %q", ti.Value)
	}
}

func TestFormModalNavigationValidationAndSubmit(t *testing.T) {
	t.Parallel()

	form := newReviewForm()
	// Move to Scope -> cycle to staged; move to Provenance -> toggle off.
	form.HandleKey(tea.KeyMsg{Type: tea.KeyRight}) // scope -> staged
	if form.Value("scope") != "staged" {
		t.Fatalf("scope = %q, want staged", form.Value("scope"))
	}
	form.HandleKey(tea.KeyMsg{Type: tea.KeyTab})   // agents
	form.HandleKey(tea.KeyMsg{Type: tea.KeyRight}) // codex
	form.HandleKey(tea.KeyMsg{Type: tea.KeyTab})   // judge
	form.HandleKey(tea.KeyMsg{Type: tea.KeyTab})   // provenance toggle
	form.HandleKey(tea.KeyMsg{Type: tea.KeySpace}) // toggle off
	if form.Bool("provenance") {
		t.Fatal("expected provenance toggled off")
	}
	sub, cancel := form.HandleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !sub || cancel {
		t.Fatalf("expected submitted=true cancelled=false, got %v %v", sub, cancel)
	}

	// Required text field blocks empty submit and sets ErrMsg.
	rem := newRememberForm("")
	sub, cancel = rem.HandleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if sub || cancel || rem.ErrMsg == "" {
		t.Fatalf("expected required validation error, got sub=%v cancel=%v err=%q", sub, cancel, rem.ErrMsg)
	}
	for _, r := range "Prefer bounded queries" {
		rem.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	sub, _ = rem.HandleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !sub || rem.Value("note") != "Prefer bounded queries" {
		t.Fatalf("remember form failed submit: sub=%v note=%q", sub, rem.Value("note"))
	}
}

func TestSplitPaneWrapClampAndOffsetClick(t *testing.T) {
	t.Parallel()

	longLine := strings.Repeat("abcdefghij ", 12)
	wrapped := WrapText(longLine, 24)
	if len(wrapped) < 4 {
		t.Fatalf("expected wrapped lines, got %d", len(wrapped))
	}
	for _, l := range wrapped {
		if w := lipgloss.Width(l); w > 24 {
			t.Fatalf("wrapped line exceeds width 24 (%d): %q", w, l)
		}
	}

	// ClampScroll eliminates scroll debt when pressing G or overshooting.
	if got := ClampScroll(999, 25, 10); got != 15 {
		t.Fatalf("ClampScroll(999, 25, 10) = %d, want 15", got)
	}
	if got := ClampScroll(-5, 25, 10); got != 0 {
		t.Fatalf("ClampScroll(-5, 25, 10) = %d, want 0", got)
	}

	// ClickedRow adds scroll offset `start` cleanly.
	idx, ok := ClickedRow(7, 5, 42, 100, 15)
	if !ok || idx != 44 {
		t.Fatalf("ClickedRow = (%d, %v), want (44, true)", idx, ok)
	}
	if _, ok := ClickedRow(4, 5, 42, 100, 15); ok {
		t.Fatal("click above listTop must not select a row")
	}
}

func TestDiffViewColorizeAndHunkNav(t *testing.T) {
	t.Parallel()

	raw := "--- a/foo.go\n+++ b/foo.go\n@@ -1,2 +1,2 @@\n-old\n+new\n@@ -20,2 +20,2 @@\n-a\n+b\n"
	dv := BuildDiffView(raw, NewTheme(true, false))
	if len(dv.HunkLines) != 2 || dv.HunkLines[0] != 2 || dv.HunkLines[1] != 5 {
		t.Fatalf("HunkLines = %v, want [2 5]", dv.HunkLines)
	}
	if got := dv.NextHunk(0); got != 2 {
		t.Fatalf("NextHunk(0) = %d, want 2", got)
	}
	if got := dv.NextHunk(2); got != 5 {
		t.Fatalf("NextHunk(2) = %d, want 5", got)
	}
	if got := dv.NextHunk(5); got != 2 {
		t.Fatalf("NextHunk(5) wrap = %d, want 2", got)
	}
	if got := dv.PrevHunk(5); got != 2 {
		t.Fatalf("PrevHunk(5) = %d, want 2", got)
	}
	if got := dv.PrevHunk(2); got != 5 {
		t.Fatalf("PrevHunk(2) wrap = %d, want 5", got)
	}
}

func TestOmnibarANSISafeAlignmentAndSingleHistory(t *testing.T) {
	t.Parallel()

	// Verify ANSI-safe padding aligns display widths identically across rows.
	th := NewTheme(true, false)
	items := []OmnibarItem{
		{Mode: OmniSlash, Primary: "/push", Category: "sync", Desc: "Upload local history"},
		{Mode: OmniSlash, Primary: "/rewind-code [step]", Category: "history", Desc: "Code-only rewind"},
	}
	rendered := renderOmnibarDropdown(items, 0, "p", OmniSlash, 90, 86, th)
	lines := strings.Split(strings.TrimSuffix(rendered, "\n"), "\n")
	if len(lines) != len(items) {
		t.Fatalf("unexpected dropdown render:\n%s", rendered)
	}
	// Every row must have the same display width, or the columns drift.
	topW := lipgloss.Width(lines[0])
	for i, l := range lines {
		if w := lipgloss.Width(l); w != topW {
			t.Fatalf("line %d display width %d != first row width %d:\n%s", i, w, topW, rendered)
		}
	}

	// Single history entry check: RecordHistory never double-pushes!
	var o Omnibar
	o.RecordHistory("/push")
	o.RecordHistory("/push")
	if len(o.History) != 1 {
		t.Fatalf("expected deduplicated single history entry, got %v", o.History)
	}
	o.RecordHistory("/doctor")
	if len(o.History) != 2 {
		t.Fatalf("expected 2 history entries, got %v", o.History)
	}
}

func TestThemeValueTypedParallelSafe(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"dark", "light", "mono"} {
		name := name
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			th := ThemeByName(name)
			if th.Name != name {
				t.Fatalf("ThemeByName(%q).Name = %q", name, th.Name)
			}
			hdr, spans := RenderHeader(HeaderState{
				Root:      "/tmp/proj",
				Branch:    "main",
				Workspace: WsTimeline,
				Width:     120,
			}, th)
			if !strings.Contains(hdr, "TRACE") || spans[WsSystem][1] <= spans[WsSystem][0] {
				t.Fatalf("invalid header for %s:\n%s", name, hdr)
			}
		})
	}
}

func TestRegressionWrappedDiffHunkNavigationAndFilterANSISafety(t *testing.T) {
	t.Parallel()

	// #22: Long diff lines before hunk 2 wrap, so wrapped hunk indices shift past unwrapped indices.
	longAdd := "+" + strings.Repeat("longtoken ", 15)
	raw := "--- a/foo.go\n+++ b/foo.go\n@@ -1,2 +1,2 @@\n" + longAdd + "\n@@ -40,2 +40,2 @@\n-old\n+new\n"
	th := NewTheme(true, false)
	unwrapped := BuildDiffView(raw, th)
	wrapped := BuildWrappedDiffView(raw, th, 32)
	if len(wrapped.HunkLines) != 2 {
		t.Fatalf("expected 2 wrapped hunks, got %v", wrapped.HunkLines)
	}
	if wrapped.HunkLines[1] <= unwrapped.HunkLines[1] {
		t.Fatalf("expected wrapped hunk 2 line (%d) > unwrapped (%d)", wrapped.HunkLines[1], unwrapped.HunkLines[1])
	}
	if !strings.Contains(wrapped.Lines[wrapped.HunkLines[1]], "@@ -40,2 +40,2 @@") {
		t.Fatalf("wrapped hunk 2 index %d points to wrong line: %q", wrapped.HunkLines[1], wrapped.Lines[wrapped.HunkLines[1]])
	}
	if got := wrapped.NextHunk(wrapped.HunkLines[0]); got != wrapped.HunkLines[1] {
		t.Fatalf("NextHunk = %d, want %d", got, wrapped.HunkLines[1])
	}

	// #17: Active filter rendering in Timeline, Brain, and Graph must never slice ANSI escapes.
	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsTimeline, Width: 68, Height: 22, DisableFocusInit: true})
	app.FilterActive = true
	app.FilterInput.Set("very-long-filter-query-for-narrow-pane")
	for _, ws := range []Workspace{WsTimeline, WsBrain, WsGraph} {
		app.Workspace = ws
		app.SubTab[ws] = 0
		view := app.View()
		if strings.Contains(view, "\x1b…") || strings.Contains(view, "[…") {
			t.Fatalf("ws %d sliced ANSI escape sequence while FilterActive:\n%q", ws, view)
		}
	}

	// #22: Graph Audits list uses ListWindow so short panes scroll cleanly to selected audit.
	app.FilterActive = false
	app.Workspace = WsGraph
	app.SubTab[WsGraph] = 3
	app.AuditCursor = len(graphAudits) - 1
	app.Width = 80
	app.Height = 16
	view := app.View()
	if app.listStart == 0 {
		t.Fatalf("expected Graph Audits ListWindow listStart > 0 at height 16 with cursor=%d", app.AuditCursor)
	}
	if !strings.Contains(view, "report (md)") {
		t.Fatalf("expected scrolled Graph Audits pane to show selected item 'report (md)':\n%s", view)
	}
}
