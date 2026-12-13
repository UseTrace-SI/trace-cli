package cli

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	mcpserver "github.com/UseTrace-SI/trace-cli/internal/mcp"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const tuiModeAgent = 10

type tuiStreamEntry struct {
	kind  string // "command", "context", "file", "shell", "info", "error"
	title string
	meta  string
	body  string
	isErr bool
}

type tuiAgentEntryMsg struct {
	entry  tuiStreamEntry
	reload bool
}

type tuiRepoFilesMsg struct {
	files []string
}

func tuiLoadRepoFiles(root string) tea.Cmd {
	return func() tea.Msg {
		if root == "" {
			return tuiRepoFilesMsg{}
		}
		isExcluded, exErr := manifest.PathExclusions(root)
		if exErr != nil {
			isExcluded = manifest.Excluded
		}
		files := make([]string, 0, 128)
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				switch name {
				case ".git", ".trace", ".trace-brain", ".trace-graph", "node_modules", "vendor", "dist", "build", ".astro", ".next", "target":
					return filepath.SkipDir
				}
				if rel, rErr := filepath.Rel(root, p); rErr == nil && rel != "." {
					if isExcluded(filepath.ToSlash(rel)) {
						return filepath.SkipDir
					}
				}
				return nil
			}
			rel, rErr := filepath.Rel(root, p)
			if rErr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if isExcluded(rel) {
				return nil
			}
			files = append(files, rel)
			if len(files) >= 500 {
				return fs.SkipAll
			}
			return nil
		})
		sort.Strings(files)
		return tuiRepoFilesMsg{files: files}
	}
}

func tuiAgentContextSearch(root, query, filePath string) tea.Cmd {
	return func() tea.Msg {
		start := time.Now()
		e, err := engine.Open(root)
		if err != nil {
			return tuiAgentEntryMsg{entry: tuiStreamEntry{
				kind:  "error",
				title: nonEmpty(filePath, query),
				body:  fmt.Sprintf("Repository is not initialized yet (%v). Run /init first.", err),
				isErr: true,
			}}
		}
		defer e.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := mcpserver.GetContextWithLearned(ctx, e, mcpserver.ContextInput{
			Path:  filePath,
			Query: query,
			Limit: 10,
		}, companions.LearnedOptions{})
		if err != nil {
			return tuiAgentEntryMsg{entry: tuiStreamEntry{
				kind:  "error",
				title: nonEmpty(filePath, query),
				body:  err.Error(),
				isErr: true,
			}}
		}
		var b strings.Builder
		if len(out.Steps) > 0 {
			b.WriteString("History steps\n")
			for _, st := range out.Steps {
				fmt.Fprintf(&b, "  #%-3d [%-10s] %s\n", st.Step, truncate(nonEmpty(st.Agent, "agent"), 10), truncate(strings.ReplaceAll(st.Prompt, "\n", " "), 76))
			}
		}
		if len(out.Brain.Memories) > 0 {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString("Brain memories\n")
			for i, mem := range out.Brain.Memories {
				if i >= 6 {
					break
				}
				fmt.Fprintf(&b, "  · [%s] %s\n", nonEmpty(mem.Scope, "project"), truncate(strings.ReplaceAll(mem.Content, "\n", " "), 78))
			}
		}
		if len(out.Graph.Symbols) > 0 {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString("Code graph symbols\n")
			for i, sym := range out.Graph.Symbols {
				if i >= 8 {
					break
				}
				fmt.Fprintf(&b, "  · %s:%d  %-8s %s\n", sym.File, sym.Line, sym.Kind, sym.Name)
			}
		}
		if len(out.Graph.Relations) > 0 {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString("Call relationships\n")
			for i, rel := range out.Graph.Relations {
				if i >= 6 {
					break
				}
				fmt.Fprintf(&b, "  · %s -> %s (%s:%d)\n", rel.From, rel.To, rel.File, rel.Line)
			}
		}
		if b.Len() == 0 {
			b.WriteString("No matching steps, memories, or symbols found. Try /refresh to update Brain & Graph.")
		}
		kind := "context"
		title := query
		if filePath != "" {
			kind = "file"
			title = "@" + filePath
			if query != "" {
				title += " " + query
			}
		}
		meta := fmt.Sprintf("%d steps · %d memories · %d symbols · %dms",
			len(out.Steps), len(out.Brain.Memories), len(out.Graph.Symbols), time.Since(start).Milliseconds())
		return tuiAgentEntryMsg{entry: tuiStreamEntry{
			kind:  kind,
			title: title,
			meta:  meta,
			body:  strings.TrimRight(b.String(), "\n"),
		}}
	}
}

