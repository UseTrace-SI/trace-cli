package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// FormFieldKind selects the widget behavior for one field inside FormModal.
type FormFieldKind int

const (
	FieldText FormFieldKind = iota
	FieldSelect
	FieldToggle
)

// FormField defines a single field in a compact guided FormModal.
type FormField struct {
	Key         string
	Label       string
	Kind        FormFieldKind
	Placeholder string
	Required    bool
	Input       TextInput
	Options     []string
	OptIdx      int
	Checked     bool
}

// FormModal is a compact 2-5 field modal replacing dead-end "Usage:" toasts for
// parameterized commands (/why, /impact, /remember, /review, /resume, /trail create,
// /pull, /rewind, /fork, otlp-endpoint).
type FormModal struct {
	ID          string
	Title       string
	Subtitle    string
	SubmitLabel string
	Fields      []FormField
	Focus       int
	ErrMsg      string
}

// Value returns the current string representation of field key.
func (f *FormModal) Value(key string) string {
	for _, fld := range f.Fields {
		if fld.Key != key {
			continue
		}
		switch fld.Kind {
		case FieldSelect:
			if fld.OptIdx >= 0 && fld.OptIdx < len(fld.Options) {
				return fld.Options[fld.OptIdx]
			}
			return ""
		case FieldToggle:
			if fld.Checked {
				return "true"
			}
			return "false"
		default:
			return strings.TrimSpace(fld.Input.Value)
		}
	}
	return ""
}

// Bool returns the boolean value of a toggle field.
func (f *FormModal) Bool(key string) bool {
	for _, fld := range f.Fields {
		if fld.Key == key {
			return fld.Checked
		}
	}
	return false
}

// HandleKey updates the form state. Returns (submitted, cancelled).
func (f *FormModal) HandleKey(msg tea.KeyMsg) (submitted bool, cancelled bool) {
	if f == nil || len(f.Fields) == 0 {
		if msg.Type == tea.KeyEsc {
			return false, true
		}
		return false, false
	}
	f.ErrMsg = ""

	switch msg.Type {
	case tea.KeyEsc:
		return false, true
	case tea.KeyTab, tea.KeyDown:
		f.Focus = (f.Focus + 1) % len(f.Fields)
		return false, false
	case tea.KeyShiftTab, tea.KeyUp:
		f.Focus = (f.Focus - 1 + len(f.Fields)) % len(f.Fields)
		return false, false
	case tea.KeyEnter:
		// Validate required fields; if a required text field is empty, focus it.
		for i, fld := range f.Fields {
			if fld.Required && fld.Kind == FieldText && strings.TrimSpace(fld.Input.Value) == "" {
				f.Focus = i
				f.ErrMsg = fld.Label + " is required"
				return false, false
			}
		}
		return true, false
	}

	cur := &f.Fields[f.Focus]
	switch cur.Kind {
	case FieldText:
		cur.Input.HandleKey(msg)
	case FieldSelect:
		if len(cur.Options) == 0 {
			return false, false
		}
		switch msg.Type {
		case tea.KeyLeft:
			cur.OptIdx = (cur.OptIdx - 1 + len(cur.Options)) % len(cur.Options)
		case tea.KeyRight, tea.KeySpace:
			cur.OptIdx = (cur.OptIdx + 1) % len(cur.Options)
		case tea.KeyRunes:
			if len(msg.Runes) == 1 && (msg.Runes[0] == ' ' || msg.Runes[0] == 'l') {
				cur.OptIdx = (cur.OptIdx + 1) % len(cur.Options)
			} else if len(msg.Runes) == 1 && msg.Runes[0] == 'h' {
				cur.OptIdx = (cur.OptIdx - 1 + len(cur.Options)) % len(cur.Options)
			}
		}
	case FieldToggle:
		switch msg.Type {
		case tea.KeySpace, tea.KeyLeft, tea.KeyRight:
			cur.Checked = !cur.Checked
		case tea.KeyRunes:
			if len(msg.Runes) == 1 && (msg.Runes[0] == ' ' || msg.Runes[0] == 'x') {
				cur.Checked = !cur.Checked
			}
		}
	}
	return false, false
}

