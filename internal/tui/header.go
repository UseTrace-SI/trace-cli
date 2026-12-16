package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// workspaceTabMeta defines full and compact labels for all 7 workspaces.
var workspaceTabMeta = [workspaceCount]struct {
	Full    string
	Compact string
}{
	{Full: "1 Hub", Compact: "1 Hub"},
	{Full: "2 Timeline", Compact: "2 Time"},
	{Full: "3 Trails", Compact: "3 Trail"},
	{Full: "4 Brain", Compact: "4 Brain"},
	{Full: "5 Graph", Compact: "5 Graph"},
	{Full: "6 Sync", Compact: "6 Sync"},
	{Full: "7 System", Compact: "7 Sys"},
}

// HeaderState holds the exact data rendered in the persistent 2-line top bar.
type HeaderState struct {
	Root          string
	Branch        string
	Workspace     Workspace
	Uninitialized bool
	SyncInfo      SyncInfo
	ActiveAgents  []ActiveAgent
	Companions    struct{ Brain, Graph string }
	OpenFindings  int
	Busy          bool
	BusyLabel     string
	SpinFrame     int
	Toast         string
	ToastIsErr    bool
	Width         int
}

// RenderHeader renders the persistent 2-line top bar and returns the exact
// display-column [start, end) hit-test spans for all 7 workspace tabs measured
// directly with lipgloss.Width — eliminating any drift or Agent-Stream hijack!
func RenderHeader(st HeaderState, th Theme) (rendered string, spans [workspaceCount][2]int) {
	w := st.Width
	if w <= 0 {
		w = 104
	}
	compact := w < 106

	brand := th.Brand.Render("TRACE")
	repoName := NonEmpty(filepath.Base(st.Root), "workspace")
	if compact {
		repoName = Truncate(repoName, 12)
	} else {
		repoName = Truncate(repoName, 20)
	}
	repoPart := th.Repo.Render(repoName)

	var line1 strings.Builder
	line1.WriteString(brand)
	line1.WriteString(" ")
	line1.WriteString(repoPart)

	if st.Branch != "" && w >= 116 {
		line1.WriteString(" ")
		line1.WriteString(th.Branch.Render("(" + Truncate(st.Branch, 16) + ")"))
	}
	line1.WriteString("  ")

	x := lipgloss.Width(line1.String())
	for i := Workspace(0); i < workspaceCount; i++ {
		lbl := workspaceTabMeta[i].Full
		if compact {
			lbl = workspaceTabMeta[i].Compact
		}
		var tabStr string
		if i == st.Workspace {
			tabStr = th.TabActive.Render(lbl)
		} else {
			tabStr = th.TabIdle.Render(lbl)
		}
		tw := lipgloss.Width(tabStr)
		spans[i] = [2]int{x, x + tw}
		line1.WriteString(tabStr)
		x += tw
		if i < workspaceCount-1 && !compact {
			line1.WriteString(" ")
			x++
		}
	}

	// Line 2: Live Telemetry Strip.
	var parts []string
	switch {
	case st.Uninitialized:
		parts = append(parts, th.Warn.Render("○")+" "+th.Dim.Render("uninitialized (/init)"))
	case st.SyncInfo.DaemonUp:
		parts = append(parts, th.Ok.Render("●")+" "+th.Dim.Render("daemon"))
	default:
		parts = append(parts, th.Subtle.Render("○")+" "+th.Dim.Render("daemon idle"))
	}

	if st.SyncInfo.Configured {
		switch {
		case st.SyncInfo.Expired:
			parts = append(parts, th.Err.Render("●")+" "+th.Dim.Render("login expired"))
		case st.SyncInfo.Paused:
			parts = append(parts, th.Warn.Render("●")+" "+th.Dim.Render("sync paused"))
		default:
			parts = append(parts, th.Ok.Render("●")+" "+th.Dim.Render("synced"))
		}
		if st.SyncInfo.Pending > 0 {
			parts = append(parts, th.Warn.Render(fmt.Sprintf("↑ %d pending", st.SyncInfo.Pending)))
		}
	} else {
		parts = append(parts, th.Subtle.Render("○")+" "+th.Dim.Render("local"))
	}

	if len(st.ActiveAgents) > 0 {
		names := make([]string, 0, min(len(st.ActiveAgents), 3))
		for i, ag := range st.ActiveAgents {
			if i >= 3 {
				break
			}
			names = append(names, NonEmpty(ag.Agent, "agent"))
		}
		parts = append(parts, th.Ok.Render(fmt.Sprintf("● %d live (%s)", len(st.ActiveAgents), strings.Join(names, ", "))))
	}

	brainSt := NonEmpty(st.Companions.Brain, "idle")
	graphSt := NonEmpty(st.Companions.Graph, "idle")
	parts = append(parts, th.Dim.Render(fmt.Sprintf("brain:%s · graph:%s", brainSt, graphSt)))

	if st.OpenFindings > 0 {
		parts = append(parts, th.Warn.Render(fmt.Sprintf("⚠ %d findings", st.OpenFindings)))
	}

	if st.Busy {
		sp := SpinnerFrames[st.SpinFrame%len(SpinnerFrames)]
		parts = append(parts, th.Accent.Render(sp+" "+Truncate(st.BusyLabel, 28)))
	} else if st.Toast != "" {
		if st.ToastIsErr {
			parts = append(parts, th.Err.Render("! "+Truncate(st.Toast, 36)))
		} else {
			parts = append(parts, th.Ok.Render("✓ "+Truncate(st.Toast, 36)))
		}
	}

	sep := th.Subtle.Render(" · ")
	line2 := TruncateANSI(" "+strings.Join(parts, sep), w)
	return TruncateANSI(line1.String(), w) + "\n" + line2, spans
}
