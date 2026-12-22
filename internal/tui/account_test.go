package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func press(t *testing.T, app *App, keys ...string) tea.Cmd {
	t.Helper()
	var cmd tea.Cmd
	for _, key := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
		switch key {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		}
		_, cmd = app.Update(msg)
	}
	return cmd
}

func accountApp(svc *fakeService) *App {
	return New(svc, Options{StartWorkspace: WsHub, Width: 110, Height: 32})
}

func pendingFlow(wait func(context.Context) error) func(bool) (LoginFlow, error) {
	return func(project bool) (LoginFlow, error) {
		return LoginFlow{Code: "ABCD-2345", URL: "https://trace.example/connect", ExpiresAt: time.Now().Add(9 * time.Minute).UnixMilli(), Project: project, Opened: true, Wait: wait}, nil
	}
}

func TestSignInStaysInsideTheTUI(t *testing.T) {
	t.Parallel()
	svc := newFakeService()
	svc.login = pendingFlow(func(context.Context) error { return nil })
	app := accountApp(svc)

	_, start := app.ExecuteSlashCommand("/login")
	_, wait := app.Update(start())
	view := app.View()
	for _, want := range []string{"ABCD-2345", "https://trace.example/connect", "Waiting for you to approve", "may contain credentials"} {
		if !strings.Contains(view, want) {
			t.Fatalf("waiting screen misses %q:\n%s", want, view)
		}
	}
	press(t, app, "c")
	if svc.copied != "ABCD-2345" {
		t.Fatalf("c copied %q", svc.copied)
	}
	press(t, app, "enter")
	if len(svc.opened) != 1 || svc.opened[0] != "https://trace.example/connect" {
		t.Fatalf("enter opened %v", svc.opened)
	}
	if _, reload := app.Update(wait()); reload == nil {
		t.Fatal("a finished sign-in must reload the account state")
	}
	if view := app.View(); !strings.Contains(view, "This computer is connected.") || !strings.Contains(view, "Sign out") {
		t.Fatalf("after sign-in:\n%s", view)
	}
	if len(svc.execCalls) != 0 {
		t.Fatalf("sign-in left the TUI: %v", svc.execCalls)
	}
}

