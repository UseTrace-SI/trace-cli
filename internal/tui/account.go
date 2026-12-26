package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// LoginFlow is a browser sign-in waiting for approval.
type LoginFlow struct {
	Code      string // one-time code to enter or compare in the browser
	URL       string
	ExpiresAt int64
	Project   bool // connects this repository only, not the whole computer
	Opened    bool // a browser was started
	// Wait blocks until the sign-in is approved and saved.
	Wait func(context.Context) error
}

// LoginStartedMsg delivers the code to show while the user approves sign-in.
type LoginStartedMsg struct {
	ReqID uint64
	Flow  LoginFlow
	Err   error
}

// LoginDoneMsg reports that a sign-in was approved and saved, or why not.
type LoginDoneMsg struct {
	ReqID   uint64
	Project bool
	Err     error
}

type accountPhase int

const (
	accountMenu accountPhase = iota
	accountStarting
	accountWaiting
	accountSignOut
)

// accountPanel is the state of OverlayAccount, the one place to sign in, sign
// out and manage the connection to the Trace platform.
type accountPanel struct {
	Phase  accountPhase
	Cursor int
	Flow   LoginFlow
	Notice string
	IsErr  bool
	reqID  uint64
	cancel context.CancelFunc
}

type accountAction struct {
	ID, Label, Desc string
}

// accountActions lists what can be done now, the most useful action first.
func (a *App) accountActions() []accountAction {
	s := a.SyncInfo
	signIn := accountAction{"sign-in", "Sign in", "Connect this computer and all its traced projects"}
	project := accountAction{"connect-project", "Connect this project only", "Nothing else on this computer is connected"}
	preview := accountAction{"preview", "Preview the upload", "See files and possible secrets before anything is sent"}
	if !s.Configured {
		if a.Uninitialized {
			return []accountAction{signIn}
		}
		return []accountAction{signIn, project, preview}
	}
	var out []accountAction
	if s.Expired {
		signIn.Label, signIn.Desc = "Sign in again", "The saved sign-in has expired"
		if s.Mode == "personal" && !s.Device && !a.Uninitialized {
			signIn = accountAction{"connect-project", "Connect this project again", "The saved connection has expired"}
		}
		out = append(out, signIn)
	}
	if s.Paused {
		out = append(out, accountAction{"enable", "Turn on recording", "Records agent turns; connected projects upload automatically"})
	}
	if !s.Expired {
		out = append(out, accountAction{"dashboard", "Open dashboard", strings.TrimRight(s.Endpoint, "/") + "/workspace"})
	}
	if !a.Uninitialized {
		if !s.Expired {
			desc := "No history rows waiting"
			if s.PendingErr != "" {
				desc = "Pending count unknown"
			} else if s.Pending > 0 {
				desc = countOf(s.Pending, "row") + " waiting"
			}
			out = append(out, accountAction{"push", "Sync now", desc})
		}
		if !s.Paused {
			if s.AutoSync {
				out = append(out, accountAction{"auto-off", "Turn off automatic upload", "Applies to this project"})
			} else {
				out = append(out, accountAction{"auto-on", "Turn on automatic upload", "Applies to this project"})
			}
		}
		out = append(out, preview)
	}
	out = append(out, accountAction{"check", "Check the connection", "Ask the server whether this sign-in is still valid"})
	return append(out, accountAction{"sign-out", "Sign out", "Revoke this computer's access"})
}

func (a *App) openAccount() (tea.Model, tea.Cmd) {
	a.Account = accountPanel{reqID: a.Account.reqID}
	a.openOverlay(OverlayAccount)
	return a, nil
}

// confirmSignOut opens the account panel at its sign-out question.
func (a *App) confirmSignOut() (tea.Model, tea.Cmd) {
	a.openAccount()
	if a.SyncInfo.Configured {
		a.Account.Phase = accountSignOut
	}
	return a, nil
}

