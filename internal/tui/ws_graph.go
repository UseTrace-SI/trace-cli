package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var graphSubTabs = []string{"Symbols", "Impact Tree", "Diff Changes", "Audits"}

var graphAudits = []struct {
	Name string
	Desc string
	Args []string
}{
	{Name: "dead-code", Desc: "Find unreferenced / dead symbols across repository", Args: []string{"inspect", "dead-code"}},
	{Name: "boundaries", Desc: "Audit cross-module boundary imports & coupling", Args: []string{"inspect", "boundaries"}},
	{Name: "complexity", Desc: "Identify high-complexity functions and hotspots", Args: []string{"inspect", "complexity"}},
	{Name: "cochange", Desc: "Detect files and symbols that change together", Args: []string{"cochange"}},
	{Name: "refresh", Desc: "Re-index repository symbols and call graph", Args: []string{"refresh"}},
	{Name: "report (html)", Desc: "Build self-contained offline HTML architecture report", Args: []string{"report", "--format", "html"}},
	{Name: "report (md)", Desc: "Build Markdown architecture report", Args: []string{"report", "--format", "md"}},
}

func (a *App) renderGraph(width, height int) string {
	th := a.Theme
	subBar, spans := RenderSubTabs(graphSubTabs, a.SubTab[WsGraph], th)
	a.subTabSpans = spans

	bodyH := max(6, height-1)
	switch a.SubTab[WsGraph] {
	case 1:
		return subBar + "\n" + a.renderGraphImpact(width, bodyH)
	case 2:
		return subBar + "\n" + a.renderGraphDiffChanges(width, bodyH)
	case 3:
		return subBar + "\n" + a.renderGraphAudits(width, bodyH)
	default:
		return subBar + "\n" + a.renderGraphSymbols(width, bodyH)
	}
}

