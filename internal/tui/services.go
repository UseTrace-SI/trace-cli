package tui

import (
	"context"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/otel"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	tea "github.com/charmbracelet/bubbletea"
)

// Workspace identifies one of the 7 top-level TUI workspaces.
type Workspace int

const (
	WsHub Workspace = iota
	WsTimeline
	WsTrails
	WsBrain
	WsGraph
	WsSync
	WsSystem
	workspaceCount
)

// Step is a recorded keyframe shown in the Timeline and Hub.
type Step struct {
	Seq       int64
	Agent     string
	Prompt    string
	Tag       string
	CreatedAt int64
}

// StepDetail holds the hydrated right-pane details for one keyframe.
type StepDetail struct {
	Seq      int64
	Detail   string
	Diff     string
	Files    []string
	Messages string
}

// ActiveAgent represents an in-flight coding agent session.
type ActiveAgent struct {
	ID        string
	Agent     string
	Worktree  string
	StartedAt int64
}

// SyncInfo summarizes cloud sync, authentication, and daemon state.
type SyncInfo struct {
	TargetID   string // opaque identifier for the saved endpoint, project, mode and connection
	Configured bool
	Endpoint   string
	Remote     string
	Mode       string
	Device     bool
	AutoSync   bool
	Paused     bool
	Expired    bool
	ExpiresAt  int64
	Pending    int64
	PendingErr string // why Pending is not known
	Health     syncclient.Health
	DaemonUp   bool
	NotesOn    bool
}

// AgentAttr holds per-agent AI attribution counts.
type AgentAttr struct {
	Agent        string
	Sessions     int64
	Turns        int64
	Ops          int64
	FilesTouched int64
	TokensIn     int64
	TokensOut    int64
}

// Attribution summarizes local AI code attribution.
type Attribution struct {
	AttributedOps   int64
	UnattributedOps int64
	AgentFiles      int64
	TotalFiles      int64
	AIPercent       float64
	ByAgent         []AgentAttr
}

// StatsInfo holds repository counters and attribution.
type StatsInfo struct {
	Turns            int64
	Ops              int64
	TokensIn         int64
	TokensOut        int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	CostUSD          float64
	StorageBytes     int64
	Attribution      *Attribution
}

// TrailItem describes one named trail.
type TrailItem struct {
	ID           string
	Title        string
	Kind         string
	Goal         string
	Status       string
	BaseStep     int64
	HeadStep     int64
	OpenFindings int
	CreatedAt    int64
	UpdatedAt    int64
}

// FindingItem describes a review finding attached to a trail.
type FindingItem struct {
	TrailID   string
	FindingID string
	Severity  string
	Summary   string
	File      string
	Line      int
	Status    string
	Rule      string
	Agent     string
}

// EvalItem describes a recorded trail eval run.
type EvalItem struct {
	ID         string
	TrailID    string
	Name       string
	Status     string
	ExitCode   int
	DurationMs int64
	Command    string
	Head       string
	Required   bool
	CreatedAt  int64
}

// AgentRow describes an installed/configured coding agent integration.
type AgentRow struct {
	Name       string
	Kind       string
	Detected   bool
	Configured bool
	Paused     bool
	CanLaunch  bool
}

// ConfigSwitch describes a boolean repository setting in `trace config`.
type ConfigSwitch struct {
	Key   string
	Desc  string
	Value bool
}

// DoctorCheck describes one diagnostic check from `trace doctor`.
type DoctorCheck struct {
	Name   string
	OK     bool
	Detail string
}

// UnifiedResult is a selectable hit returned by parallel search across History, Brain, and Graph.
type UnifiedResult struct {
	Source string // "history", "memory", "code"
	Kind   string // "turn", "memory", "symbol"
	ID     string
	Title  string
	Detail string
	Step   int64
	Path   string
	Line   int
	Symbol string
}

// RewindPreview holds the verified dry-run plan for a safe rewind.
type RewindPreview struct {
	Seq      int64
	CodeOnly bool
	Undo     bool
	PlanID   string
	Files    []string
	Text     string
}

// Watermark captures lightweight DB and file-state version markers so background
// ticks avoid full reloads and directory walks when nothing has changed.
type Watermark struct {
	SyncTargetID  string
	DataVersion   int64
	DBModTime     int64
	DBSize        int64
	WALModTime    int64
	WALSize       int64
	MaxSeq        int64
	StepCount     int64
	SessionCount  int
	ActiveAgents  int
	OpenFindings  int
	PendingSync   int64
	DaemonUp      bool
	CompUpdatedAt int64
	Uninitialized bool
	Branch        string
}

