package tui

import "strings"

// RenderSubTabs renders the inline sub-tab switcher bar for a workspace and
// returns exact [start, end) display-column hit spans for mouse clicks.
func RenderSubTabs(labels []string, active int, th Theme) (string, [][2]int) {
	spans := make([][2]int, len(labels))
	var b strings.Builder
	x := 1
	b.WriteByte(' ')
	for i, lbl := range labels {
		var s string
		if i == active {
			s = th.SubTabActive.Render(lbl)
		} else {
			s = th.SubTabIdle.Render(lbl)
		}
		// Plain rune width equals visible display width of ASCII labels.
		w := len([]rune(lbl))
		spans[i] = [2]int{x, x + w}
		b.WriteString(s)
		x += w
		if i < len(labels)-1 {
			b.WriteString(th.Subtle.Render("  │  "))
			x += 5
		}
	}
	b.WriteString("   " + th.Subtle.Render("[ / ] switch"))
	return b.String(), spans
}

// RenderStatusBar draws the bottom-most context-aware shortcut strip.
func RenderStatusBar(app *App) string {
	th := app.Theme
	w, _ := app.effectiveSize()
	render := func(plain string) string {
		return th.Footer.Render(Truncate(plain, w))
	}

	if app.Busy && app.cancellable() {
		sp := SpinnerFrames[app.SpinFrame%len(SpinnerFrames)]
		line := th.Accent.Render(" "+sp+" "+app.BusyLabel) + th.Footer.Render("   ·   Esc cancel running command")
		return TruncateANSI(line, w)
	}

	// Blocking modal overlays always take precedence over omnibar focus.
	switch app.Overlay {
	case OverlayForm:
		return render(" Tab/↑/↓ field   ←/→/Space toggle   enter submit   esc cancel")
	case OverlayConfirm:
		if app.Confirm != nil && app.Confirm.Upload {
			return render(" y confirm   n/esc cancel   ↑/↓ review")
		}
		return render(" y/enter confirm   n/esc cancel")
	case OverlayAccount:
		switch app.Account.Phase {
		case accountStarting:
			return render(" esc cancel")
		case accountWaiting:
			return render(" enter open browser   c copy code   u copy link   esc cancel")
		case accountSignOut:
			return render(" y sign out   n keep signed in")
		}
		return render(" ↑/↓ choose   enter select   esc back")
	case OverlayQuickPicker:
		return render(" ↑/↓ choose   enter launch   esc cancel")
	case OverlayRewind:
		return render(" y apply rewind   c code-only   ↑/↓ scroll   esc cancel")
	}

	if app.Omnibar.Focused && app.Workspace == WsHub && app.Omnibar.Input.Value == "" {
		return render(" / commands   @ files   # steps   $ symbols   ! shell   tab timeline   ? help")
	}
	if app.Omnibar.Focused {
		return render(" ↑/↓ select   tab complete   enter run   ctrl+r history   esc close")
	}
	if app.FilterActive {
		return render(" type to filter   enter apply   esc cancel")
	}

	switch app.Overlay {
	case OverlayHelp:
		return render(" ↑/↓/PgUp/PgDn scroll   ?/esc close help   / commands   q quit")
	case OverlayFullDiff:
		return render(" n/N next/prev hunk   ↑/↓/PgUp/PgDn scroll   Y copy   esc back")
	case OverlayCmdOutput, OverlayWhyResult:
		return render(" ↑/↓/PgUp/PgDn scroll   g/G top/bottom   Y copy   esc back")
	}

	switch app.Workspace {
	case WsHub:
		return render(" / commands   @ file   # step   $ symbol   ! shell   a run agent   tab timeline   Ctrl+B sidebar   1-7 screens   Ctrl+C quit")
	case WsTimeline:
		switch app.SubTab[WsTimeline] {
		case 1:
			return render(" / commands   [/] sub-tabs   j/k select   u resume session   ` hub   1-7 tabs   ? help   q quit")
		case 2:
			return render(" / commands   [/] sub-tabs   j/k select   u undo latest   R restore selected   ` hub   ? help   q quit")
		default:
			return render(" / commands   [/] sub-tabs   h/l pane   f filter   d diff   w explain   r rewind   F fork   u resume   e PR.md   m more   ? help")
		}
	case WsTrails:
		switch app.SubTab[WsTrails] {
		case 1:
			return render(" / commands   [/] sub-tabs   j/k finding   r resolve   d dismiss   ` hub   ? help")
		case 2:
			return render(" / commands   [/] sub-tabs   g trail gate   s trail stack   p policy check   c comments   ` hub   ? help")
		default:
			return render(" / commands   [/] sub-tabs   n new trail   R review   g gate   p policy   c comments   ` hub   ? help")
		}
	case WsBrain:
		switch app.SubTab[WsBrain] {
		case 1:
			return render(" / commands   [/] sub-tabs   l facts list   c check-stale   R refresh   ` hub   ? help")
		case 2:
			return render(" / commands   [/] sub-tabs   v review queue   a apply   x reject   u undo   ` hub   ? help")
		case 3:
			return render(" / commands   [/] sub-tabs   p patterns   e export.md   R refresh   ` hub   ? help")
		default:
			return render(" / commands   [/] sub-tabs   f search   n remember   c stale   e export.md   R refresh   Y copy   ? help")
		}
	case WsGraph:
		switch app.SubTab[WsGraph] {
		case 1:
			return render(" / commands   [/] sub-tabs   d direction   +/- depth   n neighbors   i impact   Y copy   ? help")
		case 2:
			return render(" / commands   [/] sub-tabs   c refresh diff changes   R re-index   ` hub   ? help")
		case 3:
			return render(" / commands   [/] sub-tabs   j/k audit   enter run audit   R re-index   ` hub   ? help")
		default:
			return render(" / commands   [/] sub-tabs   f query   enter impact tree   e html report   R re-index   Y copy   ? help")
		}
	case WsSync:
		return render(" / commands   P review upload   p preview   u pull   a auto-sync   v check   A account   X sign out   w/N/V notes   S daemon   W dashboard")
	case WsSystem:
		switch app.SubTab[WsSystem] {
		case 1:
			return render(" / commands   [/] sub-tabs   T tokens   A attribution report   R refresh   ` hub   ? help")
		case 2:
			return render(" / commands   [/] sub-tabs   D doctor   F doctor --fix   G gc preview   U update-check   ` hub   ? help")
		default:
			return render(" / commands   [/] sub-tabs   j/k select   Space toggle   enter launch/edit   t theme   ` hub   ? help")
		}
	default:
		return render(" / commands   1-7 tabs   ` hub   t theme   ? help   q quit")
	}
}
