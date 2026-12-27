package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	tea "github.com/charmbracelet/bubbletea"
)

func (a *App) quit() (tea.Model, tea.Cmd) {
	if a.activeClass() == commandWhole {
		if !a.quitAsked {
			a.quitAsked = true
			a.Toast = "still running: " + strings.TrimSuffix(a.activeLabel, "...") + "; press again to quit, it will finish by itself"
			a.ToastErr = true
			return a, nil
		}
		// It has its own process group and goes on without this window.
		a.cancelCmd = nil
	}
	a.cancelActive()
	a.cancelLogin()
	return a, tea.Quit
}

// cancellable reports that a command is running which Esc may end.
func (a *App) cancellable() bool {
	return a.cancelCmd != nil && a.activeClass() != commandWhole
}

func (a *App) cancelActive() {
	if a.cancelCmd != nil {
		a.cancelCmd()
		a.cancelCmd = nil
	}
	a.activeCancelReq = 0
}

// beginCancellable cancels any active cancellable command, bumps any superseded
// cancellable lane's request ID so its late Cancelled message cannot clobber the
// new request, and registers a fresh cancellable context for laneReq.
func (a *App) beginCancellable(laneReq *uint64) (context.Context, context.CancelFunc, uint64) {
	prevActive := a.activeCancelReq
	if a.cancelCmd != nil {
		a.cancelCmd()
		a.cancelCmd = nil
	}
	reqID := a.nextReq()
	if prevActive != 0 {
		if a.cmdReq == prevActive {
			a.cmdReq = reqID
		}
		if a.inspectReq == prevActive {
			a.inspectReq = reqID
		}
		if a.confirmReq == prevActive {
			a.confirmReq = reqID
		}
	}
	*laneReq = reqID
	ctx, cancel := context.WithCancel(context.Background())
	a.cancelCmd = cancel
	a.activeCancelReq = reqID
	a.active = commandQuick
	return ctx, cancel, reqID
}

// activeClass is the class of the command that is running.
func (a *App) activeClass() commandClass {
	if a.activeCancelReq == 0 {
		return commandQuick
	}
	return a.active
}

// commandRuns tells the user that a command is running which another one must
// not end. It reports false when the next command may start.
func (a *App) commandRuns() bool {
	switch a.activeClass() {
	case commandWhole:
		a.Toast = "wait until this is done: " + strings.TrimSuffix(a.activeLabel, "...")
	case commandSlow:
		a.Toast = "still running: " + strings.TrimSuffix(a.activeLabel, "...") + "; Esc cancels it"
	default:
		return false
	}
	a.ToastErr = true
	return true
}

// idle ends the busy display of a request, unless a command is running.
func (a *App) idle() {
	if a.activeCancelReq == 0 {
		a.Busy = false
		a.BusyLabel = ""
	}
}

// typing reports that the user is in the middle of an answer, which the
// result of an earlier request must not replace.
func (a *App) typing() bool {
	switch a.Overlay {
	case OverlayForm, OverlayConfirm, OverlayQuickPicker, OverlayRewind, OverlayAccount:
		return true
	}
	return a.FilterActive || a.Omnibar.Focused && a.Omnibar.Input.Value != ""
}

// selectStep selects a step by its number. One outside of the loaded list is
// kept as the selection until another is chosen.
func (a *App) selectStep(seq int64) {
	a.pinnedStep = 0
	for i, st := range a.FilteredSteps() {
		if st.Seq == seq {
			a.StepCursor = i
			return
		}
	}
	a.pinnedStep = seq
}

// showSelectedStep loads the selected step when another one is shown.
func (a *App) showSelectedStep() tea.Cmd {
	seq := a.selectedStepSeq()
	if seq == 0 || seq == a.DetailSeq || a.Svc == nil {
		return nil
	}
	a.detailReq = a.nextReq()
	return loadStepDetailCmd(a.Svc, a.detailReq, seq)
}

func (a *App) openOverlay(kind OverlayKind) {
	a.Overlay = kind
	a.OverlayScroll = 0
	a.Omnibar.Focused = false
}

func (a *App) closeOverlay() {
	a.Overlay = OverlayNone
	a.OverlayScroll = 0
	a.rewindReq = a.nextReq() // a preview still on its way is not wanted
	a.Form = nil
	a.Confirm = nil
	a.Picker = nil
	if a.Workspace == WsHub {
		a.Omnibar.Focused = true
	}
}

func (a *App) openFormModal(form *FormModal) (tea.Model, tea.Cmd) {
	a.Form = form
	a.openOverlay(OverlayForm)
	return a, nil
}

func (a *App) splitArgs(raw string) ([]string, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, true
	}
	words, err := SplitShellWords(raw)
	if err != nil {
		a.Toast = err.Error()
		a.ToastErr = true
		return nil, false
	}
	return words, true
}

func (a *App) overlayInnerWidth() int {
	w, _ := a.effectiveSize()
	return max(24, w-6)
}

func splitPrefixWords(clean string, n int) (prefix, rest string, ok bool) {
	if n <= 0 {
		return "", "", false
	}
	var toks []string
	i := 0
	for len(toks) < n {
		for i < len(clean) && unicode.IsSpace(rune(clean[i])) {
			i++
		}
		if i >= len(clean) {
			return "", "", false
		}
		start := i
		for i < len(clean) && !unicode.IsSpace(rune(clean[i])) {
			i++
		}
		toks = append(toks, strings.ToLower(clean[start:i]))
	}
	return "/" + strings.Join(toks, " "), strings.TrimSpace(clean[i:]), true
}

func hasFlagArg(args []string, flag string) bool {
	prefix := flag + "="
	for _, arg := range args {
		if arg == flag || strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}

func hasAnyFlag(args []string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			return true
		}
	}
	return false
}

// SwitchWorkspace switches cleanly to ws, remembering the previous non-Hub
// workspace for “ ` “ toggling and lazily hydrating workspace data.
func (a *App) SwitchWorkspace(ws Workspace) (tea.Model, tea.Cmd) {
	if ws < 0 || ws >= workspaceCount {
		return a, nil
	}
	if a.Workspace != ws && a.Workspace != WsHub {
		a.LastWorkspace = a.Workspace
	}
	a.Workspace = ws
	a.cancelLogin()
	a.Overlay = OverlayNone
	a.FilterActive = false
	a.Pane = 0
	a.RightScroll = 0
	if ws == WsHub {
		a.Omnibar.Focused = true
	} else {
		a.Omnibar.Focused = false
	}

	if a.Svc == nil || a.Uninitialized {
		if ws == WsSystem && a.Svc != nil {
			a.systemReq = a.nextReq()
			return a, loadSystemCmd(a.Svc, a.systemReq)
		}
		return a, nil
	}

	switch ws {
	case WsTimeline:
		if a.SubTab[WsTimeline] == 1 {
			a.sessionsReq = a.nextReq()
			return a, loadSessionsCmd(a.Svc, a.sessionsReq)
		}
		if a.SubTab[WsTimeline] == 2 {
			a.oplogReq = a.nextReq()
			return a, loadOplogCmd(a.Svc, a.oplogReq)
		}
		if seq := a.selectedStepSeq(); seq > 0 && a.DetailSeq != seq {
			a.detailReq = a.nextReq()
			return a, loadStepDetailCmd(a.Svc, a.detailReq, seq)
		}
	case WsTrails:
		a.trailsReq = a.nextReq()
		return a, loadTrailsCmd(a.Svc, a.trailsReq)
	case WsBrain:
		a.Busy = true
		a.BusyLabel = "Loading Brain..."
		a.brainReq = a.nextReq()
		return a, loadBrainCmd(a.Svc, a.brainReq, a.BrainQuery)
	case WsGraph:
		a.Busy = true
		a.BusyLabel = "Loading Graph..."
		a.graphReq = a.nextReq()
		return a, loadGraphCmd(a.Svc, a.graphReq, a.GraphQuery)
	case WsSync, WsSystem:
		a.systemReq = a.nextReq()
		return a, loadSystemCmd(a.Svc, a.systemReq)
	}
	return a, nil
}

func (a *App) switchSubTab(delta int) (tea.Model, tea.Cmd) {
	count := a.subTabCount(a.Workspace)
	if count <= 1 {
		return a, nil
	}
	next := (a.SubTab[a.Workspace] + delta + count) % count
	return a.setSubTab(next)
}

func (a *App) setSubTab(idx int) (tea.Model, tea.Cmd) {
	count := a.subTabCount(a.Workspace)
	if idx < 0 || idx >= count {
		return a, nil
	}
	a.SubTab[a.Workspace] = idx
	a.RightScroll = 0
	a.Pane = 0
	if a.Svc == nil || a.Uninitialized {
		return a, nil
	}
	switch a.Workspace {
	case WsTimeline:
		if idx == 1 {
			a.sessionsReq = a.nextReq()
			return a, loadSessionsCmd(a.Svc, a.sessionsReq)
		}
		if idx == 2 {
			a.oplogReq = a.nextReq()
			return a, loadOplogCmd(a.Svc, a.oplogReq)
		}
	case WsTrails:
		a.trailsReq = a.nextReq()
		return a, loadTrailsCmd(a.Svc, a.trailsReq)
	case WsSystem:
		a.systemReq = a.nextReq()
		return a, loadSystemCmd(a.Svc, a.systemReq)
	}
	return a, nil
}

func (a *App) subTabCount(ws Workspace) int {
	switch ws {
	case WsTimeline:
		return len(timelineSubTabs)
	case WsTrails:
		return len(trailsSubTabs)
	case WsBrain:
		return len(brainSubTabs)
	case WsGraph:
		return len(graphSubTabs)
	case WsSystem:
		return len(systemSubTabs)
	default:
		return 0
	}
}

// --- Mouse Handling (Zero Hijack, Offset-Aware List Clicks) ---

func (a *App) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	w, h := a.effectiveSize()

	switch msg.Button {
	case tea.MouseButtonWheelUp:
		if a.Overlay != OverlayNone {
			a.OverlayScroll = max(0, a.OverlayScroll-3)
			return a, nil
		}
		if a.Workspace == WsHub {
			a.StreamScroll += 3
			return a, nil
		}
		leftW, _ := a.activeLeftRightWidths(w)
		if msg.X < leftW+2 {
			return a.moveListSelection(-1)
		}
		a.RightScroll = max(0, a.RightScroll-3)
		return a, nil

	case tea.MouseButtonWheelDown:
		if a.Overlay != OverlayNone {
			a.OverlayScroll += 3
			return a, nil
		}
		if a.Workspace == WsHub {
			a.StreamScroll = max(0, a.StreamScroll-3)
			return a, nil
		}
		leftW, _ := a.activeLeftRightWidths(w)
		if msg.X < leftW+2 {
			return a.moveListSelection(1)
		}
		a.RightScroll += 3
		return a, nil

	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress {
			return a, nil
		}
		// Line 0: Persistent 7-workspace top bar (lipgloss.Width-measured spans).
		if msg.Y == 0 && a.Workspace != WsHub {
			spans := a.TabSpans()
			for i := Workspace(0); i < workspaceCount; i++ {
				if msg.X >= spans[i][0] && msg.X < spans[i][1] {
					return a.SwitchWorkspace(i)
				}
			}
			return a, nil
		}
		// Bottom omnibar region: focus omnibar in place (never hijacks workspace!).
		if msg.Y >= h-4 && msg.Y <= h-2 {
			if a.Overlay == OverlayForm || a.Overlay == OverlayConfirm || a.Overlay == OverlayQuickPicker || a.Overlay == OverlayRewind || a.Overlay == OverlayAccount {
				return a, nil
			}
			a.Omnibar.Focused = true
			return a, nil
		}
		// Do not process body clicks while an overlay covers the canvas.
		if a.Overlay != OverlayNone {
			return a, nil
		}
		// Hub body clicks NEVER hijack view or switch away from Hub!
		if a.Workspace == WsHub {
			return a, nil
		}
		// Line 2: Sub-tab bar when the workspace has sub-tabs.
		hasSub := a.subTabCount(a.Workspace) > 0
		if hasSub && msg.Y == 2 {
			for i, sp := range a.subTabSpans {
				if msg.X >= sp[0] && msg.X < sp[1] {
					return a.setSubTab(i)
				}
			}
			return a, nil
		}
		// Main split canvas: offset-aware list click selection.
		listTop := 4 // header(2) + border(1) + title(1)
		if hasSub {
			listTop = 5 // header(2) + subtab(1) + border(1) + title(1)
		}
		leftW, _ := a.activeLeftRightWidths(w)
		if msg.Y >= listTop-1 && msg.Y < h-4 {
			if msg.X < leftW+2 {
				a.Pane = 0
				total := a.activeListLen()
				if idx, ok := ClickedRow(msg.Y, listTop, a.listStart, total, max(1, a.listMaxRows)); ok {
					return a.selectListIndex(idx)
				}
			} else {
				a.Pane = 1
			}
		}
	}
	return a, nil
}

