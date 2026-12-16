package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func (a *App) renderHub(width, height int) string {
	th := a.Theme
	showSidebar := a.SidebarOpen && width >= 92
	streamW := width - 2
	sideW := 0
	if showSidebar {
		sideW = width * 28 / 100
		if sideW < 28 {
			sideW = 28
		}
		if sideW > 38 {
			sideW = 38
		}
		streamW = width - sideW - 5
	}

	panelH := max(6, height-2)
	streamContent := a.renderHubStream(max(20, streamW-4), max(4, panelH-1))
	streamBox := th.Panel.Width(streamW).Height(panelH).Render(streamContent)

	if showSidebar {
		sideContent := a.renderHubSidebar(max(18, sideW-4), max(4, panelH-1))
		sideBox := th.Panel.Width(sideW).Height(panelH).Render(sideContent)
		return lipgloss.JoinHorizontal(lipgloss.Top, streamBox, sideBox)
	}
	return streamBox
}

func (a *App) renderHubStream(innerW, maxLines int) string {
	th := a.Theme
	var doc strings.Builder

	if len(a.Stream) == 0 {
		doc.WriteString(a.renderWelcomeCard(innerW))
		if len(a.Steps) > 0 {
			doc.WriteString("\n" + th.Title.Render("Recent Activity") + "\n")
			for i, st := range a.Steps {
				if i >= 6 {
					break
				}
				promptW := max(12, innerW-28)
				fmt.Fprintf(&doc, "  %s #%-3d %-10s %-4s %s\n",
					th.Subtle.Render("·"),
					st.Seq,
					Truncate(NonEmpty(st.Agent, "agent"), 10),
					ShortAge(st.CreatedAt),
					Truncate(strings.ReplaceAll(st.Prompt, "\n", " "), promptW),
				)
			}
		}
	} else {
		accentBar := th.AccentBar.Render("│ ")
		errBar := th.ErrBar.Render("│ ")
		for idx, entry := range a.Stream {
			if idx > 0 {
				doc.WriteByte('\n')
			}
			dot := th.Ok.Render("●")
			bar := accentBar
			switch {
			case entry.IsErr:
				dot = th.Err.Render("●")
				bar = errBar
			case entry.Kind == "shell":
				dot = th.Warn.Render("!")
			case entry.Kind == "search":
				dot = th.Accent.Render("⌕")
			}
			head := dot + " " + th.Title.Render(Truncate(entry.Title, max(14, innerW-24)))
			if entry.Meta != "" {
				head += "  " + th.Dim.Render(entry.Meta)
			}
			doc.WriteString(head + "\n")

			// If this is the latest search card and has selectable results, render
			// interactive jump rows!
			if idx == len(a.Stream)-1 && len(entry.Results) > 0 {
				for ri, res := range entry.Results {
					marker := "  "
					if ri == a.SearchCursor {
						marker = "› "
					}
					srcBadge := PadRight("["+res.Source+"]", 9)
					lineText := Truncate(strings.ReplaceAll(res.Title, "\n", " "), max(12, innerW-18))
					if ri == a.SearchCursor {
						doc.WriteString(bar + th.Select.Width(max(12, innerW-4)).Render(marker+srcBadge+" "+lineText) + "\n")
					} else {
						doc.WriteString(bar + marker + th.BadgeCat.Render(srcBadge) + " " + lineText + "\n")
					}
				}
				doc.WriteString(bar + th.Dim.Render("  Press Enter on highlighted result to jump directly to workspace") + "\n")
			} else {
				for _, line := range WrapText(entry.Body, max(12, innerW-4)) {
					doc.WriteString(bar + line + "\n")
				}
			}
		}
	}

	all := strings.Split(strings.TrimRight(doc.String(), "\n"), "\n")
	if maxLines < 1 {
		maxLines = 1
	}
	if len(all) <= maxLines {
		a.StreamScroll = 0
		return strings.Join(all, "\n")
	}
	maxOff := len(all) - maxLines
	if a.StreamScroll > maxOff {
		a.StreamScroll = maxOff
	}
	if a.StreamScroll < 0 {
		a.StreamScroll = 0
	}
	// Bottom-anchored scroll: StreamScroll==0 shows newest lines.
	end := len(all) - a.StreamScroll
	start := end - maxLines
	if start < 0 {
		start = 0
	}
	return strings.Join(all[start:end], "\n")
}

func (a *App) renderWelcomeCard(innerW int) string {
	th := a.Theme
	check := func(ok bool) string {
		if ok {
			return th.Ok.Render("✓")
		}
		return th.Subtle.Render("○")
	}
	var b strings.Builder
	b.WriteString(th.Title.Render("Welcome to Trace Command Center") + "\n")
	b.WriteString(th.Dim.Render(Truncate("Every coding-agent turn, remembered locally — zero Git pollution.", innerW)) + "\n\n")

	b.WriteString(th.Title.Render("Quick Launch") + "\n")
	b.WriteString("  " + th.Key.Render("[a]") + " /run      Launch agent   " +
		th.Key.Render("/review") + " Multi-agent review   " +
		th.Key.Render("/why") + " Line blame   " +
		th.Key.Render("/impact") + " Caller blast radius\n\n")

	b.WriteString(th.Title.Render("Quick Start Checklist") + "\n")
	fmt.Fprintf(&b, "  %s Repository initialized   %s\n", check(!a.Uninitialized), th.Dim.Render("run /init (or press i)"))
	fmt.Fprintf(&b, "  %s Local daemon & hooks     %s\n", check(a.SyncInfo.DaemonUp), th.Dim.Render("run /enable or open 7 System"))
	fmt.Fprintf(&b, "  %s Optional cloud sync      %s\n\n", check(a.SyncInfo.Configured), th.Dim.Render("run /login (or stay 100% local)"))

	b.WriteString(th.Title.Render("Omnibar Grammar") + "\n")
	b.WriteString("  " + th.Key.Render("/") + " command   " +
		th.Key.Render("@") + " file   " +
		th.Key.Render("#") + " step   " +
		th.Key.Render("$") + " symbol   " +
		th.Key.Render("!") + " shell   " +
		th.Dim.Render("or plain words to search History + Brain + Graph\n"))
	return b.String()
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
