package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	mcpserver "github.com/UseTrace-SI/trace-cli/internal/mcp"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/restore"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
	"github.com/aymanbagabas/go-osc52/v2"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
)

const (
	tuiTabTimeline = 0
	tuiTabBrain    = 1
	tuiTabGraph    = 2
	tuiTabSync     = 3
	tuiTabStats    = 4
)

const (
	tuiModeNormal    = 0
	tuiModeFullDiff  = 2
	tuiModeWhyInput  = 3
	tuiModeWhyResult = 4
	tuiModeFilter    = 5
	tuiModeRewind    = 6
	tuiModeSlash     = 7
	tuiModeCmdOutput = 8
	tuiModeHelp      = 9
)

const (
	tuiPaneLeft  = 0
	tuiPaneRight = 1
)

type tuiSlashCmd struct {
	name     string // e.g. "/push"
	usage    string // e.g. "/push" or "/why <file:line>"
	category string // e.g. "sync", "auth", "history", "brain", "graph", "view", "system"
	desc     string
}

var tuiSlashCommands = []tuiSlashCmd{
	// Sync & Auth (Droid-style connection lifecycle)
	{name: "/login", usage: "/login", category: "auth", desc: "Sign in to connect this computer to Trace"},
	{name: "/logout", usage: "/logout", category: "auth", desc: "Revoke server token and clear saved login"},
	{name: "/whoami", usage: "/whoami", category: "auth", desc: "Verify live connection, device, and expiry"},
	{name: "/push", usage: "/push", category: "sync", desc: "Refresh context and upload local history now"},
	{name: "/pull", usage: "/pull <dir>", category: "sync", desc: "Recover synced history into a fresh checkout"},
	{name: "/sync", usage: "/sync", category: "sync", desc: "Open Sync & Auth panel"},
	{name: "/sync-preview", usage: "/sync-preview", category: "sync", desc: "Preview upload scope & redaction (dry-run)"},
	{name: "/auto-sync", usage: "/auto-sync on|off", category: "sync", desc: "Enable or disable background uploads for this repo"},

	// History, Blame & Time-Travel
	{name: "/why", usage: "/why <file:line>", category: "history", desc: "Rewrite-proof blame from line to prompt"},
	{name: "/show", usage: "/show [step]", category: "history", desc: "Show prompt, reasoning, symbols, and diff for a step"},
	{name: "/diff", usage: "/diff", category: "history", desc: "Open full colorized diff of selected step"},
	{name: "/rewind", usage: "/rewind [step]", category: "history", desc: "Safe dry-run rewind preview (full or code-only)"},
	{name: "/rewind-code", usage: "/rewind-code [step]", category: "history", desc: "Preview decoupled code-only rewind (preserves chat)"},
	{name: "/rewind-undo", usage: "/rewind-undo [safety-step]", category: "history", desc: "Preview undo for a completed or interrupted rewind"},
	{name: "/fork", usage: "/fork [step]", category: "history", desc: "Branch a saved step into a separate Git worktree"},
	{name: "/export-pr", usage: "/export-pr", category: "history", desc: "Generate redacted GitHub PR Markdown summary"},
	{name: "/copy", usage: "/copy", category: "history", desc: "Copy active step, memory, symbol, or output to clipboard"},
	{name: "/filter", usage: "/filter <text>", category: "history", desc: "Filter steps, memories, or symbols"},
	{name: "/clear", usage: "/clear", category: "history", desc: "Clear active filter and notifications"},

	// Brain & Graph
	{name: "/brain", usage: "/brain [query]", category: "brain", desc: "Open Brain tab or search memories"},
	{name: "/remember", usage: "/remember <note>", category: "brain", desc: "Save a redacted manual memory in Trace Brain"},
	{name: "/brain-facts", usage: "/brain-facts", category: "brain", desc: "List active temporal facts in Trace Brain"},
	{name: "/brain-stale", usage: "/brain-stale", category: "brain", desc: "Cross-check Brain facts against Graph for drift"},
	{name: "/brain-export", usage: "/brain-export", category: "brain", desc: "Export redacted Brain memories & facts as Markdown"},
	{name: "/graph", usage: "/graph [query]", category: "graph", desc: "Open Graph tab or search symbols"},
	{name: "/graph-report", usage: "/graph-report", category: "graph", desc: "Build self-contained offline HTML architecture report"},

	// Navigation & System
	{name: "/stream", usage: "/stream", category: "view", desc: "Return to coding-agent composer stream"},
	{name: "/sidebar", usage: "/sidebar", category: "view", desc: "Toggle right-side Context sidebar (Ctrl+B)"},
	{name: "/timeline", usage: "/timeline", category: "view", desc: "Switch to Timeline view"},
	{name: "/stats", usage: "/stats", category: "view", desc: "Open AI Attribution & Stats view"},
	{name: "/stats-ai", usage: "/stats-ai", category: "view", desc: "Print detailed per-agent AI attribution report"},
	{name: "/enable", usage: "/enable", category: "system", desc: "Enable Trace recording and automatic sync"},
	{name: "/disable", usage: "/disable", category: "system", desc: "Pause Trace recording and automatic uploads"},
	{name: "/refresh", usage: "/refresh", category: "system", desc: "Re-index Brain memories and Graph symbols"},
	{name: "/doctor", usage: "/doctor", category: "system", desc: "Diagnose hooks, daemon, spool, and redaction"},
	{name: "/agents", usage: "/agents", category: "system", desc: "List detected and enabled AI coding agents"},
	{name: "/init", usage: "/init", category: "system", desc: "Initialize Trace in this repository"},
	{name: "/theme", usage: "/theme [dark|light|mono]", category: "system", desc: "Switch terminal color theme (or press t)"},
	{name: "/help", usage: "/help", category: "system", desc: "Show keyboard shortcuts and slash commands"},
	{name: "/quit", usage: "/quit", category: "system", desc: "Exit Trace TUI"},
}

type tuiStep struct {
	seq       int64
	agent     string
	prompt    string
	tag       string
	createdAt int64
}

type tuiSyncInfo struct {
	configured bool
	endpoint   string
	remote     string
	mode       string
	device     bool
	autoSync   bool
	paused     bool
	expired    bool
	expiresAt  int64
	pending    int64
	health     syncclient.Health
	daemonUp   bool
}

type tuiStatsInfo struct {
	turns        int64
	ops          int64
	tokensIn     int64
	tokensOut    int64
	storageBytes int64
	attribution  *attributionSummary
}

type tuiActiveAgent struct {
	id        string
	agent     string
	worktree  string
	startedAt int64
}

type tuiModel struct {
	root          string
	width         int
	height        int
	tab           int
	view          int
	pane          int
	steps         []tuiStep
	activeAgents  []tuiActiveAgent
	sessionCount  int
	cursor        int
	brainCursor   int
	graphCursor   int
	scrollRight   int
	filterQuery   string
	detailSeq     int64
	detailText    string
	diffText      string
	changedFiles  []string
	whyInput      string
	whyText       string
	rewindPreview string
	rewindSeq     int64
	rewindCode    bool
	rewindUndo    bool
	rewindPlan    string
	rewindRequest uint64
	slashInput    string
	slashCursor   int
	slashHistory  []string
	historyIdx    int
	cmdTitle      string
	cmdOutput     string
	uninitialized bool
	brainQuery    string
	brainCtx      companions.MemoryContext
	graphQuery    string
	graphCtx      companions.CodeContext
	companionInfo companions.Report
	syncInfo      tuiSyncInfo
	statsInfo     tuiStatsInfo
	busy          bool
	busyLabel     string
	spinFrame     int
	tickCount     int
	toast         string
	toastIsErr    bool
	theme         string
	composerInput string
	composerDrop  int
	stream        []tuiStreamEntry
	streamScroll  int
	sidebarOpen   bool
	repoFiles     []string
	returnToAgent bool
	err           error
}

type tuiLoadedMsg struct {
	steps        []tuiStep
	activeAgents []tuiActiveAgent
	sessionCount int
	companions   companions.Report
	syncInfo     tuiSyncInfo
	statsInfo    tuiStatsInfo
}
type tuiErrMsg struct{ err error }
type tuiStepDetailMsg struct {
	seq    int64
	detail string
	diff   string
	files  []string
}
type tuiDiffMsg struct{ text string }
type tuiWhyMsg struct{ text string }
type tuiRewindPreviewMsg struct {
	request  uint64
	seq      int64
	codeOnly bool
	undo     bool
	plan     string
	text     string
}
type tuiCmdOutputMsg struct {
	title  string
	output string
	reload bool
	toast  string
	isErr  bool
}
type tuiContextMsg struct {
	tab   int
	brain companions.MemoryContext
	graph companions.CodeContext
}
type tuiTickMsg time.Time
type tuiExecDoneMsg struct {
	label string
	err   error
}

var tuiSpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Clean, calm, editorial dark palette inspired by OpenCode, Charm Crush & Claude Code.
var (
	colAccent    = lipgloss.Color("#7AA2F7")
	colText      = lipgloss.Color("#E6EDF3")
	colMuted     = lipgloss.Color("#8B949E")
	colSubtle    = lipgloss.Color("#484F58")
	colBorder    = lipgloss.Color("#30363D")
	colBorderAct = lipgloss.Color("#7AA2F7")
	colGreen     = lipgloss.Color("#73DACA")
	colAmber     = lipgloss.Color("#E0AF68")
	colRose      = lipgloss.Color("#F7768E")
	colLavender  = lipgloss.Color("#BB9AF7")
	colSelectBg  = lipgloss.Color("#1F2937")

	tuiBrandStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#0D1117")).Background(colAccent).Padding(0, 1)
	tuiRepoStyle       = lipgloss.NewStyle().Bold(true).Foreground(colText)
	tuiTabActive       = lipgloss.NewStyle().Bold(true).Foreground(colText).Underline(true).Padding(0, 1)
	tuiTabIdle         = lipgloss.NewStyle().Foreground(colMuted).Padding(0, 1)
	tuiPanelStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colBorder).Padding(0, 1)
	tuiPanelFocusStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colBorderAct).Padding(0, 1)
	tuiBarStyle        = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colBorder).Padding(0, 1)
	tuiBarActiveStyle  = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colBorderAct).Padding(0, 1)
	tuiSelectStyle     = lipgloss.NewStyle().Bold(true).Foreground(colText).Background(colSelectBg)
	tuiTitleStyle      = lipgloss.NewStyle().Bold(true).Foreground(colText)
	tuiDimStyle        = lipgloss.NewStyle().Foreground(colMuted)
	tuiSubtleStyle     = lipgloss.NewStyle().Foreground(colSubtle)
	tuiAddStyle        = lipgloss.NewStyle().Foreground(colGreen)
	tuiDelStyle        = lipgloss.NewStyle().Foreground(colRose)
	tuiHunkStyle       = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	tuiOkDot           = lipgloss.NewStyle().Foreground(colGreen).Bold(true)
	tuiWarnDot         = lipgloss.NewStyle().Foreground(colAmber).Bold(true)
	tuiErrDot          = lipgloss.NewStyle().Foreground(colRose).Bold(true)
	tuiBadgeCat        = lipgloss.NewStyle().Foreground(colLavender)
	tuiKeyStyle        = lipgloss.NewStyle().Foreground(colText).Bold(true)
	tuiFooterStyle     = lipgloss.NewStyle().Foreground(colMuted)
)

