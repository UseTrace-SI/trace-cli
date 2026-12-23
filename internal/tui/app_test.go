package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/otel"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// --- Fake Service & Runner for Fast Parallel Unit Tests ---

type recordedCall struct {
	Kind   string
	Binary string
	Args   []string
	Shell  string
}

type fakeRunner struct {
	mu      sync.Mutex
	calls   []recordedCall
	blockCh chan struct{}
	output  string
	isErr   bool
}

func (f *fakeRunner) RunBinary(ctx context.Context, _ string, binary string, args []string) RunResult {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{Kind: "bin", Binary: binary, Args: append([]string(nil), args...)})
	ch := f.blockCh
	out := f.output
	isErr := f.isErr
	f.mu.Unlock()

	if ch != nil {
		select {
		case <-ctx.Done():
			return RunResult{Title: binary + " " + strings.Join(args, " "), Output: "(cancelled)", Cancelled: true}
		case <-ch:
		}
	}
	if out == "" {
		out = "ok: " + strings.Join(args, " ")
	}
	return RunResult{Title: NonEmpty(binary, "trace") + " " + strings.Join(args, " "), Output: out, IsErr: isErr}
}

func (f *fakeRunner) RunShell(ctx context.Context, _ string, cmdLine string) RunResult {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{Kind: "shell", Shell: cmdLine})
	ch := f.blockCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case <-ctx.Done():
			return RunResult{Title: "!" + cmdLine, Output: "(cancelled)", Cancelled: true}
		case <-ch:
		}
	}
	return RunResult{Title: "!" + cmdLine, Output: "shell ok: " + cmdLine}
}

func (f *fakeRunner) ProbeCapabilities(_ context.Context, _ string, _ string) (bool, []CompanionTool) {
	return true, nil
}

func (f *fakeRunner) lastCall() (recordedCall, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return recordedCall{}, false
	}
	return f.calls[len(f.calls)-1], true
}

type fakeService struct {
	mu            sync.Mutex
	root          string
	branch        string
	uninit        bool
	runner        *fakeRunner
	copied        string
	toggledConfig map[string]bool
	toggledAgent  map[string]bool
	otlpVal       string
	findingStatus map[string]string
	execCalls     [][]string
	detailCalls   []int64
	whyCalls      []string
	searchResults []UnifiedResult
	login         func(project bool) (LoginFlow, error)
	opened        []string
}

func newFakeService() *fakeService {
	return &fakeService{
		root:          "/tmp/fake-repo",
		branch:        "main",
		runner:        &fakeRunner{},
		toggledConfig: map[string]bool{},
		toggledAgent:  map[string]bool{},
		findingStatus: map[string]string{},
	}
}

func (s *fakeService) RepoRoot() string    { return s.root }
func (s *fakeService) Branch() string      { return s.branch }
func (s *fakeService) Uninitialized() bool { return s.uninit }
func (s *fakeService) Runner() Runner      { return s.runner }
func (s *fakeService) CobraCommands() []CobraCmdMeta {
	return []CobraCmdMeta{
		{Path: "policy check", Use: "check", Short: "Check commits against .trace-policy"},
	}
}

func (s *fakeService) LoadWatermark(_ context.Context) (Watermark, error) {
	return Watermark{DataVersion: 1, MaxSeq: 2, StepCount: 2, Branch: s.branch}, nil
}
func (s *fakeService) LoadSnapshot(_ context.Context, _ int) (Snapshot, error) {
	return Snapshot{Branch: s.branch}, nil
}
func (s *fakeService) LoadSteps(_ context.Context, _, _ int) ([]Step, bool, error) {
	return nil, false, nil
}
func (s *fakeService) LoadStepDetail(_ context.Context, seq int64) (StepDetail, error) {
	s.mu.Lock()
	s.detailCalls = append(s.detailCalls, seq)
	s.mu.Unlock()
	return StepDetail{Seq: seq, Detail: fmt.Sprintf("Step #%d detail", seq)}, nil
}
func (s *fakeService) LoadStepDiff(_ context.Context, seq int64) (string, error) {
	return fmt.Sprintf("--- a/f.go\n+++ b/f.go\n@@ -1 +1 @@\n-old%d\n+new%d\n", seq, seq), nil
}
func (s *fakeService) LoadRepoFiles(_ context.Context) ([]string, error) {
	return []string{"internal/tui/app.go", "cmd/trace/main.go"}, nil
}
func (s *fakeService) LoadSessions(_ context.Context, _ int) ([]*otel.SessionNode, error) {
	return nil, nil
}
func (s *fakeService) LoadOplog(_ context.Context, _ int) ([]oplog.Entry, error) { return nil, nil }
func (s *fakeService) LoadTrails(_ context.Context) ([]TrailItem, []FindingItem, []EvalItem, error) {
	return nil, nil, nil, nil
}
func (s *fakeService) LoadSystem(_ context.Context) ([]AgentRow, []ConfigSwitch, string, []DoctorCheck, error) {
	return nil, nil, "", nil, nil
}
func (s *fakeService) SearchUnified(_ context.Context, query, filePath string, _ int) ([]UnifiedResult, string, error) {
	s.mu.Lock()
	res := append([]UnifiedResult(nil), s.searchResults...)
	s.mu.Unlock()
	return res, "search: " + NonEmpty(filePath, query), nil
}
func (s *fakeService) QueryBrain(_ context.Context, _ string, _ int) (companions.MemoryContext, error) {
	return companions.MemoryContext{}, nil
}
func (s *fakeService) QueryGraph(_ context.Context, _ string, _ int) (companions.CodeContext, error) {
	return companions.CodeContext{}, nil
}
func (s *fakeService) PreviewRewind(_ context.Context, seq int64, codeOnly, undo bool) (RewindPreview, error) {
	return RewindPreview{
		Seq:      seq,
		CodeOnly: codeOnly,
		Undo:     undo,
		PlanID:   strings.Repeat("b", 64),
		Files:    []string{"main.go"},
		Text:     fmt.Sprintf("Preview rewind #%d", seq),
	}, nil
}
func (s *fakeService) LookupWhy(_ context.Context, pos string) (string, error) {
	s.mu.Lock()
	s.whyCalls = append(s.whyCalls, pos)
	s.mu.Unlock()
	return "Step #5 authored " + pos, nil
}
func (s *fakeService) ToggleConfig(_ context.Context, key string, on bool) error {
	s.mu.Lock()
	s.toggledConfig[key] = on
	s.mu.Unlock()
	return nil
}
func (s *fakeService) SetOTLPEndpoint(_ context.Context, val string) error {
	s.mu.Lock()
	s.otlpVal = val
	s.mu.Unlock()
	return nil
}
func (s *fakeService) ToggleAgent(_ context.Context, name string, enable bool) error {
	s.mu.Lock()
	s.toggledAgent[name] = enable
	s.mu.Unlock()
	return nil
}
func (s *fakeService) UpdateFindingStatus(_ context.Context, trailID, findingID, status string) error {
	s.mu.Lock()
	s.findingStatus[trailID+":"+findingID] = status
	s.mu.Unlock()
	return nil
}
func (s *fakeService) CopyToClipboard(text string) error {
	s.mu.Lock()
	s.copied = text
	s.mu.Unlock()
	return nil
}
func (s *fakeService) StartLogin(_ context.Context, project bool) (LoginFlow, error) {
	return s.login(project)
}
func (s *fakeService) OpenURL(target string) bool {
	s.opened = append(s.opened, target)
	return true
}
func (s *fakeService) InteractiveExec(args ...string) tea.Cmd {
	s.mu.Lock()
	s.execCalls = append(s.execCalls, append([]string(nil), args...))
	s.mu.Unlock()
	return func() tea.Msg {
		return ExecDoneMsg{Label: "trace " + strings.Join(args, " ")}
	}
}

