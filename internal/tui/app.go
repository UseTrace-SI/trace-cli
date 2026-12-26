package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/otel"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	_ "github.com/UseTrace-SI/trace-cli/internal/tui/background" // before Bubble Tea starts
	tea "github.com/charmbracelet/bubbletea"
)

const (
	minViableWidth  = 60
	minViableHeight = 16
)

// Options configures initial App construction.
type Options struct {
	ThemeName        string
	StartWorkspace   Workspace
	Width            int
	Height           int
	DisableFocusInit bool
	Version          string
}

// App is the root Bubble Tea model for the Unified Trace TUI Command Center.
// Every style, state field, and async request ID lives on the App instance
// (zero mutable package globals), making it 100% safe for parallel tests.
type App struct {
	Svc      Service
	Theme    Theme
	Registry *CommandRegistry
	Omnibar  Omnibar

	Version       string
	Root          string
	Branch        string
	Width         int
	Height        int
	Workspace     Workspace
	LastWorkspace Workspace
	SubTab        [workspaceCount]int
	Pane          int // 0=left, 1=right

	// Overlay stack
	Overlay       OverlayKind
	OverlayScroll int
	Form          *FormModal
	Confirm       *ConfirmModal
	Picker        *QuickPicker
	Account       accountPanel

	// Repository snapshot & watermark
	Watermark     Watermark
	Uninitialized bool
	StepLimit     int
	HasMoreSteps  bool
	Steps         []Step
	ActiveAgents  []ActiveAgent
	SessionCount  int
	OpenFindings  int
	CompanionInfo companions.Report
	SyncInfo      SyncInfo
	StatsInfo     StatsInfo
	RepoFiles     []string

	// Hub state
	Stream       []StreamEntry
	StreamScroll int
	SearchCursor int
	SidebarOpen  bool

	// Timeline state
	StepCursor     int
	pinnedStep     int64 // a selected step outside of the loaded list, or 0
	DetailSeq      int64
	DetailText     string
	DetailMessages string
	DiffText       string
	ChangedFiles   []string
	SessionTrees   []*otel.SessionNode
	SessionCursor  int
	OplogEntries   []oplog.Entry
	OplogCursor    int

	// Filter state (Timeline / Brain / Graph)
	FilterActive bool
	FilterInput  TextInput
	FilterQuery  string

	// Trails state
	Trails        []TrailItem
	Findings      []FindingItem
	Evals         []EvalItem
	TrailCursor   int
	FindingCursor int

	// Brain state
	BrainQuery      string
	BrainCtx        companions.MemoryContext
	BrainCursor     int
	BrainPaneOutput string

	// Graph state
	GraphQuery      string
	GraphCtx        companions.CodeContext
	GraphCursor     int
	ImpactSymbol    string
	ImpactDirection string
	ImpactDepth     int
	ImpactOutput    string
	GraphChangesOut string
	AuditCursor     int
	GraphAuditOut   string

	// System state
	Agents         []AgentRow
	ConfigSwitches []ConfigSwitch
	OTLPEndpoint   string
	DoctorChecks   []DoctorCheck
	SystemCursor   int

	// Rewind / Why / Command Output state
	WhyPosition   string
	WhyText       string
	RewindSeq     int64
	RewindCode    bool
	RewindUndo    bool
	RewindPlan    string
	RewindPreview string
	CmdTitle      string
	CmdOutput     string

	// Scrolling & mouse layout caches
	RightScroll int
	tabSpans    [workspaceCount][2]int
	subTabSpans [][2]int
	listStart   int
	listMaxRows int

	// Async busy / cancellation / telemetry
	Busy            bool
	BusyLabel       string
	SpinFrame       int
	TickCount       int
	Toast           string
	ToastErr        bool
	cancelCmd       context.CancelFunc
	activeCancelReq uint64
	active          commandClass // of the running command, see activeClass
	activeLabel     string
	quitAsked       bool // quitting was asked for while active changes files

	// Monotonic request IDs per async lane
	reqSeq      uint64
	snapReq     uint64
	detailReq   uint64
	diffReq     uint64
	whyReq      uint64
	rewindReq   uint64
	cmdReq      uint64
	confirmReq  uint64
	searchReq   uint64
	brainReq    uint64
	graphReq    uint64
	inspectReq  uint64
	sessionsReq uint64
	oplogReq    uint64
	trailsReq   uint64
	systemReq   uint64
}

