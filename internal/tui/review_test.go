package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func pressKeys(a *App, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, key := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
		switch key {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "ctrl+c":
			msg = tea.KeyMsg{Type: tea.KeyCtrlC}
		}
		_, cmd = a.Update(msg)
	}
	return cmd
}

func typeText(a *App, text string) {
	for _, r := range text {
		pressKeys(a, string(r))
	}
}

// stepsDown returns n steps, the newest first, ending with number hi.
func stepsDown(hi, n int) []Step {
	var steps []Step
	for i := range n {
		steps = append(steps, Step{Seq: int64(hi - i), Agent: "codex", Prompt: fmt.Sprintf("prompt for %d", hi-i), CreatedAt: 1})
	}
	return steps
}

func appWithSteps(ws Workspace, steps []Step) (*App, *fakeService) {
	svc := newFakeService()
	a := New(svc, Options{StartWorkspace: ws, Width: 100, Height: 30})
	a.Steps = steps
	return a, svc
}

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, quit := cmd().(tea.QuitMsg)
	return quit
}

func TestARunningRewindIsNeverKilled(t *testing.T) {
	a, svc := appWithSteps(WsTimeline, stepsDown(5, 5))
	a.Overlay, a.RewindSeq, a.RewindPlan = OverlayRewind, 3, "plan"
	svc.runner.blockCh = make(chan struct{})
	rewind := pressKeys(a, "y")
	done := make(chan tea.Msg, 1)
	go func() { done <- rewind() }()

	if cmd := pressKeys(a, "e"); cmd != nil {
		t.Error("another command started during the rewind")
	}
	if !strings.Contains(a.Toast, "Rewinding to #3") {
		t.Errorf("the user is not told what runs: %q", a.Toast)
	}
	pressKeys(a, "esc")
	if isQuit(pressKeys(a, "ctrl+c")) {
		t.Error("the first request to quit was not questioned")
	}
	if !isQuit(pressKeys(a, "ctrl+c")) {
		t.Error("the second request to quit was ignored")
	}
	select {
	case msg := <-done:
		t.Fatalf("the rewind was ended: %+v", msg)
	case <-time.After(50 * time.Millisecond):
	}
	close(svc.runner.blockCh)
	if msg := (<-done).(CmdOutputMsg); msg.Cancelled || msg.IsErr {
		t.Errorf("rewind: %+v", msg)
	}
}

func TestSlowCommandsEndOnlyWithEsc(t *testing.T) {
	a, svc := appWithSteps(WsHub, nil)
	svc.runner.output = "Upload preview: 1 file"
	_, preview := a.ExecuteSlashCommand("/push")
	a.Update(preview())
	svc.runner.blockCh = make(chan struct{})
	push := pressKeys(a, "y")
	done := make(chan tea.Msg, 1)
	go func() { done <- push() }()
	if _, cmd := a.ExecuteSlashCommand("/doctor"); cmd != nil {
		t.Error("doctor replaced the upload")
	}
	pressKeys(a, "esc")
	msg := (<-done).(CmdOutputMsg)
	a.Update(msg)
	if !msg.Cancelled || a.Busy {
		t.Errorf("Esc did not end the upload: %+v, busy %v", msg, a.Busy)
	}
	if _, cmd := a.ExecuteSlashCommand("/doctor"); cmd == nil {
		t.Error("nothing starts after the upload was cancelled")
	}
}

func TestCommandClasses(t *testing.T) {
	for line, want := range map[string]commandClass{
		"rewind 3 --expect-plan=x": commandWhole, "undo": commandWhole, "undo --dry-run": commandQuick, "doctor": commandQuick,
		"doctor --fix": commandWhole, "review": commandSlow, "sync push": commandSlow, "status": commandQuick, "": commandQuick,
	} {
		if got := commandClassOf("", strings.Fields(line)); got != want {
			t.Errorf("trace %s: %v, want %v", line, got, want)
		}
	}
	if got := commandClassOf("trace-graph", []string{"--db", "report", "--repo", "r", "impact"}); got != commandQuick {
		t.Errorf("graph impact: %v", got)
	}
	if got := commandClassOf("trace-graph", []string{"--db", "d", "refresh"}); got != commandSlow {
		t.Errorf("graph refresh: %v", got)
	}
}

func TestSlowCommandsOutliveTheQuickLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake trace is a shell script")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "trace")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nsleep 0.4\necho done\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := NewSafeRunner()
	r.TraceExe, r.CommandTimeout = exe, 50*time.Millisecond
	if res := r.RunBinary(context.Background(), dir, "", []string{"review"}); res.IsErr || res.Output != "done" {
		t.Errorf("review: %+v", res)
	}
	if res := r.RunBinary(context.Background(), dir, "", []string{"status"}); !strings.Contains(res.Output, "timed out") {
		t.Errorf("status: %+v", res)
	}
}

func TestACancelledRewindPreviewStaysAway(t *testing.T) {
	a, svc := appWithSteps(WsTimeline, stepsDown(5, 5))
	pressKeys(a, "r")
	req := a.rewindReq
	pressKeys(a, "esc")
	a.Update(RewindPreviewMsg{ReqID: req, Seq: 5, Preview: RewindPreview{Seq: 5, PlanID: "plan", Text: "x"}})
	if cmd := pressKeys(a, "y"); cmd != nil {
		cmd()
	}
	if call, ran := svc.runner.lastCall(); ran || a.Overlay != OverlayNone {
		t.Errorf("overlay %v, ran %+v", a.Overlay, call)
	}
}

func TestAFormSurvivesTheResultOfAnEarlierCommand(t *testing.T) {
	a, _ := appWithSteps(WsBrain, nil)
	result := pressKeys(a, "D")()
	pressKeys(a, "n")
	typeText(a, "my no")
	a.Update(result)
	if a.Overlay != OverlayForm {
		t.Fatalf("overlay %v replaced the form", a.Overlay)
	}
	if isQuit(pressKeys(a, "q")) {
		t.Error("a letter of the note quit the app")
	}
	if len(a.Stream) == 0 || !strings.Contains(a.Toast, "Hub") {
		t.Errorf("the output is lost: %d entries, toast %q", len(a.Stream), a.Toast)
	}
}

func TestExactNamesWinInThePrompt(t *testing.T) {
	a, svc := appWithSteps(WsHub, stepsDown(130, 130))
	typeText(a, "#12")
	pressKeys(a, "enter")()
	if a.selectedStepSeq() != 12 || svc.detailCalls[0] != 12 {
		t.Errorf("#12 selected step %d", a.selectedStepSeq())
	}
	a, _ = appWithSteps(WsHub, nil)
	a.RepoFiles = []string{"cmd/main.go", "main.go"}
	typeText(a, "@main.go")
	pressKeys(a, "enter")
	if a.BusyLabel != "Inspecting @main.go..." {
		t.Errorf("@main.go: %q", a.BusyLabel)
	}
}

func TestTheSelectionIsTheStepOnScreen(t *testing.T) {
	// A step outside of the loaded list.
	a, _ := appWithSteps(WsHub, stepsDown(500, 200))
	typeText(a, "#7")
	a.Update(pressKeys(a, "enter")())
	pressKeys(a, "r")
	if a.DetailSeq != 7 || a.RewindSeq != 7 {
		t.Errorf("shown #%d, rewind to #%d", a.DetailSeq, a.RewindSeq)
	}

	// New steps push the selected one down.
	a, _ = appWithSteps(WsTimeline, stepsDown(5, 5))
	a.StepCursor = 2
	a.Update(SnapshotMsg{Changed: true, Snapshot: Snapshot{Steps: stepsDown(6, 6)}})
	if a.selectedStepSeq() != 3 {
		t.Errorf("a new step moved the selection from #3 to #%d", a.selectedStepSeq())
	}

	// A step that cannot be loaded must not show the one before.
	a, _ = appWithSteps(WsTimeline, stepsDown(5, 5))
	a.Update(StepDetailMsg{Seq: 5, Detail: StepDetail{Seq: 5, Detail: "five", Diff: "+FIVE"}})
	a.StepCursor = 1
	a.Update(StepDetailMsg{Seq: 4, Err: fmt.Errorf("database is locked")})
	if a.DiffText != "" {
		t.Errorf("step 4 shows %q", a.DiffText)
	}

	// Leaving a filter keeps what it found.
	a, _ = appWithSteps(WsTimeline, stepsDown(5, 5))
	a.Steps[4].Prompt = "zebra"
	pressKeys(a, "f")
	typeText(a, "zebra")
	a.Update(pressKeys(a, "enter")())
	pressKeys(a, "esc")
	if a.selectedStepSeq() != 1 || a.DetailSeq != 1 {
		t.Errorf("selected #%d, shown #%d", a.selectedStepSeq(), a.DetailSeq)
	}
}

