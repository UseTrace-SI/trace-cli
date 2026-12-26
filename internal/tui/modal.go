package tui

import (
	"fmt"
	"strings"
)

// OverlayKind selects the active modal/drawer layered over the active workspace.
type OverlayKind int

const (
	OverlayNone OverlayKind = iota
	OverlayHelp
	OverlayFullDiff
	OverlayWhyResult
	OverlayRewind
	OverlayCmdOutput
	OverlayForm
	OverlayConfirm
	OverlayQuickPicker
	OverlayAccount
)

// ConfirmModal displays a dry-run preview and requires explicit [y]/Enter confirmation
// before running a mutating command such as `trace gc` or `trace undo`.
type ConfirmModal struct {
	Title       string
	Body        string
	ConfirmCmd  string
	ConfirmArgs []string
	Upload      bool // require an explicit y, never Enter
	IntoHub     bool
	Reload      bool
}

// PickerItem is one selectable option inside OverlayQuickPicker (e.g. launch agent).
type PickerItem struct {
	ID       string
	Label    string
	Meta     string
	Action   string
	ExecArgs []string
}

// QuickPicker lets the user choose from a short list with ↑/↓ and Enter.
type QuickPicker struct {
	Title  string
	Items  []PickerItem
	Cursor int
}

// RenderOverlay draws the currently active modal or drawer within width x height.
func (a *App) RenderOverlay(width, height int) string {
	th := a.Theme
	innerW := max(24, width-6)
	innerH := max(5, height-4)

	switch a.Overlay {
	case OverlayForm:
		if a.Form != nil {
			return a.Form.Render(th, width, height)
		}
		return ""

	case OverlayAccount:
		content, clamped, _ := RenderWrappedViewport(a.renderAccount(innerW), a.OverlayScroll, innerW, max(3, height))
		a.OverlayScroll = clamped
		return th.PanelFocus.Width(width - 2).Height(height).Render(content)

	case OverlayConfirm:
		if a.Confirm == nil {
			return ""
		}
		content, clamped, _ := RenderWrappedViewport(a.Confirm.Body, a.OverlayScroll, innerW, max(3, innerH-3))
		a.OverlayScroll = clamped
		yes := "[y / enter]"
		if a.Confirm.Upload {
			yes = "[y]"
		}
		actions := th.Key.Render(yes) + " confirm   " + th.Key.Render("[n / esc]") + " cancel"
		body := th.Title.Render(a.Confirm.Title) + "\n\n" + content + "\n\n" + actions
		return th.PanelFocus.Width(width - 2).Height(height).Render(body)

	case OverlayQuickPicker:
		if a.Picker == nil {
			return ""
		}
		var b strings.Builder
		b.WriteString(th.Title.Render(a.Picker.Title) + "\n\n")
		if len(a.Picker.Items) == 0 {
			b.WriteString(th.Dim.Render("  No options available."))
		} else {
			maxRows := max(3, innerH-4)
			start, end := ListWindow(a.Picker.Cursor, len(a.Picker.Items), maxRows)
			for i := start; i < end; i++ {
				it := a.Picker.Items[i]
				marker := "  "
				if i == a.Picker.Cursor {
					marker = "› "
					row := marker + PadRight(it.Label, 22) + " " + Truncate(it.Meta, max(10, innerW-26))
					b.WriteString(th.Select.Width(innerW).Render(row) + "\n")
				} else {
					b.WriteString(marker + th.Key.Render(PadRight(it.Label, 22)) + " " + th.Dim.Render(Truncate(it.Meta, max(10, innerW-26))) + "\n")
				}
			}
		}
		b.WriteString("\n" + th.Dim.Render("  ↑/↓ choose  ·  enter launch  ·  esc cancel"))
		return th.PanelFocus.Width(width - 2).Height(height).Render(b.String())

	case OverlayRewind:
		actions := th.Key.Render("[esc]") + " cancel"
		if a.RewindPlan != "" {
			var apply string
			if a.RewindUndo {
				apply = th.Key.Render("[y]") + " undo rewind (--expect-plan)   "
			} else {
				apply = th.Key.Render("[y]") + " apply rewind   " + th.Key.Render("[c]") + " code-only rewind (--code-only)   "
			}
			actions = apply + actions
		}
		text := a.RewindPreview
		if a.RewindPlan != "" {
			text += "\nPlan ID: " + a.RewindPlan[:min(16, len(a.RewindPlan))] + "… (verified via --expect-plan)"
		}
		content, clamped, _ := RenderWrappedViewport(text, a.OverlayScroll, innerW, max(3, innerH-2))
		a.OverlayScroll = clamped
		return th.PanelFocus.Width(width - 2).Height(height).Render(content + "\n\n" + actions)

	case OverlayFullDiff:
		dv := BuildWrappedDiffView(a.DiffText, th, innerW)
		title := fmt.Sprintf("Step #%d Diff", a.DetailSeq)
		if len(dv.HunkLines) > 0 {
			title += fmt.Sprintf("  (%d hunks · n/N jump)", len(dv.HunkLines))
		}
		var body string
		if len(dv.Lines) == 0 {
			body = th.Dim.Render("No file changes recorded in this keyframe.")
		} else {
			viewH := max(3, innerH-2)
			total := len(dv.Lines)
			clamped := ClampScroll(a.OverlayScroll, total, viewH)
			a.OverlayScroll = clamped
			end := min(total, clamped+viewH)
			if total > viewH {
				title += fmt.Sprintf("  [%d/%d]", clamped+1, total)
			}
			body = strings.Join(dv.Lines[clamped:end], "\n")
		}
		return th.PanelFocus.Width(width - 2).Height(height).Render(th.Title.Render(title) + "\n\n" + body)

	case OverlayWhyResult:
		title := "Trace Why Result"
		if a.WhyPosition != "" {
			title += " — " + a.WhyPosition
		}
		content, clamped, _ := RenderWrappedViewport(a.WhyText, a.OverlayScroll, innerW, max(3, innerH-2))
		a.OverlayScroll = clamped
		return th.PanelFocus.Width(width - 2).Height(height).Render(th.Title.Render(title) + "\n\n" + content)

	case OverlayCmdOutput:
		title := "$ " + a.CmdTitle
		if a.Busy && a.cancellable() {
			sp := SpinnerFrames[a.SpinFrame%len(SpinnerFrames)]
			title = sp + " " + title + "  (Esc to cancel)"
		}
		content, clamped, total := RenderWrappedViewport(a.CmdOutput, a.OverlayScroll, innerW, max(3, innerH-2))
		a.OverlayScroll = clamped
		if total > innerH-2 {
			title += fmt.Sprintf("  [%d/%d]", clamped+1, total)
		}
		return th.PanelFocus.Width(width - 2).Height(height).Render(th.Title.Render(title) + "\n\n" + content)

	case OverlayHelp:
		help := renderHelpText(th)
		content, clamped, _ := RenderWrappedViewport(help, a.OverlayScroll, innerW, max(3, innerH))
		a.OverlayScroll = clamped
		return th.PanelFocus.Width(width - 2).Height(height).Render(content)
	}
	return ""
}