func applyTUITheme(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "light":
		colAccent = lipgloss.Color("#2563EB")
		colText = lipgloss.Color("#18181B")
		colMuted = lipgloss.Color("#52525B")
		colSubtle = lipgloss.Color("#A1A1AA")
		colBorder = lipgloss.Color("#D4D4D8")
		colBorderAct = lipgloss.Color("#2563EB")
		colGreen = lipgloss.Color("#15803D")
		colAmber = lipgloss.Color("#B45309")
		colRose = lipgloss.Color("#BE123C")
		colLavender = lipgloss.Color("#6D28D9")
		colSelectBg = lipgloss.Color("#E4E4E7")
		tuiBrandStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(colAccent).Padding(0, 1)
		name = "light"
	case "mono":
		colAccent = lipgloss.Color("15")
		colText = lipgloss.Color("15")
		colMuted = lipgloss.Color("245")
		colSubtle = lipgloss.Color("240")
		colBorder = lipgloss.Color("240")
		colBorderAct = lipgloss.Color("15")
		colGreen = lipgloss.Color("15")
		colAmber = lipgloss.Color("15")
		colRose = lipgloss.Color("15")
		colLavender = lipgloss.Color("250")
		colSelectBg = lipgloss.Color("238")
		tuiBrandStyle = lipgloss.NewStyle().Bold(true).Reverse(true).Padding(0, 1)
		name = "mono"
	default:
		colAccent = lipgloss.Color("#7AA2F7")
		colText = lipgloss.Color("#E6EDF3")
		colMuted = lipgloss.Color("#8B949E")
		colSubtle = lipgloss.Color("#484F58")
		colBorder = lipgloss.Color("#30363D")
		colBorderAct = lipgloss.Color("#7AA2F7")
		colGreen = lipgloss.Color("#73DACA")
		colAmber = lipgloss.Color("#E0AF68")
		colRose = lipgloss.Color("#F7768E")
		colLavender = lipgloss.Color("#BB9AF7")
		colSelectBg = lipgloss.Color("#1F2937")
		tuiBrandStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#0D1117")).Background(colAccent).Padding(0, 1)
		name = "dark"
	}
	tuiRepoStyle = lipgloss.NewStyle().Bold(true).Foreground(colText)
	tuiTabActive = lipgloss.NewStyle().Bold(true).Foreground(colText).Underline(true).Padding(0, 1)
	tuiTabIdle = lipgloss.NewStyle().Foreground(colMuted).Padding(0, 1)
	tuiPanelStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colBorder).Padding(0, 1)
	tuiPanelFocusStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colBorderAct).Padding(0, 1)
	tuiBarStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colBorder).Padding(0, 1)
	tuiBarActiveStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colBorderAct).Padding(0, 1)
	tuiSelectStyle = lipgloss.NewStyle().Bold(true).Foreground(colText).Background(colSelectBg)
	tuiTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(colText)
	tuiDimStyle = lipgloss.NewStyle().Foreground(colMuted)
	tuiSubtleStyle = lipgloss.NewStyle().Foreground(colSubtle)
	tuiAddStyle = lipgloss.NewStyle().Foreground(colGreen)
	tuiDelStyle = lipgloss.NewStyle().Foreground(colRose)
	tuiHunkStyle = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	tuiOkDot = lipgloss.NewStyle().Foreground(colGreen).Bold(true)
	tuiWarnDot = lipgloss.NewStyle().Foreground(colAmber).Bold(true)
	tuiErrDot = lipgloss.NewStyle().Foreground(colRose).Bold(true)
	tuiBadgeCat = lipgloss.NewStyle().Foreground(colLavender)
	tuiKeyStyle = lipgloss.NewStyle().Foreground(colText).Bold(true)
	tuiFooterStyle = lipgloss.NewStyle().Foreground(colMuted)
	return name
}

func tuiTick() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(t time.Time) tea.Msg {
		return tuiTickMsg(t)
	})
}

func loadTUISyncInfo(root string, e *engine.Engine) tuiSyncInfo {
	info := tuiSyncInfo{paused: userstate.Disabled()}
	if root != "" {
		info.daemonUp = daemon.IsRunning(filepath.Join(root, ".trace"))
	}
	var cfg syncclient.Config
	var err error
	if root != "" {
		cfg, err = readSyncConfig(root)
	} else {
		err = os.ErrNotExist
	}
	if err != nil {
		// Fall back to global computer login when outside an initialized repo.
		if path, pErr := userstate.Path("device.json"); pErr == nil {
			if data, rErr := os.ReadFile(path); rErr == nil && json.Unmarshal(data, &cfg) == nil && cfg.Endpoint != "" {
				err = nil
			}
		}
	}
	if err != nil {
		return info
	}
	info.configured = true
	info.endpoint = cfg.Endpoint
	info.remote = cfg.Remote
	info.mode = cfg.Mode
	info.device = cfg.Device
	info.autoSync = cfg.AutoSync && !info.paused
	info.expiresAt = savedConnectionExpiry(cfg)
	info.expired = info.expiresAt > 0 && info.expiresAt <= time.Now().UnixMilli()

	if root == "" || e == nil {
		return info
	}
	if h, hErr := syncclient.ReadHealth(repo.TraceDir(root)); hErr == nil && h.ConnectionID == cfg.ConnectionID {
		info.health = h
	}
	var state syncclient.State
	if data, rErr := os.ReadFile(filepath.Join(repo.TraceDir(root), "sync-state.json")); rErr == nil {
		_ = json.Unmarshal(data, &state)
	}
	expected := cfg.Endpoint + "|" + cfg.Remote + "|" + cfg.Mode + "|v2"
	if cfg.Mode == "personal" {
		expected += "|" + cfg.ConnectionID
	}
	if state.Target != expected {
		state.Cursors = nil
	}
	for _, table := range []string{"sessions", "turns", "keyframes", "ops", "commits", "messages", "comments", "trails", "sync_updates", "context_snapshots"} {
		if table == "context_snapshots" && cfg.Mode != "personal" {
			continue
		}
		query := "SELECT count(*) FROM " + table + " WHERE id>?"
		args := []any{state.Cursors[table]}
		if table == "commits" {
			query = "SELECT count(*) FROM commits"
			args = nil
			if state.Cursors[table] != "" {
				if at, sha, ok := strings.Cut(state.Cursors[table], ":"); ok {
					if millis, pErr := strconv.ParseInt(at, 10, 64); pErr == nil {
						query += " WHERE (at,sha)>(?,?)"
						args = []any{millis, sha}
					}
				}
			}
		}
		var count int64
		if qErr := e.DB.QueryRow(query, args...).Scan(&count); qErr == nil {
			info.pending += count
		}
	}
	return info
}

func loadTUIStatsInfo(root string, e *engine.Engine) tuiStatsInfo {
	var st tuiStatsInfo
	if e == nil {
		return st
	}
	_ = e.DB.QueryRow("SELECT COUNT(*) FROM turns").Scan(&st.turns)
	_ = e.DB.QueryRow("SELECT COUNT(*) FROM ops").Scan(&st.ops)
	_ = e.DB.QueryRow("SELECT COALESCE(SUM(tokens_in),0),COALESCE(SUM(tokens_out),0) FROM turns").Scan(&st.tokensIn, &st.tokensOut)
	if attr, err := computeAttribution(e.DB.DB); err == nil {
		st.attribution = attr
	}
	_ = filepath.Walk(repo.TraceDir(root), func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			st.storageBytes += info.Size()
		}
		return nil
	})
	return st
}

func tuiInit(root string) tea.Cmd {
	return func() tea.Msg {
		e, err := engine.Open(root)
		if err != nil {
			return tuiErrMsg{err}
		}
		defer e.Close()
		rows, err := e.DB.Query(`SELECT k.seq,COALESCE(s.agent,''),COALESCE(t.prompt,''),COALESCE(k.tag,''),COALESCE(k.created_at,0) FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id LEFT JOIN sessions s ON s.id=t.session_id ORDER BY k.seq DESC`)
		if err != nil {
			return tuiErrMsg{err}
		}
		defer rows.Close()
		var steps []tuiStep
		for rows.Next() {
			var st tuiStep
			if err := rows.Scan(&st.seq, &st.agent, &st.prompt, &st.tag, &st.createdAt); err != nil {
				return tuiErrMsg{err}
			}
			steps = append(steps, st)
		}
		var sessions int
		_ = e.DB.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions)
		var active []tuiActiveAgent
		if aRows, aErr := e.DB.Query(`SELECT id, COALESCE(agent,''), COALESCE(worktree,''), COALESCE(started_at,0) FROM sessions WHERE ended_at IS NULL ORDER BY started_at DESC LIMIT 8`); aErr == nil {
			for aRows.Next() {
				var ag tuiActiveAgent
				if aRows.Scan(&ag.id, &ag.agent, &ag.worktree, &ag.startedAt) == nil {
					active = append(active, ag)
				}
			}
			aRows.Close()
		}
		comp := companions.Report{Protocol: 1, Brain: companions.State{Status: "not_refreshed"}, Graph: companions.State{Status: "not_refreshed"}}
		if b, err := os.ReadFile(filepath.Join(root, ".trace", "companions", "status.json")); err == nil {
			_ = json.Unmarshal(b, &comp)
		}
		return tuiLoadedMsg{
			steps:        steps,
			activeAgents: active,
			sessionCount: sessions,
			companions:   comp,
			syncInfo:     loadTUISyncInfo(root, e),
			statsInfo:    loadTUIStatsInfo(root, e),
		}
	}
}

func tuiLoadStepDetail(root string, seq int64) tea.Cmd {
	return func() tea.Msg {
		e, err := engine.Open(root)
		if err != nil {
			return tuiStepDetailMsg{seq: seq, detail: fmt.Sprintf("error loading step %d: %v", seq, err)}
		}
		defer e.Close()
		var prompt, reasoning, agent, tag string
		err = e.DB.QueryRow(`SELECT COALESCE(t.prompt,''),COALESCE(t.reasoning,''),COALESCE(s.agent,''),COALESCE(k.tag,'') FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id LEFT JOIN sessions s ON s.id=t.session_id WHERE k.seq=?`, seq).Scan(&prompt, &reasoning, &agent, &tag)
		if err != nil && err != sql.ErrNoRows {
			return tuiStepDetailMsg{seq: seq, detail: fmt.Sprintf("error: %v", err)}
		}
		current, err := e.ManifestAt(seq)
		if err != nil {
			current = manifest.Manifest{}
		}
		previous := manifest.Manifest{}
		var prevSeq int64
		if err := e.DB.QueryRow("SELECT seq FROM keyframes WHERE seq<? ORDER BY seq DESC LIMIT 1", seq).Scan(&prevSeq); err == nil {
			previous, _ = e.ManifestAt(prevSeq)
		}
		files := restore.Plan(previous, current)
		var diff strings.Builder
		for _, p := range files {
			oldText, _, _ := blobTextLimited(e.Blobs, previous[p].Hash)
			newText, _, _ := blobTextLimited(e.Blobs, current[p].Hash)
			diff.WriteString(unifiedDiff(p, oldText, newText))
		}
		var detail strings.Builder
		fmt.Fprintf(&detail, "Step #%d  ·  %s  ·  %s\n", seq, nonEmpty(agent, "unknown"), nonEmpty(tag, "turn"))
		if strings.TrimSpace(prompt) != "" {
			fmt.Fprintf(&detail, "\nPrompt\n%s\n", strings.TrimSpace(prompt))
		}
		if strings.TrimSpace(reasoning) != "" {
			fmt.Fprintf(&detail, "\nReasoning\n%s\n", truncate(strings.TrimSpace(reasoning), 500))
		}
		if len(files) > 0 {
			fmt.Fprintf(&detail, "\nFiles (%d)\n", len(files))
			for i, f := range files {
				if i >= 20 {
					fmt.Fprintf(&detail, "  … +%d more\n", len(files)-20)
					break
				}
				fmt.Fprintf(&detail, "  · %s\n", f)
			}
		}
		return tuiStepDetailMsg{seq: seq, detail: detail.String(), diff: diff.String(), files: files}
	}
}

func tuiLoadDiff(root string, seq int64) tea.Cmd {
	return func() tea.Msg {
		e, err := engine.Open(root)
		if err != nil {
			return tuiErrMsg{err}
		}
		defer e.Close()
		current, err := e.ManifestAt(seq)
		if err != nil {
			return tuiErrMsg{err}
		}
		previous := manifest.Manifest{}
		var prevSeq int64
		if err := e.DB.QueryRow("SELECT seq FROM keyframes WHERE seq<? ORDER BY seq DESC LIMIT 1", seq).Scan(&prevSeq); err == nil {
			previous, _ = e.ManifestAt(prevSeq)
		}
		files := restore.Plan(previous, current)
		var diff strings.Builder
		for _, p := range files {
			oldText, _, _ := blobTextLimited(e.Blobs, previous[p].Hash)
			newText, _, _ := blobTextLimited(e.Blobs, current[p].Hash)
			diff.WriteString(unifiedDiff(p, oldText, newText))
		}
		return tuiDiffMsg{text: diff.String()}
	}
}