// Render draws the FormModal neatly inside width x height.
func (f *FormModal) Render(th Theme, width, height int) string {
	innerW := width - 6
	if innerW < 30 {
		innerW = 30
	}
	var b strings.Builder
	b.WriteString(th.Title.Render(f.Title) + "\n")
	if f.Subtitle != "" {
		b.WriteString(th.Dim.Render(Truncate(f.Subtitle, innerW)) + "\n")
	}
	b.WriteByte('\n')

	labelW := 16
	fieldW := max(16, innerW-labelW-6)

	for i, fld := range f.Fields {
		focused := i == f.Focus
		marker := "  "
		lblStyle := th.Dim
		if focused {
			marker = th.Accent.Render("› ")
			lblStyle = th.Key
		}
		label := lblStyle.Render(PadRight(fld.Label, labelW))

		var valStr string
		switch fld.Kind {
		case FieldText:
			valStr = fld.Input.Render(th, fld.Placeholder, fieldW, focused)
			if focused {
				valStr = "[ " + valStr + " ]"
			} else {
				valStr = "  " + valStr
			}
		case FieldSelect:
			var parts []string
			for oi, opt := range fld.Options {
				if oi == fld.OptIdx {
					if focused {
						parts = append(parts, th.Select.Render(" "+opt+" "))
					} else {
						parts = append(parts, th.Key.Render("["+opt+"]"))
					}
				} else {
					parts = append(parts, th.Dim.Render(opt))
				}
			}
			valStr = strings.Join(parts, "  ")
		case FieldToggle:
			box := "[ ]"
			if fld.Checked {
				box = th.Ok.Render("[✓]")
			}
			hint := th.Dim.Render(" (space to toggle)")
			if !focused {
				hint = ""
			}
			valStr = box + hint
		}

		fmt.Fprintf(&b, "%s%s  %s\n\n", marker, label, valStr)
	}

	if f.ErrMsg != "" {
		b.WriteString(th.Err.Render("  ! "+f.ErrMsg) + "\n\n")
	}
	submitLbl := NonEmpty(f.SubmitLabel, "Run")
	b.WriteString(th.Dim.Render("  Tab/↑/↓ move  ·  ←/→/Space choose  ·  Enter " + submitLbl + "  ·  Esc cancel"))

	return th.PanelFocus.Width(width - 2).Height(max(7, height)).Render(b.String())
}

// --- Built-in Guided Forms ---

func newExplainForm(defaultPos string) *FormModal {
	ti := TextInput{}
	if defaultPos != "" {
		ti.Set(defaultPos)
	}
	return &FormModal{
		ID:          "explain",
		Title:       "Explain a Line",
		Subtitle:    "Who wrote it and what for, the change, callers, tests, and how to take it back.",
		SubmitLabel: "Explain",
		Fields: []FormField{
			{Key: "position", Label: "File : Line", Kind: FieldText, Placeholder: "internal/auth.go:42, or a line's address on GitHub", Required: true, Input: ti},
			{Key: "conversation", Label: "Show Messages", Kind: FieldToggle, Checked: false},
		},
	}
}

func newWhyForm(defaultPos string) *FormModal {
	ti := TextInput{}
	if defaultPos != "" {
		ti.Set(defaultPos)
	}
	return &FormModal{
		ID:          "why",
		Title:       "Trace Why — Who Wrote a Line",
		Subtitle:    "The turn that wrote a line, how sure that is, and its messages.",
		SubmitLabel: "Lookup",
		Fields: []FormField{
			{Key: "position", Label: "File : Line", Kind: FieldText, Placeholder: "internal/auth.go:42", Required: true, Input: ti},
		},
	}
}

func newImpactForm(defaultSym string) *FormModal {
	ti := TextInput{}
	if defaultSym != "" {
		ti.Set(defaultSym)
	}
	return &FormModal{
		ID:          "impact",
		Title:       "Graph Impact Analysis",
		Subtitle:    "Inspect callers, callees, and transitive blast radius via trace-graph.",
		SubmitLabel: "Analyze",
		Fields: []FormField{
			{Key: "symbol", Label: "Symbol / ID", Kind: FieldText, Placeholder: "HandleLogin", Required: true, Input: ti},
			{Key: "direction", Label: "Direction", Kind: FieldSelect, Options: []string{"callers", "callees", "both"}, OptIdx: 0},
			{Key: "depth", Label: "Depth", Kind: FieldSelect, Options: []string{"1", "2", "3", "4"}, OptIdx: 1},
		},
	}
}

