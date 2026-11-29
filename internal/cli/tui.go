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
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	mcpserver "github.com/UseTrace-SI/trace-cli/internal/mcp"
	"github.com/UseTrace-SI/trace-cli/internal/restore"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
)

const (
	tuiTabTimeline = 0
	tuiTabBrain    = 1
	tuiTabGraph    = 2
	tuiTabStatus   = 3
)

const (
	tuiModeNormal    = 0
	tuiModeFullDiff  = 2
	tuiModeWhyInput  = 3
	tuiModeWhyResult = 4
	tuiModeFilter    = 5
	tuiModeRewind    = 6
	tuiModePalette   = 7
	tuiModeCmdOutput = 8
)

type tuiPaletteItem struct {
	cmd  string
	desc string
}

var tuiPaletteCommands = []tuiPaletteItem{
	{cmd: "doctor", desc: "Diagnose hooks, daemon, spool, and redaction key"},
	{cmd: "companions refresh", desc: "Re-index Trace Brain memories and Trace Graph symbols"},
	{cmd: "sync status", desc: "Check cloud sync status and pending uploads"},
	{cmd: "sync", desc: "Upload local history to hosted platform now"},
	{cmd: "agents", desc: "List detected and enabled AI coding agents"},
	{cmd: "status", desc: "Show repository, daemon, and session status"},
	{cmd: "stats", desc: "Show turn, session, and agent statistics"},
	{cmd: "review --no-launch", desc: "Preview multi-agent headless code review plan"},
	{cmd: "gc --dry-run", desc: "Preview garbage collection of expired keyframes"},
	{cmd: "init", desc: "Initialize Trace in this repository"},
}

type tuiStep struct {
	seq       int64
	agent     string
	prompt    string
	tag       string
	createdAt int64
}

type tuiModel struct {
	root          string
	width         int
	height        int
	tab           int
	view          int
	steps         []tuiStep
	sessionCount  int
	cursor        int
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
	paletteInput  string
	paletteCursor int
	cmdTitle      string
	cmdOutput     string
	uninitialized bool
	brainQuery    string
	brainCtx      companions.MemoryContext
	graphQuery    string
	graphCtx      companions.CodeContext
	companionInfo companions.Report
	statusMsg     string
	err           error
}

type tuiLoadedMsg struct {
	steps        []tuiStep
	sessionCount int
	companions   companions.Report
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
	seq  int64
	text string
}
type tuiCmdOutputMsg struct {
	title  string
	output string
	reload bool
}
type tuiContextMsg struct {
	tab   int
	brain companions.MemoryContext
	graph companions.CodeContext
}