func tuiLoadRewindPreview(root string, seq int64, codeOnly, undo bool, request uint64) tea.Cmd {
	return func() tea.Msg {
		msg := tuiRewindPreviewMsg{request: request, seq: seq, codeOnly: codeOnly, undo: undo}
		e, err := engine.Open(root)
		if err != nil {
			msg.text = fmt.Sprintf("Cannot preview rewind: %v", err)
			return msg
		}
		defer e.Close()
		approval := &engine.RewindApproval{}
		var files []string
		var operation engine.RewindUndo
		if undo {
			operation, _, files, err = e.UndoRewindApproved(seq, true, approval)
			msg.seq = operation.Step
		} else {
			_, files, err = e.RewindApproved(seq, "", true, approval)
		}
		if err != nil {
			msg.text = fmt.Sprintf("Cannot preview rewind: %v", err)
			return msg
		}
		var b strings.Builder
		if undo {
			if operation.Pending {
				fmt.Fprintf(&b, "Undo interrupted rewind at safety step #%d\n", msg.seq)
			} else {
				fmt.Fprintf(&b, "Undo rewind at safety step #%d\n", msg.seq)
			}
		} else {
			fmt.Fprintf(&b, "Rewind Dry-Run Preview to Step #%d\n", msg.seq)
		}
		if codeOnly {
			b.WriteString("Code-only rewind (--code-only · conversation context preserved)\n")
		}
		if len(files) == 0 {
			b.WriteString("No working-tree files need to change.\n")
		} else {
			msg.plan = approval.ID
			fmt.Fprintf(&b, "\nFiles affected (%d)\n", len(files))
			for _, file := range files {
				fmt.Fprintf(&b, "  %q\n", file)
			}
		}
		msg.text = b.String()
		return msg
	}
}

func (m tuiModel) startRewindPreview(seq int64, codeOnly, undo bool) (tea.Model, tea.Cmd) {
	m.view = tuiModeRewind
	m.rewindRequest++
	m.rewindPreview = "Preparing rewind preview…"
	m.rewindPlan = ""
	m.scrollRight = 0
	return m, tuiLoadRewindPreview(m.root, seq, codeOnly, undo, m.rewindRequest)
}

func (m tuiModel) applyRewindPreview(codeOnly bool) (tea.Model, tea.Cmd) {
	args := fmt.Sprintf("rewind %d --expect-plan=%s", m.rewindSeq, m.rewindPlan)
	label := fmt.Sprintf("Rewinding to #%d...", m.rewindSeq)
	if m.rewindUndo {
		args += " --undo"
		label = fmt.Sprintf("Undoing rewind at safety step #%d...", m.rewindSeq)
	} else if codeOnly {
		args += " --code-only"
	}
	m.rewindPlan = ""
	return m.startCmd(label, "", args, true)
}

// splitShellWords splits a command line into arguments, honoring single and
// double quotes and backslash escapes inside double quotes or unquoted words.
func splitShellWords(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			inToken = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
				continue
			}
			if quote == '"' && r == '\\' {
				escaped = true
				continue
			}
			cur.WriteRune(r)
			inToken = true
			continue
		}
		switch r {
		case '\\':
			escaped = true
			inToken = true
		case '\'', '"':
			quote = r
			inToken = true
		case ' ', '\t', '\n', '\r':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if escaped || quote != 0 {
		return nil, fmt.Errorf("unterminated quote or escape in command")
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

func tuiExecBinary(root, binaryName, cmdLine string, reload bool) tea.Cmd {
	fields, err := splitShellWords(strings.TrimSpace(cmdLine))
	if err != nil {
		return func() tea.Msg {
			return tuiCmdOutputMsg{title: "trace", output: err.Error(), toast: err.Error(), isErr: true}
		}
	}
	return tuiExecBinaryArgs(root, binaryName, fields, reload)
}

func tuiExecBinaryArgs(root, binaryName string, fields []string, reload bool) tea.Cmd {
	return func() tea.Msg {
		if len(fields) == 0 {
			return tuiCmdOutputMsg{title: "trace", output: "(empty command)"}
		}
		exe := binaryName
		titlePrefix := binaryName
		args := []string{}
		if exe == "" {
			var err error
			exe, err = os.Executable()
			if err != nil {
				exe = "trace"
			}
			titlePrefix = "trace"
			if root != "" {
				args = append(args, "--repo", root)
			}
		} else {
			// Look for sibling binary next to `trace` first, then PATH.
			if self, err := os.Executable(); err == nil {
				candidate := filepath.Join(filepath.Dir(self), exe)
				if _, stErr := os.Stat(candidate); stErr == nil {
					exe = candidate
				}
			}
		}
		args = append(args, fields...)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		if root != "" {
			cmd.Dir = root
		}
		out, err := cmd.CombinedOutput()
		text := strings.TrimSpace(string(out))
		isErr := err != nil
		if err != nil {
			if text != "" {
				text += "\n\n"
			}
			text += fmt.Sprintf("error: %v", err)
		}
		if text == "" {
			text = "(completed with no output)"
		}
		toast := titlePrefix + " " + fields[0] + " done"
		if isErr {
			toast = titlePrefix + " " + fields[0] + " failed"
		}
		return tuiCmdOutputMsg{
			title:  titlePrefix + " " + strings.Join(fields, " "),
			output: text,
			reload: reload,
			toast:  toast,
			isErr:  isErr,
		}
	}
}

func tuiInteractiveExec(root string, args ...string) tea.Cmd {
	exe, err := os.Executable()
	if err != nil {
		exe = "trace"
	}
	full := []string{}
	if root != "" {
		full = append(full, "--repo", root)
	}
	full = append(full, args...)
	c := exec.Command(exe, full...)
	if root != "" {
		c.Dir = root
	}
	label := "trace " + strings.Join(args, " ")
	return tea.ExecProcess(c, func(err error) tea.Msg {
		return tuiExecDoneMsg{label: label, err: err}
	})
}

func tuiQueryCompanions(root string, tab int, query string) tea.Cmd {
	return func() tea.Msg {
		e, err := engine.Open(root)
		if err != nil {
			return tuiContextMsg{tab: tab}
		}
		defer e.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out, err := mcpserver.GetContextWithLearned(ctx, e, mcpserver.ContextInput{Query: query, Limit: 30}, companions.LearnedOptions{})
		if err != nil {
			return tuiContextMsg{tab: tab}
		}
		return tuiContextMsg{tab: tab, brain: out.Brain, graph: out.Graph}
	}
}

func (m tuiModel) Init() tea.Cmd {
	if m.uninitialized {
		return tea.Batch(tuiTick(), tuiLoadRepoFiles(m.root))
	}
	return tea.Batch(tuiInit(m.root), tuiTick(), tuiLoadRepoFiles(m.root))
}

func (m tuiModel) filteredSteps() []tuiStep {
	q := strings.ToLower(strings.TrimSpace(m.filterQuery))
	if q == "" {
		return m.steps
	}
	var out []tuiStep
	for _, s := range m.steps {
		if strings.Contains(strings.ToLower(s.prompt), q) ||
			strings.Contains(strings.ToLower(s.agent), q) ||
			strings.Contains(strings.ToLower(s.tag), q) ||
			strings.Contains(fmt.Sprintf("%d", s.seq), q) {
			out = append(out, s)
		}
	}
	return out
}

func (m tuiModel) filteredSlashCommands() []tuiSlashCmd {
	raw := strings.TrimSpace(m.slashInput)
	// Match against the first token (before any inline arguments).
	token := raw
	if idx := strings.IndexByte(token, ' '); idx >= 0 {
		token = token[:idx]
	}
	q := strings.ToLower(strings.TrimPrefix(token, "/"))
	if q == "" {
		return tuiSlashCommands
	}
	var prefixMatches, containsMatches []tuiSlashCmd
	for _, item := range tuiSlashCommands {
		bare := strings.TrimPrefix(strings.ToLower(item.name), "/")
		if strings.HasPrefix(bare, q) {
			prefixMatches = append(prefixMatches, item)
		} else if strings.Contains(bare, q) || strings.Contains(strings.ToLower(item.desc), q) || strings.Contains(strings.ToLower(item.category), q) {
			containsMatches = append(containsMatches, item)
		}
	}
	return append(prefixMatches, containsMatches...)
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tuiTickMsg:
		m.tickCount++
		if m.busy {
			m.spinFrame = (m.spinFrame + 1) % len(tuiSpinnerFrames)
		}
		// Quietly refresh live state every ~5s without interrupting typing or modals.
		if m.tickCount%42 == 0 && !m.busy && !m.uninitialized && (m.view == tuiModeNormal || m.view == tuiModeAgent) {
			return m, tea.Batch(tuiInit(m.root), tuiTick())
		}
		return m, tuiTick()
	case tuiRepoFilesMsg:
		m.repoFiles = msg.files
		return m, nil
	case tuiAgentEntryMsg:
		m.busy = false
		m.busyLabel = ""
		m.appendStream(msg.entry)
		if msg.reload && m.root != "" {
			return m, tuiInit(m.root)
		}
		return m, nil
	case tuiErrMsg:
		m.err = msg.err
		return m, tea.Quit
	case tuiExecDoneMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			m.toast = msg.label + " failed"
			m.toastIsErr = true
		} else {
			m.toast = msg.label + " completed"
			m.toastIsErr = false
		}
		if !m.uninitialized {
			return m, tuiInit(m.root)
		}
		m.syncInfo = loadTUISyncInfo(m.root, nil)
		return m, nil
	case tuiLoadedMsg:
		m.steps = msg.steps
		m.activeAgents = msg.activeAgents
		m.sessionCount = msg.sessionCount
		m.companionInfo = msg.companions
		m.syncInfo = msg.syncInfo
		m.statsInfo = msg.statsInfo
		m.uninitialized = false
		visible := m.filteredSteps()
		if m.cursor >= len(visible) {
			m.cursor = 0
		}
		if len(visible) > 0 {
			return m, tuiLoadStepDetail(m.root, visible[m.cursor].seq)
		}
		return m, nil
	case tuiStepDetailMsg:
		m.detailSeq = msg.seq
		m.detailText = msg.detail
		m.diffText = msg.diff
		m.changedFiles = msg.files
		m.scrollRight = 0
		return m, nil
	case tuiDiffMsg:
		m.diffText = msg.text
		m.view = tuiModeFullDiff
		m.scrollRight = 0
		return m, nil
	case tuiWhyMsg:
		m.whyText = msg.text
		m.busy = false
		m.busyLabel = ""
		if m.returnToAgent {
			m.returnToAgent = false
			m.view = tuiModeAgent
			m.appendStream(tuiStreamEntry{kind: "context", title: "/why", body: strings.TrimSpace(msg.text)})
			return m, nil
		}
		m.view = tuiModeWhyResult
		m.scrollRight = 0
		return m, nil
	case tuiRewindPreviewMsg:
		if m.view != tuiModeRewind || msg.request != m.rewindRequest {
			return m, nil
		}
		m.rewindSeq = msg.seq
		m.rewindCode = msg.codeOnly
		m.rewindUndo = msg.undo
		m.rewindPlan = msg.plan
		m.rewindPreview = msg.text
		m.view = tuiModeRewind
		m.scrollRight = 0
		return m, nil
	case tuiCmdOutputMsg:
		m.cmdTitle = msg.title
		m.cmdOutput = msg.output
		m.scrollRight = 0
		m.busy = false
		m.busyLabel = ""
		if msg.toast != "" {
			m.toast = msg.toast
			m.toastIsErr = msg.isErr
		}
		if m.returnToAgent {
			m.returnToAgent = false
			m.view = tuiModeAgent
			m.appendStream(tuiStreamEntry{
				kind:  "command",
				title: msg.title,
				meta:  map[bool]string{true: "error", false: "ok"}[msg.isErr],
				body:  msg.output,
				isErr: msg.isErr,
			})
		} else {
			m.view = tuiModeCmdOutput
		}
		if msg.reload && m.root != "" {
			return m, tuiInit(m.root)
		}
		return m, nil
	case tuiContextMsg:
		m.brainCtx = msg.brain
		m.graphCtx = msg.graph
		m.busy = false
		m.busyLabel = ""
		if m.brainCursor >= len(m.brainCtx.Memories) {
			m.brainCursor = 0
		}
		if m.graphCursor >= len(m.graphCtx.Symbols) {
			m.graphCursor = 0
		}
		return m, nil
	case tea.MouseMsg:
		return m.handleMouse(msg)
	case tea.KeyMsg:
		if m.view == tuiModeAgent {
			return m.handleAgentKey(msg)
		}
		if m.view == tuiModeWhyInput {
			return m.handleWhyInput(msg)
		}
		if m.view == tuiModeFilter {
			return m.handleFilterInput(msg)
		}
		if m.view == tuiModeSlash {
			return m.handleSlashInput(msg)
		}
		return m.handleNormalKey(msg)
	}
	return m, nil
}