type cappedShellBuffer struct {
	limit     int
	buf       strings.Builder
	truncated bool
}

func (c *cappedShellBuffer) Write(p []byte) (int, error) {
	if c.buf.Len() >= c.limit {
		c.truncated = true
		return len(p), nil
	}
	remain := c.limit - c.buf.Len()
	if len(p) > remain {
		c.buf.Write(p[:remain])
		c.truncated = true
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}

func tuiAgentShellExec(root, cmdLine string) tea.Cmd {
	return func() tea.Msg {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		c := platform.ShellCommand(ctx, cmdLine)
		if root != "" {
			c.Dir = root
		}
		group := platform.NewProcessGroup(c)
		c.Cancel = func() error {
			if c.Process != nil {
				return group.Kill()
			}
			return nil
		}
		buf := &cappedShellBuffer{limit: 65536}
		c.Stdout = buf
		c.Stderr = buf
		err := group.Run()
		raw := buf.buf.String()
		if buf.truncated {
			raw += "\n… (output truncated at 64 KiB)"
		}
		redacted := strings.TrimSpace((redact.Redactor{}).Text(raw))
		if redacted == "" {
			if err != nil {
				redacted = err.Error()
			} else {
				redacted = "(completed with no output)"
			}
		}
		meta := fmt.Sprintf("%dms", time.Since(start).Milliseconds())
		if err != nil {
			meta += " · exit error"
		} else {
			meta += " · ok"
		}
		return tuiAgentEntryMsg{entry: tuiStreamEntry{
			kind:  "shell",
			title: "!" + cmdLine,
			meta:  meta,
			body:  redacted,
			isErr: err != nil,
		}}
	}
}

// agentAtQuery returns the active `@file` prefix being typed (if any) and the
// rune start index of `@` in m.composerInput.
func (m tuiModel) agentAtQuery() (string, int, bool) {
	s := m.composerInput
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "!") {
		return "", -1, false
	}
	idx := strings.LastIndexByte(s, '@')
	if idx < 0 {
		return "", -1, false
	}
	if idx > 0 && s[idx-1] != ' ' {
		return "", -1, false
	}
	tail := s[idx+1:]
	if strings.ContainsAny(tail, " \t\n") {
		return "", -1, false
	}
	return tail, idx, true
}

func (m tuiModel) filteredAtFiles() []string {
	q, _, ok := m.agentAtQuery()
	if !ok {
		return nil
	}
	needle := strings.ToLower(strings.TrimSpace(q))
	var out []string
	for _, f := range m.repoFiles {
		if needle == "" || strings.Contains(strings.ToLower(f), needle) {
			out = append(out, f)
			if len(out) >= 12 {
				break
			}
		}
	}
	return out
}

func (m tuiModel) filteredAgentSlash() []tuiSlashCmd {
	if !strings.HasPrefix(m.composerInput, "/") {
		return nil
	}
	raw := strings.TrimPrefix(m.composerInput, "/")
	token := raw
	if idx := strings.IndexByte(token, ' '); idx >= 0 {
		token = token[:idx]
	}
	q := strings.ToLower(strings.TrimSpace(token))
	if q == "" {
		return tuiSlashCommands
	}
	var prefix, contains []tuiSlashCmd
	for _, it := range tuiSlashCommands {
		bare := strings.TrimPrefix(strings.ToLower(it.name), "/")
		if strings.HasPrefix(bare, q) {
			prefix = append(prefix, it)
		} else if strings.Contains(bare, q) || strings.Contains(strings.ToLower(it.desc), q) || strings.Contains(strings.ToLower(it.category), q) {
			contains = append(contains, it)
		}
	}
	return append(prefix, contains...)
}

func (m *tuiModel) appendStream(entry tuiStreamEntry) {
	m.stream = append(m.stream, entry)
	if len(m.stream) > 60 {
		m.stream = m.stream[len(m.stream)-60:]
	}
	m.streamScroll = 0 // 0 means pinned to bottom (latest card), like Claude Code / OpenCode.
}