var (
	tuiHeaderStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("62")).Padding(0, 1)
	tuiTabActive   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("63")).Padding(0, 1)
	tuiTabIdle     = lipgloss.NewStyle().Foreground(lipgloss.Color("248")).Padding(0, 1)
	tuiBorderStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("240")).Padding(0, 1)
	tuiSelectStyle = lipgloss.NewStyle().Bold(true).Reverse(true)
	tuiFooterStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	tuiAddStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	tuiDelStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	tuiHunkStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true)
	tuiDimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
)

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
		comp := companions.Report{Protocol: 1, Brain: companions.State{Status: "not_refreshed"}, Graph: companions.State{Status: "not_refreshed"}}
		if b, err := os.ReadFile(filepath.Join(root, ".trace", "companions", "status.json")); err == nil {
			_ = json.Unmarshal(b, &comp)
		}
		return tuiLoadedMsg{steps: steps, sessionCount: sessions, companions: comp}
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
		fmt.Fprintf(&detail, "Step #%d  [%s]  tag=%s\n", seq, nonEmpty(agent, "unknown"), nonEmpty(tag, "-"))
		if strings.TrimSpace(prompt) != "" {
			fmt.Fprintf(&detail, "\nPrompt:\n%s\n", strings.TrimSpace(prompt))
		}
		if strings.TrimSpace(reasoning) != "" {
			fmt.Fprintf(&detail, "\nReasoning:\n%s\n", truncate(strings.TrimSpace(reasoning), 600))
		}
		if len(files) > 0 {
			fmt.Fprintf(&detail, "\nChanged Files (%d):\n", len(files))
			for i, f := range files {
				if i >= 25 {
					fmt.Fprintf(&detail, "  ... +%d more\n", len(files)-25)
					break
				}
				fmt.Fprintf(&detail, "  • %s\n", f)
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

func tuiLoadRewindPreview(root string, seq int64) tea.Cmd {
	return func() tea.Msg {
		e, err := engine.Open(root)
		if err != nil {
			return tuiRewindPreviewMsg{text: fmt.Sprintf("error: %v", err)}
		}
		defer e.Close()
		target, err := e.ManifestAt(seq)
		if err != nil {
			return tuiRewindPreviewMsg{text: fmt.Sprintf("cannot read keyframe #%d: %v", seq, err)}
		}
		var latestSeq int64
		latest := manifest.Manifest{}
		if err := e.DB.QueryRow("SELECT seq FROM keyframes ORDER BY seq DESC LIMIT 1").Scan(&latestSeq); err == nil {
			latest, _ = e.ManifestAt(latestSeq)
		}
		plan := restore.Plan(latest, target)
		var b strings.Builder
		fmt.Fprintf(&b, "Rewind Dry-Run Preview -> Step #%d (from latest #%d)\n", seq, latestSeq)
		fmt.Fprintf(&b, "No files are modified here. Run `trace rewind %d` to apply.\n\n", seq)
		if len(plan) == 0 {
			b.WriteString("Working state matches target keyframe (0 files changed).\n")
		} else {
			fmt.Fprintf(&b, "Files affected (%d):\n", len(plan))
			for _, f := range plan {
				_, inLatest := latest[f]
				_, inTarget := target[f]
				marker := "~"
				switch {
				case !inLatest && inTarget:
					marker = "+"
				case inLatest && !inTarget:
					marker = "-"
				}
				fmt.Fprintf(&b, "  %s %s\n", marker, f)
			}
		}
		return tuiRewindPreviewMsg{seq: seq, text: b.String()}
	}
}

func tuiExecCommand(root, cmdLine string, reload bool) tea.Cmd {
	return func() tea.Msg {
		fields := strings.Fields(strings.TrimSpace(cmdLine))
		if len(fields) == 0 {
			return tuiCmdOutputMsg{title: "trace", output: "(empty command)"}
		}
		exe, err := os.Executable()
		if err != nil {
			exe = "trace"
		}
		args := []string{}
		if root != "" {
			args = append(args, "--repo", root)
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
		if err != nil {
			if text != "" {
				text += "\n\n"
			}
			text += fmt.Sprintf("exit error: %v", err)
		}
		if text == "" {
			text = "(completed with no output)"
		}
		return tuiCmdOutputMsg{title: "trace " + strings.Join(fields, " "), output: text, reload: reload}
	}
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
		out, err := mcpserver.GetContextWithLearned(ctx, e, mcpserver.ContextInput{Query: query, Limit: 20}, companions.LearnedOptions{})
		if err != nil {
			return tuiContextMsg{tab: tab}
		}
		return tuiContextMsg{tab: tab, brain: out.Brain, graph: out.Graph}
	}
}

func (m tuiModel) Init() tea.Cmd {
	if m.uninitialized {
		return nil
	}
	return tuiInit(m.root)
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

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tuiErrMsg:
		m.err = msg.err
		return m, tea.Quit
	case tuiLoadedMsg:
		m.steps = msg.steps
		m.sessionCount = msg.sessionCount
		m.companionInfo = msg.companions
		m.cursor = 0
		if len(m.steps) > 0 {
			return m, tuiLoadStepDetail(m.root, m.steps[0].seq)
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
		m.view = tuiModeWhyResult
		m.scrollRight = 0
		return m, nil
	case tuiRewindPreviewMsg:
		m.rewindSeq = msg.seq
		m.rewindPreview = msg.text
		m.view = tuiModeRewind
		m.scrollRight = 0
		return m, nil
	case tuiCmdOutputMsg:
		m.cmdTitle = msg.title
		m.cmdOutput = msg.output
		m.view = tuiModeCmdOutput
		m.scrollRight = 0
		m.statusMsg = ""
		if msg.reload && m.root != "" {
			return m, tuiInit(m.root)
		}
		return m, nil
	case tuiContextMsg:
		m.brainCtx = msg.brain
		m.graphCtx = msg.graph
		m.statusMsg = ""
		return m, nil
	case tea.KeyMsg:
		if m.view == tuiModeWhyInput {
			return m.handleWhyInput(msg)
		}
		if m.view == tuiModeFilter {
			return m.handleFilterInput(msg)
		}
		if m.view == tuiModePalette {
			return m.handlePaletteInput(msg)
		}
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case ":", "ctrl+p":
			m.view = tuiModePalette
			m.paletteInput = ""
			m.paletteCursor = 0
			return m, nil
		case "D":
			m.statusMsg = "Running trace doctor..."
			return m, tuiExecCommand(m.root, "doctor", false)
		case "R":
			m.statusMsg = "Refreshing Brain & Graph companions..."
			return m, tuiExecCommand(m.root, "companions refresh", true)
		case "S":
			m.statusMsg = "Checking sync status..."
			return m, tuiExecCommand(m.root, "sync status", false)
		case "y":
			if m.view == tuiModeRewind && m.rewindSeq > 0 {
				m.statusMsg = fmt.Sprintf("Rewinding to step #%d...", m.rewindSeq)
				return m, tuiExecCommand(m.root, fmt.Sprintf("rewind %d", m.rewindSeq), true)
			}
		case "1":
			m.tab, m.view, m.scrollRight = tuiTabTimeline, tuiModeNormal, 0
			return m, nil
		case "2":
			m.tab, m.view, m.scrollRight = tuiTabBrain, tuiModeNormal, 0
			m.statusMsg = "Loading Brain memories..."
			return m, tuiQueryCompanions(m.root, tuiTabBrain, m.brainQuery)
		case "3":
			m.tab, m.view, m.scrollRight = tuiTabGraph, tuiModeNormal, 0
			m.statusMsg = "Loading Graph symbols..."
			return m, tuiQueryCompanions(m.root, tuiTabGraph, m.graphQuery)
		case "4":
			m.tab, m.view, m.scrollRight = tuiTabStatus, tuiModeNormal, 0
			return m, nil
		case "tab":
			m.tab = (m.tab + 1) % 4
			m.view, m.scrollRight = tuiModeNormal, 0
			if m.tab == tuiTabBrain {
				m.statusMsg = "Loading Brain memories..."
				return m, tuiQueryCompanions(m.root, tuiTabBrain, m.brainQuery)
			}
			if m.tab == tuiTabGraph {
				m.statusMsg = "Loading Graph symbols..."
				return m, tuiQueryCompanions(m.root, tuiTabGraph, m.graphQuery)
			}
			return m, nil
		case "/":
			if m.tab == tuiTabTimeline || m.tab == tuiTabBrain || m.tab == tuiTabGraph {
				m.view = tuiModeFilter
			}
			return m, nil
		case "up", "k":
			if m.view == tuiModeFullDiff || m.view == tuiModeWhyResult || m.view == tuiModeRewind || m.tab != tuiTabTimeline {
				if m.scrollRight > 0 {
					m.scrollRight--
				}
				return m, nil
			}
			visible := m.filteredSteps()
			if m.cursor > 0 && len(visible) > 0 {
				m.cursor--
				return m, tuiLoadStepDetail(m.root, visible[m.cursor].seq)
			}
		case "down", "j":
			if m.view == tuiModeFullDiff || m.view == tuiModeWhyResult || m.view == tuiModeRewind || m.tab != tuiTabTimeline {
				m.scrollRight++
				return m, nil
			}
			visible := m.filteredSteps()
			if m.cursor < len(visible)-1 {
				m.cursor++
				return m, tuiLoadStepDetail(m.root, visible[m.cursor].seq)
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
				seq := visible[m.cursor].seq
				if m.diffText != "" && m.detailSeq == seq && msg.String() == "enter" {
					m.view = tuiModeFullDiff
					m.scrollRight = 0
					return m, nil
				}
				return m, tuiLoadDiff(m.root, seq)
			}
		case "w":
			if m.tab == tuiTabTimeline && m.view == tuiModeNormal {
				m.view = tuiModeWhyInput
				m.whyInput = ""
			}
		case "r":
			visible := m.filteredSteps()
			if m.tab == tuiTabTimeline && m.view == tuiModeNormal && len(visible) > 0 {
				return m, tuiLoadRewindPreview(m.root, visible[m.cursor].seq)
			}
		case "esc", "backspace":
			if m.view != tuiModeNormal {
				m.view = tuiModeNormal
				m.scrollRight = 0
			} else if m.tab == tuiTabTimeline && m.filterQuery != "" {
				m.filterQuery = ""
				m.cursor = 0
			}
		}
	}
	return m, nil
}

func (m tuiModel) filteredPalette() []tuiPaletteItem {
	q := strings.ToLower(strings.TrimSpace(m.paletteInput))
	if q == "" {
		return tuiPaletteCommands
	}
	var out []tuiPaletteItem
	for _, item := range tuiPaletteCommands {
		if strings.Contains(strings.ToLower(item.cmd), q) || strings.Contains(strings.ToLower(item.desc), q) {
			out = append(out, item)
		}
	}
	return out
}

func (m tuiModel) handlePaletteInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := m.filteredPalette()
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.view = tuiModeNormal
	case tea.KeyUp:
		if m.paletteCursor > 0 {
			m.paletteCursor--
		}
	case tea.KeyDown:
		if m.paletteCursor < len(items)-1 {
			m.paletteCursor++
		}
	case tea.KeyBackspace:
		runes := []rune(m.paletteInput)
		if len(runes) > 0 {
			m.paletteInput = string(runes[:len(runes)-1])
			m.paletteCursor = 0
		}
	case tea.KeyEnter:
		cmdLine := strings.TrimSpace(m.paletteInput)
		if len(items) > 0 && m.paletteCursor >= 0 && m.paletteCursor < len(items) {
			if cmdLine == "" || strings.HasPrefix(items[m.paletteCursor].cmd, cmdLine) {
				cmdLine = items[m.paletteCursor].cmd
			}
		}
		if cmdLine == "" {
			m.view = tuiModeNormal
			return m, nil
		}
		m.statusMsg = "Running trace " + cmdLine + "..."
		reload := strings.HasPrefix(cmdLine, "init") || strings.HasPrefix(cmdLine, "rewind") || strings.HasPrefix(cmdLine, "companions")
		return m, tuiExecCommand(m.root, cmdLine, reload)
	default:
		m.paletteInput += string(msg.Runes)
		m.paletteCursor = 0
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
		m.statusMsg = "Searching..."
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
	if w < 60 {
		w = 100
	}
	if h < 16 {
		h = 30
	}
	header := m.renderHeader(w)
	bodyH := h - 4
	if bodyH < 8 {
		bodyH = 8
	}
	var body string
	switch m.view {
	case tuiModeWhyInput:
		body = tuiBorderStyle.Width(w - 2).Render("Trace Why — find the conversation & prompt for a line\n\nfile:line> " + m.whyInput + "█\n\n[enter] search   [esc] cancel")
	case tuiModeWhyResult:
		body = tuiBorderStyle.Width(w - 2).Render(sliceLines(m.whyText, m.scrollRight, bodyH-2))
	case tuiModeRewind:
		body = tuiBorderStyle.Width(w - 2).Render(sliceLines(m.rewindPreview+"\nPress [y] to apply this rewind, or [esc] to cancel.", m.scrollRight, bodyH-2))
	case tuiModePalette:
		var pb strings.Builder
		pb.WriteString(lipgloss.NewStyle().Bold(true).Render("Command Palette — run any Trace operation") + "\n\n")
		pb.WriteString("trace> " + m.paletteInput + "█\n\n")
		items := m.filteredPalette()
		if len(items) == 0 {
			pb.WriteString(tuiDimStyle.Render("Press [enter] to run custom command: trace " + m.paletteInput + "\n"))
		} else {
			for i, item := range items {
				line := fmt.Sprintf("  %-22s  %s", item.cmd, item.desc)
				if i == m.paletteCursor {
					line = tuiSelectStyle.Render("> " + fmt.Sprintf("%-22s  %s", item.cmd, item.desc))
				}
				pb.WriteString(line + "\n")
			}
		}
		body = tuiBorderStyle.Width(w - 2).Render(pb.String())
	case tuiModeCmdOutput:
		headerLine := lipgloss.NewStyle().Bold(true).Render("$ "+m.cmdTitle) + "\n\n"
		body = tuiBorderStyle.Width(w - 2).Render(sliceLines(headerLine+m.cmdOutput, m.scrollRight, bodyH-2))
	case tuiModeFullDiff:
		diffView := colorizeDiff(m.diffText)
		if strings.TrimSpace(diffView) == "" {
			diffView = tuiDimStyle.Render("(no file changes in this keyframe)")
		}
		body = tuiBorderStyle.Width(w - 2).Render(sliceLines(diffView, m.scrollRight, bodyH-2))
	default:
		switch m.tab {
		case tuiTabTimeline:
			body = m.renderTimeline(w, bodyH)
		case tuiTabBrain:
			body = m.renderBrain(w, bodyH)
		case tuiTabGraph:
			body = m.renderGraph(w, bodyH)
		case tuiTabStatus:
			body = m.renderStatus(w, bodyH)
		}
	}
	return header + "\n" + body + "\n" + m.renderFooter()
}

