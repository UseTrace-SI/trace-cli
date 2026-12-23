package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var systemSubTabs = []string{"Agents & Config", "Attribution & Tokens", "Health & GC"}

// systemRow unifies interactive Agent rows and Repo Config rows in 7 System -> Agents & Config.
type systemRow struct {
	Kind       string // "agent", "switch", "otlp"
	Key        string
	Label      string
	Meta       string
	Enabled    bool
	CanLaunch  bool
	ConfigDesc string
}

func (a *App) buildSystemRows() []systemRow {
	rows := make([]systemRow, 0, len(a.Agents)+len(a.ConfigSwitches)+1)
	for _, ag := range a.Agents {
		st := "not detected"
		if ag.Configured && !ag.Paused {
			st = "enabled"
		} else if ag.Paused {
			st = "paused"
		} else if ag.Detected {
			st = "detected"
		}
		rows = append(rows, systemRow{
			Kind:      "agent",
			Key:       ag.Name,
			Label:     ag.Name,
			Meta:      fmt.Sprintf("%-10s %s", ag.Kind, st),
			Enabled:   ag.Configured && !ag.Paused,
			CanLaunch: ag.CanLaunch,
		})
	}
	for _, sw := range a.ConfigSwitches {
		rows = append(rows, systemRow{
			Kind:       "switch",
			Key:        sw.Key,
			Label:      sw.Key,
			Meta:       sw.Desc,
			Enabled:    sw.Value,
			ConfigDesc: sw.Desc,
		})
	}
	ep := NonEmpty(a.OTLPEndpoint, "off")
	rows = append(rows, systemRow{
		Kind:       "otlp",
		Key:        "otlp-endpoint",
		Label:      "otlp-endpoint",
		Meta:       ep,
		Enabled:    a.OTLPEndpoint != "",
		ConfigDesc: "OTLP telemetry collector endpoint (Enter to edit)",
	})
	return rows
}

func (a *App) renderSystem(width, height int) string {
	th := a.Theme
	subBar, spans := RenderSubTabs(systemSubTabs, a.SubTab[WsSystem], th)
	a.subTabSpans = spans

	bodyH := max(6, height-1)
	switch a.SubTab[WsSystem] {
	case 1:
		return subBar + "\n" + a.renderSystemAttribution(width, bodyH)
	case 2:
		return subBar + "\n" + a.renderSystemHealth(width, bodyH)
	default:
		return subBar + "\n" + a.renderSystemAgentsConfig(width, bodyH)
	}
}