func (m tuiModel) handleAgentKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	slashItems := m.filteredAgentSlash()
	atFiles := m.filteredAtFiles()
	dropdownLen := len(slashItems)
	if len(atFiles) > 0 {
		dropdownLen = len(atFiles)
	}

	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyCtrlB:
		m.sidebarOpen = !m.sidebarOpen
		return m, nil
	case tea.KeyCtrlL:
		m.stream = nil
		m.streamScroll = 0
		m.toast = "stream cleared"
		m.toastIsErr = false
		return m, nil
	case tea.KeyCtrlT:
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
		return m, nil
	case tea.KeyCtrlK, tea.KeyCtrlP:
		m.composerInput = "/"
		m.composerDrop = 0
		return m, nil
	case tea.KeyCtrlR:
		if len(m.slashHistory) > 0 {
			if m.historyIdx > 0 {
				m.historyIdx--
			} else {
				m.historyIdx = len(m.slashHistory) - 1
			}
			m.composerInput = m.slashHistory[m.historyIdx]
			m.composerDrop = 0
		}
		return m, nil
	case tea.KeyPgUp, tea.KeyCtrlU:
		m.streamScroll += 8
		return m, nil
	case tea.KeyPgDown, tea.KeyCtrlD:
		m.streamScroll -= 8
		if m.streamScroll < 0 {
			m.streamScroll = 0
		}
		return m, nil
	case tea.KeyEsc:
		if m.composerInput != "" {
			m.composerInput = ""
			m.composerDrop = 0
			return m, nil
		}
		if m.toast != "" {
			m.toast = ""
			return m, nil
		}
		return m, nil
	case tea.KeyUp:
		if dropdownLen > 0 {
			if m.composerDrop > 0 {
				m.composerDrop--
			}
			return m, nil
		}
		if m.composerInput == "" && len(m.slashHistory) > 0 {
			if m.historyIdx > 0 {
				m.historyIdx--
			} else {
				m.historyIdx = len(m.slashHistory) - 1
			}
			m.composerInput = m.slashHistory[m.historyIdx]
			return m, nil
		}
		m.streamScroll += 3
		return m, nil
	case tea.KeyDown:
		if dropdownLen > 0 {
			if m.composerDrop < dropdownLen-1 {
				m.composerDrop++
			}
			return m, nil
		}
		if m.streamScroll > 0 {
			m.streamScroll -= 3
			if m.streamScroll < 0 {
				m.streamScroll = 0
			}
		}
		return m, nil
	case tea.KeyTab:
		if len(slashItems) > 0 && m.composerDrop < len(slashItems) {
			m.composerInput = slashItems[m.composerDrop].name + " "
			m.composerDrop = 0
			return m, nil
		}
		if len(atFiles) > 0 && m.composerDrop < len(atFiles) {
			if _, idx, ok := m.agentAtQuery(); ok {
				m.composerInput = m.composerInput[:idx] + "@" + atFiles[m.composerDrop] + " "
				m.composerDrop = 0
			}
			return m, nil
		}
		// Tab on empty composer opens the visual 5-tab explorer seamlessly.
		if strings.TrimSpace(m.composerInput) == "" {
			m.view = tuiModeNormal
			return m, nil
		}
		return m, nil
	case tea.KeyBackspace:
		runes := []rune(m.composerInput)
		if len(runes) > 0 {
			m.composerInput = string(runes[:len(runes)-1])
			m.composerDrop = 0
		}
		return m, nil
	case tea.KeyEnter:
		return m.submitAgentComposer(slashItems, atFiles)
	default:
		text := string(msg.Runes)
		if text != "" {
			m.composerInput += text
			m.composerDrop = 0
		}
		return m, nil
	}
}