func (m tuiModel) renderHeader(width int) string {
	tabs := []string{"[1] Timeline", "[2] Brain", "[3] Graph", "[4] Status"}
	var bar strings.Builder
	bar.WriteString(tuiHeaderStyle.Render("TRACE TUI"))
	bar.WriteString(" ")
	bar.WriteString(tuiDimStyle.Render(filepath.Base(m.root)))
	bar.WriteString("  ")
	for i, label := range tabs {
		if i == m.tab {
			bar.WriteString(tuiTabActive.Render(label))
		} else {
			bar.WriteString(tuiTabIdle.Render(label))
		}
		bar.WriteString(" ")
	}
	return bar.String()
}

func (m tuiModel) renderTimeline(width, height int) string {
	visible := m.filteredSteps()
	leftW := width * 38 / 100
	if leftW < 28 {
		leftW = 28
	}
	rightW := width - leftW - 6
	if rightW < 24 {
		rightW = 24
	}
	var left strings.Builder
	filterLabel := "STEPS"
	if m.view == tuiModeFilter {
		filterLabel = fmt.Sprintf("FILTER: %s█", m.filterQuery)
	} else if m.filterQuery != "" {
		filterLabel = fmt.Sprintf("STEPS (filter: %s)", m.filterQuery)
	}
	left.WriteString(lipgloss.NewStyle().Bold(true).Render(filterLabel) + "\n")
	maxRows := height - 3
	if maxRows < 3 {
		maxRows = 3
	}
	start := 0
	if m.cursor >= maxRows {
		start = m.cursor - maxRows + 1
	}
	if len(visible) == 0 {
		left.WriteString(tuiDimStyle.Render("No matching steps."))
	} else {
		for i := start; i < len(visible) && i < start+maxRows; i++ {
			s := visible[i]
			prefix := "  "
			if i == m.cursor {
				prefix = "> "
			}
			line := fmt.Sprintf("%s#%-4d %-10s %s", prefix, s.seq, truncate(nonEmpty(s.agent, "agent"), 10), truncate(strings.ReplaceAll(s.prompt, "\n", " "), leftW-22))
			if i == m.cursor {
				line = tuiSelectStyle.Render(line)
			}
			left.WriteString(line + "\n")
		}
	}

	var right strings.Builder
	if len(visible) == 0 {
		right.WriteString(tuiDimStyle.Render("Select a step to inspect prompt, changed files, and diff."))
	} else {
		combined := m.detailText
		if strings.TrimSpace(m.diffText) != "" {
			combined += "\nDiff Preview:\n" + colorizeDiff(m.diffText)
		}
		right.WriteString(sliceLines(combined, m.scrollRight, maxRows))
	}

	leftBox := tuiBorderStyle.Width(leftW).Height(height - 2).Render(left.String())
	rightBox := tuiBorderStyle.Width(rightW).Height(height - 2).Render(right.String())
	return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, rightBox)
}