func (a *App) activeLeftRightWidths(w int) (int, int) {
	switch a.Workspace {
	case WsTimeline:
		if a.SubTab[WsTimeline] == 1 {
			return SplitWidths(w, 42, 30)
		}
		if a.SubTab[WsTimeline] == 2 {
			return SplitWidths(w, 46, 30)
		}
		return SplitWidths(w, 36, 28)
	case WsTrails:
		if a.SubTab[WsTrails] == 1 {
			return SplitWidths(w, 46, 30)
		}
		return SplitWidths(w, 42, 28)
	case WsBrain:
		return SplitWidths(w, 42, 30)
	case WsGraph:
		if a.SubTab[WsGraph] == 3 {
			return SplitWidths(w, 36, 26)
		}
		return SplitWidths(w, 44, 30)
	case WsSystem:
		return SplitWidths(w, 50, 32)
	default:
		return w, 0
	}
}

func (a *App) activeListLen() int {
	switch a.Workspace {
	case WsTimeline:
		switch a.SubTab[WsTimeline] {
		case 1:
			return len(flattenSessionTrees(a.SessionTrees))
		case 2:
			return len(a.OplogEntries)
		default:
			return len(a.FilteredSteps())
		}
	case WsTrails:
		switch a.SubTab[WsTrails] {
		case 1:
			return len(a.Findings)
		default:
			return len(a.Trails)
		}
	case WsBrain:
		if a.SubTab[WsBrain] == 0 {
			return len(a.BrainCtx.Memories)
		}
	case WsGraph:
		if a.SubTab[WsGraph] == 0 {
			return len(a.GraphCtx.Symbols)
		}
		if a.SubTab[WsGraph] == 3 {
			return len(graphAudits)
		}
	case WsSystem:
		if a.SubTab[WsSystem] == 0 {
			return len(a.buildSystemRows())
		}
	}
	return 0
}

func (a *App) selectListIndex(idx int) (tea.Model, tea.Cmd) {
	if idx < 0 {
		return a, nil
	}
	switch a.Workspace {
	case WsTimeline:
		switch a.SubTab[WsTimeline] {
		case 1:
			rows := flattenSessionTrees(a.SessionTrees)
			if idx < len(rows) {
				a.SessionCursor = idx
				a.RightScroll = 0
			}
		case 2:
			if idx < len(a.OplogEntries) {
				a.OplogCursor = idx
				a.RightScroll = 0
			}
		default:
			vis := a.FilteredSteps()
			if idx < len(vis) {
				a.StepCursor = idx
				a.pinnedStep = 0
				a.RightScroll = 0
				if a.Svc != nil {
					a.detailReq = a.nextReq()
					return a, loadStepDetailCmd(a.Svc, a.detailReq, vis[idx].Seq)
				}
			}
		}
	case WsTrails:
		switch a.SubTab[WsTrails] {
		case 1:
			if idx < len(a.Findings) {
				a.FindingCursor = idx
				a.RightScroll = 0
			}
		default:
			if idx < len(a.Trails) {
				a.TrailCursor = idx
				a.RightScroll = 0
			}
		}
	case WsBrain:
		if a.SubTab[WsBrain] == 0 && idx < len(a.BrainCtx.Memories) {
			a.BrainCursor = idx
			a.RightScroll = 0
		}
	case WsGraph:
		if a.SubTab[WsGraph] == 0 && idx < len(a.GraphCtx.Symbols) {
			a.GraphCursor = idx
			a.RightScroll = 0
		} else if a.SubTab[WsGraph] == 3 && idx < len(graphAudits) {
			a.AuditCursor = idx
			a.RightScroll = 0
		}
	case WsSystem:
		if a.SubTab[WsSystem] == 0 && idx < len(a.buildSystemRows()) {
			a.SystemCursor = idx
			a.RightScroll = 0
		}
	}
	return a, nil
}

func (a *App) moveListSelection(delta int) (tea.Model, tea.Cmd) {
	total := a.activeListLen()
	if total == 0 {
		return a, nil
	}
	cur := 0
	switch a.Workspace {
	case WsTimeline:
		switch a.SubTab[WsTimeline] {
		case 1:
			cur = a.SessionCursor
		case 2:
			cur = a.OplogCursor
		default:
			cur = a.StepCursor
		}
	case WsTrails:
		if a.SubTab[WsTrails] == 1 {
			cur = a.FindingCursor
		} else {
			cur = a.TrailCursor
		}
	case WsBrain:
		cur = a.BrainCursor
	case WsGraph:
		if a.SubTab[WsGraph] == 3 {
			cur = a.AuditCursor
		} else {
			cur = a.GraphCursor
		}
	case WsSystem:
		cur = a.SystemCursor
	}
	next := cur + delta
	if next < 0 {
		next = 0
	}
	if next >= total {
		next = total - 1
	}
	if next == cur {
		return a, nil
	}
	return a.selectListIndex(next)
}

// --- Keyboard Routing ---

func (a *App) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Ctrl+C always quits cleanly (cancelling any active child process first).
	if msg.Type == tea.KeyCtrlC {
		return a.quit()
	}

	// Alt+1..Alt+7 jump directly to workspaces even while typing in the omnibar.
	if msg.Alt && msg.Type == tea.KeyRunes && len(msg.Runes) == 1 && msg.Runes[0] >= '1' && msg.Runes[0] <= '7' {
		return a.SwitchWorkspace(Workspace(msg.Runes[0] - '1'))
	}

	// Esc cancels an in-flight cancellable SafeRunner command immediately!
	if msg.Type == tea.KeyEsc && a.Busy && a.cancellable() {
		// A completed preview can already be in the event queue when Esc arrives.
		if a.activeCancelReq == a.confirmReq {
			a.cancelActive()
			a.confirmReq = a.nextReq()
			a.idle()
			a.Toast, a.ToastErr = "Preview cancelled", false
			return a, nil
		}
		a.cancelCmd()
		a.cancelCmd = nil
		a.Toast = "Cancelling command…"
		a.ToastErr = false
		return a, nil
	}

	// Blocking modal overlays always own keyboard input regardless of Hub omnibar focus.
	if a.Overlay == OverlayForm || a.Overlay == OverlayConfirm || a.Overlay == OverlayQuickPicker || a.Overlay == OverlayRewind || a.Overlay == OverlayAccount {
		return a.handleOverlayKey(msg)
	}
	// Other overlays (Help, Diff, Output, WhyResult) take priority unless user opened the omnibar.
	if a.Overlay != OverlayNone && !a.Omnibar.Focused {
		return a.handleOverlayKey(msg)
	}

	// Inline quick-filter input.
	if a.FilterActive {
		return a.handleFilterKey(msg)
	}

	// Omnibar input (default in Hub, or focused from any workspace via / or Ctrl+K).
	if a.Omnibar.Focused {
		return a.handleOmnibarKey(msg)
	}

	return a.handleWorkspaceKey(msg)
}

func (a *App) handleOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch a.Overlay {
	case OverlayAccount:
		return a.handleAccountKey(msg)

	case OverlayForm:
		if a.Form == nil {
			a.closeOverlay()
			return a, nil
		}
		if msg.Type == tea.KeyEnter && a.commandRuns() {
			return a, nil // what was typed stays
		}
		submitted, cancelled := a.Form.HandleKey(msg)
		if cancelled {
			a.closeOverlay()
			return a, nil
		}
		if submitted {
			form := a.Form
			a.closeOverlay()
			return a.submitForm(form)
		}
		return a, nil

	case OverlayConfirm:
		if a.Confirm == nil {
			a.closeOverlay()
			return a, nil
		}
		switch msg.String() {
		case "y", "Y", "enter":
			if a.commandRuns() {
				return a, nil
			}
			cm := a.Confirm
			if cm.Upload && (msg.String() != "y" || msg.Paste) {
				return a, nil
			}
			a.closeOverlay()
			return a.runBinaryCmd(cm.Title+"...", "", cm.ConfirmArgs, cm.Reload, cm.IntoHub, -1)
		case "n", "N", "esc":
			a.closeOverlay()
			return a, nil
		case "j", "down":
			a.OverlayScroll++
		case "k", "up":
			a.OverlayScroll = max(0, a.OverlayScroll-1)
		}
		return a, nil

	case OverlayQuickPicker:
		if a.Picker == nil {
			a.closeOverlay()
			return a, nil
		}
		switch msg.Type {
		case tea.KeyEsc:
			a.closeOverlay()
			return a, nil
		case tea.KeyUp:
			if a.Picker.Cursor > 0 {
				a.Picker.Cursor--
			}
		case tea.KeyDown:
			if a.Picker.Cursor < len(a.Picker.Items)-1 {
				a.Picker.Cursor++
			}
		case tea.KeyEnter:
			if a.Picker.Cursor >= 0 && a.Picker.Cursor < len(a.Picker.Items) {
				it := a.Picker.Items[a.Picker.Cursor]
				a.closeOverlay()
				return a.launchInteractive(it.Label, it.ExecArgs...)
			}
		}
		return a, nil
	}

	switch msg.String() {
	case "q":
		return a.quit()
	case "esc", "backspace":
		a.closeOverlay()
		return a, nil
	case "?":
		if a.Overlay == OverlayHelp {
			a.closeOverlay()
		} else {
			a.openOverlay(OverlayHelp)
		}
		return a, nil
	case "/", "ctrl+k", "ctrl+p":
		a.Omnibar.Focused = true
		a.Omnibar.Input.Set("/")
		a.Omnibar.DropCursor = 0
		return a, nil
	case "Y":
		return a.CopyActiveContent()
	case "y":
		if a.Overlay == OverlayRewind && a.RewindPlan != "" {
			return a.applyRewind(a.RewindCode)
		}
	case "c":
		if a.Overlay == OverlayRewind && a.RewindPlan != "" && !a.RewindUndo {
			return a.applyRewind(true)
		}
	case "n":
		if a.Overlay == OverlayFullDiff {
			dv := BuildWrappedDiffView(a.DiffText, a.Theme, a.overlayInnerWidth())
			a.OverlayScroll = dv.NextHunk(a.OverlayScroll)
		}
	case "N":
		if a.Overlay == OverlayFullDiff {
			dv := BuildWrappedDiffView(a.DiffText, a.Theme, a.overlayInnerWidth())
			a.OverlayScroll = dv.PrevHunk(a.OverlayScroll)
		}
	case "j", "down":
		a.OverlayScroll++
	case "k", "up":
		a.OverlayScroll = max(0, a.OverlayScroll-1)
	case "pgdown", "ctrl+d":
		a.OverlayScroll += 10
	case "pgup", "ctrl+u":
		a.OverlayScroll = max(0, a.OverlayScroll-10)
	case "g":
		a.OverlayScroll = 0
	case "G":
		a.OverlayScroll += 500 // strictly clamped on RenderOverlay
	}
	return a, nil
}

func (a *App) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		a.FilterActive = false
		if a.Workspace == WsTimeline {
			return a, a.showSelectedStep()
		}
		return a, nil
	case tea.KeyEnter:
		a.FilterActive = false
		val := strings.TrimSpace(a.FilterInput.Value)
		switch a.Workspace {
		case WsBrain:
			a.BrainQuery = val
			a.BrainCursor = 0
			if a.Svc != nil {
				a.Busy = true
				a.BusyLabel = "Searching Brain..."
				a.brainReq = a.nextReq()
				return a, loadBrainCmd(a.Svc, a.brainReq, a.BrainQuery)
			}
		case WsGraph:
			a.GraphQuery = val
			a.GraphCursor = 0
			if a.Svc != nil {
				a.Busy = true
				a.BusyLabel = "Searching Graph..."
				a.graphReq = a.nextReq()
				return a, loadGraphCmd(a.Svc, a.graphReq, a.GraphQuery)
			}
		default:
			a.FilterQuery = val
			a.StepCursor, a.pinnedStep = 0, 0
			if seq := a.selectedStepSeq(); seq > 0 && a.Svc != nil {
				a.detailReq = a.nextReq()
				return a, loadStepDetailCmd(a.Svc, a.detailReq, seq)
			}
		}
		return a, nil
	default:
		if changed, _ := a.FilterInput.HandleKey(msg); changed && a.Workspace == WsTimeline {
			a.FilterQuery = a.FilterInput.Value
			a.StepCursor, a.pinnedStep = 0, 0
		}
		return a, nil
	}
}