func (m tuiModel) tabSpans() [5][2]int {
	// Line 1 layout: " TRACE " + " " + repo + "   " + each tab (" " + label + " " + " ")
	prefixW := len(" TRACE ") + 1 + len([]rune(nonEmpty(filepath.Base(m.root), "workspace"))) + 3
	labels := [5]string{"1 Timeline", "2 Brain", "3 Graph", "4 Sync", "5 Stats"}
	var spans [5][2]int
	x := prefixW
	for i, lbl := range labels {
		w := len([]rune(lbl)) + 2 // Padding(0,1)
		spans[i] = [2]int{x, x + w}
		x += w + 1
	}
	return spans
}

func (m tuiModel) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	w := m.width
	if w < 64 {
		w = 104
	}
	h := m.height
	if h < 18 {
		h = 32
	}
	leftW := w * 36 / 100
	if m.tab == tuiTabBrain {
		leftW = w * 42 / 100
	} else if m.tab == tuiTabGraph {
		leftW = w * 44 / 100
	}
	if leftW < 28 {
		leftW = 28
	}

	switch msg.Button {
	case tea.MouseButtonWheelUp:
		if m.view == tuiModeAgent {
			m.streamScroll += 3
			return m, nil
		}
		if m.view == tuiModeNormal && msg.X < leftW+2 {
			switch m.tab {
			case tuiTabTimeline:
				visible := m.filteredSteps()
				if m.cursor > 0 && len(visible) > 0 {
					m.cursor--
					return m, tuiLoadStepDetail(m.root, visible[m.cursor].seq)
				}
			case tuiTabBrain:
				if m.brainCursor > 0 {
					m.brainCursor--
					m.scrollRight = 0
				}
			case tuiTabGraph:
				if m.graphCursor > 0 {
					m.graphCursor--
					m.scrollRight = 0
				}
			}
			return m, nil
		}
		if m.scrollRight > 0 {
			m.scrollRight -= 3
			if m.scrollRight < 0 {
				m.scrollRight = 0
			}
		}
	case tea.MouseButtonWheelDown:
		if m.view == tuiModeAgent {
			m.streamScroll -= 3
			if m.streamScroll < 0 {
				m.streamScroll = 0
			}
			return m, nil
		}
		if m.view == tuiModeNormal && msg.X < leftW+2 {
			switch m.tab {
			case tuiTabTimeline:
				visible := m.filteredSteps()
				if m.cursor < len(visible)-1 {
					m.cursor++
					return m, tuiLoadStepDetail(m.root, visible[m.cursor].seq)
				}
			case tuiTabBrain:
				if m.brainCursor < len(m.brainCtx.Memories)-1 {
					m.brainCursor++
					m.scrollRight = 0
				}
			case tuiTabGraph:
				if m.graphCursor < len(m.graphCtx.Symbols)-1 {
					m.graphCursor++
					m.scrollRight = 0
				}
			}
			return m, nil
		}
		m.scrollRight += 3
	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress {
			return m, nil
		}
		// Click on line 0: switch directly to clicked tab.
		if msg.Y == 0 {
			spans := m.tabSpans()
			for i, sp := range spans {
				if msg.X >= sp[0] && msg.X < sp[1] {
					return m.switchTab(i)
				}
			}
			return m, nil
		}
		// Click on bottom /command bar: focus slash mode immediately.
		if msg.Y >= h-4 && msg.Y <= h-2 {
			if m.view != tuiModeSlash {
				m.view = tuiModeSlash
				m.slashInput = ""
				m.slashCursor = 0
			}
			return m, nil
		}
		// Click inside main split canvas: focus pane and select row when on left.
		if m.view == tuiModeNormal && msg.Y >= 3 && msg.Y < h-4 {
			if msg.X < leftW+2 {
				m.pane = tuiPaneLeft
				rowIdx := msg.Y - 4 // header(2) + border(1) + title(1)
				if rowIdx >= 0 {
					switch m.tab {
					case tuiTabTimeline:
						visible := m.filteredSteps()
						if rowIdx < len(visible) {
							m.cursor = rowIdx
							return m, tuiLoadStepDetail(m.root, visible[m.cursor].seq)
						}
					case tuiTabBrain:
						if rowIdx < len(m.brainCtx.Memories) {
							m.brainCursor = rowIdx
							m.scrollRight = 0
						}
					case tuiTabGraph:
						if rowIdx < len(m.graphCtx.Symbols) {
							m.graphCursor = rowIdx
							m.scrollRight = 0
						}
					}
				}
			} else {
				m.pane = tuiPaneRight
			}
		}
	}
	return m, nil
}

func (m tuiModel) handleNormalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "/", ":", "ctrl+p", "ctrl+k":
		m.view = tuiModeSlash
		m.slashInput = ""
		m.slashCursor = 0
		return m, nil
	case "t":
		if m.view == tuiModeNormal {
			next := "light"
			switch m.theme {
			case "light":
				next = "mono"
			case "mono":
				next = "dark"
			}
			m.theme = applyTUITheme(next)
			m.toast = "theme: " + m.theme
			m.toastIsErr = false
		}
		return m, nil
	case "i":
		if m.uninitialized && m.view == tuiModeNormal {
			return m.startCmd("Initializing Trace...", "", "init", true)
		}
		return m, nil
	case "g":
		if m.view != tuiModeNormal || m.pane == tuiPaneRight {
			m.scrollRight = 0
			return m, nil
		}
		switch m.tab {
		case tuiTabTimeline:
			visible := m.filteredSteps()
			if len(visible) > 0 {
				m.cursor = 0
				return m, tuiLoadStepDetail(m.root, visible[0].seq)
			}
		case tuiTabBrain:
			m.brainCursor = 0
			m.scrollRight = 0
		case tuiTabGraph:
			m.graphCursor = 0
			m.scrollRight = 0
		}
		return m, nil
	case "G":
		if m.view != tuiModeNormal || m.pane == tuiPaneRight {
			m.scrollRight += 500
			return m, nil
		}
		switch m.tab {
		case tuiTabTimeline:
			visible := m.filteredSteps()
			if len(visible) > 0 {
				m.cursor = len(visible) - 1
				return m, tuiLoadStepDetail(m.root, visible[m.cursor].seq)
			}
		case tuiTabBrain:
			if len(m.brainCtx.Memories) > 0 {
				m.brainCursor = len(m.brainCtx.Memories) - 1
				m.scrollRight = 0
			}
		case tuiTabGraph:
			if len(m.graphCtx.Symbols) > 0 {
				m.graphCursor = len(m.graphCtx.Symbols) - 1
				m.scrollRight = 0
			}
		}
		return m, nil
	case "?":
		if m.view == tuiModeHelp {
			m.view = tuiModeNormal
		} else {
			m.view = tuiModeHelp
			m.scrollRight = 0
		}
		return m, nil
	case "f":
		if m.view == tuiModeNormal && (m.tab == tuiTabTimeline || m.tab == tuiTabBrain || m.tab == tuiTabGraph) {
			m.view = tuiModeFilter
		}
		return m, nil
	case "h", "left":
		if m.view == tuiModeNormal {
			m.pane = tuiPaneLeft
		}
		return m, nil
	case "l", "right":
		if m.view == tuiModeNormal {
			m.pane = tuiPaneRight
		}
		return m, nil
	case "1":
		return m.switchTab(tuiTabTimeline)
	case "2":
		return m.switchTab(tuiTabBrain)
	case "3":
		return m.switchTab(tuiTabGraph)
	case "4":
		return m.switchTab(tuiTabSync)
	case "5":
		return m.switchTab(tuiTabStats)
	case "tab":
		return m.switchTab((m.tab + 1) % 5)
	case "shift+tab":
		return m.switchTab((m.tab + 4) % 5)
	case "D":
		return m.startCmd("Running doctor...", "", "doctor", false)
	case "R":
		return m.startCmd("Refreshing Brain & Graph...", "", "companions refresh", true)
	case "P":
		return m.startCmd("Pushing history to Trace...", "", "sync push", true)
	case "p":
		if m.tab == tuiTabSync && m.view == tuiModeNormal {
			return m.startCmd("Previewing sync...", "", "sync --dry-run", false)
		}
	case "a":
		if m.tab == tuiTabSync && m.view == tuiModeNormal {
			sub := "sync enable-auto"
			if m.syncInfo.autoSync {
				sub = "sync disable-auto"
			}
			return m.startCmd("Updating auto-sync...", "", sub, true)
		}
	case "v":
		if m.tab == tuiTabSync && m.view == tuiModeNormal {
			return m.startCmd("Verifying live connection...", "", "whoami", false)
		}
	case "L":
		if m.tab == tuiTabSync && m.view == tuiModeNormal {
			m.busy = true
			m.busyLabel = "Signing in..."
			return m, tuiInteractiveExec(m.root, "login")
		}
	case "X":
		if m.tab == tuiTabSync && m.view == tuiModeNormal {
			return m.startCmd("Logging out...", "", "logout", true)
		}
	case "e":
		if m.view == tuiModeNormal {
			switch m.tab {
			case tuiTabTimeline:
				return m.startCmd("Exporting PR Markdown...", "", "export --format pr-markdown", false)
			case tuiTabBrain:
				return m.startCmdArgs("Exporting Brain Markdown...", "trace-brain", []string{"--db", companions.DBPath(m.root, "brain"), "export", "--format", "md"}, false)
			case tuiTabGraph:
				return m.startCmdArgs("Building Graph HTML report...", "trace-graph", []string{"--db", companions.DBPath(m.root, "graph"), "--repo", m.root, "report", "--format", "html"}, false)
			}
		}
	case "c":
		if m.view == tuiModeRewind && m.rewindPlan != "" && !m.rewindUndo {
			return m.applyRewindPreview(true)
		}
		if m.view == tuiModeNormal && m.tab == tuiTabBrain {
			return m.startCmdArgs("Checking stale Brain facts...", "trace-brain", []string{"--db", companions.DBPath(m.root, "brain"), "facts", "check-stale", "--graph-db", companions.DBPath(m.root, "graph")}, false)
		}
	case "y":
		if m.view == tuiModeRewind && m.rewindPlan != "" {
			return m.applyRewindPreview(m.rewindCode)
		}
	case "Y":
		return m.copyActiveContent()
	case "up", "k":
		if m.view != tuiModeNormal || m.pane == tuiPaneRight || m.tab == tuiTabSync || m.tab == tuiTabStats {
			if m.scrollRight > 0 {
				m.scrollRight--
			}
			return m, nil
		}
		switch m.tab {
		case tuiTabTimeline:
			visible := m.filteredSteps()
			if m.cursor > 0 && len(visible) > 0 {
				m.cursor--
				return m, tuiLoadStepDetail(m.root, visible[m.cursor].seq)
			}
		case tuiTabBrain:
			if m.brainCursor > 0 {
				m.brainCursor--
				m.scrollRight = 0
			}
		case tuiTabGraph:
			if m.graphCursor > 0 {
				m.graphCursor--
				m.scrollRight = 0
			}
		}
	case "down", "j":
		if m.view != tuiModeNormal || m.pane == tuiPaneRight || m.tab == tuiTabSync || m.tab == tuiTabStats {
			m.scrollRight++
			return m, nil
		}
		switch m.tab {
		case tuiTabTimeline:
			visible := m.filteredSteps()
			if m.cursor < len(visible)-1 {
				m.cursor++
				return m, tuiLoadStepDetail(m.root, visible[m.cursor].seq)
			}
		case tuiTabBrain:
			if m.brainCursor < len(m.brainCtx.Memories)-1 {
				m.brainCursor++
				m.scrollRight = 0
			}
		case tuiTabGraph:
			if m.graphCursor < len(m.graphCtx.Symbols)-1 {
				m.graphCursor++
				m.scrollRight = 0
			}
		}
	case "pgdown", "ctrl+d":
		m.scrollRight += 10
	case "pgup", "ctrl+u":
		m.scrollRight -= 10
		if m.scrollRight < 0 {
			m.scrollRight = 0
		}
	case "d", "enter":
		visible := m.filteredSteps()
		if m.tab == tuiTabTimeline && (m.view == tuiModeNormal || m.view == 1) && len(visible) > 0 {
			if m.cursor >= len(visible) {
				m.cursor = 0
			}
			seq := visible[m.cursor].seq
			if m.diffText != "" && m.detailSeq == seq && msg.String() == "enter" {
				m.view = tuiModeFullDiff
				m.scrollRight = 0
				return m, nil
			}
			return m, tuiLoadDiff(m.root, seq)
		}
	case "w":
		if m.view == tuiModeNormal {
			m.view = tuiModeWhyInput
			m.whyInput = ""
		}
	case "r":
		visible := m.filteredSteps()
		if m.tab == tuiTabTimeline && m.view == tuiModeNormal && len(visible) > 0 {
			if m.cursor >= len(visible) {
				m.cursor = 0
			}
			return m.startRewindPreview(visible[m.cursor].seq, false, false)
		}
	case "esc", "backspace":
		if m.view != tuiModeNormal {
			m.view = tuiModeNormal
			m.scrollRight = 0
		} else if m.tab == tuiTabTimeline && m.filterQuery != "" {
			m.filterQuery = ""
			m.cursor = 0
		} else if m.toast != "" {
			m.toast = ""
		}
	}
	return m, nil
}