// New constructs a new App wired to svc.
func New(svc Service, opts Options) *App {
	w, h := opts.Width, opts.Height
	if w <= 0 {
		w = 104
	}
	if h <= 0 {
		h = 32
	}
	var root, branch string
	var uninit bool
	var cobraCmds []CobraCmdMeta
	if svc != nil {
		root = svc.RepoRoot()
		branch = svc.Branch()
		uninit = svc.Uninitialized()
		cobraCmds = svc.CobraCommands()
	}

	ws := opts.StartWorkspace
	if ws < 0 || ws >= workspaceCount {
		ws = WsHub
	}

	app := &App{
		Svc:             svc,
		Theme:           ThemeByName(opts.ThemeName),
		Registry:        NewCommandRegistry(cobraCmds),
		Version:         opts.Version,
		Root:            root,
		Branch:          branch,
		Width:           w,
		Height:          h,
		Workspace:       ws,
		LastWorkspace:   WsTimeline,
		Uninitialized:   uninit,
		StepLimit:       DefaultStepLimit,
		ImpactDirection: "callers",
		ImpactDepth:     2,
	}
	if ws == WsHub && !opts.DisableFocusInit {
		app.Omnibar.Focused = true
	}
	if uninit {
		app.Toast = "not recording here yet; type /init"
	}
	return app
}

func (a *App) nextReq() uint64 {
	a.reqSeq++
	return a.reqSeq
}

// Init kicks off initial snapshot load, repo file index, companion probe, and tick timer.
func (a *App) Init() tea.Cmd {
	if a.Svc == nil {
		return tickCmd()
	}
	cmds := []tea.Cmd{
		tickCmd(),
		loadRepoFilesCmd(a.Svc, a.nextReq()),
		probeCompanionCapsCmd(a.Svc, a.nextReq()),
	}
	a.snapReq = a.nextReq()
	cmds = append(cmds, loadSnapshotCmd(a.Svc, a.snapReq, a.Watermark, a.StepLimit, false, true))
	return tea.Batch(cmds...)
}

// FilteredSteps returns steps matching FilterQuery.
func (a *App) FilteredSteps() []Step {
	q := strings.ToLower(strings.TrimSpace(a.FilterQuery))
	if q == "" {
		return a.Steps
	}
	var out []Step
	for _, s := range a.Steps {
		if strings.Contains(strings.ToLower(s.Prompt), q) ||
			strings.Contains(strings.ToLower(s.Agent), q) ||
			strings.Contains(strings.ToLower(s.Tag), q) ||
			strings.Contains(fmt.Sprintf("%d", s.Seq), q) {
			out = append(out, s)
		}
	}
	return out
}

func (a *App) contextState() ContextState {
	selStep := a.selectedStepSeq()
	var selSym string
	if len(a.GraphCtx.Symbols) > 0 {
		idx := min(max(0, a.GraphCursor), len(a.GraphCtx.Symbols)-1)
		selSym = a.GraphCtx.Symbols[idx].Name
	}
	return ContextState{
		Workspace:      a.Workspace,
		Uninitialized:  a.Uninitialized,
		SyncConfigured: a.SyncInfo.Configured,
		SyncExpired:    a.SyncInfo.Expired,
		PendingSync:    a.SyncInfo.Pending,
		BrainStatus:    a.CompanionInfo.Brain.Status,
		GraphStatus:    a.CompanionInfo.Graph.Status,
		OpenFindings:   a.OpenFindings,
		SelectedStep:   selStep,
		SelectedSymbol: selSym,
	}
}