func (a *App) renderSystemAgentsConfig(width, height int) string {
	th := a.Theme
	rows := a.buildSystemRows()
	leftW, rightW := SplitWidths(width, 50, 32)
	panelH := max(5, height-2)
	maxRows := max(3, panelH-2)
	leftInner := max(18, leftW-4)
	rightInner := max(18, rightW-4)

	var left strings.Builder
	left.WriteString(th.Title.Render(Truncate("Agents & Repository Config  (Space toggle · Enter action)", leftInner)) + "\n")
	if len(rows) == 0 {
		left.WriteString("\n" + th.Dim.Render("Loading agents and settings…"))
	} else {
		if a.SystemCursor >= len(rows) {
			a.SystemCursor = max(0, len(rows)-1)
		}
		start, end := ListWindow(a.SystemCursor, len(rows), maxRows)
		a.listStart = start
		a.listMaxRows = maxRows
		for i := start; i < end; i++ {
			r := rows[i]
			marker := "  "
			if i == a.SystemCursor {
				marker = "› "
			}
			box := "[ ]"
			if r.Enabled {
				box = "[✓]"
			}
			tag := "cfg"
			if r.Kind == "agent" {
				tag = "agt"
			}
			line := fmt.Sprintf("%s%s %-3s %-15s %s", marker, box, tag, Truncate(r.Label, 15), Truncate(r.Meta, max(8, leftInner-27)))
			if i == a.SystemCursor {
				left.WriteString(th.Select.Width(leftInner).Render(Truncate(line, leftInner)) + "\n")
			} else {
				left.WriteString(Truncate(line, leftInner) + "\n")
			}
		}
	}

	var detail strings.Builder
	if len(rows) > 0 && a.SystemCursor < len(rows) {
		r := rows[a.SystemCursor]
		fmt.Fprintf(&detail, "%s  (%s)\n\n", r.Label, r.Kind)
		switch r.Kind {
		case "agent":
			fmt.Fprintf(&detail, "State:  %s\n", r.Meta)
			detail.WriteString("\nActions\n")
			detail.WriteString("  [Space] Enable or pause recording for this agent\n")
			if r.CanLaunch {
				detail.WriteString("  [Enter] Launch interactively (`trace run " + r.Key + "`)\n")
			}
		case "switch":
			state := "off"
			if r.Enabled {
				state = "on"
			}
			fmt.Fprintf(&detail, "Current value: %s\n", state)
			if r.ConfigDesc != "" {
				fmt.Fprintf(&detail, "\n%s\n", r.ConfigDesc)
			}
			detail.WriteString("\nPress [Space] or [Enter] to toggle on/off (recorded in oplog).")
		case "otlp":
			fmt.Fprintf(&detail, "Endpoint: %s\n\n", NonEmpty(a.OTLPEndpoint, "off"))
			detail.WriteString("Press [Enter] or [Space] to edit the OTLP telemetry endpoint.")
		}
	}

	right, clamped, _ := RenderWrappedViewport(detail.String(), a.RightScroll, rightInner, max(3, panelH-1))
	a.RightScroll = clamped

	leftStyle, rightStyle := th.Panel, th.Panel
	if a.Pane == 0 {
		leftStyle = th.PanelFocus
	} else {
		rightStyle = th.PanelFocus
	}
	return lipgloss.JoinHorizontal(lipgloss.Top,
		leftStyle.Width(leftW).Height(panelH).Render(left.String()),
		rightStyle.Width(rightW).Height(panelH).Render(right),
	)
}

