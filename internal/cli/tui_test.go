package cli

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestTUINavigationSlashCommandsAndTabs(t *testing.T) {
	m := tuiModel{
		root:   "/tmp/demo-repo",
		width:  120,
		height: 34,
		steps: []tuiStep{
			{seq: 3, agent: "claude-code", prompt: "Add SCIP importer"},
			{seq: 2, agent: "codex", prompt: "Fix golden tests"},
			{seq: 1, agent: "cursor", prompt: "Init auth module"},
		},
		sessionCount: 2,
		detailSeq:    3,
		detailText:   "Step #3 · claude-code\nPrompt\nAdd SCIP importer\n",
		diffText:     "--- a/scip.go\n+++ b/scip.go\n@@ -1 +1 @@\n-old\n+new\n",
		statsInfo: tuiStatsInfo{
			turns: 3,
			ops:   4,
			attribution: &attributionSummary{
				AttributedOps:   3,
				UnattributedOps: 1,
				AgentFiles:      2,
				TotalFiles:      3,
				AIPercent:       75.0,
				ByAgent: []agentAttribution{
					{Agent: "claude-code", Sessions: 1, Turns: 2, Ops: 2, FilesTouched: 2},
					{Agent: "codex", Sessions: 1, Turns: 1, Ops: 1, FilesTouched: 1},
				},
			},
		},
	}

	view := m.View()
	for _, want := range []string{"TRACE", "1 Timeline", "4 Sync", "5 Stats", "Add SCIP importer", "Type "} {
		if !strings.Contains(view, want) {
			t.Fatalf("initial TUI view missing %q:\n%s", want, view)
		}
	}

	// Quick filter with 'f' -> "codex" -> Enter.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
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

	// Switch to Sync tab ('4') and verify clean local-only / action guidance.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	m = next.(tuiModel)
	if m.tab != tuiTabSync {
		t.Fatalf("expected sync tab, got %d", m.tab)
	}
	if !strings.Contains(m.View(), "Sync & Auth") || !strings.Contains(m.View(), "/push") || !strings.Contains(m.View(), "/logout") {
		t.Fatalf("sync tab missing expected controls:\n%s", m.View())
	}

	// Switch to Stats tab ('5') and verify counts + AI attribution bar.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("5")})
	m = next.(tuiModel)
	if m.tab != tuiTabStats {
		t.Fatalf("expected stats tab, got %d", m.tab)
	}
	statsView := m.View()
	for _, want := range []string{"Keyframes    3", "Sessions  2", "AI Code Attribution", "75.0%", "claude-code"} {
		if !strings.Contains(statsView, want) {
			t.Fatalf("stats tab missing %q:\n%s", want, statsView)
		}
	}

	// Open '/' slash-command bar, type "push", verify live autocomplete.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	m = next.(tuiModel)
	if m.view != tuiModeSlash {
		t.Fatalf("expected slash mode, got %d", m.view)
	}
	for _, r := range "push" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tuiModel)
	}
	got := m.filteredSlashCommands()
	if len(got) == 0 || got[0].name != "/push" {
		t.Fatalf("expected /push first in slash autocomplete, got %+v", got)
	}
	if !strings.Contains(m.View(), "› /push") {
		t.Fatalf("slash bar missing active input:\n%s", m.View())
	}

	// Execute '/help' via slash bar.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tuiModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	m = next.(tuiModel)
	for _, r := range "help" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tuiModel)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(tuiModel)
	if m.view != tuiModeHelp || !strings.Contains(m.View(), "Shortcuts & /commands") {
		t.Fatalf("expected help overlay after /help, view=%d", m.view)
	}

	// Switch back to Timeline ('1') and verify full diff + rewind modal options.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tuiModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	m = next.(tuiModel)
	next, _ = m.Update(tuiDiffMsg{text: "--- a/scip.go\n+++ b/scip.go\n@@ -1 +1 @@\n-old\n+new\n"})
	m = next.(tuiModel)
	if m.view != tuiModeFullDiff || !strings.Contains(m.View(), "+new") {
		t.Fatalf("full diff view failed: mode=%d", m.view)
	}
	m.view = tuiModeRewind
	next, _ = m.Update(tuiRewindPreviewMsg{seq: 2, codeOnly: true, plan: strings.Repeat("a", 64), text: "Rewind Dry-Run Preview -> Step #2"})
	m = next.(tuiModel)
	if m.view != tuiModeRewind || !strings.Contains(m.View(), "code-only rewind (--code-only)") {
		t.Fatalf("rewind modal missing code-only action:\n%s", m.View())
	}
}

