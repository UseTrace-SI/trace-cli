// Package background keeps programs from asking the terminal for its colors.
//
// Bubble Tea asks for the background color when a program that contains it
// starts, whatever the command. A terminal that does not answer, such as one
// made by a script, delayed each command by five seconds. Trace has no colors
// that depend on the answer.
//
// Go initializes packages that are ready in the order of their import paths,
// so this one, which needs only Lip Gloss, comes before Bubble Tea. It must
// not import anything that needs Bubble Tea.
package background

import "github.com/charmbracelet/lipgloss"

func init() { lipgloss.SetHasDarkBackground(true) }