func TestSignInCanBeCancelledAndRetried(t *testing.T) {
	t.Parallel()
	svc := newFakeService()
	svc.login = pendingFlow(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	app := accountApp(svc)

	_, start := app.ExecuteSlashCommand("/connect")
	_, wait := app.Update(start())
	if !strings.Contains(app.View(), "connects only this project") {
		t.Fatalf("project scope is not shown:\n%s", app.View())
	}
	press(t, app, "esc")
	app.Update(wait()) // returns at once because Esc cancelled it
	if view := app.View(); !strings.Contains(view, "Sign-in cancelled.") || strings.Contains(view, "did not finish") {
		t.Fatalf("after cancelling:\n%s", view)
	}

	svc.login = func(bool) (LoginFlow, error) { return LoginFlow{}, errors.New("contacting Trace: no route to host") }
	app.Update(press(t, app, "enter")())
	if view := app.View(); !strings.Contains(view, "no route to host") || !strings.Contains(view, "› Sign in") {
		t.Fatalf("a failed start must be explained and offer another try:\n%s", view)
	}
}

func TestLeavingTheScreenCancelsSignIn(t *testing.T) {
	t.Parallel()
	svc := newFakeService()
	svc.login = pendingFlow(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	app := accountApp(svc)
	_, start := app.ExecuteSlashCommand("/login")
	_, wait := app.Update(start())
	app.SwitchWorkspace(WsTimeline)
	done := make(chan tea.Msg, 1)
	go func() { done <- wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sign-in kept polling after the screen was closed")
	}
}

func TestSignOutAsksFirst(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		device bool
		want   string
	}{{true, "logout"}, {false, "logout --project"}} {
		svc := newFakeService()
		app := accountApp(svc)
		app.SyncInfo = SyncInfo{Configured: true, Device: tc.device, Mode: "personal", Endpoint: "https://trace.example", AutoSync: true}
		app.ExecuteSlashCommand("/logout")
		if !strings.Contains(app.View(), "Sign out of https://trace.example?") {
			t.Fatalf("no question before signing out:\n%s", app.View())
		}
		press(t, app, "n")
		if _, ran := svc.runner.lastCall(); ran {
			t.Fatal("signed out without confirmation")
		}
		app.ExecuteSlashCommand("/logout")
		press(t, app, "y")()
		if call, _ := svc.runner.lastCall(); strings.Join(call.Args, " ") != tc.want {
			t.Fatalf("sign out ran %v, want %q", call.Args, tc.want)
		}
	}
}

func TestAccountActionsFollowTheState(t *testing.T) {
	t.Parallel()
	on := SyncInfo{Configured: true, Device: true, Mode: "personal", Endpoint: "https://trace.example", AutoSync: true}
	paused, expired, project := on, on, on
	paused.Paused, paused.AutoSync = true, false
	expired.Expired = true
	project.Device, project.Expired = false, true
	for _, tc := range []struct {
		name   string
		info   SyncInfo
		uninit bool
		want   string
	}{
		{"signed out", SyncInfo{}, false, "sign-in connect-project preview"},
		{"signed out, no repository", SyncInfo{}, true, "sign-in"},
		{"signed in", on, false, "dashboard push auto-off preview check sign-out"},
		{"paused", paused, false, "enable dashboard push preview check sign-out"},
		{"expired", expired, false, "sign-in auto-off preview check sign-out"},
		{"project expired", project, false, "connect-project auto-off preview check sign-out"},
	} {
		app := accountApp(newFakeService())
		app.SyncInfo, app.Uninitialized = tc.info, tc.uninit
		var got []string
		for _, action := range app.accountActions() {
			got = append(got, action.ID)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: %v, want %q", tc.name, got, tc.want)
		}
	}
}

// Every screen must fill the terminal exactly: a longer one pushes its top off
// screen and a wider one wraps.
func TestScreensFitTheTerminal(t *testing.T) {
	t.Parallel()
	svc := newFakeService()
	svc.login = pendingFlow(func(context.Context) error { return nil })
	for _, size := range [][2]int{{60, 16}, {80, 24}, {120, 36}, {200, 60}} {
		w, h := size[0], size[1]
		app := New(svc, Options{StartWorkspace: WsHub, Width: w, Height: h})
		app.Root = "/tmp/a-repository-with-a-rather-long-name-indeed"
		app.Branch = "feature/an-even-longer-branch-name"
		for i := range 20 {
			app.Steps = append(app.Steps, Step{Seq: int64(20 - i), Agent: "claude-code", Prompt: strings.Repeat("long prompt ", 20), CreatedAt: 1})
		}
		check := func(name string) {
			t.Helper()
			lines := strings.Split(app.View(), "\n")
			if len(lines) != h {
				t.Errorf("%dx%d %s: %d lines", w, h, name, len(lines))
			}
			for i, line := range lines {
				if got := lipgloss.Width(line); got > w {
					t.Errorf("%dx%d %s: line %d is %d wide", w, h, name, i, got)
				}
			}
		}
		check("home")
		app.Omnibar.Input.Set("/")
		check("commands")
		app.Omnibar.Input.Clear()
		app.SidebarOpen = true
		check("sidebar")
		app.SidebarOpen = false
		app.appendStream(StreamEntry{Title: "/log", Body: strings.Repeat("output line\n", 100), Meta: "ok"})
		check("transcript")
		app.openAccount()
		check("account")
		_, start := app.startLogin(false)
		app.Update(start())
		check("sign-in")
		app.closeOverlay()
		app.openOverlay(OverlayHelp)
		check("help")
		for ws := WsTimeline; ws < workspaceCount; ws++ {
			app.SwitchWorkspace(ws)
			check(fmt.Sprintf("screen %d", ws+1))
		}
	}
}
