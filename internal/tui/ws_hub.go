package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// logo is drawn on the home screen until the first command runs.
var logo = []string{
	"████████ ██████   █████   ██████ ███████",
	"   ██    ██   ██ ██   ██ ██      ██     ",
	"   ██    ██████  ███████ ██      █████  ",
	"   ██    ██   ██ ██   ██ ██      ██     ",
	"   ██    ██   ██ ██   ██  ██████ ███████",
}

func (a *App) renderHub(width, height int) string {
	th := a.Theme
	streamW, side := width-2, ""
	if a.SidebarOpen && width >= 92 {
		sideW := min(38, max(28, width*28/100))
		streamW = width - sideW - 4
		side = th.Panel.Width(sideW).Height(max(4, height-2)).Render(a.renderHubSidebar(max(18, sideW-4), max(4, height-3)))
	}
	var lines []string
	if len(a.Stream) == 0 {
		lines = a.renderWelcome(streamW, height)
	} else {
		lines = strings.Split(a.renderHubStream(streamW, height), "\n")
		// The newest output sits right above the prompt.
		if gap := height - len(lines); gap > 0 {
			lines = append(make([]string, gap), lines...)
		}
	}
	for i, line := range lines {
		lines[i] = " " + TruncateANSI(line, streamW)
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	body := strings.Join(lines[:height], "\n")
	if side == "" {
		return body
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(streamW+2).Render(body), side)
}

// renderHubStream shows what was typed and what came back, like the
// transcript of a coding agent. The newest lines stay at the bottom.
func (a *App) renderHubStream(innerW, maxLines int) string {
	th := a.Theme
	var doc strings.Builder
	for idx, entry := range a.Stream {
		if idx > 0 {
			doc.WriteByte('\n')
		}
		doc.WriteString(th.Accent.Render("> ") + th.Title.Render(Truncate(entry.Title, max(14, innerW-24))))
		if entry.Meta != "" {
			style := th.Dim
			if entry.IsErr {
				style = th.Err
			}
			doc.WriteString("  " + style.Render(entry.Meta))
		}
		doc.WriteByte('\n')

		if idx == len(a.Stream)-1 && len(entry.Results) > 0 {
			var notice []string
			if entry.Notice != "" {
				notice = WrapText(entry.Notice, max(12, innerW-2))
				notice = notice[:min(len(notice), max(1, maxLines-3))]
			}
			// Reserve space for the heading, controls and any incomplete
			// source notice. Keep the selected hit visible on short screens.
			start, end := ListWindow(a.SearchCursor, len(entry.Results), maxLines-2-len(notice))
			for ri := start; ri < end; ri++ {
				res := entry.Results[ri]
				source := PadRight(res.Source, 8)
				text := Truncate(strings.ReplaceAll(res.Title, "\n", " "), max(12, innerW-14))
				if ri == a.SearchCursor {
					doc.WriteString("  " + th.Accent.Render("› "+source) + " " + th.Title.Render(text) + "\n")
				} else {
					doc.WriteString("    " + th.BadgeCat.Render(source) + " " + text + "\n")
				}
			}
			for _, line := range notice {
				doc.WriteString("  " + th.Warn.Render(line) + "\n")
			}
			doc.WriteString(th.Dim.Render(fmt.Sprintf("  ↑/↓ choose   enter open   %d/%d", a.SearchCursor+1, len(entry.Results))) + "\n")
			continue
		}
		for _, line := range WrapText(entry.Body, max(12, innerW-2)) {
			if entry.IsErr {
				line = th.Err.Render(line)
			}
			doc.WriteString("  " + line + "\n")
		}
	}

	all := strings.Split(strings.TrimRight(doc.String(), "\n"), "\n")
	maxLines = max(1, maxLines)
	a.StreamScroll = max(0, min(a.StreamScroll, len(all)-maxLines))
	end := len(all) - a.StreamScroll
	return strings.Join(all[max(0, end-maxLines):end], "\n")
}

// renderWelcome centers the logo, the most useful next step and recent turns.
func (a *App) renderWelcome(width, height int) []string {
	th := a.Theme
	var lines []string
	center := func(styled string) {
		pad := max(0, (width-lipgloss.Width(styled))/2)
		lines = append(lines, strings.Repeat(" ", pad)+styled)
	}

	if height >= 18 && width >= lipgloss.Width(logo[0])+4 {
		for _, row := range logo {
			center(th.Accent.Render(row))
		}
	} else {
		center(th.Accent.Render("T R A C E"))
	}
	lines = append(lines, "")
	if a.Version != "" {
		center(th.Dim.Render(a.Version))
	}
	center(th.Dim.Render("Every coding-agent turn, remembered on this computer"))
	lines = append(lines, "")

	command, what := "/run", "start a coding agent, or just ask about your history"
	switch {
	case a.Uninitialized:
		command, what = "/init", "start recording in this repository"
	case a.SyncInfo.Configured && a.SyncInfo.Expired:
		command, what = "/account", "sign in again; your sign-in expired"
	case a.SyncInfo.Paused:
		command, what = "/enable", "recording is paused; turn it on"
	case !a.SyncInfo.Configured:
		what = "start a coding agent    " + th.Key.Render("/account") + th.Dim.Render("  sign in to your dashboard")
	}
	center(th.Key.Render(command) + th.Dim.Render("  "+what))

	if !a.Uninitialized {
		counts := countOf(max(a.Watermark.StepCount, int64(len(a.Steps))), "step") + " · " + countOf(int64(a.SessionCount), "session")
		if a.OpenFindings > 0 {
			counts += " · " + countOf(int64(a.OpenFindings), "open finding")
		}
		center(th.Subtle.Render(counts))
	}

	if room := height - len(lines) - 4; len(a.Steps) > 0 && room > 0 {
		blockW := min(width-4, 84)
		pad := strings.Repeat(" ", max(0, (width-blockW)/2))
		lines = append(lines, "", pad+th.Dim.Render("Recent"))
		for _, st := range a.Steps[:min(len(a.Steps), 5, room)] {
			prompt := Truncate(strings.ReplaceAll(NonEmpty(st.Prompt, NonEmpty(st.Tag, "(no prompt)")), "\n", " "), max(10, blockW-27))
			lines = append(lines, pad+th.Accent.Render(PadRight(fmt.Sprintf("#%d", st.Seq), 6))+
				th.BadgeCat.Render(PadRight(Truncate(NonEmpty(st.Agent, "agent"), 12), 13))+
				prompt+"  "+th.Subtle.Render(ShortAge(st.CreatedAt)))
		}
	}

	if top := (height - len(lines)) / 3; top > 0 {
		lines = append(make([]string, top), lines...)
	}
	return lines
}

func countOf(n int64, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

// renderPromptStatus is the line above the prompt: where you are on the left,
// recording and account state on the right.
func (a *App) renderPromptStatus(width int) string {
	th := a.Theme
	sep := th.Subtle.Render(" · ")
	left := " " + th.Accent.Render("TRACE") + " " + th.Repo.Render(Truncate(NonEmpty(filepath.Base(a.Root), "workspace"), 24))
	if a.Branch != "" {
		left += " " + th.Branch.Render("⑂ "+Truncate(a.Branch, 24))
	}
	switch {
	case a.Busy:
		left += "  " + th.Accent.Render(SpinnerFrames[a.SpinFrame%len(SpinnerFrames)]+" "+Truncate(a.BusyLabel, 40))
	case a.Toast != "" && a.ToastErr:
		left += "  " + th.Err.Render("! "+Truncate(a.Toast, 60))
	case a.Toast != "":
		left += "  " + th.Dim.Render(Truncate(a.Toast, 60))
	}

	var right []string
	if n := len(a.ActiveAgents); n > 0 {
		right = append(right, th.Ok.Render(fmt.Sprintf("● %d live", n)))
	}
	switch {
	case a.Uninitialized:
		right = append(right, th.Dim.Render("not recording"))
	case a.SyncInfo.Paused:
		right = append(right, th.Warn.Render("recording paused"))
	case a.SyncInfo.DaemonUp:
		right = append(right, th.Ok.Render("●")+th.Dim.Render(" recording"))
	default:
		right = append(right, th.Dim.Render("recorder idle"))
	}
	switch {
	case !a.SyncInfo.Configured:
		right = append(right, th.Dim.Render("local only"))
	case a.SyncInfo.Expired:
		right = append(right, th.Err.Render("sign-in expired"))
	case a.SyncInfo.Pending > 0:
		right = append(right, th.Dim.Render(fmt.Sprintf("signed in ↑%d", a.SyncInfo.Pending)))
	default:
		right = append(right, th.Ok.Render("●")+th.Dim.Render(" signed in"))
	}
	r := strings.Join(right, sep) + " "
	room := width - lipgloss.Width(r) - 1
	if room < 24 {
		return TruncateANSI(left, width)
	}
	left = TruncateANSI(left, room)
	return left + strings.Repeat(" ", max(0, width-lipgloss.Width(left)-lipgloss.Width(r))) + r
}

func (a *App) renderHubSidebar(innerW, maxLines int) string {
	th := a.Theme
	var b strings.Builder
	b.WriteString(th.Title.Render("Context") + "\n")
	b.WriteString(th.Subtle.Render(strings.Repeat("─", max(8, innerW))) + "\n")
	fmt.Fprintf(&b, "Steps     %d\n", max(a.Watermark.StepCount, int64(len(a.Steps))))
	fmt.Fprintf(&b, "Sessions  %d\n", a.SessionCount)
	fmt.Fprintf(&b, "Findings  %d open\n", a.OpenFindings)
	fmt.Fprintf(&b, "Brain     %s\n", NonEmpty(a.CompanionInfo.Brain.Status, "idle"))
	fmt.Fprintf(&b, "Graph     %s\n", NonEmpty(a.CompanionInfo.Graph.Status, "idle"))

	if a.StatsInfo.Attribution != nil {
		b.WriteString("\n" + th.Title.Render("AI Attribution") + "\n")
		fmt.Fprintf(&b, "%s %.0f%%\n", th.RenderBar(a.StatsInfo.Attribution.AIPercent, max(8, innerW-6)), a.StatsInfo.Attribution.AIPercent)
	}

	if len(a.ActiveAgents) > 0 {
		b.WriteString("\n" + th.Title.Render("Live Agents") + "\n")
		for i, ag := range a.ActiveAgents {
			if i >= 4 {
				break
			}
			wt := filepath.Base(NonEmpty(ag.Worktree, a.Root))
			fmt.Fprintf(&b, "%s %s (%s · %s)\n",
				th.Ok.Render("●"),
				Truncate(NonEmpty(ag.Agent, "agent"), max(6, innerW-16)),
				ShortAge(ag.StartedAt),
				Truncate(wt, 10),
			)
		}
	}

	b.WriteString("\n" + th.Title.Render("Workspaces") + "\n")
	b.WriteString(th.Dim.Render("  1 Hub     · 2 Timeline\n  3 Trails  · 4 Brain\n  5 Graph   · 6 Sync\n  7 System  · ? Help"))

	out, _, _ := RenderWrappedViewport(b.String(), 0, innerW, maxLines)
	return out
}

func (a *App) appendStream(entry StreamEntry) {
	a.Stream = append(a.Stream, entry)
	if len(a.Stream) > 60 {
		a.Stream = a.Stream[len(a.Stream)-60:]
	}
	a.StreamScroll = 0
	a.SearchCursor = 0
}