func (a *App) handleOmnibarKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := a.DropdownItems()

	switch msg.Type {
	case tea.KeyCtrlB:
		if a.Workspace == WsHub {
			a.SidebarOpen = !a.SidebarOpen
			return a, nil
		}
		a.Omnibar.Input.HandleKey(msg)
		return a, nil
	case tea.KeyCtrlL:
		if a.Workspace == WsHub {
			a.Stream = nil
			a.StreamScroll = 0
			a.Toast = "stream cleared"
			a.ToastErr = false
		}
		return a, nil
	case tea.KeyCtrlT:
		a.cycleTheme()
		return a, nil
	case tea.KeyCtrlK, tea.KeyCtrlP:
		a.Omnibar.Input.Set("/")
		a.Omnibar.DropCursor = 0
		return a, nil
	case tea.KeyCtrlR:
		a.Omnibar.RecallPrev()
		return a, nil
	case tea.KeyPgUp:
		if a.Workspace == WsHub {
			a.StreamScroll += 8
		}
		return a, nil
	case tea.KeyPgDown:
		if a.Workspace == WsHub {
			a.StreamScroll = max(0, a.StreamScroll-8)
		}
		return a, nil
	case tea.KeyEsc:
		if a.Omnibar.Input.Value != "" {
			a.Omnibar.Input.Clear()
			a.Omnibar.DropCursor = 0
			// From non-Hub workspaces, Esc closes the omnibar right back to workspace!
			if a.Workspace != WsHub {
				a.Omnibar.Focused = false
			}
			return a, nil
		}
		a.Omnibar.Focused = false
		if a.Toast != "" {
			a.Toast = ""
		}
		return a, nil

	case tea.KeyUp:
		if len(items) > 0 {
			if a.Omnibar.DropCursor > 0 {
				a.Omnibar.DropCursor--
			}
			return a, nil
		}
		// Navigate interactive search results card in Hub when input is empty.
		if a.Workspace == WsHub && a.Omnibar.Input.Value == "" {
			if len(a.Stream) > 0 && len(a.Stream[len(a.Stream)-1].Results) > 0 {
				a.StreamScroll = 0
				if a.SearchCursor > 0 {
					a.SearchCursor--
				}
				return a, nil
			}
			if len(a.Omnibar.History) > 0 {
				a.Omnibar.RecallPrev()
				return a, nil
			}
			a.StreamScroll += 3
		}
		return a, nil

	case tea.KeyDown:
		if len(items) > 0 {
			if a.Omnibar.DropCursor < len(items)-1 {
				a.Omnibar.DropCursor++
			}
			return a, nil
		}
		if a.Workspace == WsHub && a.Omnibar.Input.Value == "" {
			if len(a.Stream) > 0 && len(a.Stream[len(a.Stream)-1].Results) > 0 {
				resLen := len(a.Stream[len(a.Stream)-1].Results)
				a.StreamScroll = 0
				if a.SearchCursor < resLen-1 {
					a.SearchCursor++
				}
				return a, nil
			}
			a.StreamScroll = max(0, a.StreamScroll-3)
		}
		return a, nil

	case tea.KeyTab:
		if len(items) > 0 && a.Omnibar.DropCursor >= 0 && a.Omnibar.DropCursor < len(items) {
			it := items[a.Omnibar.DropCursor]
			switch it.Mode {
			case OmniSlash:
				if it.Spec != nil {
					a.Omnibar.Input.Set(it.Spec.Name + " ")
				} else {
					a.Omnibar.Input.Set(it.Primary + " ")
				}
			case OmniFile:
				if _, _, idx := a.Omnibar.ActiveToken(); idx >= 0 {
					a.Omnibar.Input.Set(a.Omnibar.Input.Value[:idx] + "@" + it.FilePath + " ")
				}
			case OmniStep:
				if _, _, idx := a.Omnibar.ActiveToken(); idx >= 0 {
					a.Omnibar.Input.Set(a.Omnibar.Input.Value[:idx] + fmt.Sprintf("#%d ", it.StepSeq))
				}
			case OmniSymbol:
				if _, _, idx := a.Omnibar.ActiveToken(); idx >= 0 {
					a.Omnibar.Input.Set(a.Omnibar.Input.Value[:idx] + "$" + it.SymbolRef + " ")
				}
			}
			a.Omnibar.DropCursor = 0
			return a, nil
		}
		// Tab on empty omnibar in Hub jumps straight into 2 Timeline!
		if a.Workspace == WsHub && strings.TrimSpace(a.Omnibar.Input.Value) == "" {
			return a.SwitchWorkspace(WsTimeline)
		}
		return a, nil

	case tea.KeyEnter:
		// If Hub input is empty and latest stream card has selectable search hits, jump!
		if a.Workspace == WsHub && strings.TrimSpace(a.Omnibar.Input.Value) == "" {
			if len(a.Stream) > 0 && len(a.Stream[len(a.Stream)-1].Results) > 0 {
				results := a.Stream[len(a.Stream)-1].Results
				idx := min(max(0, a.SearchCursor), len(results)-1)
				return a.jumpToSearchResult(results[idx])
			}
			return a, nil
		}
		return a.submitOmnibar(items)

	case tea.KeyBackspace:
		if a.Omnibar.Input.Value == "" && a.Workspace != WsHub {
			a.Omnibar.Focused = false
			return a, nil
		}
		if changed, _ := a.Omnibar.Input.HandleKey(msg); changed {
			a.Omnibar.DropCursor = 0
		}
		return a, nil

	default:
		// Prevent double leading slash "//" when opened via `/`.
		if a.Omnibar.Input.Value == "/" && msg.Type == tea.KeyRunes && string(msg.Runes) == "/" {
			return a, nil
		}
		if a.Omnibar.Input.Value == "" && msg.Type == tea.KeyRunes && string(msg.Runes) == "?" {
			a.openOverlay(OverlayHelp)
			return a, nil
		}
		if changed, _ := a.Omnibar.Input.HandleKey(msg); changed {
			a.Omnibar.DropCursor = 0
		}
		return a, nil
	}
}

func (a *App) submitOmnibar(items []OmnibarItem) (tea.Model, tea.Cmd) {
	raw := strings.TrimSpace(a.Omnibar.Input.Value)
	if raw == "" {
		return a, nil
	}

	mode, token, idx := a.Omnibar.ActiveToken()
	var selectedItem *OmnibarItem
	if len(items) > 0 && a.Omnibar.DropCursor >= 0 && a.Omnibar.DropCursor < len(items) {
		it := items[a.Omnibar.DropCursor]
		selectedItem = &it
	}

	// Complete highlighted autocomplete choice when no trailing args were typed.
	switch mode {
	case OmniSlash:
		if selectedItem != nil && selectedItem.Spec != nil && !strings.Contains(strings.TrimPrefix(raw, "/"), " ") {
			raw = selectedItem.Spec.Name
		} else if selectedItem != nil && selectedItem.Spec != nil {
			// Also match two-word commands like "/trail create" or "/graph impact" if exact prefix.
			lowRaw := strings.ToLower(raw)
			if strings.HasPrefix(strings.ToLower(selectedItem.Spec.Name), lowRaw) {
				raw = selectedItem.Spec.Name
			}
		}
	case OmniFile:
		if selectedItem != nil && idx >= 0 {
			raw = strings.TrimSpace(a.Omnibar.Input.Value[:idx] + "@" + selectedItem.FilePath)
		}
	case OmniStep:
		_, notANumber := strconv.ParseInt(token, 10, 64)
		if selectedItem != nil && idx >= 0 && (notANumber != nil || a.Omnibar.DropCursor > 0) {
			raw = strings.TrimSpace(a.Omnibar.Input.Value[:idx] + fmt.Sprintf("#%d", selectedItem.StepSeq))
		}
	case OmniSymbol:
		if selectedItem != nil && idx >= 0 {
			raw = strings.TrimSpace(a.Omnibar.Input.Value[:idx] + "$" + selectedItem.SymbolRef)
		}
	}

	// Single deduplicated history recording!
	a.Omnibar.RecordHistory(raw)
	a.Omnibar.Input.Clear()
	a.Omnibar.DropCursor = 0
	if a.Workspace != WsHub {
		a.Omnibar.Focused = false
	}

	// 1. !shell passthrough (user permissions, 64 KiB cap, 20s timeout, redacted, Esc-cancelable)
	if strings.HasPrefix(raw, "!") {
		cmdLine := strings.TrimSpace(strings.TrimPrefix(raw, "!"))
		if cmdLine == "" {
			return a, nil
		}
		return a.startShellCmd(cmdLine, a.Workspace == WsHub)
	}

	// 2. /command execution (3-Tier CommandRegistry)
	if strings.HasPrefix(raw, "/") {
		return a.ExecuteSlashCommand(raw)
	}

	// 3. #step jump (optionally `#N diff`, `#N rewind`, `#N resume`, `#N fork`)
	if strings.HasPrefix(raw, "#") {
		fields := strings.Fields(strings.TrimPrefix(raw, "#"))
		if len(fields) > 0 {
			if seq, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
				if len(fields) > 1 {
					action := strings.ToLower(fields[1])
					switch action {
					case "diff":
						return a.openFullDiff(seq)
					case "rewind":
						return a.startRewindPreview(seq, false, false)
					case "resume":
						return a.openFormModal(newResumeForm(strconv.FormatInt(seq, 10)))
					case "fork":
						return a.openFormModal(newForkForm(strconv.FormatInt(seq, 10)))
					}
				}
				return a.jumpToStep(seq)
			}
		}
	}

	// 4. $symbol jump directly into 5 Graph -> Impact Tree
	if strings.HasPrefix(raw, "$") {
		sym := strings.TrimSpace(strings.TrimPrefix(raw, "$"))
		if sym != "" {
			a.Workspace = WsGraph
			a.SubTab[WsGraph] = 1
			a.Omnibar.Focused = false
			return a.runGraphImpact(sym, a.ImpactDirection, a.ImpactDepth)
		}
	}

	// 5. @file + optional query OR plain text -> Parallel Unified Search (History + Brain + Graph)
	var filePath string
	var queryWords []string
	for _, tok := range strings.Fields(raw) {
		if strings.HasPrefix(tok, "@") && len(tok) > 1 && filePath == "" {
			filePath = strings.TrimPrefix(tok, "@")
		} else {
			queryWords = append(queryWords, tok)
		}
	}
	query := strings.Join(queryWords, " ")
	if a.Workspace != WsHub {
		a.LastWorkspace = a.Workspace
		a.Workspace = WsHub
		a.Omnibar.Focused = true
	}
	if a.Svc == nil {
		return a, nil
	}
	a.Busy = true
	if filePath != "" {
		a.BusyLabel = "Inspecting @" + filePath + "..."
	} else {
		a.BusyLabel = "Searching History, Brain & Graph..."
	}
	a.searchReq = a.nextReq()
	return a, searchUnifiedCmd(a.Svc, a.searchReq, query, filePath)
}

func (a *App) jumpToStep(seq int64) (tea.Model, tea.Cmd) {
	a.Workspace = WsTimeline
	a.SubTab[WsTimeline] = 0
	a.Overlay = OverlayNone
	a.Omnibar.Focused = false
	a.FilterQuery = ""
	a.selectStep(seq)
	if a.Svc != nil {
		a.detailReq = a.nextReq()
		return a, loadStepDetailCmd(a.Svc, a.detailReq, seq)
	}
	return a, nil
}

func (a *App) jumpToSearchResult(res UnifiedResult) (tea.Model, tea.Cmd) {
	switch res.Source {
	case "history":
		if res.Step > 0 {
			return a.jumpToStep(res.Step)
		}
		return a.SwitchWorkspace(WsTimeline)
	case "memory":
		a.BrainQuery = res.Title
		return a.SwitchWorkspace(WsBrain)
	case "code":
		sym := NonEmpty(res.Symbol, res.Title)
		a.Workspace = WsGraph
		a.SubTab[WsGraph] = 1
		a.Omnibar.Focused = false
		return a.runGraphImpact(sym, a.ImpactDirection, a.ImpactDepth)
	default:
		return a, nil
	}
}

