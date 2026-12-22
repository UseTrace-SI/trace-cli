package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
)

// splitShellWords delegates to tui.SplitShellWords (kept for CLI callers and hardening tests).
func splitShellWords(s string) ([]string, error) {
	return tui.SplitShellWords(s)
}

// discoverCobraCommands walks root.Commands() recursively (skipping Hidden,
// completion, hook, help, and tui) so Tier 2 of the TUI CommandRegistry stays
// automatically in sync with every trace CLI command.
func discoverCobraCommands(root *cobra.Command) []tui.CobraCmdMeta {
	if root == nil {
		return nil
	}
	var out []tui.CobraCmdMeta
	skipTop := map[string]bool{
		"completion":   true,
		"hook":         true,
		"help":         true,
		"trailer-hook": true,
		"tui":          true,
	}
	var walk func(cmd *cobra.Command, prefix string)
	walk = func(cmd *cobra.Command, prefix string) {
		for _, sub := range cmd.Commands() {
			if sub.Hidden {
				continue
			}
			name := sub.Name()
			if prefix == "" && skipTop[name] {
				continue
			}
			full := name
			if prefix != "" {
				full = prefix + " " + name
			}
			if sub.Runnable() || len(sub.Commands()) == 0 {
				out = append(out, tui.CobraCmdMeta{
					Path:  full,
					Use:   sub.Use,
					Short: sub.Short,
				})
			}
			if len(sub.Commands()) > 0 {
				walk(sub, full)
			}
		}
	}
	walk(root, "")
	return out
}

func resolveTUIRoot(repoPath string) (string, bool) {
	root, err := initializedRoot(repoPath)
	if err == nil {
		return root, false
	}
	if strings.TrimSpace(repoPath) != "" {
		if abs, absErr := filepath.Abs(repoPath); absErr == nil {
			return abs, true
		}
		return repoPath, true
	}
	if wd, wdErr := os.Getwd(); wdErr == nil {
		return wd, true
	}
	return "", true
}

func runTUI(repoPath string, rootCmd *cobra.Command) error {
	root, uninit := resolveTUIRoot(repoPath)
	initialTheme := "dark"
	if os.Getenv("NO_COLOR") != "" {
		initialTheme = "mono"
	}
	svc := newCLITUIService(root, uninit, discoverCobraCommands(rootCmd))
	version := ""
	// root.Version reads "trace 0.0.3 (commit, date)".
	if fields := strings.Fields(rootCmd.Version); len(fields) > 1 {
		version = fields[1]
	}
	app := tui.New(svc, tui.Options{
		ThemeName:      initialTheme,
		StartWorkspace: tui.WsHub,
		Width:          104,
		Height:         32,
		Version:        version,
	})
	p := tea.NewProgram(app, tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := p.Run()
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
			return runTUI(*repoPath, c.Root())
		},
	}
}

// --- Thin Backward-Compatibility Adapter for competitive_test.go ---

type tuiStep struct {
	seq       int64
	agent     string
	prompt    string
	tag       string
	createdAt int64
}

type tuiDiffMsg struct{ text string }
type tuiWhyMsg struct{ text string }

type tuiModel struct {
	root     string
	view     int
	steps    []tuiStep
	cursor   int
	whyInput string
	whyText  string
	app      *tui.App
}

func (m *tuiModel) ensureApp() *tui.App {
	if m.app == nil {
		svc := newCLITUIService(m.root, false, nil)
		m.app = tui.New(svc, tui.Options{
			ThemeName:        "dark",
			StartWorkspace:   tui.WsTimeline,
			Width:            104,
			Height:           32,
			DisableFocusInit: true,
		})
	}
	if len(m.steps) > 0 && len(m.app.Steps) == 0 {
		steps := make([]tui.Step, len(m.steps))
		for i, st := range m.steps {
			steps[i] = tui.Step{Seq: st.seq, Agent: st.agent, Prompt: st.prompt, Tag: st.tag, CreatedAt: st.createdAt}
		}
		m.app.Steps = steps
	}
	return m.app
}

func (m tuiModel) Init() tea.Cmd { return m.ensureApp().Init() }

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	app := m.ensureApp()
	switch msg := msg.(type) {
	case tuiWhyMsg:
		app.WhyText = msg.text
		app.Overlay = tui.OverlayWhyResult
		m.whyText = msg.text
		m.view = 4
		return m, nil
	case tea.KeyMsg:
		if m.view == 3 { // why input form
			switch msg.Type {
			case tea.KeyEsc:
				m.view = 0
				app.Overlay = tui.OverlayNone
				app.Form = nil
				return m, nil
			case tea.KeyBackspace:
				runes := []rune(m.whyInput)
				if len(runes) > 0 {
					m.whyInput = string(runes[:len(runes)-1])
				}
				return m, nil
			default:
				m.whyInput += string(msg.Runes)
				return m, nil
			}
		}
		switch msg.String() {
		case "w":
			if m.view == 0 {
				m.view = 3
				m.whyInput = ""
				return m, nil
			}
		case "d":
			if (m.view == 0 || m.view == 1) && len(m.steps) > 0 {
				idx := m.cursor
				if idx < 0 || idx >= len(m.steps) {
					idx = 0
				}
				seq := m.steps[idx].seq
				root := m.root
				return m, func() tea.Msg {
					svc := newCLITUIService(root, false, nil)
					text, err := svc.LoadStepDiff(context.Background(), seq)
					if err != nil {
						return tuiDiffMsg{text: err.Error()}
					}
					return tuiDiffMsg{text: text}
				}
			}
		case "esc":
			m.view = 0
			app.Overlay = tui.OverlayNone
			return m, nil
		}
	}
	next, cmd := app.Update(msg)
	if a, ok := next.(*tui.App); ok {
		m.app = a
	}
	return m, cmd
}

func (m tuiModel) View() string {
	app := m.ensureApp()
	if m.view == 4 && strings.TrimSpace(m.whyText) != "" {
		app.WhyText = m.whyText
		app.Overlay = tui.OverlayWhyResult
	}
	return app.View()
}