// Update handles all Bubble Tea messages cleanly and deterministically.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	msg = printableMsg(msg)
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			a.Width = msg.Width
		}
		if msg.Height > 0 {
			a.Height = msg.Height
		}
		return a, nil

	case TickMsg:
		a.TickCount++
		if a.Busy || a.Overlay == OverlayAccount {
			a.SpinFrame = (a.SpinFrame + 1) % len(SpinnerFrames)
		}
		// Incremental watermark poll every ~5s when idle and not inside a blocking modal.
		if a.Svc != nil && a.TickCount%PollEveryTicks == 0 && !a.Busy && a.Overlay == OverlayNone {
			a.snapReq = a.nextReq()
			return a, tea.Batch(
				loadSnapshotCmd(a.Svc, a.snapReq, a.Watermark, a.StepLimit, true, false),
				tickCmd(),
			)
		}
		return a, tickCmd()

	case SnapshotMsg:
		if msg.ReqID != 0 && msg.ReqID < a.snapReq {
			return a, nil // stale response
		}
		if msg.Err != nil {
			// NEVER tea.Quit on transient SQLite busy or loader errors!
			a.Toast = "Refresh error: " + Truncate(msg.Err.Error(), 48)
			a.ToastErr = true
			return a, nil
		}
		a.Watermark = msg.Watermark
		if !msg.Changed {
			return a, nil
		}
		snap := msg.Snapshot
		prevSeq := a.selectedStepSeq()

		a.Steps = snap.Steps
		a.HasMoreSteps = snap.HasMoreSteps
		a.ActiveAgents = snap.ActiveAgents
		a.SessionCount = snap.SessionCount
		a.OpenFindings = snap.OpenFindings
		a.CompanionInfo = snap.Companions
		a.SyncInfo = snap.SyncInfo
		a.StatsInfo = snap.StatsInfo
		a.Uninitialized = snap.Uninitialized
		if snap.Branch != "" {
			a.Branch = snap.Branch
		}
		// NEVER reset RightScroll or StreamScroll on background refresh!
		// Only clamp StepCursor if the list shrank below it.
		vis := a.FilteredSteps()
		if len(vis) == 0 {
			a.StepCursor = 0
		} else if a.StepCursor >= len(vis) {
			a.StepCursor = len(vis) - 1
		}
		// The selection stays on its step when newer ones push it down.
		for i, st := range vis {
			if st.Seq == prevSeq {
				a.StepCursor, a.pinnedStep = i, 0
				break
			}
		}
		newSeq := a.selectedStepSeq()
		if newSeq > 0 && (newSeq != prevSeq || a.DetailSeq != newSeq) {
			a.detailReq = a.nextReq()
			return a, loadStepDetailCmd(a.Svc, a.detailReq, newSeq)
		}
		return a, nil

	case MoreStepsMsg:
		if msg.Err != nil {
			a.Toast = "Load more failed: " + msg.Err.Error()
			a.ToastErr = true
			return a, nil
		}
		// Pages overlap when steps were recorded, or the key was pressed twice.
		loaded := make(map[int64]bool, len(a.Steps))
		for _, st := range a.Steps {
			loaded[st.Seq] = true
		}
		for _, st := range msg.Steps {
			if !loaded[st.Seq] {
				loaded[st.Seq] = true
				a.Steps = append(a.Steps, st)
			}
		}
		a.StepLimit = max(DefaultStepLimit, len(a.Steps))
		a.HasMoreSteps = msg.HasMore
		a.Toast = fmt.Sprintf("Loaded %d steps", len(a.Steps))
		a.ToastErr = false
		return a, nil

	case RepoFilesMsg:
		a.RepoFiles = msg.Files
		return a, nil

	case CompanionCapsMsg:
		a.Registry.SetCompanions(msg.BrainInstalled, msg.GraphInstalled, msg.BrainTools, msg.GraphTools)
		return a, nil

	case StepDetailMsg:
		if msg.ReqID != 0 && msg.ReqID < a.detailReq {
			return a, nil
		}
		if msg.Err != nil {
			a.DetailSeq = msg.Seq
			a.DetailText = fmt.Sprintf("error loading step #%d: %v", msg.Seq, msg.Err)
			a.DetailMessages, a.DiffText, a.ChangedFiles = "", "", nil
			return a, nil
		}
		changed := a.DetailSeq != msg.Seq
		a.DetailSeq = msg.Seq
		a.DetailText = msg.Detail.Detail
		a.DetailMessages = msg.Detail.Messages
		a.DiffText = msg.Detail.Diff
		a.ChangedFiles = msg.Detail.Files
		if changed {
			a.RightScroll = 0
		}
		return a, nil

	case FullDiffMsg:
		if msg.ReqID != 0 && msg.ReqID < a.diffReq {
			return a, nil
		}
		if msg.Err != nil {
			a.Toast = "Diff failed: " + msg.Err.Error()
			a.ToastErr = true
			return a, nil
		}
		if a.typing() {
			a.Toast = fmt.Sprintf("The diff of #%d is ready; open it again when you are done here", msg.Seq)
			a.ToastErr = false
			return a, nil
		}
		var cmd tea.Cmd
		if a.DetailSeq != msg.Seq {
			// The rest of the pane belongs to another step.
			a.selectStep(msg.Seq)
			a.DetailText, a.DetailMessages, a.ChangedFiles = "", "", nil
			if a.Svc != nil {
				a.detailReq = a.nextReq()
				cmd = loadStepDetailCmd(a.Svc, a.detailReq, msg.Seq)
			}
		}
		a.DetailSeq = msg.Seq
		a.DiffText = msg.Text
		a.openOverlay(OverlayFullDiff)
		return a, cmd

	case WhyResultMsg:
		if msg.ReqID != 0 && msg.ReqID < a.whyReq {
			return a, nil
		}
		a.idle()
		text := msg.Text
		if msg.Err != nil {
			text = fmt.Sprintf("Could not find line: %v", msg.Err)
		}
		a.WhyPosition = msg.Position
		a.WhyText = text
		if msg.IntoHub && a.Workspace == WsHub || a.typing() {
			a.appendStream(StreamEntry{
				Kind:  "context",
				Title: "/why " + msg.Position,
				Body:  strings.TrimSpace(text),
				IsErr: msg.Err != nil,
			})
			return a, nil
		}
		a.openOverlay(OverlayWhyResult)
		return a, nil

	case RewindPreviewMsg:
		if msg.ReqID != 0 && (msg.ReqID != a.rewindReq || a.Overlay != OverlayRewind) {
			return a, nil
		}
		a.idle()
		if msg.Err != nil {
			a.RewindPlan = ""
			a.RewindPreview = fmt.Sprintf("Cannot preview rewind: %v", msg.Err)
			a.openOverlay(OverlayRewind)
			return a, nil
		}
		a.RewindSeq = msg.Preview.Seq
		if a.RewindSeq == 0 {
			a.RewindSeq = msg.Seq
		}
		a.RewindCode = msg.Preview.CodeOnly || msg.CodeOnly
		a.RewindUndo = msg.Preview.Undo || msg.Undo
		a.RewindPlan = msg.Preview.PlanID
		a.RewindPreview = msg.Preview.Text
		a.openOverlay(OverlayRewind)
		return a, nil

	case ConfirmPreviewMsg:
		if msg.ReqID != 0 && msg.ReqID < a.confirmReq {
			return a, nil
		}
		if msg.ReqID == 0 || msg.ReqID == a.activeCancelReq {
			a.Busy = false
			a.BusyLabel = ""
			a.cancelCmd = nil
			a.activeCancelReq = 0
		}
		if msg.Cancelled {
			a.Toast = "Command cancelled"
			a.ToastErr = false
			return a, nil
		}
		if msg.Err != nil {
			a.Toast = Truncate(strings.ReplaceAll(msg.Err.Error(), "\n", " "), 72)
			a.ToastErr = true
			return a, nil
		}
		if a.typing() {
			a.Toast = msg.Title + ": the preview is ready; run it again when you are done here"
			a.ToastErr = false
			return a, nil
		}
		a.Confirm = &ConfirmModal{
			Title:       msg.Title,
			Body:        msg.Body,
			ConfirmCmd:  msg.ConfirmCmd,
			ConfirmArgs: msg.ConfirmArgs,
			Upload:      msg.Upload,
			IntoHub:     msg.IntoHub,
			Reload:      msg.Reload,
		}
		a.openOverlay(OverlayConfirm)
		return a, nil

	case CmdOutputMsg:
		if msg.ReqID != 0 && msg.ReqID < a.cmdReq {
			return a, nil
		}
		if msg.ReqID == 0 || msg.ReqID == a.activeCancelReq {
			a.Busy = false
			a.BusyLabel = ""
			a.cancelCmd = nil
			a.activeCancelReq = 0
		}
		a.CmdTitle = msg.Title
		a.CmdOutput = msg.Output
		if msg.Cancelled {
			a.Toast = "Command cancelled"
			a.ToastErr = false
		} else if msg.Toast != "" {
			a.Toast = msg.Toast
			a.ToastErr = msg.IsErr
		}

		// Route inline pane outputs when requested (e.g. Brain sub-tabs).
		if msg.TargetTab == int(WsBrain) && a.Workspace == WsBrain {
			a.BrainPaneOutput = msg.Output
			a.RightScroll = 0
		} else if busy := a.typing(); msg.IntoHub || busy {
			if busy && !msg.IntoHub {
				a.Toast = strings.TrimSpace(a.Toast + " (output is in 1 Hub)")
			}
			meta := msg.Meta
			if meta == "" {
				if msg.Cancelled {
					meta = "cancelled"
				} else if msg.IsErr {
					meta = "error"
				} else {
					meta = "ok"
				}
			}
			a.appendStream(StreamEntry{
				Kind:  NonEmpty(msg.Kind, "command"),
				Title: msg.Title,
				Meta:  meta,
				Body:  msg.Output,
				IsErr: msg.IsErr,
			})
		} else {
			a.openOverlay(OverlayCmdOutput)
		}
		if msg.Reload && a.Svc != nil {
			return a, a.reloadAllActive()
		}
		return a, nil

	case ExecDoneMsg:
		a.idle()
		if msg.Err != nil {
			a.Toast = msg.Label + " failed"
			a.ToastErr = true
		} else {
			a.Toast = msg.Label + " completed"
			a.ToastErr = false
		}
		if a.Svc != nil {
			return a, a.reloadAllActive()
		}
		return a, nil

	case SearchResultsMsg:
		if msg.ReqID != 0 && msg.ReqID < a.searchReq {
			return a, nil
		}
		a.idle()
		if msg.Err != nil {
			a.appendStream(StreamEntry{
				Kind:  "error",
				Title: NonEmpty(msg.FilePath, msg.Query),
				Body:  msg.Err.Error(),
				IsErr: true,
			})
			return a, nil
		}
		kind := "search"
		title := msg.Query
		if msg.FilePath != "" {
			kind = "file"
			title = "@" + msg.FilePath
			if msg.Query != "" {
				title += " " + msg.Query
			}
		}
		var body strings.Builder
		for _, r := range msg.Results {
			fmt.Fprintf(&body, "  [%-7s] %s\n", r.Source, r.Title)
		}
		notice := msg.Notice
		if notice != "" {
			notice = "Incomplete search. " + notice
			body.WriteString(notice)
		} else if len(msg.Results) == 0 {
			body.WriteString("No matching steps, memories, or symbols found. Try /refresh to update Brain & Graph.")
		}
		a.appendStream(StreamEntry{
			Kind:    kind,
			Title:   title,
			Meta:    msg.Meta,
			Body:    strings.TrimRight(body.String(), "\n"),
			Notice:  notice,
			Results: msg.Results,
		})
		return a, nil

	case BrainContextMsg:
		if msg.ReqID != 0 && msg.ReqID < a.brainReq {
			return a, nil
		}
		a.idle()
		if msg.Err != nil {
			a.Toast = "Brain query failed: " + msg.Err.Error()
			a.ToastErr = true
			return a, nil
		}
		a.BrainCtx = msg.Ctx
		if a.BrainCursor >= len(a.BrainCtx.Memories) {
			a.BrainCursor = max(0, len(a.BrainCtx.Memories)-1)
		}
		return a, nil

	case GraphContextMsg:
		if msg.ReqID != 0 && msg.ReqID < a.graphReq {
			return a, nil
		}
		a.idle()
		if msg.Err != nil {
			a.Toast = "Graph query failed: " + msg.Err.Error()
			a.ToastErr = true
			return a, nil
		}
		a.GraphCtx = msg.Ctx
		if a.GraphCursor >= len(a.GraphCtx.Symbols) {
			a.GraphCursor = max(0, len(a.GraphCtx.Symbols)-1)
		}
		return a, nil

	case GraphInspectMsg:
		if msg.ReqID != 0 && msg.ReqID < a.inspectReq {
			return a, nil
		}
		if msg.ReqID == 0 || msg.ReqID == a.activeCancelReq {
			a.Busy = false
			a.BusyLabel = ""
			a.cancelCmd = nil
			a.activeCancelReq = 0
		}
		if msg.Cancelled {
			a.Toast = "Command cancelled"
			a.ToastErr = false
			return a, nil
		}
		out := msg.Output
		if msg.Err != nil && out == "" {
			out = "error: " + msg.Err.Error()
		}
		switch msg.SubTab {
		case 1:
			a.ImpactSymbol = NonEmpty(msg.Symbol, a.ImpactSymbol)
			if msg.Direction != "" {
				a.ImpactDirection = msg.Direction
			}
			if msg.Depth > 0 {
				a.ImpactDepth = msg.Depth
			}
			a.ImpactOutput = out
		case 2:
			a.GraphChangesOut = out
		case 3:
			a.GraphAuditOut = out
		}
		a.RightScroll = 0
		return a, nil

	case SessionsLoadedMsg:
		if msg.ReqID != 0 && msg.ReqID < a.sessionsReq {
			return a, nil
		}
		if msg.Err != nil {
			a.Toast = "Sessions error: " + msg.Err.Error()
			a.ToastErr = true
			return a, nil
		}
		a.SessionTrees = msg.Trees
		return a, nil

	case OplogLoadedMsg:
		if msg.ReqID != 0 && msg.ReqID < a.oplogReq {
			return a, nil
		}
		if msg.Err != nil {
			a.Toast = "Oplog error: " + msg.Err.Error()
			a.ToastErr = true
			return a, nil
		}
		a.OplogEntries = msg.Entries
		return a, nil

	case TrailsLoadedMsg:
		if msg.ReqID != 0 && msg.ReqID < a.trailsReq {
			return a, nil
		}
		if msg.Err != nil {
			a.Toast = "Trails error: " + msg.Err.Error()
			a.ToastErr = true
			return a, nil
		}
		a.Trails = msg.Trails
		a.Findings = msg.Findings
		a.Evals = msg.Evals
		open := 0
		for _, f := range a.Findings {
			if f.Status == "open" {
				open++
			}
		}
		a.OpenFindings = open
		return a, nil

	case SystemLoadedMsg:
		if msg.ReqID != 0 && msg.ReqID < a.systemReq {
			return a, nil
		}
		if msg.Err != nil {
			a.Toast = "System load error: " + msg.Err.Error()
			a.ToastErr = true
			return a, nil
		}
		a.Agents = msg.Agents
		a.ConfigSwitches = msg.Switches
		a.OTLPEndpoint = msg.OTLPEndpoint
		a.DoctorChecks = msg.Doctor
		a.SyncInfo.NotesOn = msg.NotesEnabled
		return a, nil

	case MutationDoneMsg:
		a.idle()
		a.Toast = msg.Toast
		a.ToastErr = msg.IsErr
		if msg.Reload && a.Svc != nil {
			return a, a.reloadAllActive()
		}
		return a, nil

	case LoginStartedMsg:
		return a.handleLoginStarted(msg)

	case LoginDoneMsg:
		return a.handleLoginDone(msg)

	case ToastMsg:
		a.Toast = msg.Text
		a.ToastErr = msg.IsErr
		return a, nil

	case tea.MouseMsg:
		return a.handleMouse(msg)

	case tea.KeyMsg:
		return a.handleKey(msg)
	}
	return a, nil
}