func TestMoreStepsTwiceAddsThemOnce(t *testing.T) {
	a, _ := appWithSteps(WsTimeline, stepsDown(400, 200))
	page := MoreStepsMsg{Steps: stepsDown(201, 201)} // one step was recorded in between
	a.Update(page)
	a.Update(page)
	if len(a.Steps) != 400 {
		t.Errorf("%d steps, want 400", len(a.Steps))
	}
}

func TestRecordedTextCannotControlTheTerminal(t *testing.T) {
	evil := "hi\x1b]52;c;ZXZpbA==\x07\x1b[2J\x1b[H\rover \u202e end"
	a, _ := appWithSteps(WsHub, nil)
	a.Update(SnapshotMsg{Changed: true, Snapshot: Snapshot{Steps: []Step{{Seq: 1, Agent: "codex", Prompt: evil}}}})
	a.Update(StepDetailMsg{Seq: 1, Detail: StepDetail{Seq: 1, Detail: evil, Messages: evil, Diff: "+" + evil, Files: []string{evil}}})
	if a.DiffText != "+hiover  end" {
		t.Errorf("diff kept %q", a.DiffText)
	}
	a.Toast = evil // whatever else gets on screen
	for ws := range workspaceCount {
		a.Workspace = ws
		if view := a.View(); strings.ContainsAny(view, "\a\r\u202e") || strings.Contains(view, "\x1b[2J") || strings.Contains(view, "\x1b]") {
			t.Errorf("workspace %d prints a control sequence", ws)
		}
	}
	// The command that was previewed is the one that runs.
	a.Update(ConfirmPreviewMsg{Title: "x", ConfirmArgs: []string{"op\x01"}})
	if a.Confirm == nil || a.Confirm.ConfirmArgs[0] != "op\x01" {
		t.Errorf("arguments changed: %+v", a.Confirm)
	}
}

func TestWidthsOfEmojiAndTabs(t *testing.T) {
	for _, s := range []string{"⚠️", "❤️", "1️⃣", "🇸🇮", "👨‍👩‍👧", "👍🏽", "e\u0301", "漢", "\t", "a"} {
		long := strings.Repeat(s, 80)
		if w := lipgloss.Width(Truncate(long, 40)); w > 40 {
			t.Errorf("Truncate(%q) is %d wide", s, w)
		}
		if w := lipgloss.Width(TruncateANSI("\x1b[1m"+long, 40)); w > 40 {
			t.Errorf("TruncateANSI(%q) is %d wide", s, w)
		}
		for _, line := range append(WrapText(long, 30), WrapText("\x1b[1m"+long, 30)...) {
			if w := lipgloss.Width(line); w > 30 || strings.Contains(line, "\t") {
				t.Errorf("WrapText(%q) has a line of width %d", s, w)
			}
		}
		for width := 60; width < 160; width += 7 {
			a, _ := appWithSteps(WsHub, nil)
			a.Width, a.Toast, a.Branch = width, long, long
			a.View() // must not panic
		}
	}
}

func TestWrappingALongLineIsLinear(t *testing.T) {
	line := strings.Repeat("abcdefghi,", 20<<10)
	lines := WrapText(line, 94)
	if got := strings.Join(lines, ""); got != line {
		t.Fatal("text was lost")
	}
	// It took seconds when every line measured the rest again.
	start := time.Now()
	WrapText(line, 94)
	if took := time.Since(start); took > time.Second {
		t.Errorf("200 KiB took %v", took)
	}
}