func (m tuiModel) renderBrain(width, height int) string {
	var b strings.Builder
	q := m.brainQuery
	if m.view == tuiModeFilter {
		q += "█"
	}
	fmt.Fprintf(&b, "Brain Memories  (status=%s  query=%q)\n\n", nonEmpty(m.brainCtx.Status, "idle"), q)
	if m.statusMsg != "" {
		b.WriteString(tuiDimStyle.Render(m.statusMsg) + "\n")
	} else if len(m.brainCtx.Memories) == 0 {
		b.WriteString(tuiDimStyle.Render("No memories matched. Press [/] to search or run `trace companions refresh`.\n"))
	} else {
		for _, mem := range m.brainCtx.Memories {
			fmt.Fprintf(&b, "• [%s | %s] %s\n", mem.Scope, mem.Source, truncate(strings.ReplaceAll(mem.Content, "\n", " "), width-24))
		}
	}
	return tuiBorderStyle.Width(width - 2).Height(height - 2).Render(sliceLines(b.String(), m.scrollRight, height-4))
}

func (m tuiModel) renderGraph(width, height int) string {
	var b strings.Builder
	q := m.graphQuery
	if m.view == tuiModeFilter {
		q += "█"
	}
	fmt.Fprintf(&b, "Code Graph  (status=%s  query=%q)\n\n", nonEmpty(m.graphCtx.Status, "idle"), q)
	if m.statusMsg != "" {
		b.WriteString(tuiDimStyle.Render(m.statusMsg) + "\n")
	} else if len(m.graphCtx.Symbols) == 0 {
		b.WriteString(tuiDimStyle.Render("No symbols matched. Press [/] to search or run `trace-graph analyze`.\n"))
	} else {
		b.WriteString("Symbols:\n")
		for _, sym := range m.graphCtx.Symbols {
			fmt.Fprintf(&b, "  • %s:%d  %-9s %s\n", sym.File, sym.Line, sym.Kind, sym.Name)
		}
		if len(m.graphCtx.Relations) > 0 {
			b.WriteString("\nRelationships:\n")
			for _, rel := range m.graphCtx.Relations {
				fmt.Fprintf(&b, "  • %s -[%s/%s]-> %s (%s:%d)\n", rel.From, rel.Kind, nonEmpty(rel.Resolution, "lexical"), rel.To, rel.File, rel.Line)
			}
		}
	}
	return tuiBorderStyle.Width(width - 2).Height(height - 2).Render(sliceLines(b.String(), m.scrollRight, height-4))
}