// View renders the active screen. Home looks like a coding agent's terminal:
// transcript, status line, prompt and key hints. The other workspaces add a
// header with their tabs.
func (a *App) View() string {
	return textutil.Styled(a.view())
}

func (a *App) view() string {
	w, h := a.effectiveSize()
	if w < minViableWidth || h < minViableHeight {
		return a.renderTooSmallNotice(w, h)
	}

	headerStr := ""
	if a.Workspace != WsHub {
		header, tabSpans := RenderHeader(HeaderState{
			Root:          a.Root,
			Branch:        a.Branch,
			Workspace:     a.Workspace,
			Uninitialized: a.Uninitialized,
			SyncInfo:      a.SyncInfo,
			ActiveAgents:  a.ActiveAgents,
			Companions: struct{ Brain, Graph string }{
				Brain: a.CompanionInfo.Brain.Status,
				Graph: a.CompanionInfo.Graph.Status,
			},
			OpenFindings: a.OpenFindings,
			Busy:         a.Busy,
			BusyLabel:    a.BusyLabel,
			SpinFrame:    a.SpinFrame,
			Toast:        a.Toast,
			ToastIsErr:   a.ToastErr,
			Width:        w,
		}, a.Theme)
		a.tabSpans = tabSpans
		headerStr = header + "\n"
	}

	omnibarStr := a.RenderOmnibar(w)
	statusStr := RenderStatusBar(a)

	chrome := strings.Count(headerStr, "\n") + strings.Count(omnibarStr, "\n") + 1 + 1
	bodyH := max(4, h-chrome)

	var body string
	if a.Overlay != OverlayNone {
		// The panel border adds two rows.
		body = a.RenderOverlay(w, bodyH-2)
	} else {
		switch a.Workspace {
		case WsHub:
			body = a.renderHub(w, bodyH)
		case WsTimeline:
			body = a.renderTimeline(w, bodyH)
		case WsTrails:
			body = a.renderTrails(w, bodyH)
		case WsBrain:
			body = a.renderBrain(w, bodyH)
		case WsGraph:
			body = a.renderGraph(w, bodyH)
		case WsSync:
			body = a.renderSync(w, bodyH)
		case WsSystem:
			body = a.renderSystem(w, bodyH)
		}
	}

	// A line wider than the terminal would wrap and push the prompt off screen.
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		lines[i] = TruncateANSI(line, w)
	}
	body = strings.Join(lines, "\n")

	return headerStr + body + "\n" + omnibarStr + "\n" + statusStr
}

