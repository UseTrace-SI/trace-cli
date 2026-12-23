package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/otel"
	"github.com/charmbracelet/lipgloss"
)

var timelineSubTabs = []string{"Steps", "Sessions & Tree", "Oplog & Undo"}

// flatSessionRow flattens an otel.SessionNode hierarchy for navigable list display.
type flatSessionRow struct {
	Node   *otel.SessionNode
	Prefix string
	Depth  int
}

func flattenSessionTrees(trees []*otel.SessionNode) []flatSessionRow {
	var out []flatSessionRow
	var walk func(nodes []*otel.SessionNode, indent string, depth int)
	walk = func(nodes []*otel.SessionNode, indent string, depth int) {
		for i, n := range nodes {
			isLast := i == len(nodes)-1
			branch := ""
			nextIndent := indent
			if depth > 0 {
				if isLast {
					branch = indent + "└─ "
					nextIndent = indent + "   "
				} else {
					branch = indent + "├─ "
					nextIndent = indent + "│  "
				}
			}
			out = append(out, flatSessionRow{Node: n, Prefix: branch, Depth: depth})
			if len(n.Children) > 0 {
				walk(n.Children, nextIndent, depth+1)
			}
		}
	}
	walk(trees, "", 0)
	return out
}

func (a *App) renderTimeline(width, height int) string {
	th := a.Theme
	subBar, spans := RenderSubTabs(timelineSubTabs, a.SubTab[WsTimeline], th)
	a.subTabSpans = spans

	bodyH := max(6, height-1)
	var content string
	switch a.SubTab[WsTimeline] {
	case 1:
		content = a.renderTimelineSessions(width, bodyH)
	case 2:
		content = a.renderTimelineOplog(width, bodyH)
	default:
		content = a.renderTimelineSteps(width, bodyH)
	}
	return subBar + "\n" + content
}