func (m tuiModel) submitAgentComposer(slashItems []tuiSlashCmd, atFiles []string) (tea.Model, tea.Cmd) {
	raw := strings.TrimSpace(m.composerInput)
	if raw == "" {
		return m, nil
	}

	// If typing a bare slash command without inline args and dropdown has a selection, use it.
	if strings.HasPrefix(raw, "/") && !strings.Contains(raw, " ") && len(slashItems) > 0 && m.composerDrop < len(slashItems) {
		raw = slashItems[m.composerDrop].name
	}
	// If typing an incomplete @file token and dropdown has a selection, complete it first.
	if _, idx, ok := m.agentAtQuery(); ok && len(atFiles) > 0 && m.composerDrop < len(atFiles) {
		raw = strings.TrimSpace(m.composerInput[:idx] + "@" + atFiles[m.composerDrop])
	}

	m.slashHistory = append(m.slashHistory, raw)
	if len(m.slashHistory) > 50 {
		m.slashHistory = m.slashHistory[len(m.slashHistory)-50:]
	}
	m.historyIdx = len(m.slashHistory)
	m.composerInput = ""
	m.composerDrop = 0

	// 1. Shell passthrough (!cmd) — Claude Code / OpenCode style.
	if strings.HasPrefix(raw, "!") {
		cmdLine := strings.TrimSpace(strings.TrimPrefix(raw, "!"))
		if cmdLine == "" {
			return m, nil
		}
		m.busy = true
		m.busyLabel = "Running !" + truncate(cmdLine, 24) + "..."
		return m, tuiAgentShellExec(m.root, cmdLine)
	}

	// 2. Slash command (/cmd [args]).
	if strings.HasPrefix(raw, "/") {
		fields := strings.Fields(strings.TrimPrefix(raw, "/"))
		if len(fields) == 0 {
			return m, nil
		}
		name := strings.ToLower(fields[0])
		switch name {
		case "sidebar":
			m.sidebarOpen = !m.sidebarOpen
			return m, nil
		case "stream":
			m.view = tuiModeAgent
			return m, nil
		case "clear":
			m.stream = nil
			m.streamScroll = 0
			m.toast = "stream cleared"
			m.toastIsErr = false
			return m, nil
		case "timeline", "brain", "graph", "sync", "stats", "help", "quit", "exit", "q", "login", "theme", "diff", "rewind", "rewind-code", "rewind-undo":
			return m.executeSlashCommand(raw)
		default:
			// Run command and stream its output right back into Agent Stream!
			m.returnToAgent = true
			return m.executeSlashCommand(raw)
		}
	}

	// 3. @file reference + optional natural-language question.
	var filePath string
	var queryWords []string
	for _, tok := range strings.Fields(raw) {
		if strings.HasPrefix(tok, "@") && len(tok) > 1 && filePath == "" {
			filePath = strings.TrimPrefix(tok, "@")
		} else {
			queryWords = append(queryWords, tok)
		}
	}
	query := strings.Join(queryWords, " ")
	m.busy = true
	if filePath != "" {
		m.busyLabel = "Inspecting @" + filepath.Base(filePath) + "..."
	} else {
		m.busyLabel = "Searching history, Brain & Graph..."
	}
	return m, tuiAgentContextSearch(m.root, query, filePath)
}

func (m tuiModel) renderAgentView(w, h int) string {
	header := m.renderAgentHeader(w)
	composer := m.renderAgentComposer(w)
	footer := tuiFooterStyle.Render(" / commands  ·  @ file  ·  ! shell  ·  tab explorer  ·  Ctrl+B sidebar  ·  Ctrl+T theme  ·  Ctrl+C quit")

	chrome := strings.Count(header, "\n") + 1 + strings.Count(composer, "\n") + 1 + 1
	bodyH := h - chrome
	if bodyH < 6 {
		bodyH = 6
	}

	showSidebar := m.sidebarOpen && w >= 92
	streamW := w - 2
	sideW := 0
	if showSidebar {
		sideW = w * 28 / 100
		if sideW < 28 {
			sideW = 28
		}
		if sideW > 38 {
			sideW = 38
		}
		streamW = w - sideW - 5
	}

	streamContent := m.renderAgentStreamLines(streamW-2, bodyH-2)
	streamBox := tuiPanelStyle.Width(streamW).Height(bodyH - 2).Render(streamContent)

	var body string
	if showSidebar {
		sideBox := tuiPanelStyle.Width(sideW).Height(bodyH - 2).Render(m.renderAgentSidebar(sideW-2, bodyH-2))
		body = lipgloss.JoinHorizontal(lipgloss.Top, streamBox, sideBox)
	} else {
		body = streamBox
	}
	return header + "\n" + body + "\n" + composer + "\n" + footer
}