// Snapshot is a full bounded repository snapshot loaded when the watermark advances.
type Snapshot struct {
	Steps         []Step
	HasMoreSteps  bool
	ActiveAgents  []ActiveAgent
	SessionCount  int
	OpenFindings  int
	Companions    companions.Report
	SyncInfo      SyncInfo
	StatsInfo     StatsInfo
	Branch        string
	Uninitialized bool
}

// CobraCmdMeta is a read-only descriptor auto-discovered from root.Commands().
type CobraCmdMeta struct {
	Path  string // e.g. "trail create" or "policy check"
	Use   string // e.g. "create"
	Short string
}

// CompanionTool describes a command exposed by trace-brain or trace-graph.
type CompanionTool struct {
	Binary   string // "trace-brain" or "trace-graph"
	Name     string // e.g. "/brain remember"
	Usage    string // e.g. "/brain remember <note>"
	Category string // "brain" or "graph"
	Desc     string
	Args     []string
}

// StreamEntry is one card rendered in the Hub activity stream.
type StreamEntry struct {
	Kind    string // "command", "context", "file", "shell", "info", "error", "search"
	Title   string
	Meta    string
	Body    string
	IsErr   bool
	Notice  string
	Results []UnifiedResult
}

// RunResult is the redacted, size-capped output from SafeRunner.
type RunResult struct {
	Title     string
	Output    string
	IsErr     bool
	Cancelled bool
	Truncated bool
	ElapsedMs int64
}

// Runner executes Trace CLI, companion binaries, and system shell commands
// with process-group isolation, output caps, redaction, and cancellation.
type Runner interface {
	RunBinary(ctx context.Context, root, binary string, args []string) RunResult
	RunShell(ctx context.Context, root, cmdLine string) RunResult
	ProbeCapabilities(ctx context.Context, root, binary string) (installed bool, tools []CompanionTool)
}

// Service decouples internal/tui from internal/cli so every workspace, palette,
// and overlay is 100% unit-testable with fakes and has zero circular imports.
type Service interface {
	RepoRoot() string
	Branch() string
	Uninitialized() bool

	LoadWatermark(ctx context.Context) (Watermark, error)
	LoadSnapshot(ctx context.Context, stepLimit int) (Snapshot, error)
	LoadSteps(ctx context.Context, limit, offset int) ([]Step, bool, error)
	LoadStepDetail(ctx context.Context, seq int64) (StepDetail, error)
	LoadStepDiff(ctx context.Context, seq int64) (string, error)
	LoadRepoFiles(ctx context.Context) ([]string, error)
	LoadSessions(ctx context.Context, limit int) ([]*otel.SessionNode, error)
	LoadOplog(ctx context.Context, limit int) ([]oplog.Entry, error)
	LoadTrails(ctx context.Context) ([]TrailItem, []FindingItem, []EvalItem, error)
	LoadSystem(ctx context.Context) ([]AgentRow, []ConfigSwitch, string, []DoctorCheck, error)

	SearchUnified(ctx context.Context, query, filePath string, limit int) (results []UnifiedResult, notice string, err error)
	QueryBrain(ctx context.Context, query string, limit int) (companions.MemoryContext, error)
	QueryGraph(ctx context.Context, query string, limit int) (companions.CodeContext, error)
	PreviewRewind(ctx context.Context, seq int64, codeOnly, undo bool) (RewindPreview, error)
	LookupWhy(ctx context.Context, pos string) (string, error)

	ToggleConfig(ctx context.Context, key string, on bool) error
	SetOTLPEndpoint(ctx context.Context, val string) error
	ToggleAgent(ctx context.Context, name string, enable bool) error
	UpdateFindingStatus(ctx context.Context, trailID, findingID, status string) error
	CopyToClipboard(text string) error

	// StartLogin begins a browser sign-in for this computer, or for this
	// repository only.
	StartLogin(ctx context.Context, project bool) (LoginFlow, error)
	OpenURL(target string) bool

	InteractiveExec(args ...string) tea.Cmd
	Runner() Runner
	CobraCommands() []CobraCmdMeta
}
