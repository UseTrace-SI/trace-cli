package cli

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestTUINavigationFilterAndTabs(t *testing.T) {
	m := tuiModel{
		root:   "/tmp/demo-repo",
		width:  120,
		height: 32,
		steps: []tuiStep{
			{seq: 3, agent: "claude-code", prompt: "Add SCIP importer"},
			{seq: 2, agent: "codex", prompt: "Fix golden tests"},
			{seq: 1, agent: "cursor", prompt: "Init auth module"},
		},
		sessionCount: 2,
		detailSeq:    3,
		detailText:   "Step #3 [claude-code]\nPrompt:\nAdd SCIP importer\n",
		diffText:     "--- a/scip.go\n+++ b/scip.go\n@@ -1 +1 @@\n-old\n+new\n",
	}

	view := m.View()
	if !strings.Contains(view, "TRACE TUI") || !strings.Contains(view, "Add SCIP importer") {
		t.Fatalf("unexpected initial TUI view:\n%s", view)
	}

	// Filter with '/' -> "codex" -> Enter.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	m = next.(tuiModel)
	if m.view != tuiModeFilter {
		t.Fatalf("expected filter mode, got %d", m.view)
	}
	for _, r := range "codex" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tuiModel)
	}
	filtered := m.filteredSteps()
	if len(filtered) != 1 || filtered[0].seq != 2 {
		t.Fatalf("expected only codex step #2, got %+v", filtered)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(tuiModel)
	if m.view != tuiModeNormal {
		t.Fatalf("expected normal mode after enter, got %d", m.view)
	}

	// Switch to Status tab ('4') and verify counts + shortcuts render.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	m = next.(tuiModel)
	if m.tab != tuiTabStatus {
		t.Fatalf("expected status tab, got %d", m.tab)
	}
	statusView := m.View()
	if !strings.Contains(statusView, "Keyframes:   3") || !strings.Contains(statusView, "Sessions:    2") {
		t.Fatalf("status tab missing counts:\n%s", statusView)
	}

	// Switch back to Timeline ('1') and toggle full diff via tuiDiffMsg.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	m = next.(tuiModel)
	next, _ = m.Update(tuiDiffMsg{text: "--- a/scip.go\n+++ b/scip.go\n@@ -1 +1 @@\n-old\n+new\n"})
	m = next.(tuiModel)
	if m.view != tuiModeFullDiff {
		t.Fatalf("expected full diff mode, got %d", m.view)
	}
	if !strings.Contains(m.View(), "+new") {
		t.Fatalf("full diff view missing diff content:\n%s", m.View())
	}

	// Open Command Palette with ':' and filter for "doctor".
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tuiModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(":")})
	m = next.(tuiModel)
	if m.view != tuiModePalette {
		t.Fatalf("expected palette view, got %d", m.view)
	}
	for _, r := range "doctor" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tuiModel)
	}
	if got := m.filteredPalette(); len(got) != 1 || got[0].cmd != "doctor" {
		t.Fatalf("unexpected palette filter result: %+v", got)
	}
	if !strings.Contains(m.View(), "Command Palette") || !strings.Contains(m.View(), "doctor") {
		t.Fatalf("palette view missing expected content:\n%s", m.View())
	}
}

func TestAccessibleDisablesInteractiveTUI(t *testing.T) {
	t.Setenv("ACCESSIBLE", "1")
	if isInteractiveTTY() {
		t.Fatal("expected ACCESSIBLE=1 to disable interactive TUI auto-launch")
	}
}

func TestTUIUninitializedAndPaletteBounds(t *testing.T) {
	m := tuiModel{root: "/tmp/uninit", width: 100, height: 28, uninitialized: true, tab: tuiTabStatus}
	if cmd := m.Init(); cmd != nil {
		t.Fatal("uninitialized TUI should not fail on Init")
	}
	if !strings.Contains(m.View(), "Repository:") {
		t.Fatalf("uninitialized status view unexpected:\n%s", m.View())
	}
	// Open palette with Ctrl+P, type unmatched query, press Up/Down safely.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m = next.(tuiModel)
	if m.view != tuiModePalette {
		t.Fatalf("Ctrl+P did not open palette: view=%d", m.view)
	}
	for _, r := range "zzznomatch" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tuiModel)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(tuiModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = next.(tuiModel)
	if !strings.Contains(m.View(), "custom command: trace zzznomatch") {
		t.Fatalf("palette custom-command hint missing:\n%s", m.View())
	}
}