func (m tuiModel) renderAgentHeader(w int) string {
	var parts []string
	parts = append(parts, tuiBrandStyle.Render("TRACE"))
	parts = append(parts, tuiRepoStyle.Render(nonEmpty(filepath.Base(m.root), "workspace")))

	if m.uninitialized {
		parts = append(parts, tuiWarnDot.Render("○ uninitialized"))
	} else if m.syncInfo.daemonUp {
		parts = append(parts, tuiOkDot.Render("● daemon"))
	} else {
		parts = append(parts, tuiSubtleStyle.Render("○ idle"))
	}

	if m.syncInfo.configured {
		if m.syncInfo.expired {
			parts = append(parts, tuiErrDot.Render("● expired"))
		} else if m.syncInfo.pending > 0 {
			parts = append(parts, tuiWarnDot.Render(fmt.Sprintf("↑ %d pending", m.syncInfo.pending)))
		} else {
			parts = append(parts, tuiOkDot.Render("● synced"))
		}
	} else {
		parts = append(parts, tuiDimStyle.Render("local"))
	}

	if len(m.activeAgents) > 0 {
		parts = append(parts, tuiOkDot.Render(fmt.Sprintf("● %d live", len(m.activeAgents))))
	}

	if m.busy {
		sp := tuiSpinnerFrames[m.spinFrame%len(tuiSpinnerFrames)]
		parts = append(parts, lipgloss.NewStyle().Foreground(colAccent).Render(sp+" "+m.busyLabel))
	} else if m.toast != "" {
		if m.toastIsErr {
			parts = append(parts, tuiErrDot.Render("! "+m.toast))
		} else {
			parts = append(parts, tuiOkDot.Render("✓ "+m.toast))
		}
	}
	return " " + strings.Join(parts, tuiSubtleStyle.Render("  ·  "))
}

func (m tuiModel) renderAgentStreamLines(innerW, maxLines int) string {
	var doc strings.Builder
	if len(m.stream) == 0 {
		doc.WriteString(m.renderWelcomeCard())
		if len(m.steps) > 0 {
			doc.WriteString("\n" + tuiTitleStyle.Render("Recent Activity") + "\n")
			for i, st := range m.steps {
				if i >= 5 {
					break
				}
				fmt.Fprintf(&doc, "  %s #%-3d %-10s %-4s %s\n",
					tuiSubtleStyle.Render("·"),
					st.seq,
					truncate(nonEmpty(st.agent, "agent"), 10),
					shortAge(st.createdAt),
					truncate(strings.ReplaceAll(st.prompt, "\n", " "), max(12, innerW-26)),
				)
			}
		}
	} else {
		accentBar := lipgloss.NewStyle().Foreground(colAccent).Render("│ ")
		errBar := tuiErrDot.Render("│ ")
		for idx, entry := range m.stream {
			if idx > 0 {
				doc.WriteByte('\n')
			}
			dot := tuiOkDot.Render("●")
			bar := accentBar
			if entry.isErr {
				dot = tuiErrDot.Render("●")
				bar = errBar
			} else if entry.kind == "shell" {
				dot = tuiWarnDot.Render("!")
			}
			head := dot + " " + tuiTitleStyle.Render(entry.title)
			if entry.meta != "" {
				head += "  " + tuiDimStyle.Render(entry.meta)
			}
			doc.WriteString(head + "\n")
			for _, line := range strings.Split(entry.body, "\n") {
				doc.WriteString(bar + truncate(line, max(12, innerW-4)) + "\n")
			}
		}
	}

	all := strings.Split(strings.TrimRight(doc.String(), "\n"), "\n")
	if maxLines < 1 {
		maxLines = 1
	}
	if len(all) <= maxLines {
		return strings.Join(all, "\n")
	}
	// Bottom-anchored scroll (scroll=0 shows newest lines, like Claude Code / OpenCode).
	end := len(all) - m.streamScroll
	if end < maxLines {
		end = maxLines
	}
	if end > len(all) {
		end = len(all)
	}
	start := end - maxLines
	if start < 0 {
		start = 0
	}
	return strings.Join(all[start:end], "\n")
}