func (a *App) handleWorkspaceKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Global workspace controls.
	switch key {
	case "q":
		return a.quit()
	case "1", "2", "3", "4", "5", "6", "7":
		return a.SwitchWorkspace(Workspace(key[0] - '1'))
	case "`":
		if a.Workspace == WsHub {
			target := a.LastWorkspace
			if target == WsHub {
				target = WsTimeline
			}
			return a.SwitchWorkspace(target)
		}
		return a.SwitchWorkspace(WsHub)
	case "[", "shift+tab":
		return a.switchSubTab(-1)
	case "]":
		return a.switchSubTab(1)
	case "tab":
		if a.Workspace == WsHub {
			return a.SwitchWorkspace(WsTimeline)
		}
		if a.subTabCount(a.Workspace) > 1 {
			return a.switchSubTab(1)
		}
		return a.SwitchWorkspace((a.Workspace + 1) % workspaceCount)
	case "/", ":", "ctrl+k", "ctrl+p":
		a.Omnibar.Focused = true
		if key == "/" || key == ":" || key == "ctrl+k" || key == "ctrl+p" {
			a.Omnibar.Input.Set("/")
		}
		a.Omnibar.DropCursor = 0
		return a, nil
	case "?":
		a.openOverlay(OverlayHelp)
		return a, nil
	case "t", "ctrl+t":
		a.cycleTheme()
		return a, nil
	case "ctrl+b":
		if a.Workspace == WsHub {
			a.SidebarOpen = !a.SidebarOpen
		}
		return a, nil
	case "Y":
		return a.CopyActiveContent()
	case "h", "left":
		a.Pane = 0
		return a, nil
	case "l", "right":
		// Note: in Brain subtab 1 (Facts), 'l' lists facts!
		if a.Workspace == WsBrain && a.SubTab[WsBrain] == 1 {
			return a.runBrainSubcmd("Loading Brain facts...", []string{"facts", "list"})
		}
		a.Pane = 1
		return a, nil
	case "esc":
		if a.FilterQuery != "" {
			selected := a.selectedStepSeq()
			a.FilterQuery = ""
			a.StepCursor = 0
			if selected != 0 {
				a.selectStep(selected)
			}
			return a, a.showSelectedStep()
		}
		if a.Toast != "" {
			a.Toast = ""
			return a, nil
		}
		return a, nil
	case "i":
		if a.Uninitialized {
			return a.startBinaryCmd("Initializing Trace...", "", []string{"init"}, true, a.Workspace == WsHub, -1)
		}
		if a.Workspace == WsGraph && a.SubTab[WsGraph] == 1 && a.ImpactSymbol != "" {
			return a.runGraphImpact(a.ImpactSymbol, a.ImpactDirection, a.ImpactDepth)
		}
		return a, nil
	case "D":
		return a.startBinaryCmd("Running doctor...", "", []string{"doctor"}, false, false, -1)
	case "R":
		if a.Workspace == WsTrails && a.SubTab[WsTrails] == 0 {
			return a.openFormModal(newReviewForm())
		}
		if a.Workspace == WsTimeline && a.SubTab[WsTimeline] == 2 {
			return a.previewOpRestore()
		}
		return a.startBinaryCmd("Refreshing Brain & Graph...", "", []string{"companions", "refresh"}, true, false, -1)
	case "P":
		return a.startBinaryCmd("Pushing history to Trace...", "", []string{"sync", "push"}, true, false, -1)
	case "j", "down":
		if a.Pane == 1 || a.activeListLen() == 0 {
			a.RightScroll++
			return a, nil
		}
		return a.moveListSelection(1)
	case "k", "up":
		if a.Pane == 1 || a.activeListLen() == 0 {
			a.RightScroll = max(0, a.RightScroll-1)
			return a, nil
		}
		return a.moveListSelection(-1)
	case "pgdown", "ctrl+d":
		a.RightScroll += 10
		return a, nil
	case "pgup", "ctrl+u":
		a.RightScroll = max(0, a.RightScroll-10)
		return a, nil
	case "g":
		if a.Workspace == WsTrails {
			return a.runActiveTrailCmd("Checking trail gate...", "gate")
		}
		if a.Pane == 1 || a.activeListLen() == 0 {
			a.RightScroll = 0
			return a, nil
		}
		return a.selectListIndex(0)
	case "G":
		if a.Workspace == WsSystem && a.SubTab[WsSystem] == 2 {
			return a.previewGC()
		}
		if a.Pane == 1 || a.activeListLen() == 0 {
			a.RightScroll += 500 // strictly clamped on Render
			return a, nil
		}
		if total := a.activeListLen(); total > 0 {
			return a.selectListIndex(total - 1)
		}
		return a, nil
	}

	// Workspace-specific shortcuts.
	switch a.Workspace {
	case WsHub:
		if key == "a" {
			return a.openAgentLauncherPicker()
		}
		if key == "enter" {
			a.Omnibar.Focused = true
			return a, nil
		}

	case WsTimeline:
		return a.handleTimelineKey(key)
	case WsTrails:
		return a.handleTrailsKey(key)
	case WsBrain:
		return a.handleBrainKey(key)
	case WsGraph:
		return a.handleGraphKey(key)
	case WsSync:
		return a.handleSyncKey(key)
	case WsSystem:
		return a.handleSystemKey(key)
	}
	return a, nil
}

func (a *App) handleTimelineKey(key string) (tea.Model, tea.Cmd) {
	switch a.SubTab[WsTimeline] {
	case 1: // Sessions & Tree
		if key == "u" {
			rows := flattenSessionTrees(a.SessionTrees)
			target := ""
			if len(rows) > 0 && a.SessionCursor < len(rows) {
				target = rows[a.SessionCursor].Node.ID
			}
			return a.openFormModal(newResumeForm(target))
		}
	case 2: // Oplog & Undo
		if key == "u" {
			return a.previewUndo()
		}
	default: // Steps
		switch key {
		case "f":
			a.FilterActive = true
			a.FilterInput.Set(a.FilterQuery)
			return a, nil
		case "d", "enter":
			if seq := a.selectedStepSeq(); seq > 0 {
				if a.DiffText != "" && a.DetailSeq == seq && key == "enter" {
					a.openOverlay(OverlayFullDiff)
					return a, nil
				}
				return a.openFullDiff(seq)
			}
		case "w":
			return a.openFormModal(newExplainForm(a.defaultPosition()))
		case "r":
			if seq := a.selectedStepSeq(); seq > 0 {
				return a.startRewindPreview(seq, false, false)
			}
		case "F":
			defStep := ""
			if seq := a.selectedStepSeq(); seq > 0 {
				defStep = strconv.FormatInt(seq, 10)
			}
			return a.openFormModal(newForkForm(defStep))
		case "u":
			defStep := ""
			if seq := a.selectedStepSeq(); seq > 0 {
				defStep = strconv.FormatInt(seq, 10)
			}
			return a.openFormModal(newResumeForm(defStep))
		case "e":
			return a.startBinaryCmd("Exporting PR Markdown...", "", []string{"export", "--format", "pr-markdown"}, false, false, -1)
		case "m":
			if a.HasMoreSteps && a.Svc != nil {
				return a, loadMoreStepsCmd(a.Svc, a.nextReq(), DefaultStepLimit, len(a.Steps))
			}
		}
	}
	return a, nil
}

func (a *App) handleTrailsKey(key string) (tea.Model, tea.Cmd) {
	switch a.SubTab[WsTrails] {
	case 1: // Findings triage
		if len(a.Findings) == 0 || a.FindingCursor >= len(a.Findings) {
			return a, nil
		}
		f := a.Findings[a.FindingCursor]
		switch key {
		case "r":
			return a.triageFinding(f.TrailID, f.FindingID, "resolved")
		case "d":
			return a.triageFinding(f.TrailID, f.FindingID, "dismissed")
		case "a":
			a.Toast = "Run `trace trail finding address " + f.TrailID + " " + f.FindingID + " --review REPORT.json` after follow-up review"
			a.ToastErr = true
			return a, nil
		}
	case 2: // Evals & Stack
		switch key {
		case "s":
			return a.runActiveTrailCmd("Inspecting trail stack...", "stack")
		case "p":
			return a.openFormModal(newPolicyCheckForm())
		case "c":
			return a.startBinaryCmd("Listing comments...", "", []string{"comments", "list"}, false, false, -1)
		}
	default: // Trails list
		switch key {
		case "n":
			return a.openFormModal(newTrailCreateForm())
		case "s":
			return a.runActiveTrailCmd("Inspecting trail stack...", "stack")
		case "p":
			return a.openFormModal(newPolicyCheckForm())
		case "c":
			return a.startBinaryCmd("Listing comments...", "", []string{"comments", "list"}, false, false, -1)
		}
	}
	return a, nil
}

func (a *App) handleBrainKey(key string) (tea.Model, tea.Cmd) {
	switch a.SubTab[WsBrain] {
	case 1: // Facts & Drift
		switch key {
		case "c":
			return a.runBrainSubcmd("Checking stale Brain facts...", []string{"facts", "check-stale", "--graph-db", companions.DBPath(a.Root, "graph")})
		}
	case 2: // Consolidation
		switch key {
		case "v":
			return a.runBrainSubcmd("Reviewing consolidation queue...", []string{"consolidate", "review"})
		case "a":
			return a.openFormModal(newBrainConsolidateForm("apply"))
		case "x":
			return a.openFormModal(newBrainConsolidateForm("reject"))
		case "u":
			return a.openFormModal(newBrainConsolidateForm("undo"))
		}
	case 3: // Patterns
		switch key {
		case "p":
			return a.runBrainSubcmd("Loading Brain patterns...", []string{"patterns"})
		case "e":
			return a.runBrainSubcmd("Exporting Brain Markdown...", []string{"export", "--format", "md"})
		}
	default: // Memories
		switch key {
		case "f":
			a.FilterActive = true
			a.FilterInput.Set(a.BrainQuery)
			return a, nil
		case "n":
			return a.openFormModal(newRememberForm(""))
		case "c":
			return a.runBrainSubcmd("Checking stale Brain facts...", []string{"facts", "check-stale", "--graph-db", companions.DBPath(a.Root, "graph")})
		case "e":
			return a.runBrainSubcmd("Exporting Brain Markdown...", []string{"export", "--format", "md"})
		}
	}
	return a, nil
}

func (a *App) handleGraphKey(key string) (tea.Model, tea.Cmd) {
	switch a.SubTab[WsGraph] {
	case 1: // Impact Tree
		switch key {
		case "d":
			switch a.ImpactDirection {
			case "callers":
				a.ImpactDirection = "callees"
			case "callees":
				a.ImpactDirection = "both"
			default:
				a.ImpactDirection = "callers"
			}
			if a.ImpactSymbol != "" {
				return a.runGraphImpact(a.ImpactSymbol, a.ImpactDirection, a.ImpactDepth)
			}
		case "+", "=":
			if a.ImpactDepth < 5 {
				a.ImpactDepth++
			}
			if a.ImpactSymbol != "" {
				return a.runGraphImpact(a.ImpactSymbol, a.ImpactDirection, a.ImpactDepth)
			}
		case "-", "_":
			if a.ImpactDepth > 1 {
				a.ImpactDepth--
			}
			if a.ImpactSymbol != "" {
				return a.runGraphImpact(a.ImpactSymbol, a.ImpactDirection, a.ImpactDepth)
			}
		case "n":
			if a.ImpactSymbol != "" {
				return a.runGraphInspect(1, a.ImpactSymbol, []string{"neighbors", "--", a.ImpactSymbol})
			}
		case "f":
			if a.ImpactSymbol != "" {
				return a.runGraphInspect(1, a.ImpactSymbol, []string{"def", "--", a.ImpactSymbol})
			}
		}
	case 2: // Diff Changes
		if key == "c" {
			return a.runGraphInspect(2, "", []string{"inspect", "changes"})
		}
	case 3: // Audits
		if key == "enter" && a.AuditCursor >= 0 && a.AuditCursor < len(graphAudits) {
			au := graphAudits[a.AuditCursor]
			return a.runGraphInspect(3, au.Name, au.Args)
		}
	default: // Symbols
		switch key {
		case "f":
			a.FilterActive = true
			a.FilterInput.Set(a.GraphQuery)
			return a, nil
		case "enter":
			if len(a.GraphCtx.Symbols) > 0 && a.GraphCursor < len(a.GraphCtx.Symbols) {
				sym := a.GraphCtx.Symbols[a.GraphCursor]
				ref := NonEmpty(sym.ID, sym.Name)
				a.SubTab[WsGraph] = 1
				a.ImpactSymbol = sym.Name
				return a.runGraphImpact(ref, a.ImpactDirection, a.ImpactDepth)
			}
		case "e":
			return a.startBinaryCmd("Building Graph HTML report...", "trace-graph",
				[]string{"--db", companions.DBPath(a.Root, "graph"), "--repo", a.Root, "report", "--format", "html"}, false, false, -1)
		}
	}
	return a, nil
}

func (a *App) handleSyncKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "p":
		return a.startBinaryCmd("Previewing sync...", "", []string{"sync", "--dry-run"}, false, false, -1)
	case "u":
		return a.openFormModal(newPullForm())
	case "a":
		sub := "enable-auto"
		if a.SyncInfo.AutoSync {
			sub = "disable-auto"
		}
		return a.startBinaryCmd("Updating auto-sync...", "", []string{"sync", sub}, true, false, -1)
	case "v":
		return a.startBinaryCmd("Verifying live connection...", "", []string{"whoami"}, false, false, -1)
	case "L", "A":
		return a.openAccount()
	case "X":
		return a.confirmSignOut()
	case "w":
		return a.startBinaryCmd("Writing Git notes...", "", []string{"notes", "write"}, true, false, -1)
	case "N":
		return a.startBinaryCmd("Pushing Git notes...", "", []string{"notes", "push"}, false, false, -1)
	case "V":
		return a.startBinaryCmd("Verifying Git notes...", "", []string{"notes", "verify"}, false, false, -1)
	case "S":
		sub := "start"
		if a.SyncInfo.DaemonUp {
			sub = "stop"
		}
		return a.startBinaryCmd("Daemon "+sub+"...", "", []string{"daemon", sub}, true, false, -1)
	case "W":
		return a.launchInteractive("trace dashboard", "dashboard")
	}
	return a, nil
}