func (m tuiModel) renderStatus(width, height int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Repository:  %s\n", m.root)
	fmt.Fprintf(&b, "Keyframes:   %d\n", len(m.steps))
	fmt.Fprintf(&b, "Sessions:    %d\n", m.sessionCount)
	fmt.Fprintf(&b, "Brain:       %s\n", nonEmpty(m.companionInfo.Brain.Status, "unknown"))
	fmt.Fprintf(&b, "Graph:       %s\n", nonEmpty(m.companionInfo.Graph.Status, "unknown"))
	b.WriteString("\nKeyboard Shortcuts:\n")
	b.WriteString("  1-4 / Tab   Switch tabs (Timeline, Brain, Graph, Status)\n")
	b.WriteString("  ↑/↓ or j/k  Navigate steps / scroll active view\n")
	b.WriteString("  PgUp/PgDn   Scroll right detail / diff pane\n")
	b.WriteString("  /           Filter steps, search Brain memories, or query Graph symbols\n")
	b.WriteString("  d / Enter   Toggle full-screen colorized diff\n")
	b.WriteString("  w           Run `trace why file:line` provenance lookup\n")
	b.WriteString("  r           Safe rewind dry-run preview (read-only)\n")
	b.WriteString("  Esc / q     Back / Quit\n")
	return tuiBorderStyle.Width(width - 2).Height(height - 2).Render(b.String())
}