func newRememberForm(defaultNote string) *FormModal {
	ti := TextInput{}
	if defaultNote != "" {
		ti.Set(defaultNote)
	}
	return &FormModal{
		ID:          "remember",
		Title:       "Save Brain Memory",
		Subtitle:    "Store a redacted local decision or project note in Trace Brain.",
		SubmitLabel: "Save",
		Fields: []FormField{
			{Key: "note", Label: "Memory Note", Kind: FieldText, Placeholder: "Always validate JWT issuer before session lookup", Required: true, Input: ti},
			{Key: "scope", Label: "Scope", Kind: FieldSelect, Options: []string{"project", "global", "architecture", "convention"}, OptIdx: 0},
		},
	}
}

func newReviewForm() *FormModal {
	return &FormModal{
		ID:          "review",
		Title:       "Guided Multi-Agent Review",
		Subtitle:    "Run independent code review over local changes with optional judge, provenance, and caller impact.",
		SubmitLabel: "Run Review",
		Fields: []FormField{
			{Key: "scope", Label: "Scope", Kind: FieldSelect, Options: []string{"working-tree", "staged", "HEAD~1..HEAD"}, OptIdx: 0},
			{Key: "agents", Label: "Reviewers", Kind: FieldSelect, Options: []string{"claude-code", "codex", "claude-code,codex"}, OptIdx: 0},
			{Key: "judge", Label: "Judge", Kind: FieldSelect, Options: []string{"none", "claude-code", "codex"}, OptIdx: 0},
			{Key: "provenance", Label: "With Provenance", Kind: FieldToggle, Checked: true},
			{Key: "impact", Label: "With Impact", Kind: FieldToggle, Checked: false},
		},
	}
}

func newResumeForm(defaultTarget string) *FormModal {
	ti := TextInput{}
	if defaultTarget != "" {
		ti.Set(defaultTarget)
	}
	return &FormModal{
		ID:          "resume",
		Title:       "Resume Recorded Session",
		Subtitle:    "Continue a saved step or session in the same or another coding agent with redacted handoff context.",
		SubmitLabel: "Resume",
		Fields: []FormField{
			{Key: "target", Label: "Step / Session", Kind: FieldText, Placeholder: "12 or session-id", Required: true, Input: ti},
			{Key: "agent", Label: "Agent", Kind: FieldSelect, Options: []string{"auto", "claude-code", "codex", "cursor", "aider"}, OptIdx: 0},
			{Key: "fork", Label: "Fork Worktree", Kind: FieldToggle, Checked: false},
			{Key: "no_rewind", Label: "Keep Tree (--no-rewind)", Kind: FieldToggle, Checked: false},
		},
	}
}

func newTrailCreateForm() *FormModal {
	return &FormModal{
		ID:          "trail-create",
		Title:       "Create Named Trail",
		Subtitle:    "Track a reviewable unit of work over recorded history.",
		SubmitLabel: "Create Trail",
		Fields: []FormField{
			{Key: "title", Label: "Title", Kind: FieldText, Placeholder: "Auth token refresh hardening", Required: true},
			{Key: "type", Label: "Type", Kind: FieldSelect, Options: []string{"feature", "bugfix", "refactor", "chore"}, OptIdx: 0},
			{Key: "goal", Label: "Goal", Kind: FieldText, Placeholder: "Optional summary of intended outcome"},
		},
	}
}

func newPullForm() *FormModal {
	return &FormModal{
		ID:          "pull",
		Title:       "Sync Pull Into Checkout",
		Subtitle:    "Recover synced Trace history into a fresh repository checkout.",
		SubmitLabel: "Pull",
		Fields: []FormField{
			{Key: "dir", Label: "Target Dir", Kind: FieldText, Placeholder: "/path/to/checkout", Required: true},
		},
	}
}

func newRewindForm(defaultStep string) *FormModal {
	ti := TextInput{}
	if defaultStep != "" {
		ti.Set(defaultStep)
	}
	return &FormModal{
		ID:          "rewind",
		Title:       "Preview Safe Rewind",
		Subtitle:    "Always runs a dry-run plan preview first before modifying any working-tree files.",
		SubmitLabel: "Preview Plan",
		Fields: []FormField{
			{Key: "step", Label: "Target Step #", Kind: FieldText, Placeholder: "e.g. 5", Required: true, Input: ti},
			{Key: "mode", Label: "Mode", Kind: FieldSelect, Options: []string{"full", "code-only"}, OptIdx: 0},
		},
	}
}