func (a *App) handleSystemKey(key string) (tea.Model, tea.Cmd) {
	switch a.SubTab[WsSystem] {
	case 1: // Attribution & Tokens
		switch key {
		case "T":
			return a.startBinaryCmd("Analyzing tokens...", "", []string{"tokens"}, false, false, -1)
		case "A":
			return a.startBinaryCmd("Building attribution report...", "", []string{"report"}, false, false, -1)
		}
	case 2: // Health & GC
		switch key {
		case "F":
			return a.startBinaryCmd("Running doctor --fix...", "", []string{"doctor", "--fix"}, true, false, -1)
		case "U":
			return a.startBinaryCmd("Checking for updates...", "", []string{"update-check"}, false, false, -1)
		}
	default: // Agents & Config
		rows := a.buildSystemRows()
		if len(rows) == 0 || a.SystemCursor >= len(rows) {
			return a, nil
		}
		r := rows[a.SystemCursor]
		switch key {
		case " ":
			switch r.Kind {
			case "agent":
				return a.toggleAgent(r.Key, !r.Enabled)
			case "switch":
				return a.toggleConfig(r.Key, !r.Enabled)
			case "otlp":
				return a.openFormModal(newOTLPForm(a.OTLPEndpoint))
			}
		case "enter":
			switch r.Kind {
			case "agent":
				if r.CanLaunch {
					return a.launchInteractive("trace run "+r.Key, "run", r.Key)
				}
				return a.toggleAgent(r.Key, !r.Enabled)
			case "switch":
				return a.toggleConfig(r.Key, !r.Enabled)
			case "otlp":
				return a.openFormModal(newOTLPForm(a.OTLPEndpoint))
			}
		}
	}
	return a, nil
}

// --- Command Execution, Forms & Safe Rewind ---

// ExecuteSlashCommand dispatches a `/...` command through the 3-tier CommandRegistry.
func (a *App) ExecuteSlashCommand(raw string) (tea.Model, tea.Cmd) {
	clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
	if clean == "" {
		return a, nil
	}
	fields := strings.Fields(clean)
	name := strings.ToLower(fields[0])
	intoHub := a.Workspace == WsHub

	// Match the longest registered command prefix first (4-word -> 3-word -> 2-word -> 1-word)
	// so 3-word companion tools (e.g. "/brain consolidate scan", "/brain documents list",
	// "/brain workspace query") dispatch cleanly instead of falling through.
	for n := min(len(fields), 4); n >= 1; n-- {
		prefix, rest, ok := splitPrefixWords(clean, n)
		if !ok {
			continue
		}
		if spec, found := a.Registry.Lookup(prefix); found {
			return a.dispatchCommandSpec(spec, rest, intoHub)
		}
	}

	// Custom fallback: execute any arbitrary trace CLI subcommand cleanly.
	words, ok := a.splitArgs(clean)
	if !ok {
		return a, nil
	}
	reload := name == "enable" || name == "disable" || name == "init"
	return a.startBinaryCmd("Running trace "+clean+"...", "", words, reload, intoHub, -1)
}

func (a *App) dispatchCommandSpec(spec CommandSpec, rest string, intoHub bool) (tea.Model, tea.Cmd) {
	if spec.ActionID != "" {
		switch spec.ActionID {
		case "ws-hub":
			return a.SwitchWorkspace(WsHub)
		case "ws-timeline":
			return a.SwitchWorkspace(WsTimeline)
		case "ws-sessions":
			a.SubTab[WsTimeline] = 1
			return a.SwitchWorkspace(WsTimeline)
		case "ws-oplog":
			a.SubTab[WsTimeline] = 2
			return a.SwitchWorkspace(WsTimeline)
		case "ws-trails":
			a.SubTab[WsTrails] = 0
			return a.SwitchWorkspace(WsTrails)
		case "ws-findings":
			a.SubTab[WsTrails] = 1
			return a.SwitchWorkspace(WsTrails)
		case "ws-brain":
			if rest != "" {
				a.BrainQuery = rest
			}
			a.SubTab[WsBrain] = 0
			return a.SwitchWorkspace(WsBrain)
		case "ws-graph":
			if rest != "" {
				a.GraphQuery = rest
			}
			a.SubTab[WsGraph] = 0
			return a.SwitchWorkspace(WsGraph)
		case "ws-sync":
			return a.SwitchWorkspace(WsSync)
		case "ws-system":
			a.SubTab[WsSystem] = 0
			return a.SwitchWorkspace(WsSystem)
		case "ws-stats":
			if rest != "" {
				extra, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				return a.startBinaryCmd("Running stats...", "", append([]string{"stats"}, extra...), false, intoHub, -1)
			}
			a.SubTab[WsSystem] = 1
			return a.SwitchWorkspace(WsSystem)
		case "sidebar":
			a.SidebarOpen = !a.SidebarOpen
			return a, nil
		case "help":
			a.openOverlay(OverlayHelp)
			return a, nil
		case "quit":
			return a.quit()
		case "clear":
			a.FilterQuery = ""
			a.BrainQuery = ""
			a.GraphQuery = ""
			a.Toast = ""
			a.Stream = nil
			a.StreamScroll = 0
			a.StepCursor, a.pinnedStep = 0, 0
			return a, a.showSelectedStep()
		case "copy":
			return a.CopyActiveContent()
		case "theme":
			target := strings.ToLower(strings.TrimSpace(rest))
			if target == "" {
				target = NextThemeName(a.Theme.Name)
			}
			a.Theme = ThemeByName(target)
			a.Toast = "theme: " + a.Theme.Name
			a.ToastErr = false
			return a, nil
		case "filter":
			switch a.Workspace {
			case WsBrain:
				a.BrainQuery = rest
				return a.SwitchWorkspace(WsBrain)
			case WsGraph:
				a.GraphQuery = rest
				return a.SwitchWorkspace(WsGraph)
			default:
				a.FilterQuery = rest
				a.StepCursor, a.pinnedStep = 0, 0
				if seq := a.selectedStepSeq(); seq > 0 && a.Svc != nil {
					a.detailReq = a.nextReq()
					return a, loadStepDetailCmd(a.Svc, a.detailReq, seq)
				}
				return a, nil
			}
		case "run":
			if rest != "" {
				words, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				args := append([]string{"run"}, words...)
				return a.launchInteractive("trace "+strings.Join(args, " "), args...)
			}
			return a.openAgentLauncherPicker()
		case "account":
			return a.openAccount()
		case "login":
			if rest != "" {
				extra, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				return a.launchInteractive("trace login", append([]string{"login"}, extra...)...)
			}
			if a.SyncInfo.Configured && !a.SyncInfo.Expired {
				return a.openAccount()
			}
			return a.startLogin(false)
		case "connect":
			if rest != "" {
				extra, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				return a.launchInteractive("trace connect", append([]string{"connect"}, extra...)...)
			}
			if a.Uninitialized {
				a.Toast, a.ToastErr = "run /init first, then /connect", true
				return a, nil
			}
			return a.startLogin(true)
		case "dashboard":
			return a.launchInteractive("trace dashboard", "dashboard")
		case "explain":
			if strings.TrimSpace(rest) == "" {
				return a.openFormModal(newExplainForm(a.defaultPosition()))
			}
			return a.startExplain(strings.Fields(rest), intoHub)
		case "why":
			if strings.TrimSpace(rest) == "" {
				return a.openFormModal(newWhyForm(a.defaultPosition()))
			}
			return a.startWhyLookup(strings.TrimSpace(rest), intoHub)
		case "impact":
			if strings.TrimSpace(rest) == "" {
				defSym := a.ImpactSymbol
				if defSym == "" && len(a.GraphCtx.Symbols) > 0 && a.GraphCursor < len(a.GraphCtx.Symbols) {
					defSym = a.GraphCtx.Symbols[a.GraphCursor].Name
				}
				return a.openFormModal(newImpactForm(defSym))
			}
			a.Workspace = WsGraph
			a.SubTab[WsGraph] = 1
			a.Omnibar.Focused = false
			return a.runGraphImpact(strings.TrimSpace(rest), a.ImpactDirection, a.ImpactDepth)
		case "remember":
			if strings.TrimSpace(rest) == "" {
				return a.openFormModal(newRememberForm(""))
			}
			return a.startBinaryCmd("Saving Brain memory...", "trace-brain",
				[]string{"--db", companions.DBPath(a.Root, "brain"), "remember", "--", rest}, true, intoHub, -1)
		case "review":
			if strings.TrimSpace(rest) == "" {
				return a.openFormModal(newReviewForm())
			}
			extra, ok := a.splitArgs(rest)
			if !ok {
				return a, nil
			}
			return a.startBinaryCmd("Running review...", "", append([]string{"review"}, extra...), true, intoHub, -1)
		case "resume":
			if strings.TrimSpace(rest) == "" {
				defTarget := ""
				if seq := a.selectedStepSeq(); seq > 0 {
					defTarget = strconv.FormatInt(seq, 10)
				}
				return a.openFormModal(newResumeForm(defTarget))
			}
			extra, ok := a.splitArgs(rest)
			if !ok {
				return a, nil
			}
			return a.launchInteractive("trace resume "+rest, append([]string{"resume"}, extra...)...)
		case "trail-create":
			if strings.TrimSpace(rest) == "" {
				return a.openFormModal(newTrailCreateForm())
			}
			extra, ok := a.splitArgs(rest)
			if !ok {
				return a, nil
			}
			return a.startBinaryCmd("Creating trail...", "", append([]string{"trail", "create"}, extra...), true, intoHub, -1)
		case "trail-review":
			return a.runTrailCmd("Reviewing trail...", "review", rest, intoHub)
		case "trail-gate":
			return a.runTrailCmd("Checking trail gate...", "gate", rest, intoHub)
		case "trail-stack":
			return a.runTrailCmd("Inspecting trail stack...", "stack", rest, intoHub)
		case "pull":
			if strings.TrimSpace(rest) == "" {
				return a.openFormModal(newPullForm())
			}
			return a.startBinaryCmd("Pulling synced history...", "", []string{"sync", "pull", "--into", strings.TrimSpace(rest)}, true, intoHub, -1)
		case "rewind", "rewind-code", "rewind-undo":
			undo := spec.ActionID == "rewind-undo"
			codeOnly := spec.ActionID == "rewind-code" || strings.Contains(rest, "--code-only")
			cleanStep := strings.TrimSpace(strings.ReplaceAll(rest, "--code-only", ""))
			if cleanStep == "" && !undo {
				if seq := a.selectedStepSeq(); seq > 0 && a.Workspace == WsTimeline {
					return a.startRewindPreview(seq, codeOnly, false)
				}
				defStep := ""
				if seq := a.selectedStepSeq(); seq > 0 {
					defStep = strconv.FormatInt(seq, 10)
				}
				return a.openFormModal(newRewindForm(defStep))
			}
			var seq int64
			if cleanStep != "" {
				n, err := strconv.ParseInt(cleanStep, 10, 64)
				if err != nil || n < 0 || (undo && n == 0) {
					a.Toast = "Invalid step number: " + cleanStep
					a.ToastErr = true
					return a, nil
				}
				seq = n
			}
			return a.startRewindPreview(seq, codeOnly && !undo, undo)
		case "fork":
			if strings.TrimSpace(rest) == "" {
				defStep := ""
				if seq := a.selectedStepSeq(); seq > 0 {
					defStep = strconv.FormatInt(seq, 10)
				}
				return a.openFormModal(newForkForm(defStep))
			}
			extra, ok := a.splitArgs(rest)
			if !ok {
				return a, nil
			}
			args := append([]string{"fork"}, extra...)
			if !hasFlagArg(extra, "--no-launch") {
				args = append(args, "--no-launch")
			}
			return a.startBinaryCmd("Forking step...", "", args, false, intoHub, -1)
		case "undo":
			return a.previewUndo()
		case "diff":
			if seq := a.selectedStepSeq(); seq > 0 {
				return a.openFullDiff(seq)
			}
			a.Toast = "No step selected"
			return a, nil
		case "show":
			target := strings.TrimSpace(rest)
			if target == "" {
				seq := a.selectedStepSeq()
				if seq == 0 {
					a.Toast = "No step selected"
					return a, nil
				}
				target = strconv.FormatInt(seq, 10)
			}
			return a.startBinaryCmd("Inspecting step #"+target+"...", "", []string{"show", "--", target}, false, intoHub, -1)
		case "export-pr":
			return a.startBinaryCmd("Exporting PR Markdown...", "", []string{"export", "--format", "pr-markdown"}, false, intoHub, -1)
		case "push":
			args := []string{"sync", "push"}
			if rest != "" {
				extra, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				args = append(args, extra...)
			}
			return a.startBinaryCmd("Pushing to Trace...", "", args, true, intoHub, -1)
		case "sync-preview":
			return a.startBinaryCmd("Previewing upload...", "", []string{"sync", "--dry-run"}, false, intoHub, -1)
		case "auto-sync":
			arg := strings.ToLower(strings.TrimSpace(rest))
			if arg == "off" || arg == "disable" || arg == "false" {
				return a.startBinaryCmd("Disabling auto-sync...", "", []string{"sync", "disable-auto"}, true, intoHub, -1)
			}
			return a.startBinaryCmd("Enabling auto-sync...", "", []string{"sync", "enable-auto"}, true, intoHub, -1)
		case "whoami":
			return a.startBinaryCmd("Checking connection...", "", []string{"whoami"}, false, intoHub, -1)
		case "logout":
			if rest != "" {
				extra, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				return a.startBinaryCmd("Signing out...", "", append([]string{"logout"}, extra...), true, intoHub, -1)
			}
			return a.confirmSignOut()
		case "notes":
			sub := strings.TrimSpace(rest)
			if sub == "" {
				sub = "verify"
			}
			extra, ok := a.splitArgs(sub)
			if !ok {
				return a, nil
			}
			return a.startBinaryCmd("Running notes "+sub+"...", "", append([]string{"notes"}, extra...), true, intoHub, -1)
		case "daemon":
			sub := strings.ToLower(strings.TrimSpace(rest))
			switch sub {
			case "", "status":
				return a.startBinaryCmd("Checking daemon status...", "", []string{"status"}, false, intoHub, -1)
			case "start", "stop":
				return a.startBinaryCmd("Daemon "+sub+"...", "", []string{"daemon", sub}, true, intoHub, -1)
			default:
				a.Toast = "Usage: /daemon [start|stop|status]"
				a.ToastErr = true
				return a, nil
			}
		case "init":
			return a.startBinaryCmd("Initializing Trace...", "", []string{"init"}, true, intoHub, -1)
		case "setup":
			return a.startBinaryCmd("Running setup...", "", []string{"setup"}, true, intoHub, -1)
		case "enable":
			args := []string{"enable"}
			if rest != "" {
				extra, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				args = append(args, extra...)
			}
			return a.startBinaryCmd("Enabling Trace...", "", args, true, intoHub, -1)
		case "disable":
			args := []string{"disable"}
			if rest != "" {
				extra, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				args = append(args, extra...)
			}
			return a.startBinaryCmd("Pausing Trace...", "", args, true, intoHub, -1)
		case "refresh":
			return a.startBinaryCmd("Refreshing Brain & Graph...", "", []string{"companions", "refresh"}, true, intoHub, -1)
		case "doctor":
			return a.startBinaryCmd("Running doctor...", "", []string{"doctor"}, false, intoHub, -1)
		case "doctor-fix":
			return a.startBinaryCmd("Running doctor --fix...", "", []string{"doctor", "--fix"}, true, intoHub, -1)
		case "gc":
			return a.previewGC()
		case "stats-ai":
			return a.startBinaryCmd("Computing AI attribution...", "", []string{"stats", "--ai-attribution"}, false, intoHub, -1)
		case "tokens":
			return a.startBinaryCmd("Analyzing tokens...", "", []string{"tokens"}, false, intoHub, -1)
		case "update-check":
			return a.startBinaryCmd("Checking for updates...", "", []string{"update-check"}, false, intoHub, -1)
		case "brain-facts":
			return a.startBinaryCmd("Loading Brain facts...", "trace-brain", []string{"--db", companions.DBPath(a.Root, "brain"), "facts", "list"}, false, intoHub, -1)
		case "brain-stale":
			return a.startBinaryCmd("Checking stale Brain facts...", "trace-brain", []string{"--db", companions.DBPath(a.Root, "brain"), "facts", "check-stale", "--graph-db", companions.DBPath(a.Root, "graph")}, false, intoHub, -1)
		case "brain-export":
			return a.startBinaryCmd("Exporting Brain Markdown...", "trace-brain", []string{"--db", companions.DBPath(a.Root, "brain"), "export", "--format", "md"}, false, intoHub, -1)
		case "brain-consolidate":
			args := []string{"--db", companions.DBPath(a.Root, "brain"), "consolidate"}
			if strings.TrimSpace(rest) == "" {
				args = append(args, "review")
			} else {
				extra, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				if len(extra) == 1 {
					switch strings.ToLower(extra[0]) {
					case "apply", "reject", "undo":
						return a.openFormModal(newBrainConsolidateForm(strings.ToLower(extra[0])))
					}
				}
				args = append(args, extra...)
			}
			return a.startBinaryCmd("Running Brain consolidate...", "trace-brain", args, true, intoHub, -1)
		case "graph-report":
			args := []string{"--db", companions.DBPath(a.Root, "graph"), "--repo", a.Root, "report"}
			format := "html"
			if strings.TrimSpace(rest) == "" {
				args = append(args, "--format", "html")
			} else {
				extra, ok := a.splitArgs(rest)
				if !ok {
					return a, nil
				}
				if len(extra) > 0 && !strings.HasPrefix(extra[0], "-") {
					switch strings.ToLower(extra[0]) {
					case "html":
						format = "html"
						args = append(args, "--format", "html")
						args = append(args, extra[1:]...)
					case "md", "markdown":
						format = "md"
						args = append(args, "--format", "md")
						args = append(args, extra[1:]...)
					default:
						a.Toast = "Usage: /graph report [html|md]"
						a.ToastErr = true
						return a, nil
					}
				} else if hasFlagArg(extra, "--format") {
					format = ""
					args = append(args, extra...)
				} else {
					args = append(args, "--format", "html")
					args = append(args, extra...)
				}
			}
			label := "Building Graph report..."
			if format != "" {
				label = "Building Graph " + strings.ToUpper(format) + " report..."
			}
			return a.startBinaryCmd(label, "trace-graph", args, false, intoHub, -1)
		}
	}

	// Tier 3 Companion tools
	if spec.Tier == TierCompanion && spec.Binary != "" {
		extra, ok := a.splitArgs(rest)
		if !ok {
			return a, nil
		}
		if spec.Name == "/brain verify" && len(extra) == 0 {
			return a.openFormModal(newBrainVerifyForm())
		}
		if spec.Name == "/brain workspace query" && len(extra) == 0 {
			return a.openFormModal(newBrainWorkspaceQueryForm(companions.DBPath(a.Root, "brain")))
		}

		args := make([]string, 0, len(spec.Args)+len(extra)+8)
		if spec.Binary == "trace-brain" {
			args = append(args, "--db", companions.DBPath(a.Root, "brain"))
		} else if spec.Binary == "trace-graph" {
			args = append(args, "--db", companions.DBPath(a.Root, "graph"), "--repo", a.Root)
		}

		switch spec.Name {
		case "/brain documents list":
			args = append(args, "documents", "list")
			if !hasFlagArg(extra, "--root") && a.Root != "" {
				args = append(args, "--root", a.Root)
			}
			args = append(args, extra...)
		case "/brain verify":
			args = append(args, "verify")
			if !hasAnyFlag(extra) {
				args = append(args, "--")
			}
			args = append(args, extra...)
		case "/brain workspace query":
			args = append(args, "workspace", "query")
			if !hasFlagArg(extra, "--databases") && a.Root != "" {
				args = append(args, "--databases", companions.DBPath(a.Root, "brain"))
			}
			if !hasAnyFlag(extra) {
				args = append(args, "--")
			}
			args = append(args, extra...)
		case "/graph neighbors", "/graph def":
			args = append(args, spec.Args...)
			if len(extra) > 0 && !hasAnyFlag(extra) {
				args = append(args, "--")
			}
			args = append(args, extra...)
		default:
			args = append(args, spec.Args...)
			if spec.Name == "/brain stale" {
				args = append(args, "--graph-db", companions.DBPath(a.Root, "graph"))
			}
			args = append(args, extra...)
		}
		return a.startBinaryCmd("Running "+spec.Name+"...", spec.Binary, args, false, intoHub, -1)
	}

	// Tier 2 Auto-discovered Cobra commands
	if len(spec.CLIPath) > 0 {
		args := append([]string(nil), spec.CLIPath...)
		if rest != "" {
			extra, ok := a.splitArgs(rest)
			if !ok {
				return a, nil
			}
			args = append(args, extra...)
		}
		return a.startBinaryCmd("Running trace "+strings.Join(args, " ")+"...", "", args, false, intoHub, -1)
	}

	return a, nil
}

