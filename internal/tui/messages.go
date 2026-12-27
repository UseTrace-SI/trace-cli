package tui

import (
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/otel"
)

// SpinnerFrames are the Braille spinner glyphs for active async work.
var SpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// TickMsg drives spinner animation and incremental background watermark checks.
type TickMsg time.Time

// SnapshotMsg delivers either a watermark-only no-op or an updated repository snapshot.
// Transient errors are surfaced as non-fatal toasts and NEVER quit the TUI.
type SnapshotMsg struct {
	ReqID      uint64
	Background bool
	Changed    bool
	Watermark  Watermark
	Snapshot   Snapshot
	Err        error
}

// MoreStepsMsg appends additional paged steps to the Timeline workspace.
type MoreStepsMsg struct {
	ReqID   uint64
	Steps   []Step
	HasMore bool
	Err     error
}

// RepoFilesMsg carries the repository's indexed file list for @file completion.
type RepoFilesMsg struct {
	ReqID uint64
	Files []string
}

// StepDetailMsg carries the hydrated prompt, reasoning, files, messages, and diff for one step.
type StepDetailMsg struct {
	ReqID  uint64
	Seq    int64
	Detail StepDetail
	Err    error
}

// FullDiffMsg opens or refreshes the full-screen colorized diff overlay.
type FullDiffMsg struct {
	ReqID uint64
	Seq   int64
	Text  string
	Err   error
}

// WhyResultMsg delivers line provenance output from `trace why`.
type WhyResultMsg struct {
	ReqID    uint64
	Position string
	Text     string
	IntoHub  bool
	Err      error
}

// RewindPreviewMsg delivers a dry-run rewind plan including its 64-char PlanID.
type RewindPreviewMsg struct {
	ReqID    uint64
	Seq      int64
	CodeOnly bool
	Undo     bool
	Preview  RewindPreview
	Err      error
}

// CmdOutputMsg delivers redacted output from SafeRunner (CLI, companion, or !shell).
type CmdOutputMsg struct {
	ReqID     uint64
	Title     string
	Kind      string // "command", "shell", "context"
	Meta      string
	Output    string
	Reload    bool
	Toast     string
	IsErr     bool
	Cancelled bool
	IntoHub   bool
	TargetTab int // optional: -1 means output drawer / Hub card
}

// ExecDoneMsg fires when an interactive tea.ExecProcess finishes and returns to TUI.
type ExecDoneMsg struct {
	Label string
	Err   error
}

// SearchResultsMsg delivers unified parallel search hits across History, Brain, and Graph.
type SearchResultsMsg struct {
	ReqID    uint64
	Query    string
	FilePath string
	Results  []UnifiedResult
	Notice   string
	Meta     string
	Err      error
}

// BrainContextMsg delivers memories loaded for the Brain workspace.
type BrainContextMsg struct {
	ReqID uint64
	Ctx   companions.MemoryContext
	Err   error
}

// GraphContextMsg delivers symbols and relations loaded for the Graph workspace.
type GraphContextMsg struct {
	ReqID uint64
	Ctx   companions.CodeContext
	Err   error
}

// GraphInspectMsg delivers def/neighbors/impact/audit text for the Graph workspace.
type GraphInspectMsg struct {
	ReqID     uint64
	SubTab    int
	Symbol    string
	Direction string
	Depth     int
	Title     string
	Output    string
	Cancelled bool
	Err       error
}

// SessionsLoadedMsg delivers parent->child session trees with waterfall spans.
type SessionsLoadedMsg struct {
	ReqID uint64
	Trees []*otel.SessionNode
	Err   error
}

// OplogLoadedMsg delivers recent local operation log entries.
type OplogLoadedMsg struct {
	ReqID   uint64
	Entries []oplog.Entry
	Err     error
}

// TrailsLoadedMsg delivers trails, findings, and evals for the Trails workspace.
type TrailsLoadedMsg struct {
	ReqID    uint64
	Trails   []TrailItem
	Findings []FindingItem
	Evals    []EvalItem
	Err      error
}

// SystemLoadedMsg delivers agents, repo switches, OTLP endpoint, and doctor checks.
type SystemLoadedMsg struct {
	ReqID        uint64
	Agents       []AgentRow
	Switches     []ConfigSwitch
	OTLPEndpoint string
	Doctor       []DoctorCheck
	NotesEnabled bool
	Err          error
}

// CompanionCapsMsg delivers lazily-probed Brain & Graph availability and capabilities.
type CompanionCapsMsg struct {
	ReqID          uint64
	BrainInstalled bool
	GraphInstalled bool
	BrainTools     []CompanionTool
	GraphTools     []CompanionTool
}

// ConfirmPreviewMsg delivers a dry-run preview (e.g. gc --dry-run, undo --dry-run)
// before the user confirms executing the real mutating command.
type ConfirmPreviewMsg struct {
	ReqID       uint64
	Title       string
	Body        string
	ConfirmCmd  string
	ConfirmArgs []string
	Upload      bool // require an explicit y, never Enter
	IntoHub     bool
	Reload      bool
	Cancelled   bool
	Err         error
}

// MutationDoneMsg reports completion of an inline mutation (config toggle, agent toggle, finding triage).
type MutationDoneMsg struct {
	ReqID  uint64
	Toast  string
	IsErr  bool
	Reload bool
}

// ToastMsg displays a non-fatal status notification.
type ToastMsg struct {
	Text  string
	IsErr bool
}