// startLogin asks the platform for a one-time code without leaving the TUI.
func (a *App) startLogin(project bool) (tea.Model, tea.Cmd) {
	a.cancelLogin()
	if a.Svc == nil {
		return a, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := a.nextReq()
	a.Account = accountPanel{Phase: accountStarting, reqID: req, cancel: cancel}
	a.openOverlay(OverlayAccount)
	svc := a.Svc
	return a, func() tea.Msg {
		flow, err := svc.StartLogin(ctx, project)
		return LoginStartedMsg{ReqID: req, Flow: flow, Err: err}
	}
}

func (a *App) cancelLogin() {
	if a.Account.cancel != nil {
		a.Account.cancel()
		a.Account.cancel = nil
	}
}

func (a *App) handleLoginStarted(msg LoginStartedMsg) (tea.Model, tea.Cmd) {
	if msg.ReqID != a.Account.reqID || a.Account.Phase != accountStarting {
		return a, nil
	}
	if msg.Err != nil {
		a.cancelLogin()
		a.Account.Phase = accountMenu
		a.Account.Notice, a.Account.IsErr = "Could not start sign-in: "+msg.Err.Error(), true
		return a, nil
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.UnixMilli(msg.Flow.ExpiresAt))
	a.cancelLogin()
	a.Account.cancel = cancel
	a.Account.Phase = accountWaiting
	a.Account.Flow = msg.Flow
	return a, func() tea.Msg {
		return LoginDoneMsg{ReqID: msg.ReqID, Project: msg.Flow.Project, Err: msg.Flow.Wait(ctx)}
	}
}

func (a *App) handleLoginDone(msg LoginDoneMsg) (tea.Model, tea.Cmd) {
	current := msg.ReqID == a.Account.reqID && a.Account.Phase == accountWaiting
	if msg.Err != nil {
		if current {
			a.cancelLogin()
			a.Account.Phase = accountMenu
			a.Account.Notice, a.Account.IsErr = "Sign-in did not finish: "+msg.Err.Error(), true
		}
		return a, nil
	}
	// An approval that arrives while the user cancels is still saved, so the
	// screen has to show it.
	if current {
		a.cancelLogin()
		a.Account = accountPanel{reqID: msg.ReqID}
	}
	a.Account.Notice, a.Account.IsErr = "This computer is connected.", false
	if msg.Project {
		a.Account.Notice = "This project is connected."
	}
	a.Toast, a.ToastErr = "signed in", false
	a.SyncInfo.Configured, a.SyncInfo.Expired = true, false
	return a, a.reloadAllActive()
}

func (a *App) handleAccountKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := &a.Account
	key := msg.String()
	switch p.Phase {
	case accountStarting, accountWaiting:
		switch key {
		case "esc":
			a.cancelLogin()
			*p = accountPanel{Notice: "Sign-in cancelled.", reqID: a.nextReq()}
		case "o", "enter":
			if p.Phase == accountWaiting && a.Svc != nil {
				p.Flow.Opened = a.Svc.OpenURL(p.Flow.URL)
			}
		case "c":
			if p.Phase == accountWaiting {
				a.copyAccountText(p.Flow.Code, "code copied")
			}
		case "u":
			if p.Phase == accountWaiting {
				a.copyAccountText(p.Flow.URL, "link copied")
			}
		}
		return a, nil

	case accountSignOut:
		switch key {
		case "y", "Y", "enter":
			args := []string{"logout"}
			if !a.SyncInfo.Device {
				args = append(args, "--project")
			}
			a.closeOverlay()
			return a.startBinaryCmd("Signing out...", "", args, true, a.Workspace == WsHub, -1)
		case "n", "N", "esc":
			p.Phase = accountMenu
		}
		return a, nil
	}

	actions := a.accountActions()
	switch key {
	case "esc", "q":
		a.closeOverlay()
	case "up", "k":
		p.Cursor = max(0, min(p.Cursor, len(actions)-1)-1)
	case "down", "j":
		p.Cursor = min(len(actions)-1, p.Cursor+1)
	case "enter":
		return a.runAccountAction(actions[min(p.Cursor, len(actions)-1)].ID)
	}
	return a, nil
}

func (a *App) copyAccountText(text, done string) {
	if a.Svc == nil || text == "" {
		return
	}
	if err := a.Svc.CopyToClipboard(text); err != nil {
		a.Account.Notice, a.Account.IsErr = "Could not copy: "+err.Error(), true
		return
	}
	a.Account.Notice, a.Account.IsErr = done, false
}

func (a *App) runAccountAction(id string) (tea.Model, tea.Cmd) {
	run := func(label string, reload bool, args ...string) (tea.Model, tea.Cmd) {
		a.closeOverlay()
		return a.startBinaryCmd(label, "", args, reload, a.Workspace == WsHub, -1)
	}
	switch id {
	case "sign-in":
		return a.startLogin(false)
	case "connect-project":
		return a.startLogin(true)
	case "dashboard":
		target := strings.TrimRight(a.SyncInfo.Endpoint, "/") + "/workspace"
		if a.Svc != nil && a.Svc.OpenURL(target) {
			a.Account.Notice, a.Account.IsErr = "Opened "+target, false
		} else {
			a.Account.Notice, a.Account.IsErr = "Open "+target+" in a browser.", false
		}
		return a, nil
	case "enable":
		return run("Turning on recording...", true, "enable")
	case "push":
		return run("Syncing...", true, "sync", "push")
	case "auto-on":
		return run("Turning on automatic upload...", true, "sync", "enable-auto")
	case "auto-off":
		return run("Turning off automatic upload...", true, "sync", "disable-auto")
	case "preview":
		// connect --preview also works before the first sign-in.
		return run("Previewing the upload...", false, "connect", "--preview")
	case "check":
		return run("Checking the connection...", false, "whoami")
	case "sign-out":
		a.Account.Phase = accountSignOut
	}
	return a, nil
}