func (a *App) submitForm(form *FormModal) (tea.Model, tea.Cmd) {
	intoHub := a.Workspace == WsHub
	switch form.ID {
	case "explain":
		args := []string{form.Value("position")}
		if form.Value("conversation") == "true" {
			args = append(args, "--conversation")
		}
		return a.startExplain(args, intoHub)

	case "why":
		return a.startWhyLookup(form.Value("position"), intoHub)

	case "impact":
		sym := form.Value("symbol")
		dir := NonEmpty(form.Value("direction"), "callers")
		depth, _ := strconv.Atoi(form.Value("depth"))
		if depth < 1 {
			depth = 2
		}
		a.Workspace = WsGraph
		a.SubTab[WsGraph] = 1
		a.Omnibar.Focused = false
		return a.runGraphImpact(sym, dir, depth)

	case "remember":
		note := form.Value("note")
		scope := NonEmpty(form.Value("scope"), "project")
		args := []string{"--db", companions.DBPath(a.Root, "brain"), "remember", "--scope", scope, "--", note}
		return a.startBinaryCmd("Saving Brain memory...", "trace-brain", args, true, intoHub, -1)

	case "review":
		args := []string{"review"}
		switch form.Value("scope") {
		case "staged":
			args = append(args, "--staged")
		case "HEAD~1..HEAD":
			args = append(args, "--rev", "HEAD~1..HEAD")
		}
		if ag := form.Value("agents"); ag != "" {
			if strings.Contains(ag, ",") {
				args = append(args, "--agents", ag)
			} else {
				args = append(args, "--agent", ag)
			}
		}
		if judge := form.Value("judge"); judge != "" && judge != "none" {
			args = append(args, "--judge", judge)
		}
		if form.Bool("provenance") {
			args = append(args, "--with-provenance")
		}
		if form.Bool("impact") && form.Value("scope") == "HEAD~1..HEAD" {
			args = append(args, "--with-impact")
		}
		return a.startBinaryCmd("Running multi-agent review...", "", args, true, intoHub, -1)

	case "resume":
		target := form.Value("target")
		args := []string{"resume"}
		if ag := form.Value("agent"); ag != "" && ag != "auto" {
			args = append(args, "--agent", ag)
		}
		if form.Bool("fork") {
			args = append(args, "--fork")
		} else if form.Bool("no_rewind") {
			args = append(args, "--no-rewind")
		}
		args = append(args, "--", target)
		return a.launchInteractive("trace "+strings.Join(args, " "), args...)

	case "trail-create":
		args := []string{"trail", "create", "--title", form.Value("title"), "--type", NonEmpty(form.Value("type"), "feature")}
		if goal := form.Value("goal"); goal != "" {
			args = append(args, "--goal", goal)
		}
		return a.startBinaryCmd("Creating trail...", "", args, true, intoHub, -1)

	case "pull":
		return a.startBinaryCmd("Pulling history...", "", []string{"sync", "pull", "--into", form.Value("dir")}, true, intoHub, -1)

	case "rewind":
		n, err := strconv.ParseInt(form.Value("step"), 10, 64)
		if err != nil || n < 0 {
			a.Toast = "Invalid step number"
			a.ToastErr = true
			return a, nil
		}
		return a.startRewindPreview(n, form.Value("mode") == "code-only", false)

	case "fork":
		args := []string{"fork"}
		if name := form.Value("name"); name != "" {
			args = append(args, "--name", name)
		}
		if ag := form.Value("agent"); ag != "" {
			args = append(args, "--agent", ag)
		}
		if form.Bool("no_launch") {
			args = append(args, "--no-launch", "--", form.Value("step"))
			return a.startBinaryCmd("Forking step...", "", args, false, intoHub, -1)
		}
		args = append(args, "--", form.Value("step"))
		return a.launchInteractive("trace "+strings.Join(args, " "), args...)

	case "policy-check":
		args := []string{"policy", "check", "--rev", form.Value("rev")}
		if fmtVal := form.Value("format"); fmtVal != "" && fmtVal != "text" {
			args = append(args, "--format", fmtVal)
		}
		return a.startBinaryCmd("Checking .trace-policy...", "", args, false, intoHub, -1)

	case "brain-consolidate-apply", "brain-consolidate-reject", "brain-consolidate-undo":
		action := strings.TrimPrefix(form.ID, "brain-consolidate-")
		propID := form.Value("id")
		if a.Workspace == WsBrain {
			return a.runBrainSubcmd("Running consolidate "+action+"...", []string{"consolidate", action, "--", propID})
		}
		args := []string{"--db", companions.DBPath(a.Root, "brain"), "consolidate", action, "--", propID}
		return a.startBinaryCmd("Running consolidate "+action+"...", "trace-brain", args, true, intoHub, -1)

	case "brain-verify":
		memID := form.Value("id")
		args := []string{"--db", companions.DBPath(a.Root, "brain"), "verify", "--", memID}
		return a.startBinaryCmd("Verifying Brain memory...", "trace-brain", args, false, intoHub, -1)

	case "brain-workspace-query":
		dbs := form.Value("databases")
		qWords, ok := a.splitArgs(form.Value("query"))
		if !ok {
			return a, nil
		}
		args := append([]string{"--db", companions.DBPath(a.Root, "brain"), "workspace", "query", "--databases", dbs, "--"}, qWords...)
		return a.startBinaryCmd("Querying Brain workspace...", "trace-brain", args, false, intoHub, -1)

	case "otlp-endpoint":
		if a.Svc == nil {
			return a, nil
		}
		val := form.Value("endpoint")
		a.Busy = true
		a.BusyLabel = "Saving OTLP endpoint..."
		reqID := a.nextReq()
		return a, func() tea.Msg {
			err := a.Svc.SetOTLPEndpoint(context.Background(), val)
			if err != nil {
				return MutationDoneMsg{ReqID: reqID, Toast: err.Error(), IsErr: true}
			}
			return MutationDoneMsg{ReqID: reqID, Toast: "otlp-endpoint updated", Reload: true}
		}
	}
	return a, nil
}