func (a *App) renderTooSmallNotice(w, h int) string {
	th := a.Theme
	lines := []string{
		th.Brand.Render("TRACE") + " " + th.Title.Render(Truncate("Terminal too small", max(1, w-8))),
		th.Dim.Render(Truncate(fmt.Sprintf("Current: %dx%d · Minimum: %dx%d", w, h, minViableWidth, minViableHeight), max(1, w))),
		th.Dim.Render(Truncate("Resize terminal or press Ctrl+C / q to quit.", max(1, w))),
	}
	if h < len(lines) {
		lines = lines[:max(1, h)]
	}
	for i := range lines {
		lines[i] = TruncateANSI(lines[i], max(1, w))
	}
	return strings.Join(lines, "\n")
}

func (a *App) effectiveSize() (int, int) {
	w, h := a.Width, a.Height
	if w <= 0 {
		w = 104
	}
	if h <= 0 {
		h = 32
	}
	return w, h
}

// TabSpans returns the measured [start, end) columns of all 7 header tabs.
func (a *App) TabSpans() [workspaceCount][2]int {
	// Ensure spans are freshly calculated even if View() hasn't run yet.
	w, _ := a.effectiveSize()
	_, spans := RenderHeader(HeaderState{
		Root:      a.Root,
		Branch:    a.Branch,
		Workspace: a.Workspace,
		Width:     w,
	}, a.Theme)
	return spans
}