// --- Regression Tests (All 5 Core Bugs + New Features) ---

func TestRegressionHubMouseClickNeverHijacksView(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 34})
	_ = app.View()

	// Clicking inside Hub body must NEVER hijack into Timeline or close Hub.
	app.Update(tea.MouseMsg{X: 25, Y: 10, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if app.Workspace != WsHub {
		t.Fatalf("Hub body click hijacked workspace to %d", app.Workspace)
	}

	// Home has no tabs, so its first line is not clickable either.
	spans := app.TabSpans()
	app.Update(tea.MouseMsg{X: spans[WsGraph][0] + 1, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if app.Workspace != WsHub {
		t.Fatalf("a click on the first line of Home opened workspace %d", app.Workspace)
	}

	// Clicking every measured header tab on line 0 lands on the EXACT workspace.
	for ws := Workspace(0); ws < workspaceCount; ws++ {
		app.SwitchWorkspace(WsSystem)
		mid := (spans[ws][0] + spans[ws][1]) / 2
		app.Update(tea.MouseMsg{X: mid, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		if app.Workspace != ws {
			t.Fatalf("header click at X=%d (span %v) selected workspace %d, want %d", mid, spans[ws], app.Workspace, ws)
		}
	}
}

func TestRegressionScrolledListClickUsesScrollOffset(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsTimeline, Width: 120, Height: 26, DisableFocusInit: true})
	steps := make([]Step, 80)
	for i := range steps {
		steps[i] = Step{Seq: int64(80 - i), Agent: "claude-code", Prompt: fmt.Sprintf("Step prompt %d", 80-i)}
	}
	app.Steps = steps
	app.StepCursor = 55
	_ = app.View() // populates listStart and listMaxRows cleanly

	if app.listStart == 0 {
		t.Fatalf("expected non-zero listStart when StepCursor=55, got 0")
	}
	wantIdx := app.listStart + 2
	// Timeline has sub-tabs, so listTop = 5; row 2 is Y = 7.
	_, cmd := app.Update(tea.MouseMsg{X: 10, Y: 7, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if app.StepCursor != wantIdx {
		t.Fatalf("clicked row 2 with listStart=%d: StepCursor=%d, want %d", app.listStart, app.StepCursor, wantIdx)
	}
	if cmd == nil {
		t.Fatal("expected step detail load cmd after click")
	}
	msg := cmd()
	det, ok := msg.(StepDetailMsg)
	if !ok || det.Seq != steps[wantIdx].Seq {
		t.Fatalf("expected StepDetailMsg for seq %d, got %+v", steps[wantIdx].Seq, msg)
	}
}

func TestRegressionWatermarkPollPreservesScrollAndNonFatalError(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsTimeline, Width: 120, Height: 32, DisableFocusInit: true})
	app.Steps = []Step{{Seq: 2, Agent: "codex", Prompt: "Two"}, {Seq: 1, Agent: "codex", Prompt: "One"}}
	app.DetailSeq = 2
	app.RightScroll = 14
	app.StreamScroll = 7

	// 1. Transient SQLite busy error NEVER returns tea.Quit — surfaces non-fatal toast instead!
	_, cmd := app.Update(SnapshotMsg{Background: true, Err: errors.New("database is locked")})
	if cmd != nil {
		t.Fatalf("transient background error returned cmd (possible tea.Quit!): %v", cmd)
	}
	if !app.ToastErr || !strings.Contains(app.Toast, "database is locked") {
		t.Fatalf("expected non-fatal toast for busy DB, got toast=%q err=%v", app.Toast, app.ToastErr)
	}

	// 2. Watermark update preserves RightScroll and StreamScroll.
	app.Update(SnapshotMsg{
		Background: true,
		Changed:    true,
		Watermark:  Watermark{DataVersion: 2, MaxSeq: 2},
		Snapshot: Snapshot{
			Steps: app.Steps,
		},
	})
	if app.RightScroll != 14 || app.StreamScroll != 7 {
		t.Fatalf("background refresh reset scroll positions: RightScroll=%d StreamScroll=%d", app.RightScroll, app.StreamScroll)
	}

	// 3. Stale request ID is ignored.
	app.snapReq = 10
	app.Update(SnapshotMsg{
		ReqID:    5,
		Changed:  true,
		Snapshot: Snapshot{Steps: []Step{{Seq: 99, Prompt: "stale"}}},
	})
	if len(app.Steps) != 2 || app.Steps[0].Seq != 2 {
		t.Fatalf("stale SnapshotMsg overwrote current steps: %+v", app.Steps)
	}
}

func TestRegressionEscCancelsRunningCommand(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	svc.runner.blockCh = make(chan struct{})
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})

	_, cmd := app.ExecuteSlashCommand("/doctor")
	if cmd == nil || !app.Busy || app.cancelCmd == nil {
		t.Fatal("expected running cancellable command")
	}

	done := make(chan tea.Msg, 1)
	go func() {
		done <- cmd()
	}()

	// Press Esc to cancel immediately!
	app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	select {
	case msg := <-done:
		out, ok := msg.(CmdOutputMsg)
		if !ok || !out.Cancelled {
			t.Fatalf("expected cancelled CmdOutputMsg, got %+v", msg)
		}
		app.Update(out)
		if app.Busy {
			t.Fatal("expected Busy=false after cancellation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("command did not cancel promptly on Esc")
	}
}

func TestRegressionCopyInHubAndAllWorkspaces(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})
	app.appendStream(StreamEntry{Kind: "command", Title: "trace doctor", Body: "all checks passed"})

	app.ExecuteSlashCommand("/copy")
	if svc.copied != "all checks passed" || app.ToastErr {
		t.Fatalf("Hub /copy failed: copied=%q toast=%q err=%v", svc.copied, app.Toast, app.ToastErr)
	}

	// Timeline step copy
	app.Workspace = WsTimeline
	app.DetailSeq = 9
	app.DetailText = "Step #9 summary"
	app.CopyActiveContent()
	if svc.copied != "Step #9 summary" {
		t.Fatalf("Timeline copy = %q", svc.copied)
	}

	// Graph symbol copy
	app.Workspace = WsGraph
	app.GraphCtx.Symbols = []companions.Symbol{{File: "auth.go", Line: 12, Kind: "func", Name: "Verify"}}
	app.CopyActiveContent()
	if !strings.Contains(svc.copied, "auth.go:12") {
		t.Fatalf("Graph copy = %q", svc.copied)
	}
}

func TestSafeRewindNeverBypassesExpectPlan(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsTimeline, Width: 120, Height: 32, DisableFocusInit: true})
	app.Steps = []Step{{Seq: 7, Agent: "claude-code", Prompt: "Fix bug"}}

	// Open Rewind modal without a PlanID -> pressing 'y' MUST refuse!
	app.Overlay = OverlayRewind
	app.RewindSeq = 7
	app.RewindPlan = ""
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if cmd != nil {
		t.Fatal("rewind ran without a verified --expect-plan!")
	}

	// Now receive valid preview with 64-char PlanID -> pressing 'c' runs with --expect-plan AND --code-only!
	planID := strings.Repeat("c", 64)
	app.Update(RewindPreviewMsg{
		ReqID: app.rewindReq,
		Seq:   7,
		Preview: RewindPreview{
			Seq:    7,
			PlanID: planID,
			Text:   "Rewind Dry-Run Preview",
		},
	})
	_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if cmd == nil {
		t.Fatal("expected rewind cmd after valid preview")
	}
	cmd()
	call, ok := svc.runner.lastCall()
	if !ok {
		t.Fatal("expected runner call")
	}
	joined := strings.Join(call.Args, " ")
	if !strings.Contains(joined, "--expect-plan="+planID) || !strings.Contains(joined, "--code-only") {
		t.Fatalf("rewind args must contain --expect-plan and --code-only, got: %v", call.Args)
	}
}