// --- Async Command Helpers ---

// uploadArgs recognizes the history upload commands, including the checkpoint
// alias and global flags before or between command words. Return nil for
// unrelated commands and previews. Never preview one repository and then run
// with a different --repo, or let later flags override --dry-run.
func uploadArgs(args []string) ([]string, error) {
	if len(args) == 0 || (args[0] != "sync" && args[0] != "checkpoint" && args[0] != "checkpoints" && !strings.HasPrefix(args[0], "-")) {
		return nil, nil
	}
	var words []string
	var unsupported, previewOnly, json bool
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; arg {
		case "--json":
			json = true
		case "--dry-run", "--dry-run=true", "--help", "-h":
			previewOnly = true
		case "--":
			unsupported = true
			i = len(args) // later words cannot select a subcommand
		case "--repo":
			unsupported = true
			i++ // the repository path
		default:
			if strings.HasPrefix(arg, "-") {
				unsupported = true
			} else {
				words = append(words, arg)
			}
		}
	}
	if len(words) == 0 {
		return nil, nil
	}
	switch words[0] {
	case "sync":
		if len(words) > 1 {
			switch words[1] {
			case "pull", "status", "disable-auto":
				return nil, nil
			case "push", "enable-auto":
			default:
				unsupported = true
			}
		}
	case "checkpoint", "checkpoints":
		if len(words) < 2 || words[1] != "push" {
			return nil, nil
		}
		words[0] = "sync" // same CLI action, with the normal upload cancellation policy
	default:
		return nil, nil
	}
	if unsupported || len(words) > 2 {
		return nil, errors.New("use the CLI for custom upload flags")
	}
	if previewOnly {
		return nil, nil
	}
	if json {
		words = append(words, "--json")
	}
	return words, nil
}

func (a *App) startBinaryCmd(label, binary string, args []string, reload, intoHub bool, targetTab int) (tea.Model, tea.Cmd) {
	if binary == "" {
		upload, err := uploadArgs(args)
		if err != nil {
			a.Toast, a.ToastErr = err.Error(), true
			return a, nil
		}
		if upload != nil {
			return a.previewUpload(upload, intoHub)
		}
	}
	return a.runBinaryCmd(label, binary, args, reload, intoHub, targetTab)
}

// runBinaryCmd starts a command after any required confirmation.
func (a *App) runBinaryCmd(label, binary string, args []string, reload, intoHub bool, targetTab int) (tea.Model, tea.Cmd) {
	if a.Svc == nil || a.Svc.Runner() == nil {
		return a, nil
	}
	if a.commandRuns() {
		return a, nil
	}
	ctx, cancel, reqID := a.beginCancellable(&a.cmdReq)
	a.active, a.activeLabel, a.quitAsked = commandClassOf(binary, args), label, false
	a.Busy = true
	a.BusyLabel = label
	runner := a.Svc.Runner()
	root := a.Root

	return a, func() tea.Msg {
		defer cancel()
		res := runner.RunBinary(ctx, root, binary, args)
		toast := ""
		if len(args) > 0 {
			verb := args[0]
			if res.Cancelled {
				toast = "cancelled"
			} else if res.IsErr {
				toast = verb + " failed"
			} else {
				toast = verb + " done"
			}
		}
		return CmdOutputMsg{
			ReqID:     reqID,
			Title:     res.Title,
			Kind:      "command",
			Meta:      fmt.Sprintf("%dms", res.ElapsedMs),
			Output:    res.Output,
			Reload:    reload && !res.IsErr && !res.Cancelled,
			Toast:     toast,
			IsErr:     res.IsErr,
			Cancelled: res.Cancelled,
			IntoHub:   intoHub,
			TargetTab: targetTab,
		}
	}
}

func (a *App) startShellCmd(cmdLine string, intoHub bool) (tea.Model, tea.Cmd) {
	if a.Svc == nil || a.Svc.Runner() == nil {
		return a, nil
	}
	if a.commandRuns() {
		return a, nil
	}
	ctx, cancel, reqID := a.beginCancellable(&a.cmdReq)
	a.Busy = true
	a.BusyLabel = "Running !" + Truncate(cmdLine, 22) + "..."
	runner := a.Svc.Runner()
	root := a.Root

	return a, func() tea.Msg {
		defer cancel()
		res := runner.RunShell(ctx, root, cmdLine)
		meta := fmt.Sprintf("%dms · ok", res.ElapsedMs)
		if res.Cancelled {
			meta = fmt.Sprintf("%dms · cancelled", res.ElapsedMs)
		} else if res.IsErr {
			meta = fmt.Sprintf("%dms · exit error", res.ElapsedMs)
		}
		return CmdOutputMsg{
			ReqID:     reqID,
			Title:     res.Title,
			Kind:      "shell",
			Meta:      meta,
			Output:    res.Output,
			IsErr:     res.IsErr,
			Cancelled: res.Cancelled,
			IntoHub:   intoHub,
			TargetTab: -1,
		}
	}
}

func (a *App) launchInteractive(label string, args ...string) (tea.Model, tea.Cmd) {
	if a.Svc == nil {
		return a, nil
	}
	a.Busy = true
	a.BusyLabel = "Launching " + label + "..."
	return a, a.Svc.InteractiveExec(args...)
}

func (a *App) openAgentLauncherPicker() (tea.Model, tea.Cmd) {
	items := []PickerItem{}
	for _, ag := range a.Agents {
		if ag.CanLaunch {
			meta := ag.Kind
			if ag.Detected {
				meta += " · detected"
			}
			items = append(items, PickerItem{
				ID:       ag.Name,
				Label:    ag.Name,
				Meta:     meta,
				ExecArgs: []string{"run", ag.Name},
			})
		}
	}
	if len(items) == 0 {
		items = []PickerItem{
			{ID: "claude-code", Label: "claude-code", Meta: "Launch Claude Code via `trace run`", ExecArgs: []string{"run", "claude-code"}},
			{ID: "codex", Label: "codex", Meta: "Launch Codex via `trace run`", ExecArgs: []string{"run", "codex"}},
			{ID: "aider", Label: "aider", Meta: "Launch Aider via `trace run`", ExecArgs: []string{"run", "aider"}},
			{ID: "crush", Label: "crush", Meta: "Launch Crush via `trace run`", ExecArgs: []string{"run", "crush"}},
		}
	}
	a.Picker = &QuickPicker{Title: "Quick Launch Coding Agent (`trace run`)", Items: items}
	a.openOverlay(OverlayQuickPicker)
	return a, nil
}

func (a *App) openFullDiff(seq int64) (tea.Model, tea.Cmd) {
	if a.Svc == nil {
		return a, nil
	}
	a.diffReq = a.nextReq()
	return a, loadFullDiffCmd(a.Svc, a.diffReq, seq)
}

// defaultPosition suggests a line for the forms that ask for one.
func (a *App) defaultPosition() string {
	if len(a.ChangedFiles) == 0 {
		return ""
	}
	return a.ChangedFiles[0] + ":1"
}

func (a *App) startExplain(args []string, intoHub bool) (tea.Model, tea.Cmd) {
	return a.startBinaryCmd("Explaining "+args[0]+"...", "", append([]string{"explain"}, args...), false, intoHub, -1)
}

func (a *App) startWhyLookup(pos string, intoHub bool) (tea.Model, tea.Cmd) {
	if a.Svc == nil {
		return a, nil
	}
	a.Busy = true
	a.BusyLabel = "Looking up " + pos + "..."
	a.whyReq = a.nextReq()
	return a, loadWhyCmd(a.Svc, a.whyReq, pos, intoHub)
}

func (a *App) startRewindPreview(seq int64, codeOnly, undo bool) (tea.Model, tea.Cmd) {
	a.openOverlay(OverlayRewind)
	a.RewindSeq = seq
	a.RewindCode = codeOnly
	a.RewindUndo = undo
	a.RewindPlan = ""
	a.RewindPreview = "Preparing safe rewind dry-run preview…"
	if a.Svc == nil {
		return a, nil
	}
	a.rewindReq = a.nextReq()
	return a, loadRewindPreviewCmd(a.Svc, a.rewindReq, seq, codeOnly, undo)
}

// applyRewind NEVER bypasses --expect-plan!
func (a *App) applyRewind(codeOnly bool) (tea.Model, tea.Cmd) {
	if a.RewindPlan == "" {
		a.Toast = "Rewind requires a verified preview plan"
		a.ToastErr = true
		return a, nil
	}
	if a.commandRuns() {
		return a, nil
	}
	args := []string{"rewind", strconv.FormatInt(a.RewindSeq, 10), "--expect-plan=" + a.RewindPlan}
	label := fmt.Sprintf("Rewinding to #%d...", a.RewindSeq)
	if a.RewindUndo {
		args = append(args, "--undo")
		label = fmt.Sprintf("Undoing rewind at safety step #%d...", a.RewindSeq)
	} else if codeOnly {
		args = append(args, "--code-only")
	}
	a.RewindPlan = ""
	a.closeOverlay()
	return a.startBinaryCmd(label, "", args, true, false, -1)
}

// previewUpload always runs a fixed, local dry run. Only a successful
// preview can turn into a request to upload history or enable background sync.
func (a *App) previewUpload(args []string, intoHub bool) (tea.Model, tea.Cmd) {
	if a.Svc == nil || a.Svc.Runner() == nil || a.commandRuns() {
		return a, nil
	}
	ctx, cancel, reqID := a.beginCancellable(&a.confirmReq)
	a.Busy, a.BusyLabel = true, "Checking local history..."
	root, runner := a.Root, a.Svc.Runner()
	title := "Upload history once?"
	scope := "This sends waiting history. Automatic upload settings stay unchanged."
	if len(args) > 1 && args[1] == "enable-auto" {
		title = "Turn on automatic uploads?"
		scope = "This allows background uploads of existing history and future turns in this project."
	}
	if a.SyncInfo.Endpoint != "" {
		scope = "Saved destination: " + a.SyncInfo.Endpoint + " " + a.SyncInfo.Remote + " (" + a.SyncInfo.Mode + ")\n" + scope
	}
	args = append(args, "--expect-destination="+a.SyncInfo.TargetID)
	return a, func() tea.Msg {
		defer cancel()
		res := runner.RunBinary(ctx, root, "", []string{"sync", "--dry-run"})
		switch {
		case res.Cancelled:
			return ConfirmPreviewMsg{ReqID: reqID, Cancelled: true}
		case res.IsErr:
			return ConfirmPreviewMsg{ReqID: reqID, Err: errors.New(NonEmpty(strings.TrimSpace(res.Output), "Upload preview failed"))}
		case res.Truncated || !strings.HasPrefix(res.Output, "Upload preview:"):
			return ConfirmPreviewMsg{ReqID: reqID, Err: errors.New("incomplete preview. Review local history with trace sync --dry-run")}
		}
		summary, detail, _ := strings.Cut(res.Output, "\n")
		return ConfirmPreviewMsg{
			ReqID: reqID, Title: title, Body: summary + "\n" + scope + "\n\n" + detail, Upload: true,
			ConfirmCmd: strings.Join(args, " "), ConfirmArgs: args, Reload: true, IntoHub: intoHub,
		}
	}
}