func newForkForm(defaultStep string) *FormModal {
	ti := TextInput{}
	if defaultStep != "" {
		ti.Set(defaultStep)
	}
	return &FormModal{
		ID:          "fork",
		Title:       "Fork Step Into Git Worktree",
		Subtitle:    "Branch a recorded step into an isolated worktree without touching current edits.",
		SubmitLabel: "Fork",
		Fields: []FormField{
			{Key: "step", Label: "Step #", Kind: FieldText, Placeholder: "e.g. 5", Required: true, Input: ti},
			{Key: "name", Label: "Fork Name", Kind: FieldText, Placeholder: "optional-branch-suffix"},
			{Key: "agent", Label: "Agent", Kind: FieldSelect, Options: []string{"claude-code", "codex", "cursor", "aider"}, OptIdx: 0},
			{Key: "no_launch", Label: "Create Only (--no-launch)", Kind: FieldToggle, Checked: true},
		},
	}
}

func newOTLPForm(current string) *FormModal {
	ti := TextInput{}
	if current != "" {
		ti.Set(current)
	}
	return &FormModal{
		ID:          "otlp-endpoint",
		Title:       "Configure OTLP Telemetry Endpoint",
		Subtitle:    "Set a local or collector OTLP URL, or type 'off' to disable OTLP export.",
		SubmitLabel: "Save",
		Fields: []FormField{
			{Key: "endpoint", Label: "OTLP Endpoint", Kind: FieldText, Placeholder: "http://127.0.0.1:4318 or off", Required: true, Input: ti},
		},
	}
}

func newPolicyCheckForm() *FormModal {
	ti := TextInput{}
	ti.Set("HEAD~1..HEAD")
	return &FormModal{
		ID:          "policy-check",
		Title:       "Check .trace-policy Rules",
		Subtitle:    "Evaluate commits against committed .trace-policy rules (`trace policy check --rev`).",
		SubmitLabel: "Check",
		Fields: []FormField{
			{Key: "rev", Label: "Revision", Kind: FieldText, Placeholder: "HEAD~1..HEAD or HEAD", Required: true, Input: ti},
			{Key: "format", Label: "Format", Kind: FieldSelect, Options: []string{"text", "json", "sarif"}, OptIdx: 0},
		},
	}
}

func newBrainConsolidateForm(action string) *FormModal {
	verb := strings.ToUpper(action[:1]) + action[1:]
	return &FormModal{
		ID:          "brain-consolidate-" + action,
		Title:       verb + " Brain Consolidation Proposal",
		Subtitle:    "Run `trace-brain consolidate " + action + " <id>` (press [v] first to list proposal IDs).",
		SubmitLabel: verb,
		Fields: []FormField{
			{Key: "id", Label: "Proposal ID", Kind: FieldText, Placeholder: "e.g. prop-123", Required: true},
		},
	}
}

func newBrainVerifyForm() *FormModal {
	return &FormModal{
		ID:          "brain-verify",
		Title:       "Verify Brain Memory References",
		Subtitle:    "Check whether referenced files and symbols still exist (`trace-brain verify <id>`).",
		SubmitLabel: "Verify",
		Fields: []FormField{
			{Key: "id", Label: "Memory ID", Kind: FieldText, Placeholder: "e.g. mem-123", Required: true},
		},
	}
}

func newBrainWorkspaceQueryForm(defaultDB string) *FormModal {
	dbIn := TextInput{}
	if defaultDB != "" {
		dbIn.Set(defaultDB)
	}
	return &FormModal{
		ID:          "brain-workspace-query",
		Title:       "Federated Brain Workspace Query",
		Subtitle:    "Search across one or more local Brain SQLite databases (`trace-brain workspace query --databases`).",
		SubmitLabel: "Search",
		Fields: []FormField{
			{Key: "databases", Label: "Databases", Kind: FieldText, Placeholder: "/path/to/a.db,/path/to/b.db", Required: true, Input: dbIn},
			{Key: "query", Label: "Query", Kind: FieldText, Placeholder: "auth token refresh", Required: true},
		},
	}
}