func (m tuiModel) switchTab(tab int) (tea.Model, tea.Cmd) {
	m.tab = tab
	m.view = tuiModeNormal
	m.pane = tuiPaneLeft
	m.scrollRight = 0
	if tab == tuiTabBrain && !m.uninitialized {
		m.busy = true
		m.busyLabel = "Loading Brain..."
		return m, tuiQueryCompanions(m.root, tuiTabBrain, m.brainQuery)
	}
	if tab == tuiTabGraph && !m.uninitialized {
		m.busy = true
		m.busyLabel = "Loading Graph..."
		return m, tuiQueryCompanions(m.root, tuiTabGraph, m.graphQuery)
	}
	return m, nil
}

func (m tuiModel) startCmd(label, binary, args string, reload bool) (tea.Model, tea.Cmd) {
	m.busy = true
	m.busyLabel = label
	return m, tuiExecBinary(m.root, binary, args, reload)
}

func (m tuiModel) startCmdArgs(label, binary string, args []string, reload bool) (tea.Model, tea.Cmd) {
	m.busy = true
	m.busyLabel = label
	return m, tuiExecBinaryArgs(m.root, binary, args, reload)
}

func (m tuiModel) executeSlashCommand(raw string) (tea.Model, tea.Cmd) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "/")
	if raw == "" {
		m.view = tuiModeNormal
		return m, nil
	}
	fields := strings.Fields(raw)
	name := strings.ToLower(fields[0])
	rest := ""
	if len(fields) > 1 {
		rest = strings.TrimSpace(raw[len(fields[0]):])
	}

	m.view = tuiModeNormal
	if raw != "" {
		m.slashHistory = append(m.slashHistory, raw)
		if len(m.slashHistory) > 50 {
			m.slashHistory = m.slashHistory[len(m.slashHistory)-50:]
		}
	}
	m.historyIdx = len(m.slashHistory)
	m.slashInput = ""
	m.slashCursor = 0

	switch name {
	case "quit", "exit", "q":
		return m, tea.Quit
	case "help", "?":
		m.view = tuiModeHelp
		m.scrollRight = 0
		return m, nil
	case "clear":
		m.filterQuery = ""
		m.brainQuery = ""
		m.graphQuery = ""
		m.toast = ""
		m.cursor = 0
		return m, nil
	case "timeline":
		return m.switchTab(tuiTabTimeline)
	case "stream":
		m.view = tuiModeAgent
		return m, nil
	case "sidebar":
		m.sidebarOpen = !m.sidebarOpen
		m.view = tuiModeAgent
		return m, nil
	case "sync":
		return m.switchTab(tuiTabSync)
	case "stats":
		if rest != "" {
			return m.startCmd("Running stats...", "", "stats "+rest, false)
		}
		return m.switchTab(tuiTabStats)
	case "stats-ai":
		return m.startCmd("Computing AI attribution...", "", "stats --ai-attribution", false)
	case "enable":
		return m.startCmd("Enabling Trace...", "", "enable", true)
	case "disable":
		return m.startCmd("Pausing Trace...", "", "disable", true)
	case "show":
		target := strings.TrimSpace(rest)
		if target == "" {
			visible := m.filteredSteps()
			if len(visible) == 0 {
				m.toast = "No step selected"
				return m, nil
			}
			if m.cursor >= len(visible) {
				m.cursor = 0
			}
			target = strconv.FormatInt(visible[m.cursor].seq, 10)
		}
		return m.startCmd("Inspecting step #"+target+"...", "", "show "+target, false)
	case "fork":
		target := strings.TrimSpace(rest)
		if target == "" {
			visible := m.filteredSteps()
			if len(visible) == 0 {
				m.toast = "No step available to fork"
				return m, nil
			}
			if m.cursor >= len(visible) {
				m.cursor = 0
			}
			target = strconv.FormatInt(visible[m.cursor].seq, 10)
		}
		return m.startCmd("Forking step #"+target+"...", "", "fork "+target+" --no-launch", false)
	case "remember":
		if strings.TrimSpace(rest) == "" {
			m.toast = "Usage: /remember <note>"
			m.toastIsErr = true
			return m, nil
		}
		return m.startCmdArgs("Saving Brain memory...", "trace-brain", []string{"--db", companions.DBPath(m.root, "brain"), "remember", rest}, true)
	case "brain-facts":
		return m.startCmdArgs("Loading Brain facts...", "trace-brain", []string{"--db", companions.DBPath(m.root, "brain"), "facts", "list"}, false)
	case "brain":
		if rest != "" {
			m.brainQuery = rest
		}
		return m.switchTab(tuiTabBrain)
	case "graph":
		if rest != "" {
			m.graphQuery = rest
		}
		return m.switchTab(tuiTabGraph)
	case "filter":
		switch m.tab {
		case tuiTabBrain:
			m.brainQuery = rest
			return m.switchTab(tuiTabBrain)
		case tuiTabGraph:
			m.graphQuery = rest
			return m.switchTab(tuiTabGraph)
		default:
			m.filterQuery = rest
			m.cursor = 0
			visible := m.filteredSteps()
			if len(visible) > 0 {
				return m, tuiLoadStepDetail(m.root, visible[0].seq)
			}
			return m, nil
		}
	case "login":
		m.busy = true
		m.busyLabel = "Signing in..."
		return m, tuiInteractiveExec(m.root, "login")
	case "logout":
		cmd := "logout"
		if rest != "" {
			cmd += " " + rest
		}
		return m.startCmd("Logging out...", "", cmd, true)
	case "whoami":
		cmd := "whoami"
		if rest != "" {
			cmd += " " + rest
		}
		return m.startCmd("Checking connection...", "", cmd, false)
	case "push":
		cmd := "sync push"
		if rest != "" {
			cmd += " " + rest
		}
		return m.startCmd("Pushing to Trace...", "", cmd, true)
	case "pull":
		if rest == "" {
			m.toast = "Usage: /pull <fresh-checkout-dir>"
			m.toastIsErr = true
			return m, nil
		}
		return m.startCmdArgs("Pulling history...", "", []string{"sync", "pull", "--into", rest}, false)
	case "sync-preview":
		return m.startCmd("Previewing upload...", "", "sync --dry-run", false)
	case "auto-sync":
		arg := strings.ToLower(strings.TrimSpace(rest))
		if arg == "off" || arg == "disable" || arg == "false" {
			return m.startCmd("Disabling auto-sync...", "", "sync disable-auto", true)
		}
		return m.startCmd("Enabling auto-sync...", "", "sync enable-auto", true)
	case "why":
		if rest == "" {
			m.view = tuiModeWhyInput
			m.whyInput = ""
			return m, nil
		}
		m.busy = true
		m.busyLabel = "Looking up " + rest + "..."
		return m, tuiWhy(m.root, rest)
	case "diff":
		visible := m.filteredSteps()
		if len(visible) == 0 {
			m.toast = "No step selected"
			return m, nil
		}
		if m.cursor >= len(visible) {
			m.cursor = 0
		}
		return m, tuiLoadDiff(m.root, visible[m.cursor].seq)
	case "rewind", "rewind-code", "rewind-undo":
		undo := name == "rewind-undo"
		codeOnly := name == "rewind-code" || strings.Contains(rest, "--code-only")
		clean := strings.TrimSpace(strings.ReplaceAll(rest, "--code-only", ""))
		var seq int64
		if clean != "" {
			n, err := strconv.ParseInt(clean, 10, 64)
			if err != nil || n < 0 || (undo && n == 0) {
				m.toast = "Invalid step number: " + clean
				m.toastIsErr = true
				return m, nil
			}
			seq = n
		} else if !undo {
			visible := m.filteredSteps()
			if len(visible) == 0 {
				m.toast = "No step available to rewind"
				return m, nil
			}
			if m.cursor >= len(visible) {
				m.cursor = 0
			}
			seq = visible[m.cursor].seq
		}
		return m.startRewindPreview(seq, codeOnly && !undo, undo)
	case "export-pr":
		return m.startCmd("Exporting PR Markdown...", "", "export --format pr-markdown", false)
	case "copy":
		return m.copyActiveContent()
	case "brain-stale":
		return m.startCmdArgs("Checking stale Brain facts...", "trace-brain", []string{"--db", companions.DBPath(m.root, "brain"), "facts", "check-stale", "--graph-db", companions.DBPath(m.root, "graph")}, false)
	case "brain-export":
		return m.startCmdArgs("Exporting Brain Markdown...", "trace-brain", []string{"--db", companions.DBPath(m.root, "brain"), "export", "--format", "md"}, false)
	case "graph-report":
		return m.startCmdArgs("Building Graph HTML report...", "trace-graph", []string{"--db", companions.DBPath(m.root, "graph"), "--repo", m.root, "report", "--format", "html"}, false)
	case "refresh":
		return m.startCmd("Refreshing Brain & Graph...", "", "companions refresh", true)
	case "doctor":
		return m.startCmd("Running doctor...", "", "doctor", false)
	case "agents":
		return m.startCmd("Listing agents...", "", "agents", false)
	case "init":
		return m.startCmd("Initializing Trace...", "", "init", true)
	case "theme":
		target := strings.ToLower(strings.TrimSpace(rest))
		if target == "" {
			if m.theme == "light" {
				target = "dark"
			} else {
				target = "light"
			}
		}
		m.theme = applyTUITheme(target)
		m.toast = "theme: " + m.theme
		m.toastIsErr = false
		return m, nil
	default:
		// Run any arbitrary trace CLI subcommand cleanly.
		reload := name == "enable" || name == "disable"
		return m.startCmd("Running trace "+raw+"...", "", raw, reload)
	}
}

func (m tuiModel) activeCopyPayload() (string, string) {
	switch m.view {
	case tuiModeFullDiff:
		if strings.TrimSpace(m.diffText) != "" {
			return m.diffText, fmt.Sprintf("step #%d diff", m.detailSeq)
		}
	case tuiModeWhyResult:
		if strings.TrimSpace(m.whyText) != "" {
			return m.whyText, "why result"
		}
	case tuiModeCmdOutput:
		if strings.TrimSpace(m.cmdOutput) != "" {
			return m.cmdOutput, m.cmdTitle
		}
	}
	switch m.tab {
	case tuiTabTimeline:
		if strings.TrimSpace(m.detailText) != "" {
			return strings.TrimSpace(m.detailText), fmt.Sprintf("step #%d", m.detailSeq)
		}
	case tuiTabBrain:
		if m.brainCursor >= 0 && m.brainCursor < len(m.brainCtx.Memories) {
			return m.brainCtx.Memories[m.brainCursor].Content, "Brain memory"
		}
	case tuiTabGraph:
		if m.graphCursor >= 0 && m.graphCursor < len(m.graphCtx.Symbols) {
			sym := m.graphCtx.Symbols[m.graphCursor]
			return fmt.Sprintf("%s:%d %s %s", sym.File, sym.Line, sym.Kind, nonEmpty(sym.Signature, sym.Name)), sym.Name
		}
	case tuiTabSync:
		if m.syncInfo.endpoint != "" {
			return m.syncInfo.endpoint, "sync endpoint"
		}
	}
	return "", ""
}