func TestGuidedFormsOpenAndSubmitWithoutDeadEndUsageToasts(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})

	for _, cmdName := range []string{"/explain", "/why", "/impact", "/remember", "/review", "/resume", "/trail create", "/pull", "/rewind", "/fork"} {
		app.Overlay = OverlayNone
		app.Form = nil
		app.ExecuteSlashCommand(cmdName)
		if app.Overlay != OverlayForm || app.Form == nil {
			t.Fatalf("%s without args did not open guided FormModal (overlay=%d toast=%q)", cmdName, app.Overlay, app.Toast)
		}
	}

	// Explain a line, first without and then with its conversation.
	for _, tc := range []struct{ conversation, want string }{{"", "explain internal/auth.go:42"}, {" ", "explain internal/auth.go:42 --conversation"}} {
		app.ChangedFiles = nil
		app.ExecuteSlashCommand("/explain")
		for _, r := range "internal/auth.go:42" {
			app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
		app.Update(tea.KeyMsg{Type: tea.KeyTab})
		if tc.conversation != "" {
			app.Update(tea.KeyMsg{Type: tea.KeySpace})
		}
		_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if cmd == nil {
			t.Fatal("expected explain command on form submit")
		}
		cmd()
		if call, ok := svc.runner.lastCall(); !ok || call.Binary != "" || strings.Join(call.Args, " ") != tc.want {
			t.Fatalf("explain runs %+v; want %q", call, tc.want)
		}
	}
	// The same with the line in the command, and the line of the changed file as a suggestion.
	_, cmd := app.ExecuteSlashCommand("/explain main.go:3 --rev HEAD~1")
	cmd()
	if call, _ := svc.runner.lastCall(); strings.Join(call.Args, " ") != "explain main.go:3 --rev HEAD~1" {
		t.Fatalf("explain runs %+v", call)
	}
	app.ChangedFiles = []string{"cmd/main.go"}
	app.ExecuteSlashCommand("/explain")
	if got := app.Form.Value("position"); got != "cmd/main.go:1" {
		t.Fatalf("suggested line = %q", got)
	}

	// Submit /remember guided form with scope -> invokes trace-brain remember --scope ...
	app.ExecuteSlashCommand("/remember")
	for _, r := range "Use bounded queries" {
		app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected remember command on form submit")
	}
	cmd()
	call, ok := svc.runner.lastCall()
	if !ok || call.Binary != "trace-brain" || !strings.Contains(strings.Join(call.Args, " "), "remember") {
		t.Fatalf("unexpected remember runner call: %+v", call)
	}
}