func (a *App) previewGC() (tea.Model, tea.Cmd) {
	if a.Svc == nil || a.Svc.Runner() == nil {
		return a, nil
	}
	if a.commandRuns() {
		return a, nil
	}
	ctx, cancel, reqID := a.beginCancellable(&a.confirmReq)
	a.Busy = true
	a.BusyLabel = "Previewing gc --dry-run..."
	runner := a.Svc.Runner()
	root := a.Root
	return a, func() tea.Msg {
		defer cancel()
		res := runner.RunBinary(ctx, root, "", []string{"gc", "--dry-run"})
		if res.Cancelled {
			return ConfirmPreviewMsg{ReqID: reqID, Cancelled: true}
		}
		if res.IsErr {
			return ConfirmPreviewMsg{ReqID: reqID, Err: errors.New(NonEmpty(strings.TrimSpace(res.Output), "gc preview failed"))}
		}
		return ConfirmPreviewMsg{
			ReqID:       reqID,
			Title:       "Confirm Garbage Collection (`trace gc`)",
			Body:        res.Output,
			ConfirmCmd:  "gc",
			ConfirmArgs: []string{"gc"},
			Reload:      true,
		}
	}
}

func (a *App) previewUndo() (tea.Model, tea.Cmd) {
	if a.Svc == nil || a.Svc.Runner() == nil {
		return a, nil
	}
	if a.commandRuns() {
		return a, nil
	}
	ctx, cancel, reqID := a.beginCancellable(&a.confirmReq)
	a.Busy = true
	a.BusyLabel = "Previewing undo --dry-run..."
	runner := a.Svc.Runner()
	root := a.Root
	return a, func() tea.Msg {
		defer cancel()
		res := runner.RunBinary(ctx, root, "", []string{"undo", "--dry-run"})
		if res.Cancelled {
			return ConfirmPreviewMsg{ReqID: reqID, Cancelled: true}
		}
		if res.IsErr {
			return ConfirmPreviewMsg{ReqID: reqID, Err: errors.New(NonEmpty(strings.TrimSpace(res.Output), "undo preview failed"))}
		}
		return ConfirmPreviewMsg{
			ReqID:       reqID,
			Title:       "Confirm Undo (`trace undo`)",
			Body:        res.Output,
			ConfirmCmd:  "undo",
			ConfirmArgs: []string{"undo"},
			Reload:      true,
		}
	}
}

func (a *App) previewOpRestore() (tea.Model, tea.Cmd) {
	if len(a.OplogEntries) == 0 || a.OplogCursor >= len(a.OplogEntries) {
		return a, nil
	}
	e := a.OplogEntries[a.OplogCursor]
	if !e.Reversible || e.Kind == "undo" || e.UndoneBy != "" {
		a.Toast = "Selected operation is not reversible"
		a.ToastErr = true
		return a, nil
	}
	a.Confirm = &ConfirmModal{
		Title:       "Confirm Operation Restore",
		Body:        fmt.Sprintf("Restore state before operation %s?\n\nCommand: %s\nSummary: %s", e.ID, e.Command, e.Summary),
		ConfirmCmd:  "op restore",
		ConfirmArgs: []string{"op", "restore", e.ID},
		Reload:      true,
	}
	a.openOverlay(OverlayConfirm)
	return a, nil
}

func (a *App) runTrailCmd(label, sub, rest string, intoHub bool) (tea.Model, tea.Cmd) {
	if strings.TrimSpace(rest) != "" {
		extra, ok := a.splitArgs(rest)
		if !ok {
			return a, nil
		}
		args := append([]string{"trail", sub}, extra...)
		return a.startBinaryCmd(label, "", args, sub == "review", intoHub, -1)
	}
	return a.runActiveTrailCmd(label, sub)
}

func (a *App) runActiveTrailCmd(label, sub string) (tea.Model, tea.Cmd) {
	if len(a.Trails) == 0 {
		a.Toast = "No trail available — run /trail create"
		a.ToastErr = true
		return a, nil
	}
	idx := min(max(0, a.TrailCursor), len(a.Trails)-1)
	id := a.Trails[idx].ID
	return a.startBinaryCmd(label, "", []string{"trail", sub, "--", id}, sub == "review", a.Workspace == WsHub, -1)
}

func (a *App) runBrainSubcmd(label string, subArgs []string) (tea.Model, tea.Cmd) {
	args := append([]string{"--db", companions.DBPath(a.Root, "brain")}, subArgs...)
	return a.startBinaryCmd(label, "trace-brain", args, false, false, int(WsBrain))
}

func (a *App) runGraphImpact(sym, direction string, depth int) (tea.Model, tea.Cmd) {
	if direction == "" {
		direction = "callers"
	}
	if depth < 1 {
		depth = 2
	}
	a.ImpactSymbol = sym
	a.ImpactDirection = direction
	a.ImpactDepth = depth
	return a.runGraphInspect(1, sym, []string{"impact", "--direction", direction, "--depth", strconv.Itoa(depth), "--", sym})
}

func (a *App) runGraphInspect(subTab int, symbol string, subArgs []string) (tea.Model, tea.Cmd) {
	if a.Svc == nil || a.Svc.Runner() == nil {
		return a, nil
	}
	if a.commandRuns() {
		return a, nil
	}
	ctx, cancel, reqID := a.beginCancellable(&a.inspectReq)
	a.Busy = true
	a.BusyLabel = "Querying trace-graph..."
	runner := a.Svc.Runner()
	root := a.Root
	dir := a.ImpactDirection
	depth := a.ImpactDepth
	fullArgs := append([]string{"--db", companions.DBPath(root, "graph"), "--repo", root}, subArgs...)

	return a, func() tea.Msg {
		defer cancel()
		res := runner.RunBinary(ctx, root, "trace-graph", fullArgs)
		return GraphInspectMsg{
			ReqID:     reqID,
			SubTab:    subTab,
			Symbol:    symbol,
			Direction: dir,
			Depth:     depth,
			Title:     res.Title,
			Output:    res.Output,
			Cancelled: res.Cancelled,
		}
	}
}

func (a *App) toggleConfig(key string, on bool) (tea.Model, tea.Cmd) {
	if a.Svc == nil {
		return a, nil
	}
	a.Busy = true
	a.BusyLabel = "Updating " + key + "..."
	reqID := a.nextReq()
	return a, func() tea.Msg {
		if err := a.Svc.ToggleConfig(context.Background(), key, on); err != nil {
			return MutationDoneMsg{ReqID: reqID, Toast: err.Error(), IsErr: true}
		}
		state := "off"
		if on {
			state = "on"
		}
		return MutationDoneMsg{ReqID: reqID, Toast: key + " -> " + state, Reload: true}
	}
}

func (a *App) toggleAgent(name string, enable bool) (tea.Model, tea.Cmd) {
	if a.Svc == nil {
		return a, nil
	}
	a.Busy = true
	a.BusyLabel = "Updating " + name + "..."
	reqID := a.nextReq()
	return a, func() tea.Msg {
		if err := a.Svc.ToggleAgent(context.Background(), name, enable); err != nil {
			return MutationDoneMsg{ReqID: reqID, Toast: err.Error(), IsErr: true}
		}
		verb := "paused"
		if enable {
			verb = "enabled"
		}
		return MutationDoneMsg{ReqID: reqID, Toast: name + " " + verb, Reload: true}
	}
}

func (a *App) triageFinding(trailID, findingID, status string) (tea.Model, tea.Cmd) {
	if a.Svc == nil {
		return a, nil
	}
	a.Busy = true
	a.BusyLabel = "Updating finding..."
	reqID := a.nextReq()
	return a, func() tea.Msg {
		if err := a.Svc.UpdateFindingStatus(context.Background(), trailID, findingID, status); err != nil {
			return MutationDoneMsg{ReqID: reqID, Toast: err.Error(), IsErr: true}
		}
		return MutationDoneMsg{ReqID: reqID, Toast: "finding " + status, Reload: true}
	}
}

func (a *App) cycleTheme() {
	next := NextThemeName(a.Theme.Name)
	a.Theme = ThemeByName(next)
	a.Toast = "theme: " + a.Theme.Name
	a.ToastErr = false
}

// ActiveCopyPayload selects the most relevant text to copy from overlays or ANY workspace (including Hub!).
func (a *App) ActiveCopyPayload() (string, string) {
	switch a.Overlay {
	case OverlayFullDiff:
		if strings.TrimSpace(a.DiffText) != "" {
			return a.DiffText, fmt.Sprintf("step #%d diff", a.DetailSeq)
		}
	case OverlayWhyResult:
		if strings.TrimSpace(a.WhyText) != "" {
			return a.WhyText, "why result"
		}
	case OverlayCmdOutput:
		if strings.TrimSpace(a.CmdOutput) != "" {
			return a.CmdOutput, a.CmdTitle
		}
	}

	switch a.Workspace {
	case WsHub:
		if len(a.Stream) > 0 {
			last := a.Stream[len(a.Stream)-1]
			if strings.TrimSpace(last.Body) != "" {
				return last.Body, last.Title
			}
			if len(last.Results) > 0 {
				idx := min(max(0, a.SearchCursor), len(last.Results)-1)
				return last.Results[idx].Title, last.Results[idx].Source + " hit"
			}
		}
	case WsTimeline:
		switch a.SubTab[WsTimeline] {
		case 1:
			rows := flattenSessionTrees(a.SessionTrees)
			if len(rows) > 0 && a.SessionCursor < len(rows) {
				return rows[a.SessionCursor].Node.ID, "session ID"
			}
		case 2:
			if len(a.OplogEntries) > 0 && a.OplogCursor < len(a.OplogEntries) {
				e := a.OplogEntries[a.OplogCursor]
				return fmt.Sprintf("%s %s: %s", e.ID, e.Command, e.Summary), "oplog entry"
			}
		default:
			if strings.TrimSpace(a.DetailText) != "" {
				return strings.TrimSpace(a.DetailText), fmt.Sprintf("step #%d", a.DetailSeq)
			}
		}
	case WsTrails:
		if a.SubTab[WsTrails] == 1 && len(a.Findings) > 0 && a.FindingCursor < len(a.Findings) {
			f := a.Findings[a.FindingCursor]
			return fmt.Sprintf("[%s] %s:%d %s", f.Severity, f.File, f.Line, f.Summary), "finding"
		}
		if len(a.Trails) > 0 && a.TrailCursor < len(a.Trails) {
			t := a.Trails[a.TrailCursor]
			return fmt.Sprintf("%s %s (%s)", t.ID, t.Title, t.Status), "trail " + t.ID
		}
	case WsBrain:
		if a.SubTab[WsBrain] == 0 && a.BrainCursor >= 0 && a.BrainCursor < len(a.BrainCtx.Memories) {
			return a.BrainCtx.Memories[a.BrainCursor].Content, "Brain memory"
		}
		if strings.TrimSpace(a.BrainPaneOutput) != "" {
			return a.BrainPaneOutput, "Brain output"
		}
	case WsGraph:
		if a.SubTab[WsGraph] == 1 && strings.TrimSpace(a.ImpactOutput) != "" {
			return a.ImpactOutput, "impact " + a.ImpactSymbol
		}
		if a.GraphCursor >= 0 && a.GraphCursor < len(a.GraphCtx.Symbols) {
			sym := a.GraphCtx.Symbols[a.GraphCursor]
			return fmt.Sprintf("%s:%d %s %s", sym.File, sym.Line, sym.Kind, NonEmpty(sym.Signature, sym.Name)), sym.Name
		}
	case WsSync:
		if a.SyncInfo.Endpoint != "" {
			return a.SyncInfo.Endpoint, "sync endpoint"
		}
	case WsSystem:
		if len(a.DoctorChecks) > 0 {
			var lines []string
			for _, c := range a.DoctorChecks {
				lines = append(lines, fmt.Sprintf("%t %s %s", c.OK, c.Name, c.Detail))
			}
			return strings.Join(lines, "\n"), "doctor report"
		}
	}
	return "", ""
}

// CopyActiveContent copies the active content via Service.CopyToClipboard (OSC-52).
func (a *App) CopyActiveContent() (tea.Model, tea.Cmd) {
	payload, label := a.ActiveCopyPayload()
	if payload == "" {
		a.Toast = "Nothing selected to copy"
		a.ToastErr = true
		return a, nil
	}
	if a.Svc != nil {
		if err := a.Svc.CopyToClipboard(payload); err != nil {
			a.Toast = "Copy failed: " + err.Error()
			a.ToastErr = true
			return a, nil
		}
	}
	a.Toast = "copied " + label
	a.ToastErr = false
	return a, nil
}