func (m tuiModel) copyActiveContent() (tea.Model, tea.Cmd) {
	payload, label := m.activeCopyPayload()
	if payload == "" {
		m.toast = "Nothing selected to copy"
		m.toastIsErr = true
		return m, nil
	}
	// OSC-52 writes directly to the controlling terminal clipboard (works over SSH/tmux).
	if isCharDevice(os.Stdout) {
		_, _ = osc52.New(payload).WriteTo(os.Stdout)
	}
	m.toast = "copied " + label
	m.toastIsErr = false
	return m, nil
}

func (m tuiModel) handleSlashInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := m.filteredSlashCommands()
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.view = tuiModeNormal
		m.slashInput = ""
		m.slashCursor = 0
		m.historyIdx = len(m.slashHistory)
	case tea.KeyCtrlR:
		if len(m.slashHistory) > 0 {
			if m.historyIdx > 0 {
				m.historyIdx--
			} else {
				m.historyIdx = len(m.slashHistory) - 1
			}
			m.slashInput = m.slashHistory[m.historyIdx]
			m.slashCursor = 0
		}
	case tea.KeyUp:
		if m.slashCursor > 0 {
			m.slashCursor--
		}
	case tea.KeyDown:
		if m.slashCursor < len(items)-1 {
			m.slashCursor++
		}
	case tea.KeyTab:
		if len(items) > 0 && m.slashCursor >= 0 && m.slashCursor < len(items) {
			m.slashInput = strings.TrimPrefix(items[m.slashCursor].name, "/") + " "
			m.slashCursor = 0
		}
	case tea.KeyBackspace:
		runes := []rune(m.slashInput)
		if len(runes) > 0 {
			m.slashInput = string(runes[:len(runes)-1])
			m.slashCursor = 0
			m.historyIdx = len(m.slashHistory)
		} else {
			m.view = tuiModeNormal
		}
	case tea.KeyEnter:
		raw := strings.TrimSpace(m.slashInput)
		// If user didn't pass extra args and has an autocomplete item highlighted, use it.
		if !strings.Contains(raw, " ") && len(items) > 0 && m.slashCursor >= 0 && m.slashCursor < len(items) {
			raw = items[m.slashCursor].name
		}
		return m.executeSlashCommand(raw)
	default:
		text := string(msg.Runes)
		if m.slashInput == "" && text == "/" {
			// Avoid double slash `//` when user hits `/` twice.
			return m, nil
		}
		m.slashInput += text
		m.slashCursor = 0
		m.historyIdx = len(m.slashHistory)
	}
	return m, nil
}

func (m tuiModel) handleWhyInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.view = tuiModeNormal
	case tea.KeyBackspace:
		runes := []rune(m.whyInput)
		if len(runes) > 0 {
			m.whyInput = string(runes[:len(runes)-1])
		}
	case tea.KeyEnter:
		if strings.TrimSpace(m.whyInput) != "" {
			m.busy = true
			m.busyLabel = "Looking up " + strings.TrimSpace(m.whyInput) + "..."
			return m, tuiWhy(m.root, strings.TrimSpace(m.whyInput))
		}
	default:
		m.whyInput += string(msg.Runes)
	}
	return m, nil
}

func (m tuiModel) handleFilterInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	active := &m.filterQuery
	if m.tab == tuiTabBrain {
		active = &m.brainQuery
	} else if m.tab == tuiTabGraph {
		active = &m.graphQuery
	}
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.view = tuiModeNormal
	case tea.KeyBackspace:
		runes := []rune(*active)
		if len(runes) > 0 {
			*active = string(runes[:len(runes)-1])
		}
	case tea.KeyEnter:
		m.view = tuiModeNormal
		if m.tab == tuiTabTimeline {
			m.cursor = 0
			visible := m.filteredSteps()
			if len(visible) > 0 {
				return m, tuiLoadStepDetail(m.root, visible[0].seq)
			}
			return m, nil
		}
		m.busy = true
		m.busyLabel = "Searching..."
		return m, tuiQueryCompanions(m.root, m.tab, *active)
	default:
		*active += string(msg.Runes)
		if m.tab == tuiTabTimeline {
			m.cursor = 0
		}
	}
	return m, nil
}

func (m tuiModel) View() string {
	if m.err != nil {
		return fmt.Sprintf("error: %v\n", m.err)
	}
	w, h := m.width, m.height
	if w < 64 {
		w = 104
	}
	if h < 18 {
		h = 32
	}
	if m.view == tuiModeAgent {
		return m.renderAgentView(w, h)
	}

	header := m.renderHeader(w)
	commandBar := m.renderCommandBar(w)
	footer := m.renderFooter()

	chromeLines := strings.Count(header, "\n") + 1 + strings.Count(commandBar, "\n") + 1 + 1
	bodyH := h - chromeLines
	if bodyH < 7 {
		bodyH = 7
	}

	var body string
	switch m.view {
	case tuiModeWhyInput:
		body = tuiPanelFocusStyle.Width(w - 2).Height(bodyH).Render(
			tuiTitleStyle.Render("Trace Why — line provenance") + "\n\n" +
				tuiDimStyle.Render("Enter a repository path and line number (e.g. internal/auth.go:42):") + "\n\n" +
				"  › " + m.whyInput + "█\n\n" +
				tuiDimStyle.Render("enter search   esc cancel"),
		)
	case tuiModeWhyResult:
		body = tuiPanelFocusStyle.Width(w - 2).Height(bodyH).Render(
			tuiTitleStyle.Render("Trace Why Result") + "\n\n" +
				sliceLines(m.whyText, m.scrollRight, bodyH-4),
		)
	case tuiModeRewind:
		actions := tuiKeyStyle.Render("[esc]") + " cancel"
		if m.rewindPlan != "" {
			apply := tuiKeyStyle.Render("[y]") + " apply rewind   "
			if m.rewindUndo {
				apply = tuiKeyStyle.Render("[y]") + " undo rewind   "
			} else {
				apply += tuiKeyStyle.Render("[c]") + " code-only rewind (--code-only)   "
			}
			actions = apply + actions
		}
		body = tuiPanelFocusStyle.Width(w - 2).Height(bodyH).Render(
			sliceLines(m.rewindPreview, m.scrollRight, bodyH-4) + "\n" + actions,
		)
	case tuiModeCmdOutput:
		body = tuiPanelFocusStyle.Width(w - 2).Height(bodyH).Render(
			tuiTitleStyle.Render("$ "+m.cmdTitle) + "\n\n" +
				sliceLines(m.cmdOutput, m.scrollRight, bodyH-4),
		)
	case tuiModeFullDiff:
		diffView := colorizeDiff(m.diffText)
		if strings.TrimSpace(diffView) == "" {
			diffView = tuiDimStyle.Render("No file changes recorded in this keyframe.")
		}
		body = tuiPanelFocusStyle.Width(w - 2).Height(bodyH).Render(
			tuiTitleStyle.Render(fmt.Sprintf("Step #%d Diff", m.detailSeq)) + "\n\n" +
				sliceLines(diffView, m.scrollRight, bodyH-4),
		)
	case tuiModeHelp:
		body = m.renderHelp(w, bodyH)
	default:
		switch m.tab {
		case tuiTabTimeline:
			body = m.renderTimeline(w, bodyH)
		case tuiTabBrain:
			body = m.renderBrain(w, bodyH)
		case tuiTabGraph:
			body = m.renderGraph(w, bodyH)
		case tuiTabSync:
			body = m.renderSync(w, bodyH)
		case tuiTabStats:
			body = m.renderStats(w, bodyH)
		}
	}
	return header + "\n" + body + "\n" + commandBar + "\n" + footer
}

func (m tuiModel) renderHeader(width int) string {
	tabs := []string{"1 Timeline", "2 Brain", "3 Graph", "4 Sync", "5 Stats"}
	var line1 strings.Builder
	line1.WriteString(tuiBrandStyle.Render("TRACE"))
	line1.WriteString(" ")
	line1.WriteString(tuiRepoStyle.Render(nonEmpty(filepath.Base(m.root), "workspace")))
	line1.WriteString("   ")
	for i, label := range tabs {
		if i == m.tab {
			line1.WriteString(tuiTabActive.Render(label))
		} else {
			line1.WriteString(tuiTabIdle.Render(label))
		}
		line1.WriteString(" ")
	}

	// Quiet telemetry strip on line 2 (OpenCode / K9s / Droid style).
	var parts []string
	if m.uninitialized {
		parts = append(parts, tuiWarnDot.Render("○")+" "+tuiDimStyle.Render("uninitialized (run /init)"))
	} else if m.syncInfo.daemonUp {
		parts = append(parts, tuiOkDot.Render("●")+" "+tuiDimStyle.Render("daemon"))
	} else {
		parts = append(parts, tuiSubtleStyle.Render("○")+" "+tuiDimStyle.Render("daemon idle"))
	}

	if m.syncInfo.configured {
		if m.syncInfo.expired {
			parts = append(parts, tuiErrDot.Render("●")+" "+tuiDimStyle.Render("login expired"))
		} else if m.syncInfo.paused {
			parts = append(parts, tuiWarnDot.Render("●")+" "+tuiDimStyle.Render("sync paused"))
		} else {
			parts = append(parts, tuiOkDot.Render("●")+" "+tuiDimStyle.Render("connected"))
		}
		if m.syncInfo.pending > 0 {
			parts = append(parts, tuiWarnDot.Render(fmt.Sprintf("↑ %d pending", m.syncInfo.pending)))
		} else {
			parts = append(parts, tuiDimStyle.Render("↑ synced"))
		}
	} else {
		parts = append(parts, tuiSubtleStyle.Render("○")+" "+tuiDimStyle.Render("local only"))
	}

	if len(m.activeAgents) > 0 {
		names := make([]string, 0, min(len(m.activeAgents), 3))
		for i, ag := range m.activeAgents {
			if i >= 3 {
				break
			}
			names = append(names, nonEmpty(ag.agent, "agent"))
		}
		parts = append(parts, tuiOkDot.Render(fmt.Sprintf("● %d live (%s)", len(m.activeAgents), strings.Join(names, ", "))))
	}

	brainSt := nonEmpty(m.companionInfo.Brain.Status, "idle")
	graphSt := nonEmpty(m.companionInfo.Graph.Status, "idle")
	parts = append(parts, tuiDimStyle.Render(fmt.Sprintf("brain:%s · graph:%s", brainSt, graphSt)))

	if m.busy {
		spinner := tuiSpinnerFrames[m.spinFrame%len(tuiSpinnerFrames)]
		parts = append(parts, lipgloss.NewStyle().Foreground(colAccent).Render(spinner+" "+m.busyLabel))
	} else if m.toast != "" {
		if m.toastIsErr {
			parts = append(parts, tuiErrDot.Render("! "+m.toast))
		} else {
			parts = append(parts, tuiOkDot.Render("✓ "+m.toast))
		}
	}

	line2 := " " + strings.Join(parts, tuiSubtleStyle.Render("   ·   "))
	return line1.String() + "\n" + line2
}

func (m tuiModel) renderCommandBar(width int) string {
	innerW := width - 2
	if m.view != tuiModeSlash {
		// Truncate plain text BEFORE applying ANSI styles so escape sequences are never sliced.
		hintText := truncate("Type / for commands  (/push, /login, /logout, /whoami, /why, /rewind, /remember, /help)", max(12, width-8))
		prompt := lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render("› ") + tuiDimStyle.Render(hintText)
		return tuiBarStyle.Width(innerW).Render(prompt)
	}

	// Active slash command bar with clean live autocomplete menu right above the input.
	items := m.filteredSlashCommands()
	var popup strings.Builder
	maxShown := 7
	if len(items) == 0 {
		popup.WriteString(tuiDimStyle.Render("  Run custom command: trace "+strings.TrimPrefix(strings.TrimSpace(m.slashInput), "/")) + "\n")
	} else {
		start := 0
		if m.slashCursor >= maxShown {
			start = m.slashCursor - maxShown + 1
		}
		end := start + maxShown
		if end > len(items) {
			end = len(items)
		}
		for i := start; i < end; i++ {
			it := items[i]
			marker := "  "
			if i == m.slashCursor {
				marker = "› "
			}
			row := fmt.Sprintf("%s%-20s %-9s %s", marker, it.usage, it.category, truncate(it.desc, max(16, width-38)))
			if i == m.slashCursor {
				popup.WriteString(tuiSelectStyle.Width(innerW-2).Render(row) + "\n")
			} else {
				styled := fmt.Sprintf("%s%-20s %s %s",
					marker,
					tuiKeyStyle.Render(it.usage),
					tuiBadgeCat.Render(fmt.Sprintf("%-9s", it.category)),
					tuiDimStyle.Render(truncate(it.desc, max(16, width-38))),
				)
				popup.WriteString(styled + "\n")
			}
		}
		if len(items) > maxShown {
			popup.WriteString(tuiSubtleStyle.Render(fmt.Sprintf("  … %d commands (↑/↓ select · tab complete · enter run)", len(items))) + "\n")
		}
	}

	inputLine := lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render("› /") + m.slashInput + "█"
	popupBox := tuiPanelStyle.Width(innerW).Render(strings.TrimRight(popup.String(), "\n"))
	inputBox := tuiBarActiveStyle.Width(innerW).Render(inputLine)
	return popupBox + "\n" + inputBox
}

