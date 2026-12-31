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
	"github.com/gostega/code-pantry/internal/unasked"
)

func init() { unasked.Done() }

// The look is PHOSPHOR: P1 green on near-black, the way a real terminal of
// the era looked because it could look no other way. TASK-31 settles this as
// a decision, not a default — the TUI is Phosphor-only while the web UI gets
// switchable skins — so these are fixed colours, deliberately not adaptive.
//
// The register it aims for is the machine room, not the arcade: block
// capitals for labels, one rule where one rule is needed, and colour spent
// only where it means something. The band colours are the ones the maintainer approved
// in the device-space mockup, unchanged under Phosphor (TASK-28 notes), so
// the terminal and the web answer the same question in the same ink.
var (
	colPhos  = lipgloss.Color("#3ef07f") // P1 phosphor green: the voice of the machine
	colDim   = lipgloss.Color("#1c7d45") // the same phosphor, decayed: chrome, hints
	colAmber = lipgloss.Color("#f0c33e") // caution — the other phosphor they made
	colAlarm = lipgloss.Color("#f2543f") // things that will not wait
	colInk   = lipgloss.Color("#05070a") // the glass itself, for inverse video
	colCream = lipgloss.Color("#f7f2e8") // text on the armed chip

	// Band colours, from the approved mockup (dark set).
	colProtect    = lipgloss.Color("#e08a72") // cannot be remade
	colKeep       = lipgloss.Color("#8fbaa0") // keep if possible
	colDisposable = lipgloss.Color("#8a8780") // safe to discard first
	colWaiting    = lipgloss.Color("#d4ab5e") // waiting on you
	colOutside    = lipgloss.Color("#6a6773") // not ours; never walked
)

var (
	styTitle = lipgloss.NewStyle().Bold(true).Foreground(colPhos)
	styMuted = lipgloss.NewStyle().Foreground(colDim)
	styKeep  = lipgloss.NewStyle().Foreground(colPhos)
	styWait  = lipgloss.NewStyle().Foreground(colAmber)
	styAlarm = lipgloss.NewStyle().Foreground(colAlarm).Bold(true)

	// The ARMED chip: inverse video on the red the mockup's HOLD state uses.
	// Loud on the calm screen, precisely because the attach screen will not be.
	styArmed = lipgloss.NewStyle().Foreground(colCream).Background(lipgloss.Color("#a4341f")).Bold(true)

	// The active screen's tab is inverse video — the one place the green
	// becomes the ground instead of the figure, which is how a 3270 said
	// "you are here" with two colours to its name.
	styTabOn  = lipgloss.NewStyle().Foreground(colInk).Background(colPhos).Bold(true)
	styTabOff = lipgloss.NewStyle().Foreground(colDim)

	styHeader = lipgloss.NewStyle().Foreground(colDim).Bold(true)
	styRow    = lipgloss.NewStyle().Foreground(colPhos)
	styRowOn  = lipgloss.NewStyle().Foreground(colInk).Background(colDim).Bold(true)
	styRule   = lipgloss.NewStyle().Foreground(colDim)

	styBandProtect    = lipgloss.NewStyle().Foreground(colProtect)
	styBandKeep       = lipgloss.NewStyle().Foreground(colKeep)
	styBandDisposable = lipgloss.NewStyle().Foreground(colDisposable)
	styBandWaiting    = lipgloss.NewStyle().Foreground(colWaiting)
	styBandOutside    = lipgloss.NewStyle().Foreground(colOutside)

	// Align(Left) matters: without it lipgloss centres short lines against the
	// longest one in the box, which right-shifts a YAML fragment into
	// something nobody could paste.
	styBox = lipgloss.NewStyle().Border(lipgloss.NormalBorder()).
		BorderForeground(colDim).Padding(0, 1).Align(lipgloss.Left)
)

// bytesOf is model.Bytes under a local name.
var bytesOf = model.Bytes