func TestUnifiedOmnibarGrammarAllSigils(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	svc.searchResults = []UnifiedResult{
		{Source: "history", Kind: "turn", ID: "4", Title: "#4 [codex] Fix auth", Step: 4},
		{Source: "code", Kind: "func", ID: "sym1", Title: "auth.go:10 Verify", Symbol: "Verify"},
	}
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})
	app.Steps = []Step{{Seq: 4, Agent: "codex", Prompt: "Fix auth"}}
	app.RepoFiles = []string{"internal/auth.go"}
	app.GraphCtx.Symbols = []companions.Symbol{{ID: "sym1", Name: "Verify", Kind: "func", File: "auth.go", Line: 10}}

	// 1. #step jumps to Timeline step #4
	app.Omnibar.Input.Set("#4")
	app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if app.Workspace != WsTimeline || app.StepCursor != 0 {
		t.Fatalf("#4 did not jump to Timeline: ws=%d cursor=%d", app.Workspace, app.StepCursor)
	}
	// History recorded ONCE (no double push).
	if len(app.Omnibar.History) != 1 || app.Omnibar.History[0] != "#4" {
		t.Fatalf("unexpected omnibar history: %v", app.Omnibar.History)
	}

	// 2. $symbol jumps directly into 5 Graph -> Impact Tree
	app.Omnibar.Focused = true
	app.Omnibar.Input.Set("$Verify")
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if app.Workspace != WsGraph || app.SubTab[WsGraph] != 1 || cmd == nil {
		t.Fatalf("$Verify did not jump to Graph Impact Tree: ws=%d sub=%d", app.Workspace, app.SubTab[WsGraph])
	}

	// 3. Plain text triggers unified search -> Enter on result jumps to Timeline!
	app.SwitchWorkspace(WsHub)
	app.Omnibar.Input.Set("auth")
	_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected unified search cmd")
	}
	app.Update(cmd())
	if len(app.Stream) == 0 || len(app.Stream[0].Results) != 2 {
		t.Fatalf("expected unified search card with 2 results, got %+v", app.Stream)
	}
	// Press Enter on empty Hub input with result #0 selected -> jumps to Timeline step #4!
	app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if app.Workspace != WsTimeline {
		t.Fatalf("Enter on history search hit did not jump to Timeline, got ws=%d", app.Workspace)
	}
}