func TestAccessibleDisablesInteractiveTUI(t *testing.T) {
	t.Setenv("ACCESSIBLE", "1")
	if isInteractiveTTY() {
		t.Fatal("expected ACCESSIBLE=1 to disable interactive TUI auto-launch")
	}
}

func TestTUIUninitializedAndSlashCustomCommand(t *testing.T) {
	m := tuiModel{root: "/tmp/uninit", width: 104, height: 30, uninitialized: true, tab: tuiTabSync}
	if !strings.Contains(m.View(), "uninitialized") {
		t.Fatalf("uninitialized view should guide user:\n%s", m.View())
	}
	// Open slash bar with Ctrl+P, type unmatched query, verify custom command fallback.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m = next.(tuiModel)
	if m.view != tuiModeSlash {
		t.Fatalf("Ctrl+P did not open slash bar: view=%d", m.view)
	}
	for _, r := range "zzznomatch" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tuiModel)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(tuiModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = next.(tuiModel)
	if !strings.Contains(m.View(), "Run custom command: trace zzznomatch") {
		t.Fatalf("slash bar custom-command hint missing:\n%s", m.View())
	}
}

func TestTUIMouseClickTabsAndNarrowRender(t *testing.T) {
	m := tuiModel{
		root:   "/tmp/demo",
		width:  68,
		height: 22,
		steps:  []tuiStep{{seq: 2, agent: "codex", prompt: "Second"}, {seq: 1, agent: "claude-code", prompt: "First"}},
	}
	// Narrow terminal render must not panic or corrupt ANSI escapes.
	out := m.View()
	if !strings.Contains(out, "TRACE") || !strings.Contains(out, "Second") {
		t.Fatalf("narrow render unexpected:\n%s", out)
	}

	// Click on tab 4 (Sync) on line 0 using exact tabSpans.
	spans := m.tabSpans()
	next, _ := m.Update(tea.MouseMsg{X: spans[tuiTabSync][0] + 1, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m = next.(tuiModel)
	if m.tab != tuiTabSync {
		t.Fatalf("expected mouse click to switch to Sync tab (%d), got %d", tuiTabSync, m.tab)
	}

	// Click on bottom command bar opens slash mode.
	next, _ = m.Update(tea.MouseMsg{X: 10, Y: m.height - 3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m = next.(tuiModel)
	if m.view != tuiModeSlash {
		t.Fatalf("expected click on command bar to open slash mode, got %d", m.view)
	}

	// Execute /clear clears filter & toast cleanly.
	m.filterQuery = "codex"
	m.toast = "old toast"
	next, _ = m.executeSlashCommand("/clear")
	m = next.(tuiModel)
	if m.filterQuery != "" || m.toast != "" {
		t.Fatalf("expected /clear to clear filter and toast, got filter=%q toast=%q", m.filterQuery, m.toast)
	}

	// Recall previous slash command via Ctrl+R history.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	m = next.(tuiModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	m = next.(tuiModel)
	if m.slashInput != "clear" {
		t.Fatalf("expected Ctrl+R to recall 'clear', got %q", m.slashInput)
	}

	// Copy active step content via /copy and Y shortcut.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tuiModel)
	m.tab = tuiTabTimeline
	m.detailSeq = 2
	m.detailText = "Step #2 · codex"
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Y")})
	m = next.(tuiModel)
	if m.toast != "copied step #2" || m.toastIsErr {
		t.Fatalf("expected copy toast, got toast=%q err=%v", m.toast, m.toastIsErr)
	}

	// Active multi-agent mission control strip renders in header and Stats tab.
	m.activeAgents = []tuiActiveAgent{
		{id: "s1", agent: "claude-code", worktree: "/tmp/demo", startedAt: 1},
		{id: "s2", agent: "codex", worktree: "/tmp/demo-fork", startedAt: 2},
	}
	m.tab = tuiTabStats
	liveOut := m.View()
	for _, want := range []string{"2 live (claude-code, codex)", "Live Agents (2 active)", "demo-fork"} {
		if !strings.Contains(liveOut, want) {
			t.Fatalf("live multi-agent strip missing %q:\n%s", want, liveOut)
		}
	}

	// Empty Timeline renders the Welcome onboarding checklist card.
	emptyM := tuiModel{root: "/tmp/new-repo", width: 104, height: 32, uninitialized: true, tab: tuiTabTimeline}
	if !strings.Contains(emptyM.View(), "Welcome to Trace Command Center") || !strings.Contains(emptyM.View(), "Quick Start Checklist") {
		t.Fatalf("welcome onboarding card missing:\n%s", emptyM.View())
	}

	// Ctrl+K opens slash bar (Web/Raycast parity), /theme switches themes, g/G jump bounds.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	m = next.(tuiModel)
	if m.view != tuiModeSlash {
		t.Fatalf("expected Ctrl+K to open slash mode, got %d", m.view)
	}
	next, _ = m.executeSlashCommand("/theme light")
	m = next.(tuiModel)
	if m.theme != "light" {
		t.Fatalf("expected light theme, got %q", m.theme)
	}
	next, _ = m.executeSlashCommand("/theme dark")
	m = next.(tuiModel)
	if m.theme != "dark" {
		t.Fatalf("expected dark theme restored, got %q", m.theme)
	}
	m.tab = tuiTabTimeline
	m.cursor = 0
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")})
	m = next.(tuiModel)
	if m.cursor != len(m.steps)-1 {
		t.Fatalf("expected G to jump to last step, got %d", m.cursor)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("g")})
	m = next.(tuiModel)
	if m.cursor != 0 {
		t.Fatalf("expected g to jump to first step, got %d", m.cursor)
	}
}

func TestAgentComposerTUIWorkflow(t *testing.T) {
	m := tuiModel{
		root:        "/tmp/agent-demo",
		width:       120,
		height:      34,
		view:        tuiModeAgent,
		sidebarOpen: true,
		theme:       applyTUITheme("dark"),
		repoFiles:   []string{"cmd/trace/main.go", "internal/cli/tui.go", "internal/syncclient/pair.go"},
		steps:       []tuiStep{{seq: 4, agent: "claude-code", prompt: "Add sliding refresh"}},
	}

	// 1. Landing view renders coding-agent stream + Context sidebar + always-ready composer.
	v := m.View()
	for _, want := range []string{"TRACE", "Context", "Recent Activity", "Ask history/Brain/Graph, @file, /command, or !shell"} {
		if !strings.Contains(v, want) {
			t.Fatalf("agent landing view missing %q:\n%s", want, v)
		}
	}

	// 2. Typing '/pu' opens live slash autocomplete above composer; Tab completes '/push '.
	for _, r := range "/pu" {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tuiModel)
	}
	if !strings.Contains(m.View(), "/push") || !strings.Contains(m.View(), "/pull") {
		t.Fatalf("slash autocomplete dropdown missing /push and /pull:\n%s", m.View())
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = next.(tuiModel)
	if m.composerInput != "/push " {
		t.Fatalf("expected Tab to complete '/push ', got %q", m.composerInput)
	}

	// 3. Esc clears composer; typing '@tui' opens live @file picker; Tab completes '@internal/cli/tui.go '.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tuiModel)
	for _, r := range "@tui" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tuiModel)
	}
	if !strings.Contains(m.View(), "@internal/cli/tui.go") {
		t.Fatalf("@file picker missing matched file:\n%s", m.View())
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = next.(tuiModel)
	if m.composerInput != "@internal/cli/tui.go " {
		t.Fatalf("expected Tab to complete @file, got %q", m.composerInput)
	}

	// 4. Ctrl+B toggles sidebar; Ctrl+T cycles theme; Esc + Tab enters visual 5-tab explorer.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlB})
	m = next.(tuiModel)
	if m.sidebarOpen {
		t.Fatal("expected Ctrl+B to hide sidebar")
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	m = next.(tuiModel)
	if m.theme != "light" {
		t.Fatalf("expected Ctrl+T to switch to light theme, got %q", m.theme)
	}
	applyTUITheme("dark")
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tuiModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = next.(tuiModel)
	if m.view != tuiModeNormal {
		t.Fatalf("expected Tab on empty composer to open visual explorer, got view=%d", m.view)
	}

	// 5. Shell passthrough redacts secrets before entering stream.
	cmd := tuiAgentShellExec(t.TempDir(), "echo key=AKIAIOSFODNN7EXAMPLE")
	msg := cmd().(tuiAgentEntryMsg)
	if strings.Contains(msg.entry.body, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatalf("shell output leaked secret: %s", msg.entry.body)
	}
}
