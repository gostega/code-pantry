// Package tui is code-pantry's interactive terminal surface.
//
// ADR-0010 governs everything here, and its line is short enough to hold in
// your head:
//
//	Interactive to decide, and to start. Never to interrupt.
//
// So: this package may START anything a command can start — a scan, a sync, a
// place, a mirror — and that is most of the reason to have it. What it must
// never do is sit inside an execute path waiting for a keypress. Every action
// below runs as a tea.Cmd on its own goroutine, reads no input, and reports
// back by message. A hard mirror that paused here to ask "delete 40 files?"
// would defeat the requirement ADR-0008 exists to serve: plug it in, watch a
// bar, pull it out, leave.
//
// The second rule, equally load-bearing: this package holds NO logic of its
// own. Every action calls the same internal/app function the corresponding
// command calls. A TUI that grew its own copy of the place rules would be a
// second thing to keep correct, and the one that got fixed second.
package tui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/gostega/code-pantry/internal/model"
)

// The palette is the one the HTML export already uses, so the three surfaces
// look like one program rather than three.
var (
	colProtect = lipgloss.AdaptiveColor{Light: "#a4341f", Dark: "#e08a72"}
	colKeep    = lipgloss.AdaptiveColor{Light: "#3f5a4a", Dark: "#8fbaa0"}
	colWait    = lipgloss.AdaptiveColor{Light: "#8a6410", Dark: "#d4ab5e"}
	colMuted   = lipgloss.AdaptiveColor{Light: "#6b6862", Dark: "#9a97a3"}
	colInk     = lipgloss.AdaptiveColor{Light: "#1a1917", Dark: "#eceaf0"}
	colLine    = lipgloss.AdaptiveColor{Light: "#e5e1d8", Dark: "#2f2d36"}
)

var (
	styTitle = lipgloss.NewStyle().Bold(true).Foreground(colInk)
	styMuted = lipgloss.NewStyle().Foreground(colMuted)
	styKeep  = lipgloss.NewStyle().Foreground(colKeep)
	styWait  = lipgloss.NewStyle().Foreground(colWait)
	styAlarm = lipgloss.NewStyle().Foreground(colProtect).Bold(true)
	// No border on the active tab: a bottom border makes lipgloss render the
	// tab as a block, which puts the rest of the row on the next line.
	styTabOn  = lipgloss.NewStyle().Bold(true).Foreground(colKeep)
	styTabOff = lipgloss.NewStyle().Foreground(colMuted)
	styHeader = lipgloss.NewStyle().Foreground(colMuted).Bold(true)
	styRow    = lipgloss.NewStyle().Foreground(colInk)
	styRowOn  = lipgloss.NewStyle().Bold(true).Foreground(colInk)
	styRule   = lipgloss.NewStyle().Foreground(colLine)
	// Align(Left) matters: without it lipgloss centres short lines against the
	// longest one in the box, which right-shifts a YAML fragment into
	// something nobody could paste.
	styBox = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).
		BorderForeground(colLine).Padding(0, 1).Align(lipgloss.Left)
)

// bytesOf is model.Bytes under a local name.
var bytesOf = model.Bytes