func (a *App) renderGraphSymbols(width, height int) string {
	th := a.Theme
	leftW, rightW := SplitWidths(width, 44, 30)
	panelH := max(5, height-2)
	maxRows := max(3, panelH-2)
	leftInner := max(16, leftW-4)
	rightInner := max(18, rightW-4)

	var left strings.Builder
	if a.FilterActive {
		left.WriteString(th.Title.Render("Search Graph: ") + a.FilterInput.Render(th, "symbol or file…", max(6, leftInner-14), true) + "\n")
	} else {
		hdr := fmt.Sprintf("Code Graph Symbols (%d)", len(a.GraphCtx.Symbols))
		if a.GraphQuery != "" {
			hdr = fmt.Sprintf("Graph (%d · %q)", len(a.GraphCtx.Symbols), a.GraphQuery)
		}
		left.WriteString(th.Title.Render(Truncate(hdr, leftInner)) + "\n")
	}

	if len(a.GraphCtx.Symbols) == 0 {
		left.WriteString("\n" + th.Dim.Render("No symbols loaded.\nPress [f] to search, [R] to index, or open Audits."))
	} else {
		if a.GraphCursor >= len(a.GraphCtx.Symbols) {
			a.GraphCursor = max(0, len(a.GraphCtx.Symbols)-1)
		}
		start, end := ListWindow(a.GraphCursor, len(a.GraphCtx.Symbols), maxRows)
		a.listStart = start
		a.listMaxRows = maxRows
		for i := start; i < end; i++ {
			sym := a.GraphCtx.Symbols[i]
			prefix := "  "
			if i == a.GraphCursor {
				prefix = "› "
			}
			line := fmt.Sprintf("%s%-8s %s", prefix,
				Truncate(sym.Kind, 8),
				Truncate(sym.Name+" · "+sym.File, max(10, leftInner-12)),
			)
			if i == a.GraphCursor {
				left.WriteString(th.Select.Width(leftInner).Render(Truncate(line, leftInner)) + "\n")
			} else {
				left.WriteString(Truncate(line, leftInner) + "\n")
			}
		}
	}

	var detail strings.Builder
	if len(a.GraphCtx.Symbols) == 0 || a.GraphCursor >= len(a.GraphCtx.Symbols) {
		detail.WriteString(th.Title.Render("Graph Actions") + "\n\n")
		detail.WriteString(th.Dim.Render("  [f] or /graph <q>     Search indexed symbols\n" +
			"  [Enter]               Inspect def / neighbors / impact tree\n" +
			"  [e] or /graph report  Build offline HTML architecture report\n" +
			"  [R] or /refresh       Re-analyze repository"))
	} else {
		sym := a.GraphCtx.Symbols[a.GraphCursor]
		fmt.Fprintf(&detail, "%s  (%s)\n", sym.Name, sym.Kind)
		fmt.Fprintf(&detail, "Location: %s:%d\n", sym.File, sym.Line)
		if sym.ID != "" {
			fmt.Fprintf(&detail, "ID:       %s\n", sym.ID)
		}
		if strings.TrimSpace(sym.Signature) != "" {
			fmt.Fprintf(&detail, "\nSignature\n  %s\n", strings.TrimSpace(sym.Signature))
		}
		var rels []string
		for _, r := range a.GraphCtx.Relations {
			if r.From == sym.Name || r.To == sym.Name {
				rels = append(rels, fmt.Sprintf("  %s -[%s/%s]-> %s (%s:%d)", r.From, r.Kind, NonEmpty(r.Resolution, "lexical"), r.To, r.File, r.Line))
			}
		}
		if len(rels) > 0 {
			detail.WriteString("\nRelationships\n" + strings.Join(rels, "\n") + "\n")
		}
		detail.WriteString("\nPress [Enter] to open transitive Impact Tree (callers / callees / depth)")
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

func (a *App) renderGraphImpact(width, height int) string {
	th := a.Theme
	panelH := max(5, height-2)
	innerW := max(24, width-6)

	var b strings.Builder
	sym := NonEmpty(a.ImpactSymbol, "(none selected — press Enter on a symbol or run /impact)")
	fmt.Fprintf(&b, "%s   direction=%s  depth=%d\n", th.Title.Render("Impact Tree: "+sym), a.ImpactDirection, a.ImpactDepth)
	b.WriteString(th.Dim.Render("  [d] cycle direction (callers/callees/both)   [+/-] depth   [i] impact   [n] neighbors   [f] def") + "\n\n")
	if strings.TrimSpace(a.ImpactOutput) == "" {
		b.WriteString(th.Dim.Render("Select a symbol in Symbols and press Enter, or run /impact <symbol>."))
	} else {
		b.WriteString(a.ImpactOutput)
	}
	out, clamped, _ := RenderWrappedViewport(b.String(), a.RightScroll, innerW, max(3, panelH-1))
	a.RightScroll = clamped
	return th.PanelFocus.Width(width - 2).Height(panelH).Render(out)
}

func (a *App) renderGraphDiffChanges(width, height int) string {
	th := a.Theme
	panelH := max(5, height-2)
	innerW := max(24, width-6)

	var b strings.Builder
	b.WriteString(th.Title.Render("Diff Symbol Changes & Blast Radius") + "\n")
	b.WriteString(th.Dim.Render("  [c] run `trace-graph inspect changes`   [R] refresh graph index") + "\n\n")
	if strings.TrimSpace(a.GraphChangesOut) == "" {
		b.WriteString(th.Dim.Render("Press [c] to compute changed symbols and caller blast radius for current changes."))
	} else {
		b.WriteString(a.GraphChangesOut)
	}
	out, clamped, _ := RenderWrappedViewport(b.String(), a.RightScroll, innerW, max(3, panelH-1))
	a.RightScroll = clamped
	return th.PanelFocus.Width(width - 2).Height(panelH).Render(out)
}

func (a *App) renderGraphAudits(width, height int) string {
	th := a.Theme
	leftW, rightW := SplitWidths(width, 36, 26)
	panelH := max(5, height-2)
	leftInner := max(16, leftW-4)
	rightInner := max(18, rightW-4)

	var left strings.Builder
	left.WriteString(th.Title.Render("Graph Audits & Reports") + "\n")
	maxRows := max(3, panelH-2)
	if a.AuditCursor >= len(graphAudits) {
		a.AuditCursor = max(0, len(graphAudits)-1)
	}
	start, end := ListWindow(a.AuditCursor, len(graphAudits), maxRows)
	a.listStart = start
	a.listMaxRows = maxRows
	for i := start; i < end; i++ {
		au := graphAudits[i]
		prefix := "  "
		if i == a.AuditCursor {
			prefix = "› "
			left.WriteString(th.Select.Width(leftInner).Render(Truncate(prefix+au.Name, leftInner)) + "\n")
		} else {
			left.WriteString(Truncate(prefix+au.Name, leftInner) + "\n")
		}
	}

	var rightBuf strings.Builder
	if a.AuditCursor >= 0 && a.AuditCursor < len(graphAudits) {
		au := graphAudits[a.AuditCursor]
		rightBuf.WriteString(th.Title.Render("trace-graph "+strings.Join(au.Args, " ")) + "\n")
		rightBuf.WriteString(th.Dim.Render(au.Desc) + "\n")
		rightBuf.WriteString(th.Dim.Render("Press [Enter] to run audit.") + "\n\n")
	}
	if strings.TrimSpace(a.GraphAuditOut) != "" {
		rightBuf.WriteString(a.GraphAuditOut)
	}
	right, clamped, _ := RenderWrappedViewport(rightBuf.String(), a.RightScroll, rightInner, max(3, panelH-1))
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