func renderHelpText(th Theme) string {
	var b strings.Builder
	b.WriteString(th.Title.Render("Shortcuts & /commands") + "\n\n")

	b.WriteString(th.Title.Render("Prompt") + "  (press / from any screen)\n")
	b.WriteString("  /command    Every Trace command, with completion\n")
	b.WriteString("  @file       A file's history, memories and symbols\n")
	b.WriteString("  #step       A recorded step; add diff, rewind, resume or fork\n")
	b.WriteString("  $symbol     Callers and impact of a symbol\n")
	b.WriteString("  !command    Shell command (20 s limit, secrets redacted)\n")
	b.WriteString("  plain text  Search history, Brain and Graph\n\n")

	b.WriteString(th.Title.Render("Account") + "\n")
	b.WriteString("  /account    Sign in or out, connect a project, sync, open the dashboard\n\n")

	b.WriteString(th.Title.Render("Screens") + "  (Alt+1-7, or 1-7 when the prompt is not active)\n")
	b.WriteString("  1 Hub       Home: prompt, search results and command output\n")
	b.WriteString("  2 Timeline  Steps, sessions and local operations\n")
	b.WriteString("  3 Trails    Trails, review findings and evals\n")
	b.WriteString("  4 Brain     Memories, facts and patterns\n")
	b.WriteString("  5 Graph     Symbols, impact and audits\n")
	b.WriteString("  6 Sync      Uploads, Git notes and the daemon\n")
	b.WriteString("  7 System    Agents, settings, usage and health\n\n")

	b.WriteString(th.Title.Render("Navigation & Global Keys") + "\n")
	b.WriteString("  1-7 / `       Switch screen / go back to the last one\n")
	b.WriteString("  [ / ]         Switch sub-tab within active workspace\n")
	b.WriteString("  h / l         Focus left list or right detail pane\n")
	b.WriteString("  j / k / ↑ / ↓ Move selection or scroll detail pane (mouse click & wheel supported)\n")
	b.WriteString("  g / G         Jump to top / bottom (strictly clamped, zero scroll debt)\n")
	b.WriteString("  PgUp / PgDn   Fast scroll · n / N jump to next/prev diff hunk\n")
	b.WriteString("  f             Quick filter in Timeline, Brain, or Graph\n")
	b.WriteString("  Y / /copy     Copy active step, diff, memory, symbol, output, or Hub card via OSC-52\n")
	b.WriteString("  t / Ctrl+T    Cycle theme (dark / light / mono)\n")
	b.WriteString("  Ctrl+R        Recall command history in omnibar\n")
	b.WriteString("  ? / Esc / q   Help / Cancel running command or Back / Quit (Ctrl+C always quits)\n")
	return b.String()
}