func TestViewKeepsItsHeight(t *testing.T) {
	a, _ := appWithSteps(WsTimeline, stepsDown(5, 5))
	a.DetailText = "Step"
	a.DiffText = "@@ -1 +1 @@\n" + strings.Repeat("+\t\t\tif err := foo(ctx, something); err != nil { return x }\n", 40)
	for _, size := range [][2]int{{60, 45}, {100, 30}, {140, 20}} {
		a.Width, a.Height = size[0], size[1]
		for _, overlay := range []OverlayKind{OverlayNone, OverlayFullDiff} {
			a.Overlay = overlay
			if h := lipgloss.Height(a.View()); h > a.Height {
				t.Errorf("%v, overlay %d: %d rows", size, overlay, h)
			}
		}
	}
}

func TestClickSelectsTheRowInSystem(t *testing.T) {
	for _, width := range []int{70, 100, 140} {
		a, _ := appWithSteps(WsSystem, nil)
		a.Width = width
		for range 8 {
			a.Agents = append(a.Agents, AgentRow{Name: "agent", Kind: "k"})
		}
		for y, line := range strings.Split(a.View(), "\n") {
			if strings.Contains(line, "› ") {
				a.Update(tea.MouseMsg{X: 5, Y: y + 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
				break
			}
		}
		if a.SystemCursor != 2 {
			t.Errorf("width %d: clicked row 2, selected row %d", width, a.SystemCursor)
		}
	}
}

func TestAFailedEvalIsNeverShownAsPassed(t *testing.T) {
	a, _ := appWithSteps(WsTrails, nil)
	a.SubTab[WsTrails] = 2
	a.Evals = []EvalItem{{Name: "tests", Status: "fail", TrailID: "x"}}
	if view := a.View(); strings.Contains(view, "✓") || !strings.Contains(view, "✗") {
		t.Error("a failed eval has a check mark")
	}
}

func TestUploadsRequireLocalPreviewAndExplicitConsent(t *testing.T) {
	for _, tc := range []struct {
		entry, want string
	}{
		{"P", "sync push"},
		{"/push --json", "sync push --json"},
		{"/sync push", "sync push"},
		{"/checkpoint push", "sync push"},
		{"/checkpoints push", "sync push"},
		{"/--json sync push", "sync push --json"},
		{"/--json sync", "sync --json"},
		{"/checkpoint --json push", "sync push --json"},
		{"/auto-sync on", "sync enable-auto"},
		{"push", "sync push"},
		{"auto-on", "sync enable-auto"},
	} {
		t.Run(tc.entry, func(t *testing.T) {
			a, svc := appWithSteps(WsHub, nil)
			a.Registry = NewCommandRegistry([]CobraCmdMeta{{Path: "sync push"}, {Path: "checkpoint push"}})
			a.SyncInfo = SyncInfo{Configured: true, Endpoint: "https://trace.example", Remote: "org/project", TargetID: "saved"}
			svc.runner.output = "Upload preview: 3 files"
			open := func() {
				t.Helper()
				var cmd tea.Cmd
				switch tc.entry {
				case "P":
					a.SwitchWorkspace(WsTimeline)
					cmd = pressKeys(a, "P")
				case "push", "auto-on":
					a.openAccount()
					_, cmd = a.runAccountAction(tc.entry)
				default:
					_, cmd = a.ExecuteSlashCommand(tc.entry)
				}
				if cmd == nil {
					t.Fatal("no preview")
				}
				a.Update(cmd())
				if got, _ := svc.runner.lastCall(); strings.Join(got.Args, " ") != "sync --dry-run" {
					t.Fatalf("first ran %v", got)
				}
				if view := a.View(); a.Overlay != OverlayConfirm || !strings.Contains(view, "3 files") || !strings.Contains(view, "org/project") || strings.Contains(view, "y / enter") {
					t.Fatalf("wrong preview: %s", view)
				}
			}
			open()
			if cmd := pressKeys(a, "enter"); cmd != nil || a.Overlay != OverlayConfirm {
				t.Fatal("Enter confirmed")
			}
			if cmd := pressKeys(a, "Y"); cmd != nil || a.Overlay != OverlayConfirm {
				t.Fatal("the copy shortcut confirmed")
			}
			pressKeys(a, "esc")
			if a.Overlay != OverlayNone || len(svc.runner.calls) != 1 {
				t.Fatal("cancel did not stop upload")
			}
			open()
			a.SyncInfo.TargetID = "changed" // confirmation must keep the original target
			push := pressKeys(a, "y")
			if push == nil {
				t.Fatal("confirmation did nothing")
			}
			result := push().(CmdOutputMsg)
			got, _ := svc.runner.lastCall()
			if strings.Join(got.Args, " ") != tc.want+" --expect-destination=saved" || !result.Reload || result.IntoHub != (tc.entry != "P") {
				t.Errorf("upload: %v, result %+v", got, result)
			}
		})
	}
}

func TestUploadPreviewsFailClosed(t *testing.T) {
	a, svc := appWithSteps(WsSync, nil)
	svc.runner.isErr = true
	a.Update(pressKeys(a, "P")())
	if a.Overlay != OverlayNone || !a.ToastErr || pressKeys(a, "y") != nil {
		t.Fatal("a failed preview allowed an upload")
	}
	svc.runner.isErr = false
	svc.runner.output = "(completed with no output)"
	a.Update(pressKeys(a, "P")())
	if a.Overlay != OverlayNone || !a.ToastErr {
		t.Fatal("an empty preview allowed an upload")
	}
	svc.runner.output = "Upload preview: 1 file"
	late := pressKeys(a, "P")()
	pressKeys(a, "esc")
	a.Update(late)
	if a.Overlay != OverlayNone || a.Busy || pressKeys(a, "y") != nil {
		t.Fatal("a cancelled preview allowed an upload")
	}
	for _, line := range []string{"/push --repo other", "/push --dry-run --dry-run=false", "/--repo elsewhere sync push", "/--json sync --watch", "/--json sync -- pull"} {
		if _, cmd := a.ExecuteSlashCommand(line); cmd != nil {
			t.Fatalf("unsafe custom flags accepted: %q", line)
		}
	}
	for _, line := range []string{"/push --dry-run", "/auto-sync off"} {
		_, cmd := a.ExecuteSlashCommand(line)
		if _, ok := cmd().(CmdOutputMsg); !ok {
			t.Fatalf("%s should run directly", line)
		}
	}
}

func TestSearchFailurePreservesWorkingResults(t *testing.T) {
	a, _ := appWithSteps(WsHub, nil)
	for _, results := range [][]UnifiedResult{nil, {{Source: "history", Step: 2, Title: "usable result"}}} {
		a.Update(SearchResultsMsg{Query: "foo", Results: results, Notice: "Graph timed out"})
		if view := a.View(); !strings.Contains(view, "Graph timed out") || strings.Contains(view, "No matching") {
			t.Fatalf("search failure hidden: %s", view)
		}
	}
	if view := a.View(); !strings.Contains(view, "usable result") {
		t.Fatalf("partial result missing: %s", view)
	}
	pressKeys(a, "enter")
	if a.Workspace != WsTimeline || a.selectedStepSeq() != 2 {
		t.Fatal("partial results were not selectable")
	}
}

func TestSearchKeepsSelectionAndIncompleteNoticeInView(t *testing.T) {
	a, _ := appWithSteps(WsHub, nil)
	var results []UnifiedResult
	for i := range 40 {
		results = append(results, UnifiedResult{Source: "history", Step: int64(i + 1), Title: fmt.Sprintf("result #%02d", i+1)})
	}
	a.Update(SearchResultsMsg{Query: "foo", Results: results, Notice: "Brain timed out"})
	for i := range results {
		view := a.renderHubStream(60, 7)
		if !strings.Contains(view, fmt.Sprintf("result #%02d", i+1)) || !strings.Contains(view, "Brain timed out") {
			t.Fatalf("selected result or warning missing: %s", view)
		}
		a.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
}
