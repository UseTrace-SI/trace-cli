// Package tui implements the modular Unified TUI Command Center and
// zero-memorization /commands omnibar for Trace.
package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Theme holds value-typed Lipgloss styles for the TUI.
// No package-level mutable style variables are used, making all rendering
// deterministic and safe under parallel tests (`t.Parallel()`).
type Theme struct {
	Name string

	AccentColor    lipgloss.Color
	TextColor      lipgloss.Color
	MutedColor     lipgloss.Color
	SubtleColor    lipgloss.Color
	BorderColor    lipgloss.Color
	BorderActColor lipgloss.Color
	GreenColor     lipgloss.Color
	AmberColor     lipgloss.Color
	RoseColor      lipgloss.Color
	LavenderColor  lipgloss.Color
	SelectBgColor  lipgloss.Color

	Brand        lipgloss.Style
	Repo         lipgloss.Style
	Branch       lipgloss.Style
	TabActive    lipgloss.Style
	TabIdle      lipgloss.Style
	SubTabActive lipgloss.Style
	SubTabIdle   lipgloss.Style
	Panel        lipgloss.Style
	PanelFocus   lipgloss.Style
	Bar          lipgloss.Style
	BarActive    lipgloss.Style
	BarShell     lipgloss.Style
	Select       lipgloss.Style
	Title        lipgloss.Style
	Dim          lipgloss.Style
	Subtle       lipgloss.Style
	Add          lipgloss.Style
	Del          lipgloss.Style
	Hunk         lipgloss.Style
	Ok           lipgloss.Style
	Warn         lipgloss.Style
	Err          lipgloss.Style
	BadgeCat     lipgloss.Style
	BadgeMuted   lipgloss.Style
	Key          lipgloss.Style
	Footer       lipgloss.Style
	Accent       lipgloss.Style
	AccentBar    lipgloss.Style
	ErrBar       lipgloss.Style
	CursorBlock  lipgloss.Style
}