func (m tuiModel) renderAgentSidebar(innerW, maxLines int) string {
	var b strings.Builder
	b.WriteString(tuiTitleStyle.Render("Context") + "\n")
	b.WriteString(tuiSubtleStyle.Render(strings.Repeat("─", max(8, innerW))) + "\n")
	fmt.Fprintf(&b, "Steps     %d\n", len(m.steps))
	fmt.Fprintf(&b, "Sessions  %d\n", m.sessionCount)
	fmt.Fprintf(&b, "Brain     %s\n", nonEmpty(m.companionInfo.Brain.Status, "idle"))
	fmt.Fprintf(&b, "Graph     %s\n", nonEmpty(m.companionInfo.Graph.Status, "idle"))
	if m.statsInfo.attribution != nil {
		b.WriteString("\n" + tuiTitleStyle.Render("AI Attribution") + "\n")
		fmt.Fprintf(&b, "%s %.0f%%\n", renderBar(m.statsInfo.attribution.AIPercent, max(8, innerW-6)), m.statsInfo.attribution.AIPercent)
	}
	if len(m.activeAgents) > 0 {
		b.WriteString("\n" + tuiTitleStyle.Render("Live Agents") + "\n")
		for i, ag := range m.activeAgents {
			if i >= 4 {
				break
			}
			fmt.Fprintf(&b, "%s %s (%s)\n", tuiOkDot.Render("●"), truncate(nonEmpty(ag.agent, "agent"), max(6, innerW-10)), shortAge(ag.startedAt))
		}
	}
	b.WriteString("\n" + tuiTitleStyle.Render("Views") + "\n")
	b.WriteString(tuiDimStyle.Render("  /timeline · /brain\n  /graph    · /sync\n  /stats    · /help"))
	return sliceLines(b.String(), 0, maxLines)
}

func (m tuiModel) renderAgentComposer(width int) string {
	innerW := width - 2
	var popupStr string

	if slashItems := m.filteredAgentSlash(); len(slashItems) > 0 {
		var pb strings.Builder
		maxShown := 7
		start := 0
		if m.composerDrop >= maxShown {
			start = m.composerDrop - maxShown + 1
		}
		end := min(len(slashItems), start+maxShown)
		for i := start; i < end; i++ {
			it := slashItems[i]
			marker := "  "
			if i == m.composerDrop {
				marker = "› "
			}
			descW := max(14, width-38)
			if i == m.composerDrop {
				row := fmt.Sprintf("%s%-20s %-9s %s", marker, it.usage, it.category, truncate(it.desc, descW))
				pb.WriteString(tuiSelectStyle.Width(innerW-2).Render(row) + "\n")
			} else {
				pb.WriteString(fmt.Sprintf("%s%-20s %s %s\n", marker, tuiKeyStyle.Render(it.usage), tuiBadgeCat.Render(fmt.Sprintf("%-9s", it.category)), tuiDimStyle.Render(truncate(it.desc, descW))))
			}
		}
		popupStr = tuiPanelStyle.Width(innerW).Render(strings.TrimRight(pb.String(), "\n")) + "\n"
	} else if atFiles := m.filteredAtFiles(); len(atFiles) > 0 {
		var pb strings.Builder
		pb.WriteString(tuiDimStyle.Render("  Attach repository file (@file):") + "\n")
		maxShown := 7
		start := 0
		if m.composerDrop >= maxShown {
			start = m.composerDrop - maxShown + 1
		}
		end := min(len(atFiles), start+maxShown)
		for i := start; i < end; i++ {
			marker := "  "
			if i == m.composerDrop {
				marker = "› "
				pb.WriteString(tuiSelectStyle.Width(innerW-2).Render(marker+"@"+atFiles[i]) + "\n")
			} else {
				pb.WriteString(marker + tuiKeyStyle.Render("@"+atFiles[i]) + "\n")
			}
		}
		popupStr = tuiPanelStyle.Width(innerW).Render(strings.TrimRight(pb.String(), "\n")) + "\n"
	}

	prefix := lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render("› ")
	boxStyle := tuiBarActiveStyle
	if strings.HasPrefix(m.composerInput, "!") {
		prefix = tuiWarnDot.Render("! ")
		boxStyle = tuiBarStyle.BorderForeground(colAmber)
	}

	var line string
	if m.composerInput == "" {
		placeholder := truncate("Ask history/Brain/Graph, @file, /command, or !shell…", max(16, width-10))
		line = prefix + tuiDimStyle.Render(placeholder)
	} else {
		line = prefix + m.composerInput + "█"
	}
	return popupStr + boxStyle.Width(innerW).Render(line)
}
