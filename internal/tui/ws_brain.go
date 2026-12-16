package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

var brainSubTabs = []string{"Memories", "Facts & Drift", "Consolidation", "Patterns"}

func (a *App) renderBrain(width, height int) string {
	th := a.Theme
	subBar, spans := RenderSubTabs(brainSubTabs, a.SubTab[WsBrain], th)
	a.subTabSpans = spans

	bodyH := max(6, height-1)
	switch a.SubTab[WsBrain] {
	case 1:
		return subBar + "\n" + a.renderBrainToolPane(width, bodyH, "Temporal Facts & Graph Drift",
			"  [l] /brain facts    List active temporal facts in Trace Brain\n"+
				"  [c] /brain stale    Cross-check Brain facts against Graph for symbol drift\n"+
				"  [R] /refresh        Import latest recorded turns into Brain\n",
			a.BrainPaneOutput)
	case 2:
		return subBar + "\n" + a.renderBrainToolPane(width, bodyH, "Memory Consolidation Queue",
			"  [v] review   Preview proposed memory consolidations (`consolidate review`)\n"+
				"  [a] apply    Apply a pending proposal by ID (`consolidate apply <id>`)\n"+
				"  [x] reject   Reject a pending proposal by ID (`consolidate reject <id>`)\n"+
				"  [u] undo     Undo an applied proposal by ID (`consolidate undo <id>`)\n",
			a.BrainPaneOutput)
	case 3:
		return subBar + "\n" + a.renderBrainToolPane(width, bodyH, "Learned Patterns & Markdown Export",
			"  [p] /brain patterns  List recurring project conventions & patterns\n"+
				"  [e] /brain export    Export redacted Brain memories & facts as Markdown\n"+
				"  [R] /refresh         Rebuild Brain from latest local history\n",
			a.BrainPaneOutput)
	default:
		return subBar + "\n" + a.renderBrainMemories(width, bodyH)
	}
}

func (a *App) renderBrainMemories(width, height int) string {
	th := a.Theme
	leftW, rightW := SplitWidths(width, 42, 30)
	panelH := max(5, height-2)
	maxRows := max(3, panelH-2)
	leftInner := max(16, leftW-4)
	rightInner := max(18, rightW-4)

	var left strings.Builder
	if a.FilterActive {
		left.WriteString(th.Title.Render("Search Brain: ") + a.FilterInput.Render(th, "query…", max(6, leftInner-14), true) + "\n")
	} else {
		hdr := fmt.Sprintf("Brain Memories (%d)", len(a.BrainCtx.Memories))
		if a.BrainQuery != "" {
			hdr = fmt.Sprintf("Brain (%d · %q)", len(a.BrainCtx.Memories), a.BrainQuery)
		}
		left.WriteString(th.Title.Render(Truncate(hdr, leftInner)) + "\n")
	}

	if len(a.BrainCtx.Memories) == 0 {
		left.WriteString("\n" + th.Dim.Render("No memories loaded.\nPress [f] to search, [n] to save a memory, or [R] to refresh."))
	} else {
		if a.BrainCursor >= len(a.BrainCtx.Memories) {
			a.BrainCursor = max(0, len(a.BrainCtx.Memories)-1)
		}
		start, end := ListWindow(a.BrainCursor, len(a.BrainCtx.Memories), maxRows)
		a.listStart = start
		a.listMaxRows = maxRows
		for i := start; i < end; i++ {
			mem := a.BrainCtx.Memories[i]
			prefix := "  "
			if i == a.BrainCursor {
				prefix = "› "
			}
			line := fmt.Sprintf("%s[%-7s] %s", prefix,
				Truncate(NonEmpty(mem.Scope, "proj"), 7),
				Truncate(strings.ReplaceAll(mem.Content, "\n", " "), max(10, leftInner-13)),
			)
			if i == a.BrainCursor {
				left.WriteString(th.Select.Width(leftInner).Render(Truncate(line, leftInner)) + "\n")
			} else {
				left.WriteString(Truncate(line, leftInner) + "\n")
			}
		}
	}

	var detail strings.Builder
	if len(a.BrainCtx.Memories) == 0 || a.BrainCursor >= len(a.BrainCtx.Memories) {
		detail.WriteString(th.Title.Render("Brain Actions") + "\n\n")
		detail.WriteString(th.Dim.Render("  [f] or /brain <q>    Search local memories\n" +
			"  [n] or /remember     Save a scoped redacted note (guided form)\n" +
			"  [c] or /brain stale  Cross-check facts vs code graph\n" +
			"  [e] or /brain export Export redacted Obsidian Markdown\n" +
			"  [R] or /refresh      Import latest Trace history"))
	} else {
		mem := a.BrainCtx.Memories[a.BrainCursor]
		fmt.Fprintf(&detail, "Memory %s\n", mem.ID)
		created := "—"
		if mem.CreatedAt > 0 {
			created = time.UnixMilli(mem.CreatedAt).Format("2006-01-02 15:04")
		}
		fmt.Fprintf(&detail, "Scope: %s  ·  Source: %s  ·  Created: %s\n\n",
			NonEmpty(mem.Scope, "project"), NonEmpty(mem.Source, "local"), created)
		detail.WriteString(strings.TrimSpace(mem.Content))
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

func (a *App) renderBrainToolPane(width, height int, title, controls, output string) string {
	th := a.Theme
	panelH := max(5, height-2)
	innerW := max(24, width-6)

	var b strings.Builder
	b.WriteString(th.Title.Render(title) + "\n\n")
	b.WriteString(controls + "\n")
	if strings.TrimSpace(output) != "" {
		b.WriteString(th.Subtle.Render(strings.Repeat("─", min(60, innerW))) + "\n")
		b.WriteString(output)
	}
	out, clamped, _ := RenderWrappedViewport(b.String(), a.RightScroll, innerW, max(3, panelH-1))
	a.RightScroll = clamped
	return th.PanelFocus.Width(width - 2).Height(panelH).Render(out)
}