func TestAllSevenWorkspacesSubTabsMutationsAndResize(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsTimeline, Width: 120, Height: 34, DisableFocusInit: true})
	app.Steps = []Step{{Seq: 1, Agent: "claude-code", Prompt: "Initial commit"}}
	app.SessionTrees = []*otel.SessionNode{{ID: "s1", Agent: "claude-code", Turns: 2, Children: []*otel.SessionNode{{ID: "s2", Agent: "subagent", Turns: 1}}}}
	app.OplogEntries = []oplog.Entry{{ID: "op1", Command: "config set notes", Kind: "config", Summary: "notes off -> on", Reversible: true}}
	app.Trails = []TrailItem{{ID: "t1", Title: "Auth hardening", Kind: "feature", Status: "open", BaseStep: 1, HeadStep: 2, OpenFindings: 1}}
	app.Findings = []FindingItem{{TrailID: "t1", FindingID: "f1", Severity: "high", Summary: "Missing nil check", File: "auth.go", Line: 22, Status: "open"}}
	app.Evals = []EvalItem{{ID: "e1", TrailID: "t1", Name: "go test", Status: "pass", Required: true, Command: "go test ./..."}}
	app.Agents = []AgentRow{{Name: "claude-code", Kind: "cli", Detected: true, Configured: true, CanLaunch: true}}
	app.ConfigSwitches = []ConfigSwitch{{Key: "notes", Desc: "Git notes", Value: false}}
	app.DoctorChecks = []DoctorCheck{{Name: "trace database", OK: true, Detail: "ok"}}

	// Switch through all 7 workspaces + sub-tabs + narrow & wide renders without panic.
	for _, size := range [][2]int{{68, 20}, {140, 40}} {
		app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for ws := Workspace(0); ws < workspaceCount; ws++ {
			app.SwitchWorkspace(ws)
			if v := app.View(); !strings.Contains(v, "TRACE") {
				t.Fatalf("ws %d at %v missing TRACE brand", ws, size)
			}
			for st := 0; st < app.subTabCount(ws); st++ {
				app.setSubTab(st)
				_ = app.View()
			}
		}
	}

	// Backtick toggles Hub <-> last workspace.
	app.SwitchWorkspace(WsTrails)
	app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("`")})
	if app.Workspace != WsHub {
		t.Fatalf("backtick from Trails went to %d, want Hub", app.Workspace)
	}
	app.Omnibar.Focused = false
	app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("`")})
	if app.Workspace != WsTrails {
		t.Fatalf("backtick from Hub went to %d, want Trails", app.Workspace)
	}

	// Trails Findings triage: 'r' marks finding resolved!
	app.setSubTab(1)
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if cmd == nil {
		t.Fatal("expected resolve mutation cmd")
	}
	app.Update(cmd())
	if svc.findingStatus["t1:f1"] != "resolved" {
		t.Fatalf("finding status = %q, want resolved", svc.findingStatus["t1:f1"])
	}

	// System -> Agents & Config: Space toggles config switch!
	app.SwitchWorkspace(WsSystem)
	app.setSubTab(0)
	app.SystemCursor = 1 // "notes" switch (index 0 is claude-code agent)
	_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" ")})
	if cmd == nil {
		t.Fatal("expected config toggle cmd")
	}
	app.Update(cmd())
	if !svc.toggledConfig["notes"] {
		t.Fatal("expected 'notes' config toggled to true")
	}

	// Graph Impact Tree: 'd' cycles direction and '+' increments depth!
	app.SwitchWorkspace(WsGraph)
	app.setSubTab(1)
	app.ImpactSymbol = "Verify"
	app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if app.ImpactDirection != "callees" {
		t.Fatalf("expected ImpactDirection=callees, got %q", app.ImpactDirection)
	}
	app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("+")})
	if app.ImpactDepth != 3 {
		t.Fatalf("expected ImpactDepth=3, got %d", app.ImpactDepth)
	}
}

func TestRegressionAgentLaunchUsesPositionalArg(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})

	// 1. Default picker items must pass `trace run <agent>` positionally (never `--agent`).
	app.openAgentLauncherPicker()
	if app.Overlay != OverlayQuickPicker || app.Picker == nil || len(app.Picker.Items) == 0 {
		t.Fatal("expected agent quick picker")
	}
	for _, it := range app.Picker.Items {
		if strings.Join(it.ExecArgs, " ") != "run "+it.ID {
			t.Fatalf("default picker item %q ExecArgs = %v, want [run %s]", it.ID, it.ExecArgs, it.ID)
		}
	}

	// 2. Populated Agents list picker + 7 System Enter launch both use positional agent arg.
	app.closeOverlay()
	app.Agents = []AgentRow{{Name: "codex", Kind: "cli", Detected: true, Configured: true, CanLaunch: true}}
	app.openAgentLauncherPicker()
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected interactive exec cmd from picker")
	}
	if len(svc.execCalls) != 1 || strings.Join(svc.execCalls[0], " ") != "run codex" {
		t.Fatalf("picker launched %v, want [run codex]", svc.execCalls)
	}

	app.SwitchWorkspace(WsSystem)
	app.setSubTab(0)
	app.SystemCursor = 0
	if view := app.View(); !strings.Contains(view, "trace run codex") || strings.Contains(view, "trace run --agent") {
		t.Fatalf("system agent detail hint wrong:\n%s", view)
	}
	_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected interactive exec cmd from system workspace")
	}
	if len(svc.execCalls) != 2 || strings.Join(svc.execCalls[1], " ") != "run codex" {
		t.Fatalf("system Enter launched %v, want [run codex]", svc.execCalls)
	}
}

func TestRegressionDaemonSlashCommandRouting(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})

	for _, cmdLine := range []string{"/daemon", "/daemon status"} {
		_, cmd := app.ExecuteSlashCommand(cmdLine)
		if cmd == nil {
			t.Fatalf("%s returned nil cmd", cmdLine)
		}
		cmd()
		call, ok := svc.runner.lastCall()
		if !ok || strings.Join(call.Args, " ") != "status" {
			t.Fatalf("%s executed %+v, want trace status", cmdLine, call)
		}
	}

	_, cmd := app.ExecuteSlashCommand("/daemon start")
	if cmd == nil {
		t.Fatal("/daemon start returned nil cmd")
	}
	cmd()
	if call, _ := svc.runner.lastCall(); strings.Join(call.Args, " ") != "daemon start" {
		t.Fatalf("/daemon start executed %+v", call)
	}

	beforeCalls := len(svc.runner.calls)
	_, cmd = app.ExecuteSlashCommand("/daemon bogus")
	if cmd != nil || !app.ToastErr || len(svc.runner.calls) != beforeCalls {
		t.Fatalf("/daemon bogus must error without running: cmd=%v toastErr=%v toast=%q", cmd, app.ToastErr, app.Toast)
	}
}