func (m tuiModel) renderTimeline(width, height int) string {
	visible := m.filteredSteps()
	leftW := width * 36 / 100
	if leftW < 28 {
		leftW = 28
	}
	rightW := width - leftW - 6
	if rightW < 26 {
		rightW = 26
	}

	var left strings.Builder
	title := fmt.Sprintf("Steps (%d)", len(visible))
	if m.view == tuiModeFilter {
		title = fmt.Sprintf("Filter: %s█", m.filterQuery)
	} else if m.filterQuery != "" {
		title = fmt.Sprintf("Steps (%d · %q)", len(visible), m.filterQuery)
	}
	left.WriteString(tuiTitleStyle.Render(title) + "\n")

	maxRows := height - 3
	if maxRows < 3 {
		maxRows = 3
	}
	start := 0
	if m.cursor >= maxRows {
		start = m.cursor - maxRows + 1
	}
	if len(visible) == 0 {
		left.WriteString("\n" + tuiDimStyle.Render("No keyframes recorded yet.\nStart an AI agent or run /init."))
	} else {
		for i := start; i < len(visible) && i < start+maxRows; i++ {
			s := visible[i]
			prefix := "  "
			if i == m.cursor {
				prefix = "› "
			}
			age := shortAge(s.createdAt)
			promptW := leftW - 24
			if promptW < 8 {
				promptW = 8
			}
			line := fmt.Sprintf("%s#%-3d %-8s %-4s %s", prefix, s.seq, truncate(nonEmpty(s.agent, "agent"), 8), age, truncate(strings.ReplaceAll(s.prompt, "\n", " "), promptW))
			if i == m.cursor {
				line = tuiSelectStyle.Width(leftW - 2).Render(line)
			}
			left.WriteString(line + "\n")
		}
	}

	var right strings.Builder
	if len(visible) == 0 {
		if m.filterQuery != "" {
			right.WriteString(tuiDimStyle.Render(fmt.Sprintf("No steps match %q. Press [Esc] or run /clear to reset.", m.filterQuery)))
		} else {
			right.WriteString(m.renderWelcomeCard())
		}
	} else {
		combined := m.detailText
		if strings.TrimSpace(m.diffText) != "" {
			combined += "\nDiff\n" + colorizeDiff(m.diffText)
		}
		right.WriteString(sliceLines(combined, m.scrollRight, maxRows+1))
	}

	leftStyle, rightStyle := tuiPanelStyle, tuiPanelStyle
	if m.pane == tuiPaneLeft {
		leftStyle = tuiPanelFocusStyle
	} else {
		rightStyle = tuiPanelFocusStyle
	}
	leftBox := leftStyle.Width(leftW).Height(height - 2).Render(left.String())
	rightBox := rightStyle.Width(rightW).Height(height - 2).Render(right.String())
	return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, rightBox)
}

func (m tuiModel) renderWelcomeCard() string {
	check := func(ok bool) string {
		if ok {
			return tuiOkDot.Render("✓")
		}
		return tuiSubtleStyle.Render("○")
	}
	var b strings.Builder
	b.WriteString(tuiTitleStyle.Render("Welcome to Trace Command Center") + "\n")
	b.WriteString(tuiDimStyle.Render("Every coding-agent turn, remembered locally — zero Git pollution.") + "\n\n")
	b.WriteString(tuiTitleStyle.Render("Quick Start Checklist") + "\n")
	fmt.Fprintf(&b, "  %s Repository initialized   %s\n", check(!m.uninitialized), tuiDimStyle.Render("run /init (or press i)"))
	fmt.Fprintf(&b, "  %s Local daemon & hooks     %s\n", check(m.syncInfo.daemonUp), tuiDimStyle.Render("run /enable or /agents"))
	fmt.Fprintf(&b, "  %s Optional cloud sync      %s\n\n", check(m.syncInfo.configured), tuiDimStyle.Render("run /login (or stay 100% local)"))
	b.WriteString(tuiTitleStyle.Render("Try These Commands") + "\n")
	b.WriteString("  " + tuiKeyStyle.Render("/") + " or " + tuiKeyStyle.Render("Ctrl+K") + "   Open live slash-command autocomplete\n")
	b.WriteString("  " + tuiKeyStyle.Render("t") + "             Switch theme (dark / light / mono)\n")
	b.WriteString("  " + tuiKeyStyle.Render("?") + "             View all keyboard shortcuts\n")
	return b.String()
}

func (m tuiModel) renderBrain(width, height int) string {
	leftW := width * 42 / 100
	if leftW < 30 {
		leftW = 30
	}
	rightW := width - leftW - 6
	if rightW < 26 {
		rightW = 26
	}
	maxRows := height - 3
	if maxRows < 3 {
		maxRows = 3
	}

	var left strings.Builder
	hdr := fmt.Sprintf("Brain Memories (%d)", len(m.brainCtx.Memories))
	if m.view == tuiModeFilter {
		hdr = fmt.Sprintf("Search Brain: %s█", m.brainQuery)
	} else if m.brainQuery != "" {
		hdr = fmt.Sprintf("Brain (%d · %q)", len(m.brainCtx.Memories), m.brainQuery)
	}
	left.WriteString(tuiTitleStyle.Render(hdr) + "\n")
	if len(m.brainCtx.Memories) == 0 {
		left.WriteString("\n" + tuiDimStyle.Render("No memories loaded.\nPress [f] to search, [R] to refresh, or run /brain-stale."))
	} else {
		start := 0
		if m.brainCursor >= maxRows {
			start = m.brainCursor - maxRows + 1
		}
		for i := start; i < len(m.brainCtx.Memories) && i < start+maxRows; i++ {
			mem := m.brainCtx.Memories[i]
			prefix := "  "
			if i == m.brainCursor {
				prefix = "› "
			}
			line := fmt.Sprintf("%s[%-7s] %s", prefix, truncate(nonEmpty(mem.Scope, "proj"), 7), truncate(strings.ReplaceAll(mem.Content, "\n", " "), max(10, leftW-15)))
			if i == m.brainCursor {
				line = tuiSelectStyle.Width(leftW - 2).Render(line)
			}
			left.WriteString(line + "\n")
		}
	}

	var right strings.Builder
	if len(m.brainCtx.Memories) == 0 || m.brainCursor >= len(m.brainCtx.Memories) {
		right.WriteString(tuiTitleStyle.Render("Brain Actions") + "\n\n")
		right.WriteString(tuiDimStyle.Render("  [f] or /brain <q>   Search local memories\n  [c] or /brain-stale Cross-check facts vs code graph\n  [e] or /brain-export Export redacted Obsidian Markdown\n  [R] or /refresh     Import latest Trace history"))
	} else {
		mem := m.brainCtx.Memories[m.brainCursor]
		var detail strings.Builder
		fmt.Fprintf(&detail, "Memory %s\n", mem.ID)
		fmt.Fprintf(&detail, "Scope: %s  ·  Source: %s  ·  Created: %s\n\n", nonEmpty(mem.Scope, "project"), nonEmpty(mem.Source, "local"), formatUnixMillis(mem.CreatedAt))
		detail.WriteString(strings.TrimSpace(mem.Content))
		right.WriteString(sliceLines(detail.String(), m.scrollRight, maxRows+1))
	}

	leftStyle, rightStyle := tuiPanelStyle, tuiPanelStyle
	if m.pane == tuiPaneLeft {
		leftStyle = tuiPanelFocusStyle
	} else {
		rightStyle = tuiPanelFocusStyle
	}
	return lipgloss.JoinHorizontal(lipgloss.Top,
		leftStyle.Width(leftW).Height(height-2).Render(left.String()),
		rightStyle.Width(rightW).Height(height-2).Render(right.String()),
	)
}

func (m tuiModel) renderGraph(width, height int) string {
	leftW := width * 44 / 100
	if leftW < 30 {
		leftW = 30
	}
	rightW := width - leftW - 6
	if rightW < 26 {
		rightW = 26
	}
	maxRows := height - 3
	if maxRows < 3 {
		maxRows = 3
	}

	var left strings.Builder
	hdr := fmt.Sprintf("Code Graph Symbols (%d)", len(m.graphCtx.Symbols))
	if m.view == tuiModeFilter {
		hdr = fmt.Sprintf("Search Graph: %s█", m.graphQuery)
	} else if m.graphQuery != "" {
		hdr = fmt.Sprintf("Graph (%d · %q)", len(m.graphCtx.Symbols), m.graphQuery)
	}
	left.WriteString(tuiTitleStyle.Render(hdr) + "\n")
	if len(m.graphCtx.Symbols) == 0 {
		left.WriteString("\n" + tuiDimStyle.Render("No symbols loaded.\nPress [f] to search, [R] to index, or [e] for HTML report."))
	} else {
		start := 0
		if m.graphCursor >= maxRows {
			start = m.graphCursor - maxRows + 1
		}
		for i := start; i < len(m.graphCtx.Symbols) && i < start+maxRows; i++ {
			sym := m.graphCtx.Symbols[i]
			prefix := "  "
			if i == m.graphCursor {
				prefix = "› "
			}
			line := fmt.Sprintf("%s%-8s %s", prefix, truncate(sym.Kind, 8), truncate(sym.Name+" · "+sym.File, max(10, leftW-14)))
			if i == m.graphCursor {
				line = tuiSelectStyle.Width(leftW - 2).Render(line)
			}
			left.WriteString(line + "\n")
		}
	}

	var right strings.Builder
	if len(m.graphCtx.Symbols) == 0 || m.graphCursor >= len(m.graphCtx.Symbols) {
		right.WriteString(tuiTitleStyle.Render("Graph Actions") + "\n\n")
		right.WriteString(tuiDimStyle.Render("  [f] or /graph <q>    Search indexed symbols\n  [e] or /graph-report Build offline HTML architecture report\n  [R] or /refresh      Re-analyze repository"))
	} else {
		sym := m.graphCtx.Symbols[m.graphCursor]
		var detail strings.Builder
		fmt.Fprintf(&detail, "%s  (%s)\n", sym.Name, sym.Kind)
		fmt.Fprintf(&detail, "Location: %s:%d\n", sym.File, sym.Line)
		if strings.TrimSpace(sym.Signature) != "" {
			fmt.Fprintf(&detail, "\nSignature\n  %s\n", strings.TrimSpace(sym.Signature))
		}
		var rels []string
		for _, r := range m.graphCtx.Relations {
			if r.From == sym.Name || r.To == sym.Name {
				rels = append(rels, fmt.Sprintf("  %s -[%s/%s]-> %s (%s:%d)", r.From, r.Kind, nonEmpty(r.Resolution, "lexical"), r.To, r.File, r.Line))
			}
		}
		if len(rels) > 0 {
			detail.WriteString("\nRelationships\n" + strings.Join(rels, "\n"))
		} else if len(m.graphCtx.Relations) > 0 {
			detail.WriteString(fmt.Sprintf("\nMatched Relations (%d)\n", len(m.graphCtx.Relations)))
			for i, r := range m.graphCtx.Relations {
				if i >= 15 {
					break
				}
				fmt.Fprintf(&detail, "  %s -[%s]-> %s\n", r.From, r.Kind, r.To)
			}
		}
		right.WriteString(sliceLines(detail.String(), m.scrollRight, maxRows+1))
	}

	leftStyle, rightStyle := tuiPanelStyle, tuiPanelStyle
	if m.pane == tuiPaneLeft {
		leftStyle = tuiPanelFocusStyle
	} else {
		rightStyle = tuiPanelFocusStyle
	}
	return lipgloss.JoinHorizontal(lipgloss.Top,
		leftStyle.Width(leftW).Height(height-2).Render(left.String()),
		rightStyle.Width(rightW).Height(height-2).Render(right.String()),
	)
}

