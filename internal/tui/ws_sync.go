package tui

import (
	"fmt"
	"strings"
	"time"
)

func (a *App) renderSync(width, height int) string {
	th := a.Theme
	panelH := max(6, height-2)
	innerW := max(24, width-6)

	var b strings.Builder
	b.WriteString(th.Title.Render("Sync & Auth") + "\n\n")

	if !a.SyncInfo.Configured {
		b.WriteString(th.Subtle.Render("○ ") + "Not connected — running 100% locally.\n\n")
		b.WriteString(th.Dim.Render("Your history, Brain memories, and Graph index stay on this machine.\nPress [A] or run /account to sign in and sync to your Trace dashboard.\n"))
	} else {
		dot := th.Ok.Render("● Connected")
		if a.SyncInfo.Expired {
			dot = th.Err.Render("● Expired — run /login")
		} else if a.SyncInfo.Paused {
			dot = th.Warn.Render("● Paused — run `trace enable`")
		}
		scope := "project"
		if a.SyncInfo.Device {
			scope = "account (all projects)"
		}
		fmt.Fprintf(&b, "  Status       %s\n", dot)
		fmt.Fprintf(&b, "  Endpoint     %s\n", a.SyncInfo.Endpoint)
		fmt.Fprintf(&b, "  Project      %s (%s · %s)\n", NonEmpty(a.SyncInfo.Remote, "-"), NonEmpty(a.SyncInfo.Mode, "personal"), scope)
		fmt.Fprintf(&b, "  Auto-sync    %t\n", a.SyncInfo.AutoSync)
		if a.SyncInfo.PendingErr != "" {
			fmt.Fprintf(&b, "  Pending      not known: %s\n", a.SyncInfo.PendingErr)
		} else {
			fmt.Fprintf(&b, "  Pending      %d rows\n", a.SyncInfo.Pending)
		}
		fmt.Fprintf(&b, "  Expires      %s\n", formatMillis(a.SyncInfo.ExpiresAt))
		fmt.Fprintf(&b, "  Last sync    %s\n", formatMillis(a.SyncInfo.Health.LastSuccess))
		if a.SyncInfo.Health.LastError != "" {
			fmt.Fprintf(&b, "  Last error   %s\n", th.Err.Render(a.SyncInfo.Health.LastError))
		}
	}

	b.WriteString("\n" + th.Title.Render("Git Notes & Local Daemon") + "\n\n")
	daemonStatus := th.Subtle.Render("○ idle")
	if a.SyncInfo.DaemonUp {
		daemonStatus = th.Ok.Render("● running")
	}
	notesStatus := "off"
	if a.SyncInfo.NotesOn {
		notesStatus = "on (refs/notes/trace)"
	}
	fmt.Fprintf(&b, "  Daemon       %s   [S] start / stop daemon\n", daemonStatus)
	fmt.Fprintf(&b, "  Git Notes    %s   [w] write · [N] push · [V] verify\n", notesStatus)

	b.WriteString("\n" + th.Title.Render("Quick Actions") + "\n\n")
	b.WriteString("  " + th.Key.Render("[P]") + " /push          Refresh context and upload local history now\n")
	b.WriteString("  " + th.Key.Render("[p]") + " /sync-preview  Audit exact files & redaction before uploading\n")
	b.WriteString("  " + th.Key.Render("[u]") + " /pull          Recover synced history into a fresh checkout (form)\n")
	b.WriteString("  " + th.Key.Render("[a]") + " /auto-sync     Toggle background uploads for this project\n")
	b.WriteString("  " + th.Key.Render("[v]") + " /whoami        Verify live token & device with server\n")
	b.WriteString("  " + th.Key.Render("[A]") + " /account       Sign in, connect this project, manage the connection\n")
	b.WriteString("  " + th.Key.Render("[X]") + " /logout        Sign out and revoke this computer's access\n")
	b.WriteString("  " + th.Key.Render("[W]") + " /dashboard     Launch local read-only web dashboard\n")

	out, clamped, _ := RenderWrappedViewport(b.String(), a.RightScroll, innerW, max(3, panelH-1))
	a.RightScroll = clamped
	return th.PanelFocus.Width(width - 2).Height(panelH).Render(out)
}

func formatMillis(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}