func TestRegressionGraphSubcommandsAndReportFormat(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})

	for _, tc := range []struct {
		slash    string
		wantTail string
	}{
		{"/graph dead-code", "inspect dead-code"},
		{"/graph boundaries", "inspect boundaries"},
		{"/graph complexity", "inspect complexity"},
		{"/graph report", "report --format html"},
		{"/graph report md", "report --format md"},
		{"/graph report html", "report --format html"},
	} {
		_, cmd := app.ExecuteSlashCommand(tc.slash)
		if cmd == nil {
			t.Fatalf("%s returned nil cmd", tc.slash)
		}
		app.Update(cmd())
		call, ok := svc.runner.lastCall()
		if !ok || call.Binary != "trace-graph" || !strings.HasSuffix(strings.Join(call.Args, " "), tc.wantTail) {
			t.Fatalf("%s invoked %+v, want tail %q", tc.slash, call, tc.wantTail)
		}
	}

	// Invalid format argument to /graph report must fail with toast without running trace-graph.
	before := len(svc.runner.calls)
	_, cmd := app.ExecuteSlashCommand("/graph report pdf")
	if cmd != nil || !app.ToastErr || len(svc.runner.calls) != before {
		t.Fatalf("/graph report pdf should reject invalid format: cmd=%v toast=%q", cmd, app.Toast)
	}

	// Audit list entries also use `inspect <subcmd>`.
	for _, au := range graphAudits[:3] {
		if len(au.Args) < 2 || au.Args[0] != "inspect" {
			t.Fatalf("audit %q args = %v, want inspect prefix", au.Name, au.Args)
		}
	}
}

func TestRegressionBrainThreeWordCommandsAndConsolidateForm(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})
	app.Update(CompanionCapsMsg{
		BrainInstalled: true,
		GraphInstalled: true,
		BrainTools: []CompanionTool{
			{Binary: "trace-brain", Name: "/brain consolidate scan", Usage: "/brain consolidate scan", Category: "brain", Args: []string{"consolidate", "scan"}},
			{Binary: "trace-brain", Name: "/brain documents list", Usage: "/brain documents list [--root <dir>]", Category: "brain", Args: []string{"documents", "list", "--root", svc.root}},
			{Binary: "trace-brain", Name: "/brain verify", Usage: "/brain verify <id>", Category: "brain", Args: []string{"verify"}},
			{Binary: "trace-brain", Name: "/brain workspace query", Usage: "/brain workspace query --databases <db1,db2> <query>", Category: "brain", Args: []string{"workspace", "query"}},
		},
	})

	// 1. 3-word `/brain consolidate scan` executes trace-brain consolidate scan.
	_, cmd := app.ExecuteSlashCommand("/brain consolidate scan")
	if cmd == nil {
		t.Fatal("/brain consolidate scan returned nil cmd")
	}
	app.Update(cmd())
	if call, _ := svc.runner.lastCall(); call.Binary != "trace-brain" || !strings.HasSuffix(strings.Join(call.Args, " "), "consolidate scan") {
		t.Fatalf("/brain consolidate scan invoked %+v", call)
	}

	// 2. 3-word `/brain documents list` supplies --root <repo>, and honors explicit --root override without duplicating.
	_, cmd = app.ExecuteSlashCommand("/brain documents list")
	app.Update(cmd())
	if call, _ := svc.runner.lastCall(); call.Binary != "trace-brain" || !strings.HasSuffix(strings.Join(call.Args, " "), "documents list --root "+svc.root) {
		t.Fatalf("/brain documents list invoked %+v", call)
	}
	_, cmd = app.ExecuteSlashCommand("/brain documents list --root /custom/docs")
	app.Update(cmd())
	if call, _ := svc.runner.lastCall(); strings.Count(strings.Join(call.Args, " "), "--root") != 1 || !strings.Contains(strings.Join(call.Args, " "), "--root /custom/docs") {
		t.Fatalf("/brain documents list override invoked %+v", call)
	}

	// 3. `/brain consolidate` defaults to review, while `/brain consolidate apply p1` forwards args.
	_, cmd = app.ExecuteSlashCommand("/brain consolidate")
	app.Update(cmd())
	if call, _ := svc.runner.lastCall(); !strings.HasSuffix(strings.Join(call.Args, " "), "consolidate review") {
		t.Fatalf("/brain consolidate invoked %+v", call)
	}
	_, cmd = app.ExecuteSlashCommand("/brain consolidate apply p1")
	app.Update(cmd())
	if call, _ := svc.runner.lastCall(); !strings.HasSuffix(strings.Join(call.Args, " "), "consolidate apply p1") {
		t.Fatalf("/brain consolidate apply p1 invoked %+v", call)
	}

	// 4. Bare `/brain verify` and `/brain workspace query` open guided forms instead of failing with 0 args.
	app.ExecuteSlashCommand("/brain verify")
	if app.Overlay != OverlayForm || app.Form == nil || app.Form.ID != "brain-verify" {
		t.Fatalf("/brain verify did not open form: overlay=%d form=%+v", app.Overlay, app.Form)
	}
	app.closeOverlay()
	app.ExecuteSlashCommand("/brain workspace query")
	if app.Overlay != OverlayForm || app.Form == nil || app.Form.ID != "brain-workspace-query" {
		t.Fatalf("/brain workspace query did not open form: overlay=%d form=%+v", app.Overlay, app.Form)
	}
	app.closeOverlay()

	// 5. 4 Brain -> Consolidation `a`/`x`/`u` open 1-field Proposal ID form and submit with `-- <id>`.
	app.SwitchWorkspace(WsBrain)
	app.setSubTab(2)
	for _, tc := range []struct {
		key    string
		action string
	}{
		{"a", "apply"},
		{"x", "reject"},
		{"u", "undo"},
	} {
		_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tc.key)})
		if cmd != nil || app.Overlay != OverlayForm || app.Form == nil || app.Form.ID != "brain-consolidate-"+tc.action {
			t.Fatalf("Brain Consolidation %q should open form, got cmd=%v overlay=%d form=%+v", tc.key, cmd, app.Overlay, app.Form)
		}
		for _, r := range "prop-7" {
			app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
		_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if cmd == nil {
			t.Fatalf("submitting consolidate %s form returned nil cmd", tc.action)
		}
		app.Update(cmd())
		if call, _ := svc.runner.lastCall(); call.Binary != "trace-brain" || !strings.HasSuffix(strings.Join(call.Args, " "), "consolidate "+tc.action+" -- prop-7") {
			t.Fatalf("consolidate %s submit invoked %+v", tc.action, call)
		}
	}
}