func (m tuiModel) renderSync(width, height int) string {
	var b strings.Builder
	b.WriteString(tuiTitleStyle.Render("Sync & Auth") + "\n\n")

	if !m.syncInfo.configured {
		b.WriteString(tuiSubtleStyle.Render("○ ") + "Not connected — running 100% locally.\n\n")
		b.WriteString(tuiDimStyle.Render("Your history, Brain memories, and Graph index stay on this machine.\nPress [L] or run /login whenever you want optional encrypted sync to your Trace dashboard.\n"))
	} else {
		dot := tuiOkDot.Render("● Connected")
		if m.syncInfo.expired {
			dot = tuiErrDot.Render("● Expired — run /login")
		} else if m.syncInfo.paused {
			dot = tuiWarnDot.Render("● Paused — run `trace enable`")
		}
		scope := "project"
		if m.syncInfo.device {
			scope = "account (all projects)"
		}
		fmt.Fprintf(&b, "  Status       %s\n", dot)
		fmt.Fprintf(&b, "  Endpoint     %s\n", m.syncInfo.endpoint)
		fmt.Fprintf(&b, "  Project      %s (%s · %s)\n", nonEmpty(m.syncInfo.remote, "-"), nonEmpty(m.syncInfo.mode, "personal"), scope)
		fmt.Fprintf(&b, "  Auto-sync    %t\n", m.syncInfo.autoSync)
		fmt.Fprintf(&b, "  Pending      %d rows\n", m.syncInfo.pending)
		fmt.Fprintf(&b, "  Expires      %s\n", formatUnixMillis(m.syncInfo.expiresAt))
		fmt.Fprintf(&b, "  Last sync    %s\n", formatUnixMillis(m.syncInfo.health.LastSuccess))
		if m.syncInfo.health.LastError != "" {
			fmt.Fprintf(&b, "  Last error   %s\n", tuiErrDot.Render(m.syncInfo.health.LastError))
		}
	}

	b.WriteString("\n" + tuiTitleStyle.Render("Quick Actions") + "\n\n")
	b.WriteString("  " + tuiKeyStyle.Render("[P]") + " /push          Refresh context and upload local history now\n")
	b.WriteString("  " + tuiKeyStyle.Render("[p]") + " /sync-preview  Audit exact files & redaction before uploading\n")
	b.WriteString("  " + tuiKeyStyle.Render("[a]") + " /auto-sync     Toggle background uploads for this project\n")
	b.WriteString("  " + tuiKeyStyle.Render("[v]") + " /whoami        Verify live token & device with server\n")
	b.WriteString("  " + tuiKeyStyle.Render("[L]") + " /login         Connect this computer via browser code\n")
	b.WriteString("  " + tuiKeyStyle.Render("[X]") + " /logout        Revoke server token & wipe local credentials\n")
	b.WriteString("  " + tuiKeyStyle.Render("[D]") + " /doctor        Run full diagnostics (hooks, daemon, spool)\n")

	return tuiPanelFocusStyle.Width(width - 2).Height(height - 2).Render(sliceLines(b.String(), m.scrollRight, height-4))
}

func (m tuiModel) renderStats(width, height int) string {
	var b strings.Builder
	b.WriteString(tuiTitleStyle.Render("Repository & AI Attribution") + "\n\n")
	fmt.Fprintf(&b, "  Repository   %s\n", m.root)
	fmt.Fprintf(&b, "  Keyframes    %d    Sessions  %d    Turns  %d    Ops  %d\n", len(m.steps), m.sessionCount, m.statsInfo.turns, m.statsInfo.ops)
	fmt.Fprintf(&b, "  Tokens       %d in / %d out    Storage  %s\n", m.statsInfo.tokensIn, m.statsInfo.tokensOut, formatBytes(m.statsInfo.storageBytes))
	fmt.Fprintf(&b, "  Companions   Brain: %s   Graph: %s\n", nonEmpty(m.companionInfo.Brain.Status, "idle"), nonEmpty(m.companionInfo.Graph.Status, "idle"))

	if len(m.activeAgents) > 0 {
		b.WriteString("\n" + tuiTitleStyle.Render(fmt.Sprintf("Live Agents (%d active)", len(m.activeAgents))) + "\n\n")
		for _, ag := range m.activeAgents {
			wt := filepath.Base(nonEmpty(ag.worktree, m.root))
			fmt.Fprintf(&b, "  %s %-13s active %-4s  worktree: %s\n", tuiOkDot.Render("●"), truncate(nonEmpty(ag.agent, "agent"), 13), shortAge(ag.startedAt), wt)
		}
	}

	if a := m.statsInfo.attribution; a != nil {
		b.WriteString("\n" + tuiTitleStyle.Render("AI Code Attribution") + "\n\n")
		bar := renderBar(a.AIPercent, 24)
		fmt.Fprintf(&b, "  Agent Ops    %s  %.1f%% (%d / %d)\n", bar, a.AIPercent, a.AttributedOps, a.AttributedOps+a.UnattributedOps)
		fmt.Fprintf(&b, "  Files        %d agent-touched / %d total\n", a.AgentFiles, a.TotalFiles)
		if len(a.ByAgent) > 0 {
			b.WriteString("\n  Per-Agent Breakdown\n")
			totalOps := a.AttributedOps
			if totalOps == 0 {
				totalOps = 1
			}
			for _, ag := range a.ByAgent {
				pct := float64(ag.Ops) * 100 / float64(totalOps)
				fmt.Fprintf(&b, "    %-13s %s  %3d ops · %2d files · %d turns\n",
					truncate(ag.Agent, 13), renderBar(pct, 16), ag.Ops, ag.FilesTouched, ag.Turns)
			}
		}
	}

	return tuiPanelFocusStyle.Width(width - 2).Height(height - 2).Render(sliceLines(b.String(), m.scrollRight, height-4))
}

func (m tuiModel) renderHelp(width, height int) string {
	var b strings.Builder
	b.WriteString(tuiTitleStyle.Render("Trace Command Center — Shortcuts & /commands") + "\n\n")
	b.WriteString("Navigation\n")
	b.WriteString("  1-5 / Tab      Switch tabs (Timeline, Brain, Graph, Sync, Stats)\n")
	b.WriteString("  h / l          Focus left list or right detail pane\n")
	b.WriteString("  j / k / ↑ / ↓  Move selection or scroll detail pane (mouse wheel supported)\n")
	b.WriteString("  PgUp / PgDn    Scroll detail/diff/output quickly\n")
	b.WriteString("  f              Quick filter current tab\n")
	b.WriteString("  / or Ctrl+P    Open live /command bar with autocomplete\n\n")
	b.WriteString("Actions\n")
	b.WriteString("  d / Enter      Full colorized diff (Timeline)\n")
	b.WriteString("  w              Line blame (`trace why file:line`)\n")
	b.WriteString("  r              Rewind dry-run preview ([y] full · [c] code-only)\n")
	b.WriteString("  e              Export (Timeline: PR .md · Brain: Obsidian .md · Graph: HTML)\n")
	b.WriteString("  P              Push local history (`trace sync push`)\n")
	b.WriteString("  R / D          Refresh Brain & Graph  /  Run `trace doctor`\n")
	b.WriteString("  ? / Esc / q    Close help / Back / Quit\n")
	return tuiPanelFocusStyle.Width(width - 2).Height(height - 2).Render(sliceLines(b.String(), m.scrollRight, height-4))
}

func (m tuiModel) renderFooter() string {
	switch m.view {
	case tuiModeSlash:
		return tuiFooterStyle.Render(" ↑/↓ select   tab complete   enter run   esc cancel")
	case tuiModeFilter:
		return tuiFooterStyle.Render(" enter apply filter   esc cancel")
	case tuiModeRewind:
		return tuiFooterStyle.Render(" ↑/↓ scroll   esc cancel")
	case tuiModeWhyInput:
		return tuiFooterStyle.Render(" enter lookup   esc cancel")
	case tuiModeHelp:
		return tuiFooterStyle.Render(" ? / esc close help   / commands   q quit")
	case tuiModeFullDiff, tuiModeWhyResult, tuiModeCmdOutput:
		return tuiFooterStyle.Render(" ↑/↓/PgUp/PgDn scroll   / commands   esc back   q quit")
	default:
		switch m.tab {
		case tuiTabTimeline:
			return tuiFooterStyle.Render(" / commands   h/l pane   j/k move   f filter   d diff   w why   r rewind   e PR.md   ? help   q quit")
		case tuiTabBrain:
			return tuiFooterStyle.Render(" / commands   f search   c check-stale   e export.md   R refresh   ? help   q quit")
		case tuiTabGraph:
			return tuiFooterStyle.Render(" / commands   f query   e html report   R re-analyze   ? help   q quit")
		case tuiTabSync:
			return tuiFooterStyle.Render(" / commands   P push   p preview   a auto-sync   v whoami   L login   X logout   ? help   q quit")
		default:
			return tuiFooterStyle.Render(" / commands   R refresh   D doctor   P push   1-5 tabs   ? help   q quit")
		}
	}
}

func renderBar(pct float64, width int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int(pct/100*float64(width) + 0.5)
	if filled > width {
		filled = width
	}
	return tuiOkDot.Render(strings.Repeat("█", filled)) + tuiSubtleStyle.Render(strings.Repeat("░", width-filled))
}

func shortAge(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	d := time.Since(time.UnixMilli(ms))
	if d < 0 {
		return "now"
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func colorizeDiff(raw string) string {
	if raw == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	var out strings.Builder
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			out.WriteString(tuiTitleStyle.Render(line))
		case strings.HasPrefix(line, "@@"):
			out.WriteString(tuiHunkStyle.Render(line))
		case strings.HasPrefix(line, "+"):
			out.WriteString(tuiAddStyle.Render(line))
		case strings.HasPrefix(line, "-"):
			out.WriteString(tuiDelStyle.Render(line))
		default:
			out.WriteString(line)
		}
		if i < len(lines)-1 {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func sliceLines(text string, offset, maxLines int) string {
	if maxLines < 1 {
		maxLines = 1
	}
	lines := strings.Split(text, "\n")
	if offset < 0 {
		offset = 0
	}
	if offset >= len(lines) {
		if len(lines) == 0 {
			return ""
		}
		offset = len(lines) - 1
	}
	end := offset + maxLines
	if end > len(lines) {
		end = len(lines)
	}
	return strings.Join(lines[offset:end], "\n")
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func tuiWhy(root, position string) tea.Cmd {
	return func() tea.Msg {
		jsonOutput := false
		cmd := whyCommand(&root, &jsonOutput)
		cmd.SetArgs([]string{"--messages", position})
		cmd.SilenceErrors = true
		cmd.SilenceUsage = true
		var out bytes.Buffer
		cmd.SetOut(&out)
		if err := cmd.Execute(); err != nil {
			return tuiWhyMsg{text: fmt.Sprintf("Could not find line: %v", err)}
		}
		return tuiWhyMsg{text: out.String()}
	}
}

func truncate(s string, n int) string {
	if n <= 1 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n-1]) + "…"
}

func runTUI(repoPath string) error {
	root, err := initializedRoot(repoPath)
	uninit := false
	if err != nil {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			root = wd
		}
		uninit = true
	}
	initialTheme := "dark"
	if os.Getenv("NO_COLOR") != "" {
		initialTheme = "mono"
	}
	m := tuiModel{
		root:          root,
		width:         104,
		height:        32,
		view:          tuiModeAgent,
		sidebarOpen:   true,
		uninitialized: uninit,
		theme:         applyTUITheme(initialTheme),
	}
	if uninit {
		m.syncInfo = loadTUISyncInfo(root, nil)
		m.toast = "Repo not initialized — type /init or /login"
	}
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err = p.Run()
	return err
}

func isInteractiveTTY() bool {
	return !accessible() && isCharDevice(os.Stdin) && isCharDevice(os.Stdout)
}

func isCharDevice(f *os.File) bool {
	if f == nil {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func tuiCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Open the interactive Trace terminal command center",
		RunE: func(c *cobra.Command, _ []string) error {
			return runTUI(*repoPath)
		},
	}
}
