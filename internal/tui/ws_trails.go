package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var trailsSubTabs = []string{"Trails", "Findings", "Evals & Stack"}

func (a *App) renderTrails(width, height int) string {
	th := a.Theme
	subBar, spans := RenderSubTabs(trailsSubTabs, a.SubTab[WsTrails], th)
	a.subTabSpans = spans

	bodyH := max(6, height-1)
	var content string
	switch a.SubTab[WsTrails] {
	case 1:
		content = a.renderTrailsFindings(width, bodyH)
	case 2:
		content = a.renderTrailsEvals(width, bodyH)
	default:
		content = a.renderTrailsList(width, bodyH)
	}
	return subBar + "\n" + content
}

func (a *App) renderTrailsList(width, height int) string {
	th := a.Theme
	leftW, rightW := SplitWidths(width, 42, 28)
	panelH := max(5, height-2)
	maxRows := max(3, panelH-2)
	leftInner := max(16, leftW-4)
	rightInner := max(18, rightW-4)

	var left strings.Builder
	left.WriteString(th.Title.Render(fmt.Sprintf("Trails (%d)", len(a.Trails))) + "\n")
	if len(a.Trails) == 0 {
		left.WriteString("\n" + th.Dim.Render("No trails created yet.\nPress [n] to create a trail or [R] to run a guided multi-agent review."))
	} else {
		if a.TrailCursor >= len(a.Trails) {
			a.TrailCursor = max(0, len(a.Trails)-1)
		}
		start, end := ListWindow(a.TrailCursor, len(a.Trails), maxRows)
		a.listStart = start
		a.listMaxRows = maxRows
		for i := start; i < end; i++ {
			tr := a.Trails[i]
			marker := "  "
			if i == a.TrailCursor {
				marker = "› "
			}
			badge := fmt.Sprintf("[%s]", tr.Status)
			warn := ""
			if tr.OpenFindings > 0 {
				warn = fmt.Sprintf(" ⚠%d", tr.OpenFindings)
			}
			line := fmt.Sprintf("%s%-8s %s%s", marker, badge, Truncate(tr.Title, max(8, leftInner-16)), warn)
			if i == a.TrailCursor {
				left.WriteString(th.Select.Width(leftInner).Render(Truncate(line, leftInner)) + "\n")
			} else {
				left.WriteString(Truncate(line, leftInner) + "\n")
			}
		}
	}

	var detail strings.Builder
	if len(a.Trails) == 0 || a.TrailCursor >= len(a.Trails) {
		detail.WriteString(th.Title.Render("Trails & Guided Review") + "\n\n")
		detail.WriteString("  " + th.Key.Render("[n]") + " /trail create   Create a named trail from recorded history\n")
		detail.WriteString("  " + th.Key.Render("[R]") + " /review         Guided multi-agent review (Scope, Agents, Judge, Provenance/Impact)\n")
		detail.WriteString("  " + th.Key.Render("[p]") + " policy check    Check commits against .trace-policy rules\n")
		detail.WriteString("  " + th.Key.Render("[c]") + " comments list   List anchored line review comments\n")
	} else {
		tr := a.Trails[a.TrailCursor]
		fmt.Fprintf(&detail, "Trail %s  (%s · %s)\n", tr.ID, tr.Kind, tr.Status)
		fmt.Fprintf(&detail, "Title:    %s\n", tr.Title)
		if tr.Goal != "" {
			fmt.Fprintf(&detail, "Goal:     %s\n", tr.Goal)
		}
		fmt.Fprintf(&detail, "Steps:    #%d .. #%d\n", tr.BaseStep, tr.HeadStep)
		fmt.Fprintf(&detail, "Findings: %d open\n", tr.OpenFindings)
		detail.WriteString("\nQuick Actions\n")
		detail.WriteString("  [n] Create new trail        [R] Guided multi-agent review\n")
		detail.WriteString("  [g] Check trail gate        [s] Inspect trail stack\n")
		detail.WriteString("  [p] Run policy check        [c] List anchored comments\n")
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

func (a *App) renderTrailsFindings(width, height int) string {
	th := a.Theme
	leftW, rightW := SplitWidths(width, 46, 30)
	panelH := max(5, height-2)
	maxRows := max(3, panelH-2)
	leftInner := max(16, leftW-4)
	rightInner := max(18, rightW-4)

	var left strings.Builder
	left.WriteString(th.Title.Render(fmt.Sprintf("Review Findings (%d)", len(a.Findings))) + "\n")
	if len(a.Findings) == 0 {
		left.WriteString("\n" + th.Dim.Render("No findings recorded.\nRun [R] /review or /trail review to attach findings."))
	} else {
		if a.FindingCursor >= len(a.Findings) {
			a.FindingCursor = max(0, len(a.Findings)-1)
		}
		start, end := ListWindow(a.FindingCursor, len(a.Findings), maxRows)
		a.listStart = start
		a.listMaxRows = maxRows
		for i := start; i < end; i++ {
			f := a.Findings[i]
			marker := "  "
			if i == a.FindingCursor {
				marker = "› "
			}
			sev := strings.ToUpper(Truncate(NonEmpty(f.Severity, "med"), 4))
			st := Truncate(f.Status, 8)
			line := fmt.Sprintf("%s%-4s [%-8s] %s", marker, sev, st, Truncate(f.Summary, max(8, leftInner-20)))
			if i == a.FindingCursor {
				left.WriteString(th.Select.Width(leftInner).Render(Truncate(line, leftInner)) + "\n")
			} else {
				left.WriteString(Truncate(line, leftInner) + "\n")
			}
		}
	}

	var detail strings.Builder
	if len(a.Findings) == 0 || a.FindingCursor >= len(a.Findings) {
		detail.WriteString(th.Dim.Render("Select a finding to triage.\nKeys: [r] resolve · [d] dismiss"))
	} else {
		f := a.Findings[a.FindingCursor]
		fmt.Fprintf(&detail, "Finding %s  (Trail %s)\n", f.FindingID, f.TrailID)
		fmt.Fprintf(&detail, "Severity: %s   Status: %s\n", strings.ToUpper(f.Severity), f.Status)
		if f.File != "" {
			loc := f.File
			if f.Line > 0 {
				loc = fmt.Sprintf("%s:%d", f.File, f.Line)
			}
			fmt.Fprintf(&detail, "Location: %s\n", loc)
		}
		if f.Agent != "" || f.Rule != "" {
			fmt.Fprintf(&detail, "Source:   agent=%s  rule=%s\n", NonEmpty(f.Agent, "-"), NonEmpty(f.Rule, "default"))
		}
		fmt.Fprintf(&detail, "\nSummary\n%s\n\n", f.Summary)
		detail.WriteString("Triage Actions\n")
		detail.WriteString("  [r] Mark resolved   [d] Dismiss finding\n")
		detail.WriteString("  (To mark addressed, run `trace trail finding address` after a follow-up review.)\n")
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

func (a *App) renderTrailsEvals(width, height int) string {
	th := a.Theme
	panelH := max(5, height-2)
	innerW := max(24, width-6)

	var b strings.Builder
	b.WriteString(th.Title.Render(fmt.Sprintf("Trail Evals, Gate & Stack (%d runs)", len(a.Evals))) + "\n\n")
	if len(a.Evals) == 0 {
		b.WriteString(th.Dim.Render("No trail eval runs recorded yet.\nRun `trace trail eval <trail> --name tests -- go test ./...` to attach gate evidence.\n"))
	} else {
		for _, ev := range a.Evals {
			icon := th.Ok.Render("✓")
			if ev.Status != "pass" && ev.ExitCode != 0 {
				icon = th.Err.Render("✗")
			}
			req := "optional"
			if ev.Required {
				req = "required"
			}
			fmt.Fprintf(&b, "  %s %-16s trail=%-10s %-8s %dms  %s\n",
				icon, Truncate(ev.Name, 16), Truncate(ev.TrailID, 10), req, ev.DurationMs, Truncate(ev.Command, max(12, innerW-54)))
		}
	}
	b.WriteString("\n" + th.Title.Render("Quick Actions") + "\n\n")
	b.WriteString("  " + th.Key.Render("[g]") + " trail gate     Verify open findings and required evals on active trail\n")
	b.WriteString("  " + th.Key.Render("[s]") + " trail stack    Show stacked PR commits for active trail\n")
	b.WriteString("  " + th.Key.Render("[p]") + " policy check   Evaluate .trace-policy commit & AI-impact rules\n")
	b.WriteString("  " + th.Key.Render("[c]") + " comments list  Show anchored review comments\n")

	out, clamped, _ := RenderWrappedViewport(b.String(), a.RightScroll, innerW, max(3, panelH-1))
	a.RightScroll = clamped
	return th.PanelFocus.Width(width - 2).Height(panelH).Render(out)
}