func (a *App) renderTimelineSteps(width, height int) string {
	th := a.Theme
	visible := a.FilteredSteps()
	leftW, rightW := SplitWidths(width, 36, 28)
	panelH := max(5, height-2)
	maxRows := max(3, panelH-2)
	leftInner := max(16, leftW-4)
	rightInner := max(18, rightW-4)

	var left strings.Builder
	if a.FilterActive {
		left.WriteString(th.Title.Render("Filter: ") + a.FilterInput.Render(th, "agent, prompt, #seq…", max(6, leftInner-8), true) + "\n")
	} else {
		title := fmt.Sprintf("Steps (%d)", len(visible))
		if a.HasMoreSteps && a.FilterQuery == "" {
			title += "+"
		}
		if a.FilterQuery != "" {
			title = fmt.Sprintf("Steps (%d · %q)", len(visible), a.FilterQuery)
		}
		left.WriteString(th.Title.Render(Truncate(title, leftInner)) + "\n")
	}

	if len(visible) == 0 {
		left.WriteString("\n" + th.Dim.Render("No keyframes recorded yet.\nStart an AI agent or run /init."))
	} else {
		start, end := ListWindow(a.StepCursor, len(visible), maxRows)
		a.listStart = start
		a.listMaxRows = maxRows
		promptW := max(8, leftInner-22)
		for i := start; i < end; i++ {
			s := visible[i]
			prefix := "  "
			if i == a.StepCursor && a.pinnedStep == 0 {
				prefix = "› "
			}
			line := fmt.Sprintf("%s#%-3d %-8s %-4s %s",
				prefix,
				s.Seq,
				Truncate(NonEmpty(s.Agent, "agent"), 8),
				ShortAge(s.CreatedAt),
				Truncate(strings.ReplaceAll(s.Prompt, "\n", " "), promptW),
			)
			if i == a.StepCursor && a.pinnedStep == 0 {
				line = th.Select.Width(leftInner).Render(Truncate(line, leftInner))
			} else {
				line = Truncate(line, leftInner)
			}
			left.WriteString(line + "\n")
		}
		if a.HasMoreSteps && a.FilterQuery == "" && end == len(visible) {
			left.WriteString(th.Dim.Render("  [m] Load more steps…"))
		}
	}

	var right string
	if len(visible) == 0 {
		if a.FilterQuery != "" {
			right = th.Dim.Render(fmt.Sprintf("No steps match %q. Press [Esc] or run /clear to reset.", a.FilterQuery))
		} else {
			right = a.emptyTimeline()
		}
	} else {
		combined := a.DetailText
		if strings.TrimSpace(a.DetailMessages) != "" {
			combined += "\nMessages\n" + a.DetailMessages
		}
		if strings.TrimSpace(a.DiffText) != "" {
			combined += "\nDiff  (press d or Enter for full screen)\n" + ColorizeDiff(a.DiffText, th)
		}
		if strings.TrimSpace(combined) == "" {
			combined = th.Dim.Render("Loading step details…")
		}
		rendered, clamped, _ := RenderWrappedViewport(combined, a.RightScroll, rightInner, max(3, panelH-1))
		a.RightScroll = clamped
		right = rendered
	}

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

func (a *App) renderTimelineSessions(width, height int) string {
	th := a.Theme
	rows := flattenSessionTrees(a.SessionTrees)
	leftW, rightW := SplitWidths(width, 42, 30)
	panelH := max(5, height-2)
	maxRows := max(3, panelH-2)
	leftInner := max(18, leftW-4)
	rightInner := max(18, rightW-4)

	var left strings.Builder
	left.WriteString(th.Title.Render(fmt.Sprintf("Session & Subagent Tree (%d)", len(rows))) + "\n")
	if len(rows) == 0 {
		left.WriteString("\n" + th.Dim.Render("No sessions recorded yet."))
	} else {
		if a.SessionCursor >= len(rows) {
			a.SessionCursor = max(0, len(rows)-1)
		}
		start, end := ListWindow(a.SessionCursor, len(rows), maxRows)
		a.listStart = start
		a.listMaxRows = maxRows
		for i := start; i < end; i++ {
			r := rows[i]
			n := r.Node
			marker := "  "
			if i == a.SessionCursor {
				marker = "› "
			}
			live := "○"
			if n.EndedAt == nil {
				live = "●"
			}
			loopWarn := ""
			if len(n.StuckLoops) > 0 {
				loopWarn = " ⚠loop"
			}
			line := fmt.Sprintf("%s%s%s %-10s %dt %s%s",
				marker, r.Prefix, live,
				Truncate(NonEmpty(n.Agent, "agent"), 10),
				n.Turns,
				ShortAge(n.StartedAt),
				loopWarn,
			)
			if i == a.SessionCursor {
				left.WriteString(th.Select.Width(leftInner).Render(Truncate(line, leftInner)) + "\n")
			} else {
				left.WriteString(Truncate(line, leftInner) + "\n")
			}
		}
	}

	var detail strings.Builder
	if len(rows) == 0 || a.SessionCursor >= len(rows) {
		detail.WriteString(th.Dim.Render("Select a session to view subagent tree, token cost, and execution spans.\nPress [u] to resume a session."))
	} else {
		n := rows[a.SessionCursor].Node
		fmt.Fprintf(&detail, "Session %s  (%s)\n", n.ID, NonEmpty(n.Agent, "agent"))
		if n.ParentSessionID != "" {
			fmt.Fprintf(&detail, "Parent:  %s\n", n.ParentSessionID)
		}
		status := "live"
		if n.EndedAt != nil {
			status = fmt.Sprintf("ended (%dms)", n.DurationMs)
		}
		fmt.Fprintf(&detail, "Status:  %s  ·  Started: %s\n", status, ShortAge(n.StartedAt))
		fmt.Fprintf(&detail, "Turns:   %d  ·  Subagents: %d\n", n.Turns, len(n.Children))
		fmt.Fprintf(&detail, "Tokens:  %d in / %d out (subtree: %d in / %d out)\n",
			n.TokensIn, n.TokensOut, n.SubtreeTokensIn, n.SubtreeTokensOut)
		if n.SubtreeCostUSD > 0 || n.CostUSD > 0 {
			fmt.Fprintf(&detail, "Cost:    $%.4f (subtree $%.4f)\n", n.CostUSD, n.SubtreeCostUSD)
		}
		if len(n.StuckLoops) > 0 {
			detail.WriteString("\n" + th.Warn.Render("⚠ Stuck-Loop Warnings") + "\n")
			for _, w := range n.StuckLoops {
				fmt.Fprintf(&detail, "  · tool %s repeated %dx in turn %s\n", w.ToolName, w.Count, w.TurnID)
			}
		}
		if len(n.Spans) > 0 {
			detail.WriteString("\nExecution Spans\n")
			for i, sp := range n.Spans {
				if i >= 20 {
					fmt.Fprintf(&detail, "  … +%d more spans\n", len(n.Spans)-20)
					break
				}
				fmt.Fprintf(&detail, "  · %-22s %-10s %dms\n", Truncate(sp.Name, 22), Truncate(sp.Operation, 10), sp.DurationMs)
			}
		}
		detail.WriteString("\nActions:  [u] resume session   [/resume] guided form")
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

func (a *App) renderTimelineOplog(width, height int) string {
	th := a.Theme
	leftW, rightW := SplitWidths(width, 46, 30)
	panelH := max(5, height-2)
	maxRows := max(3, panelH-2)
	leftInner := max(18, leftW-4)
	rightInner := max(18, rightW-4)

	var left strings.Builder
	left.WriteString(th.Title.Render(fmt.Sprintf("Operation Log (%d)", len(a.OplogEntries))) + "\n")
	if len(a.OplogEntries) == 0 {
		left.WriteString("\n" + th.Dim.Render("No mutating local operations recorded yet."))
	} else {
		if a.OplogCursor >= len(a.OplogEntries) {
			a.OplogCursor = max(0, len(a.OplogEntries)-1)
		}
		start, end := ListWindow(a.OplogCursor, len(a.OplogEntries), maxRows)
		a.listStart = start
		a.listMaxRows = maxRows
		for i := start; i < end; i++ {
			e := a.OplogEntries[i]
			marker := "  "
			if i == a.OplogCursor {
				marker = "› "
			}
			badge := "○"
			if e.UndoneBy != "" {
				badge = "↩"
			} else if e.Reversible && e.Kind != "undo" {
				badge = "↺"
			}
			line := fmt.Sprintf("%s%s %-14s %s", marker, badge, Truncate(e.Command, 14), Truncate(e.Summary, max(8, leftInner-20)))
			if i == a.OplogCursor {
				left.WriteString(th.Select.Width(leftInner).Render(Truncate(line, leftInner)) + "\n")
			} else {
				left.WriteString(Truncate(line, leftInner) + "\n")
			}
		}
	}

	var detail strings.Builder
	if len(a.OplogEntries) == 0 || a.OplogCursor >= len(a.OplogEntries) {
		detail.WriteString(th.Dim.Render("Local operations such as rewinds, config changes, and trail updates appear here.\nPress [u] to preview `trace undo --dry-run`."))
	} else {
		e := a.OplogEntries[a.OplogCursor]
		fmt.Fprintf(&detail, "Operation %s\n", e.ID)
		fmt.Fprintf(&detail, "Time:       %s (%s ago)\n", time.UnixMilli(e.At).Format("2006-01-02 15:04:05"), ShortAge(e.At))
		fmt.Fprintf(&detail, "Command:    %s\n", e.Command)
		fmt.Fprintf(&detail, "Kind:       %s\n", e.Kind)
		fmt.Fprintf(&detail, "Summary:    %s\n", e.Summary)
		fmt.Fprintf(&detail, "Reversible: %t\n", e.Reversible)
		if e.UndoneBy != "" {
			fmt.Fprintf(&detail, "Status:     already undone by %s\n", e.UndoneBy)
		}
		detail.WriteString("\nActions\n")
		detail.WriteString("  [u] Preview & undo latest reversible operation (`trace undo --dry-run`)\n")
		if e.Reversible && e.Kind != "undo" && e.UndoneBy == "" {
			detail.WriteString("  [R] Preview & restore state before this operation (`trace op restore " + e.ID + "`)\n")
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

func (a *App) emptyTimeline() string {
	th := a.Theme
	if a.Uninitialized {
		return th.Dim.Render("Trace is not recording here yet. Run ") + th.Key.Render("/init") + th.Dim.Render(" to start.")
	}
	return th.Dim.Render("No steps yet. Start an agent with ") + th.Key.Render("/run") + th.Dim.Render("; every turn appears here.")
}