func TestRegressionTrailsPolicyCheckFormAndRestrictedFindingTriage(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsTrails, Width: 120, Height: 32, DisableFocusInit: true})
	app.Findings = []FindingItem{{TrailID: "t1", FindingID: "f1", Severity: "high", Summary: "Bug", Status: "open"}}

	// #6: 'p' in Trails (subtab 0 and 2) opens policy-check form prefilled with --rev HEAD~1..HEAD.
	for _, sub := range []int{0, 2} {
		app.setSubTab(sub)
		_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
		if cmd != nil || app.Overlay != OverlayForm || app.Form == nil || app.Form.ID != "policy-check" {
			t.Fatalf("Trails subtab %d 'p' did not open policy-check form", sub)
		}
		_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if cmd == nil {
			t.Fatal("expected policy check cmd on form submit")
		}
		cmd()
		if call, _ := svc.runner.lastCall(); strings.Join(call.Args, " ") != "policy check --rev HEAD~1..HEAD" {
			t.Fatalf("policy check args = %v, want [policy check --rev HEAD~1..HEAD]", call.Args)
		}
	}

	// #7: 'a' in Trails -> Findings must NOT call UpdateFindingStatus("addressed").
	app.setSubTab(1)
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if cmd != nil || svc.findingStatus["t1:f1"] != "" || !app.ToastErr || !strings.Contains(app.Toast, "trace trail finding address") {
		t.Fatalf("pressing 'a' in Findings must refuse direct addressed triage: cmd=%v status=%v toast=%q", cmd, svc.findingStatus, app.Toast)
	}
}

func TestRegressionSplitShellWordsErrorsNeverExecute(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})

	malformed := []string{
		`/stats "unterminated`,
		`/review "unterminated`,
		`/resume "unterminated`,
		`/trail create "unterminated`,
		`/trail gate "unterminated`,
		`/fork "unterminated`,
		`/push "unterminated`,
		`/notes "unterminated`,
		`/enable "unterminated`,
		`/disable "unterminated`,
		`/brain consolidate "unterminated`,
		`/graph report "unterminated`,
		`/graph neighbors "unterminated`,
		`/policy check "unterminated`,
		`/unknowncmd "unterminated`,
	}
	for _, raw := range malformed {
		app.Toast = ""
		app.ToastErr = false
		_, cmd := app.ExecuteSlashCommand(raw)
		if cmd != nil {
			t.Fatalf("%s returned non-nil cmd on malformed quote", raw)
		}
		if !app.ToastErr || app.Toast == "" {
			t.Fatalf("%s did not set error toast (toast=%q err=%v)", raw, app.Toast, app.ToastErr)
		}
	}
	if len(svc.runner.calls) != 0 || len(svc.execCalls) != 0 {
		t.Fatalf("malformed quotes triggered execution: runner=%+v exec=%+v", svc.runner.calls, svc.execCalls)
	}
}

func TestRegressionCrossLaneCancelIsolationAndQuitCancels(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	svc.runner.blockCh = make(chan struct{})
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})

	// 1. Start blocking command in cmdReq lane.
	_, cmd1 := app.ExecuteSlashCommand("/doctor")
	done1 := make(chan tea.Msg, 1)
	go func() { done1 <- cmd1() }()

	// 2. Supersede from inspectReq lane (runGraphImpact).
	_, cmd2 := app.runGraphImpact("Verify", "callers", 2)
	done2 := make(chan tea.Msg, 1)
	go func() { done2 <- cmd2() }()

	// Lane 1 should cancel immediately; delivering its late Cancelled msg must NOT clear Busy or cancelCmd of lane 2!
	select {
	case msg1 := <-done1:
		app.Update(msg1)
	case <-time.After(2 * time.Second):
		t.Fatal("superseded lane 1 did not cancel")
	}
	if !app.Busy || app.cancelCmd == nil {
		t.Fatalf("stale Cancelled msg from lane 1 clobbered active lane 2: busy=%v cancelCmd=%v", app.Busy, app.cancelCmd != nil)
	}

	// 3. Quitting via /quit cancels the active lane 2 child process and returns tea.Quit!
	_, quitCmd := app.ExecuteSlashCommand("/quit")
	if quitCmd == nil {
		t.Fatal("/quit must return tea.Quit")
	}
	select {
	case msg2 := <-done2:
		gm, ok := msg2.(GraphInspectMsg)
		if !ok || !gm.Cancelled {
			t.Fatalf("expected cancelled GraphInspectMsg on /quit, got %+v", msg2)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("/quit left active command orphaned without cancelling")
	}
}