func (a *App) renderSystemAttribution(width, height int) string {
	th := a.Theme
	panelH := max(5, height-2)
	innerW := max(24, width-6)

	var b strings.Builder
	b.WriteString(th.Title.Render("Repository, AI Attribution & Tokens") + "\n\n")
	fmt.Fprintf(&b, "  Repository   %s\n", a.Root)
	fmt.Fprintf(&b, "  Keyframes    %d    Sessions  %d    Turns  %d    Ops  %d\n", max(a.Watermark.StepCount, int64(len(a.Steps))), a.SessionCount, a.StatsInfo.Turns, a.StatsInfo.Ops)
	fmt.Fprintf(&b, "  Tokens       %d in / %d out    Storage  %s\n", a.StatsInfo.TokensIn, a.StatsInfo.TokensOut, FormatBytes(a.StatsInfo.StorageBytes))
	if a.StatsInfo.CostUSD > 0 || a.StatsInfo.CacheReadTokens > 0 {
		fmt.Fprintf(&b, "  Cost / Cache $%.4f  (cache %d read / %d write · %d reasoning)\n",
			a.StatsInfo.CostUSD, a.StatsInfo.CacheReadTokens, a.StatsInfo.CacheWriteTokens, a.StatsInfo.ReasoningTokens)
	}
	fmt.Fprintf(&b, "  Companions   Brain: %s   Graph: %s\n", NonEmpty(a.CompanionInfo.Brain.Status, "idle"), NonEmpty(a.CompanionInfo.Graph.Status, "idle"))

	if len(a.ActiveAgents) > 0 {
		b.WriteString("\n" + th.Title.Render(fmt.Sprintf("Live Agents (%d active)", len(a.ActiveAgents))) + "\n\n")
		for _, ag := range a.ActiveAgents {
			wt := filepath.Base(NonEmpty(ag.Worktree, a.Root))
			fmt.Fprintf(&b, "  %s %-13s active %-4s  worktree: %s\n",
				th.Ok.Render("●"), Truncate(NonEmpty(ag.Agent, "agent"), 13), ShortAge(ag.StartedAt), wt)
		}
	}

	if attr := a.StatsInfo.Attribution; attr != nil {
		b.WriteString("\n" + th.Title.Render("AI Code Attribution") + "\n\n")
		bar := th.RenderBar(attr.AIPercent, 24)
		fmt.Fprintf(&b, "  Agent Ops    %s  %.1f%% (%d / %d)\n", bar, attr.AIPercent, attr.AttributedOps, attr.AttributedOps+attr.UnattributedOps)
		fmt.Fprintf(&b, "  Files        %d agent-touched / %d total\n", attr.AgentFiles, attr.TotalFiles)
		if len(attr.ByAgent) > 0 {
			b.WriteString("\n  Per-Agent Breakdown\n")
			totalOps := attr.AttributedOps
			if totalOps == 0 {
				totalOps = 1
			}
			for _, ag := range attr.ByAgent {
				pct := float64(ag.Ops) * 100 / float64(totalOps)
				fmt.Fprintf(&b, "    %-13s %s  %3d ops · %2d files · %d turns\n",
					Truncate(ag.Agent, 13), th.RenderBar(pct, 16), ag.Ops, ag.FilesTouched, ag.Turns)
			}
		}
	}

	b.WriteString("\n  " + th.Key.Render("[T]") + " trace tokens   " + th.Key.Render("[A]") + " trace report   " + th.Key.Render("[R]") + " refresh companions")

	out, clamped, _ := RenderWrappedViewport(b.String(), a.RightScroll, innerW, max(3, panelH-1))
	a.RightScroll = clamped
	return th.PanelFocus.Width(width - 2).Height(panelH).Render(out)
}

func (a *App) renderSystemHealth(width, height int) string {
	th := a.Theme
	panelH := max(5, height-2)
	innerW := max(24, width-6)

	var b strings.Builder
	b.WriteString(th.Title.Render("Health Diagnostics, GC & Updates") + "\n\n")
	if len(a.DoctorChecks) == 0 {
		b.WriteString(th.Dim.Render("Press [D] to run `trace doctor` or [F] to run `trace doctor --fix`.\n"))
	} else {
		for _, chk := range a.DoctorChecks {
			icon := th.Ok.Render("✓")
			if !chk.OK {
				icon = th.Warn.Render("!")
			}
			detail := ""
			if chk.Detail != "" {
				detail = "  " + th.Dim.Render(chk.Detail)
			}
			fmt.Fprintf(&b, "  %s %-28s%s\n", icon, chk.Name, detail)
		}
	}

	b.WriteString("\n" + th.Title.Render("Maintenance Actions") + "\n\n")
	b.WriteString("  " + th.Key.Render("[D]") + " /doctor        Run full diagnostics (hooks, daemon, spool, redaction)\n")
	b.WriteString("  " + th.Key.Render("[F]") + " /doctor-fix    Repair local state with `trace doctor --fix`\n")
	b.WriteString("  " + th.Key.Render("[G]") + " /gc            Preview `trace gc --dry-run` -> confirm cleanup\n")
	b.WriteString("  " + th.Key.Render("[U]") + " /update-check  Check for newer Trace CLI releases\n")
	b.WriteString("  " + th.Key.Render("[t]") + " /theme         Switch color theme (dark / light / mono)\n")

	out, clamped, _ := RenderWrappedViewport(b.String(), a.RightScroll, innerW, max(3, panelH-1))
	a.RightScroll = clamped
	return th.PanelFocus.Width(width - 2).Height(panelH).Render(out)
}