func (m tuiModel) renderFooter() string {
	switch m.view {
	case tuiModeFilter:
		return tuiFooterStyle.Render("[enter] apply filter   [esc] cancel")
	case tuiModePalette:
		return tuiFooterStyle.Render("[↑/↓] select   [enter] run command   [esc] cancel")
	case tuiModeRewind:
		return tuiFooterStyle.Render("[y] confirm rewind   [↑/↓] scroll   [esc] cancel   [q] quit")
	case tuiModeFullDiff, tuiModeWhyResult, tuiModeCmdOutput:
		return tuiFooterStyle.Render("[↑/↓/PgUp/PgDn] scroll   [:] command palette   [esc] back   [q] quit")
	case tuiModeWhyInput:
		return tuiFooterStyle.Render("[enter] lookup   [esc] cancel")
	default:
		if m.tab == tuiTabTimeline {
			return tuiFooterStyle.Render("[:] commands  [↑/↓] step  [/] filter  [d] diff  [w] why  [r] rewind  [R] refresh  [D] doctor  [1-4] tabs  [q] quit")
		}
		return tuiFooterStyle.Render("[:] commands  [/] search  [↑/↓] scroll  [R] refresh  [D] doctor  [S] sync  [1-4/Tab] tabs  [q] quit")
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
			out.WriteString(lipgloss.NewStyle().Bold(true).Render(line))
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
		// Still open the TUI control plane even outside an initialized repo so
		// the user can press ':' and run `init` or `doctor` directly.
		if wd, wdErr := os.Getwd(); wdErr == nil {
			root = wd
		}
		uninit = true
	}
	m := tuiModel{root: root, width: 100, height: 30, uninitialized: uninit}
	if uninit {
		m.tab = tuiTabStatus
		m.statusMsg = "Not initialized yet — press [:] and run `init` to start tracking this repo."
	}
	p := tea.NewProgram(m, tea.WithAltScreen())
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
		Use: "tui",
		RunE: func(c *cobra.Command, _ []string) error {
			return runTUI(*repoPath)
		},
	}
}