func TestRegressionConfirmPreviewPropagatesErrorAndCancels(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	svc.runner.isErr = true
	svc.runner.output = "nothing to undo"
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})

	_, cmd := app.ExecuteSlashCommand("/undo")
	if cmd == nil {
		t.Fatal("expected previewUndo cmd")
	}
	app.Update(cmd())
	if app.Overlay != OverlayNone || app.Confirm != nil {
		t.Fatalf("failed undo --dry-run must NOT open confirm modal: overlay=%d confirm=%+v", app.Overlay, app.Confirm)
	}
	if !app.ToastErr || !strings.Contains(app.Toast, "nothing to undo") {
		t.Fatalf("expected error toast for failed dry-run, got toast=%q err=%v", app.Toast, app.ToastErr)
	}

	// Esc cancels an in-flight previewGC cleanly.
	svc.runner.isErr = false
	svc.runner.output = ""
	svc.runner.blockCh = make(chan struct{})
	_, gcCmd := app.ExecuteSlashCommand("/gc")
	done := make(chan tea.Msg, 1)
	go func() { done <- gcCmd() }()
	app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	select {
	case msg := <-done:
		app.Update(msg)
		if app.Overlay != OverlayNone || app.Busy {
			t.Fatalf("cancelled previewGC left overlay=%d busy=%v", app.Overlay, app.Busy)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("previewGC did not cancel on Esc")
	}
}

func TestRegressionDashDashAndTrailArgsAndOverlayFocusAndSmallSize(t *testing.T) {
	t.Parallel()

	svc := newFakeService()
	app := New(svc, Options{StartWorkspace: WsHub, Width: 120, Height: 32})

	// #13: "--" before positional user args (leading-dash values cannot be interpreted as flags).
	_, cmd := app.ExecuteSlashCommand("/remember --not-a-flag")
	cmd()
	if call, _ := svc.runner.lastCall(); !strings.Contains(strings.Join(call.Args, " "), "remember -- --not-a-flag") {
		t.Fatalf("/remember args missing '--': %v", call.Args)
	}

	_, cmd = app.runGraphImpact("-weirdSym", "callers", 2)
	cmd()
	if call, _ := svc.runner.lastCall(); !strings.HasSuffix(strings.Join(call.Args, " "), "impact --direction callers --depth 2 -- -weirdSym") {
		t.Fatalf("runGraphImpact args missing '--': %v", call.Args)
	}

	// #19: /trail review|gate|stack forwards supplied ID even when app.Trails is empty.
	for _, sub := range []string{"review", "gate", "stack"} {
		_, cmd = app.ExecuteSlashCommand("/trail " + sub + " tr-42")
		if cmd == nil {
			t.Fatalf("/trail %s tr-42 returned nil cmd", sub)
		}
		app.Update(cmd())
		if call, _ := svc.runner.lastCall(); strings.Join(call.Args, " ") != "trail "+sub+" tr-42" {
			t.Fatalf("/trail %s tr-42 invoked %v", sub, call.Args)
		}
	}

	// #15: Opening an overlay clears Omnibar.Focused; blocking overlays win in RenderStatusBar;
	// closing back to Hub restores Omnibar.Focused = true.
	app.SwitchWorkspace(WsHub)
	if !app.Omnibar.Focused {
		t.Fatal("expected Hub omnibar focused")
	}
	app.openAgentLauncherPicker()
	if app.Omnibar.Focused {
		t.Fatal("opening QuickPicker must clear Omnibar.Focused")
	}
	app.Omnibar.Focused = true // simulate stale focus -> blocking overlay still wins in statusbar
	if bar := RenderStatusBar(app); !strings.Contains(bar, "enter launch") {
		t.Fatalf("status bar should prioritize OverlayQuickPicker over omnibar, got %q", bar)
	}
	app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if app.Overlay != OverlayNone || !app.Omnibar.Focused {
		t.Fatalf("closing overlay back to Hub should restore omnibar focus: overlay=%d focused=%v", app.Overlay, app.Omnibar.Focused)
	}

	// #21: True watermark step count shown in Hub sidebar & System Attribution.
	app.Steps = []Step{{Seq: 2, Prompt: "two"}, {Seq: 1, Prompt: "one"}}
	app.Watermark.StepCount = 350
	app.SidebarOpen = true
	if hubView := app.View(); !strings.Contains(hubView, "Steps     350") {
		t.Fatalf("Hub sidebar should show Watermark.StepCount 350:\n%s", hubView)
	}
	app.SwitchWorkspace(WsSystem)
	app.setSubTab(1)
	if sysView := app.View(); !strings.Contains(sysView, "Keyframes    350") {
		t.Fatalf("System Attribution should show Watermark.StepCount 350:\n%s", sysView)
	}

	// #18: Below-minimum terminal shows compact resize notice bounded to w x h, and narrow/short
	// viable terminals clip header/statusbar cleanly to w.
	app.Update(tea.WindowSizeMsg{Width: 38, Height: 10})
	small := app.View()
	smallLines := strings.Split(small, "\n")
	if len(smallLines) > 10 || !strings.Contains(small, "too small") {
		t.Fatalf("expected compact resize notice for 38x10:\n%s", small)
	}
	for _, l := range smallLines {
		if lw := lipgloss.Width(l); lw > 38 {
			t.Fatalf("resize notice line width %d > 38: %q", lw, l)
		}
	}

	app.Update(tea.WindowSizeMsg{Width: 64, Height: 18})
	app.SwitchWorkspace(WsHub)
	app.Toast = "a very long toast notification that would otherwise wrap header line two"
	hdr, _ := RenderHeader(HeaderState{Root: "/tmp/very-long-repository-name", Branch: "main", Workspace: WsHub, Toast: app.Toast, Width: 64}, app.Theme)
	for i, l := range strings.Split(hdr, "\n") {
		if lw := lipgloss.Width(l); lw > 64 {
			t.Fatalf("header line %d width %d > 64: %q", i+1, lw, l)
		}
	}
	if sw := lipgloss.Width(RenderStatusBar(app)); sw > 64 {
		t.Fatalf("status bar width %d > 64", sw)
	}
}