// NewTheme returns a value-typed Theme for the requested dark/light/mono palette.
func NewTheme(dark, mono bool) Theme {
	var t Theme
	switch {
	case mono:
		t.Name = "mono"
		t.AccentColor = lipgloss.Color("15")
		t.TextColor = lipgloss.Color("15")
		t.MutedColor = lipgloss.Color("245")
		t.SubtleColor = lipgloss.Color("240")
		t.BorderColor = lipgloss.Color("240")
		t.BorderActColor = lipgloss.Color("15")
		t.GreenColor = lipgloss.Color("15")
		t.AmberColor = lipgloss.Color("15")
		t.RoseColor = lipgloss.Color("15")
		t.LavenderColor = lipgloss.Color("250")
		t.SelectBgColor = lipgloss.Color("238")
		t.Brand = lipgloss.NewStyle().Bold(true).Reverse(true).Padding(0, 1)
	case !dark:
		t.Name = "light"
		t.AccentColor = lipgloss.Color("#2563EB")
		t.TextColor = lipgloss.Color("#18181B")
		t.MutedColor = lipgloss.Color("#52525B")
		t.SubtleColor = lipgloss.Color("#A1A1AA")
		t.BorderColor = lipgloss.Color("#D4D4D8")
		t.BorderActColor = lipgloss.Color("#2563EB")
		t.GreenColor = lipgloss.Color("#15803D")
		t.AmberColor = lipgloss.Color("#B45309")
		t.RoseColor = lipgloss.Color("#BE123C")
		t.LavenderColor = lipgloss.Color("#6D28D9")
		t.SelectBgColor = lipgloss.Color("#E4E4E7")
		t.Brand = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(t.AccentColor).Padding(0, 1)
	default:
		t.Name = "dark"
		t.AccentColor = lipgloss.Color("#7AA2F7")
		t.TextColor = lipgloss.Color("#E6EDF3")
		t.MutedColor = lipgloss.Color("#8B949E")
		t.SubtleColor = lipgloss.Color("#484F58")
		t.BorderColor = lipgloss.Color("#30363D")
		t.BorderActColor = lipgloss.Color("#7AA2F7")
		t.GreenColor = lipgloss.Color("#73DACA")
		t.AmberColor = lipgloss.Color("#E0AF68")
		t.RoseColor = lipgloss.Color("#F7768E")
		t.LavenderColor = lipgloss.Color("#BB9AF7")
		t.SelectBgColor = lipgloss.Color("#1F2937")
		t.Brand = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#0D1117")).Background(t.AccentColor).Padding(0, 1)
	}

	t.Repo = lipgloss.NewStyle().Bold(true).Foreground(t.TextColor)
	t.Branch = lipgloss.NewStyle().Foreground(t.LavenderColor)
	t.TabActive = lipgloss.NewStyle().Bold(true).Foreground(t.TextColor).Underline(true).Padding(0, 1)
	t.TabIdle = lipgloss.NewStyle().Foreground(t.MutedColor).Padding(0, 1)
	t.SubTabActive = lipgloss.NewStyle().Bold(true).Foreground(t.AccentColor).Underline(true)
	t.SubTabIdle = lipgloss.NewStyle().Foreground(t.MutedColor)
	t.Panel = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(t.BorderColor).Padding(0, 1)
	t.PanelFocus = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(t.BorderActColor).Padding(0, 1)
	t.Bar = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(t.BorderColor).Padding(0, 1)
	t.BarActive = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(t.BorderActColor).Padding(0, 1)
	t.BarShell = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(t.AmberColor).Padding(0, 1)
	t.Select = lipgloss.NewStyle().Bold(true).Foreground(t.TextColor).Background(t.SelectBgColor)
	t.Title = lipgloss.NewStyle().Bold(true).Foreground(t.TextColor)
	t.Dim = lipgloss.NewStyle().Foreground(t.MutedColor)
	t.Subtle = lipgloss.NewStyle().Foreground(t.SubtleColor)
	t.Add = lipgloss.NewStyle().Foreground(t.GreenColor)
	t.Del = lipgloss.NewStyle().Foreground(t.RoseColor)
	t.Hunk = lipgloss.NewStyle().Foreground(t.AccentColor).Bold(true)
	t.Ok = lipgloss.NewStyle().Foreground(t.GreenColor).Bold(true)
	t.Warn = lipgloss.NewStyle().Foreground(t.AmberColor).Bold(true)
	t.Err = lipgloss.NewStyle().Foreground(t.RoseColor).Bold(true)
	t.BadgeCat = lipgloss.NewStyle().Foreground(t.LavenderColor)
	t.BadgeMuted = lipgloss.NewStyle().Foreground(t.SubtleColor)
	t.Key = lipgloss.NewStyle().Foreground(t.TextColor).Bold(true)
	t.Footer = lipgloss.NewStyle().Foreground(t.MutedColor)
	t.Accent = lipgloss.NewStyle().Foreground(t.AccentColor).Bold(true)
	t.AccentBar = lipgloss.NewStyle().Foreground(t.AccentColor)
	t.ErrBar = lipgloss.NewStyle().Foreground(t.RoseColor)
	t.CursorBlock = lipgloss.NewStyle().Reverse(true)
	return t
}

// ThemeByName resolves "dark", "light", or "mono" (defaulting to "dark").
func ThemeByName(name string) Theme {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "light":
		return NewTheme(false, false)
	case "mono":
		return NewTheme(false, true)
	default:
		return NewTheme(true, false)
	}
}

// NextThemeName cycles dark -> light -> mono -> dark.
func NextThemeName(current string) string {
	switch strings.ToLower(strings.TrimSpace(current)) {
	case "dark":
		return "light"
	case "light":
		return "mono"
	default:
		return "dark"
	}
}

// RenderBar renders a proportional progress bar using the theme's colors.
func (t Theme) RenderBar(pct float64, width int) string {
	if width < 1 {
		width = 1
	}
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
	return t.Ok.Render(strings.Repeat("█", filled)) + t.Subtle.Render(strings.Repeat("░", width-filled))
}
