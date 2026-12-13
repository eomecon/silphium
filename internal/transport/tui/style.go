package tui

import "charm.land/lipgloss/v2"

// Styles. Inline mode draws no background: the terminal already holds text
// above the live area, and a filled background fights it.
var (
	dimStyle                = lipgloss.NewStyle().Faint(true)
	userStyle               = lipgloss.NewStyle().Bold(true)
	errorStyle              = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	completionStyle         = lipgloss.NewStyle().Faint(true)
	completionSelectedStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
)