func (a *App) selectedStepSeq() int64 {
	if a.pinnedStep != 0 {
		return a.pinnedStep
	}
	vis := a.FilteredSteps()
	if len(vis) == 0 {
		return 0
	}
	idx := min(max(0, a.StepCursor), len(vis)-1)
	return vis[idx].Seq
}

func (a *App) reloadAllActive() tea.Cmd {
	if a.Svc == nil {
		return nil
	}
	a.snapReq = a.nextReq()
	cmds := []tea.Cmd{
		loadSnapshotCmd(a.Svc, a.snapReq, a.Watermark, a.StepLimit, false, true),
	}
	switch a.Workspace {
	case WsTimeline:
		if a.SubTab[WsTimeline] == 1 {
			a.sessionsReq = a.nextReq()
			cmds = append(cmds, loadSessionsCmd(a.Svc, a.sessionsReq))
		} else if a.SubTab[WsTimeline] == 2 {
			a.oplogReq = a.nextReq()
			cmds = append(cmds, loadOplogCmd(a.Svc, a.oplogReq))
		}
	case WsTrails:
		a.trailsReq = a.nextReq()
		cmds = append(cmds, loadTrailsCmd(a.Svc, a.trailsReq))
	case WsBrain:
		a.brainReq = a.nextReq()
		cmds = append(cmds, loadBrainCmd(a.Svc, a.brainReq, a.BrainQuery))
	case WsGraph:
		a.graphReq = a.nextReq()
		cmds = append(cmds, loadGraphCmd(a.Svc, a.graphReq, a.GraphQuery))
	case WsSystem, WsSync:
		a.systemReq = a.nextReq()
		cmds = append(cmds, loadSystemCmd(a.Svc, a.systemReq))
	}
	return tea.Batch(cmds...)
}