const uploadNotice = "Once recording is on, existing history and new turns upload. Source files are sent as they are and may contain credentials; the server stores them encrypted."

func (a *App) renderAccount(width int) string {
	th, p := a.Theme, a.Account
	para := func(text string) string {
		return th.Dim.Render(strings.Join(WrapText(text, width), "\n"))
	}
	var b strings.Builder
	b.WriteString(th.Title.Render("Account") + "\n\n")

	switch p.Phase {
	case accountStarting:
		b.WriteString(th.Accent.Render(SpinnerFrames[a.SpinFrame%len(SpinnerFrames)]) + " Contacting Trace…\n")

	case accountWaiting:
		b.WriteString("Your code   " + th.Accent.Render(NonEmpty(p.Flow.Code, "(shown in the browser)")) + "\n")
		b.WriteString("Open        " + th.Key.Render(Truncate(p.Flow.URL, max(10, width-12))) + "\n\n")
		left := max(0, time.Until(time.UnixMilli(p.Flow.ExpiresAt)))
		waiting := fmt.Sprintf("Waiting for you to approve… %d:%02d left", int(left.Minutes()), int(left.Seconds())%60)
		b.WriteString(th.Accent.Render(SpinnerFrames[a.SpinFrame%len(SpinnerFrames)]) + " " + waiting + "\n\n")
		scope := "Approving connects every traced project on this computer. "
		if p.Flow.Project {
			scope = "Approving connects only this project. "
		}
		b.WriteString(para(scope+uploadNotice) + "\n")
		if !p.Flow.Opened {
			b.WriteString("\n" + th.Warn.Render("No browser opened. Visit the link on any device.") + "\n")
		}

	case accountSignOut:
		b.WriteString("Sign out of " + a.SyncInfo.Endpoint + "?\n\n")
		b.WriteString(para("The server revokes this computer's access and the saved credential is deleted. Local history stays; uploads stop.") + "\n\n")
		b.WriteString(th.Key.Render("y") + " sign out   " + th.Key.Render("n") + " keep signed in\n")

	default:
		b.WriteString(a.renderAccountStatus(width) + "\n")
		actions := a.accountActions()
		cursor := min(p.Cursor, len(actions)-1)
		for i, action := range actions {
			label := PadRight(action.Label, 27)
			desc := Truncate(action.Desc, max(8, width-30))
			if i == cursor {
				b.WriteString(th.Accent.Render("› "+label) + " " + desc + "\n")
			} else {
				b.WriteString("  " + label + " " + th.Dim.Render(desc) + "\n")
			}
		}
		if !a.SyncInfo.Configured {
			b.WriteString("\n" + para("Optional: Trace works fully offline. "+uploadNotice) + "\n")
		}
	}

	if p.Notice != "" {
		style := th.Ok
		if p.IsErr {
			style = th.Err
		}
		b.WriteString("\n" + style.Render(strings.Join(WrapText(p.Notice, width), "\n")) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (a *App) renderAccountStatus(width int) string {
	th, s := a.Theme, a.SyncInfo
	if !s.Configured {
		return th.Subtle.Render("○") + " Not signed in. History stays on this computer.\n"
	}
	var b strings.Builder
	field := func(name, value string) {
		b.WriteString("  " + th.Dim.Render(PadRight(name, 10)) + Truncate(value, max(10, width-12)) + "\n")
	}
	switch {
	case s.Expired:
		b.WriteString(th.Err.Render("●") + " Sign-in expired\n")
	case s.Paused:
		b.WriteString(th.Warn.Render("●") + " Signed in, recording is paused\n")
	default:
		b.WriteString(th.Ok.Render("●") + " Signed in\n")
	}
	field("Platform", s.Endpoint)
	if s.Device {
		field("Scope", "all traced projects on this computer")
	} else {
		field("Scope", "this project only")
	}
	if s.Remote != "" && !a.Uninitialized {
		field("Project", s.Remote)
	}
	if s.ExpiresAt > 0 {
		field("Expires", formatMillis(s.ExpiresAt))
	}
	if s.Health.LastSuccess > 0 {
		field("Last sync", formatMillis(s.Health.LastSuccess))
	}
	if s.Health.LastError != "" {
		field("Problem", s.Health.LastError)
	}
	return b.String()
}
