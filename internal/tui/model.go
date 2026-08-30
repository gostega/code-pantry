package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
)

type view int

const (
	viewShelf view = iota
	viewMedia
	viewReview
	viewPlan
)

var viewNames = []string{"Shelf", "Media", "Review", "Plan"}

// Model is the whole TUI. One model rather than one per view, because the
// views are windows onto one ledger — which is the same reason spec.md §9 calls
// the surfaces "renderers over one ledger" rather than four programs.
type Model struct {
	p       *app.Pantry
	version string

	view   view
	cursor map[view]int
	width  int
	height int

	// Loaded state. Refreshed after anything that could have changed it,
	// because a TUI showing yesterday's answer is worse than a command that
	// prints today's.
	rows    []ledger.Row
	sum     ledger.Summary
	targets []app.TargetView
	pending []app.Pending
	counts  app.ReviewCounts
	plan    app.Plan

	// busy names the action currently running, empty when idle. Actions run on
	// their own goroutine and never read input; this is display only.
	busy    string
	lastMsg string
	lastErr error

	// Review interaction state.
	adopting   string // the YAML fragment being shown, empty when not
	ignoring   bool
	ignoreText string

	quitting bool
}

// New builds the model over an already-open pantry.
func New(p *app.Pantry, version string) Model {
	return Model{p: p, version: version, cursor: map[view]int{}}
}

func (m Model) Init() tea.Cmd { return m.reload() }

// ── messages ────────────────────────────────────────────────────────────────

type loadedMsg struct {
	rows    []ledger.Row
	sum     ledger.Summary
	targets []app.TargetView
	pending []app.Pending
	counts  app.ReviewCounts
	plan    app.Plan
	err     error
}

type doneMsg struct {
	action string
	note   string
	err    error
}

// reload gathers everything the views render, on a goroutine.
func (m Model) reload() tea.Cmd {
	p := m.p
	return func() tea.Msg {
		var out loadedMsg
		rows, sum, err := p.Rows()
		if err != nil {
			out.err = err
			return out
		}
		out.rows, out.sum = rows, sum
		if out.targets, err = p.Targets(); err != nil {
			out.err = err
			return out
		}
		if out.pending, err = p.Pending(); err != nil {
			out.err = err
			return out
		}
		if out.counts, err = p.ReviewCounts(); err != nil {
			out.err = err
			return out
		}
		if out.plan, err = p.Plan(); err != nil {
			out.err = err
			return out
		}
		return out
	}
}

// run starts one of the real commands.
//
// This is the whole of ADR-0010's permitted half: the operator is present, they
// chose, and the work runs. It calls into internal/app exactly as the CLI does
// — no second implementation — and it reads no input while it runs, so a
// mirror started here behaves identically to one started from a timer.
func (m Model) run(action string) tea.Cmd {
	p := m.p
	return func() tea.Msg {
		switch action {
		case "scan":
			res, err := p.Scan()
			if err != nil {
				return doneMsg{action: action, err: err}
			}
			sw, serr := p.Sweep()
			if serr != nil {
				return doneMsg{action: action, err: serr}
			}
			if err := p.Flush(); err != nil {
				return doneMsg{action: action, err: err}
			}
			return doneMsg{action: action, note: fmt.Sprintf(
				"%d claimed, %d discoveries, %d copies confirmed on other media, %d cleared",
				res.Claimed, len(res.Discoveries), sw.Confirmed, res.Forgotten+sw.Forgotten)}

		case "sync":
			// Cancellation is wired to the context rather than to a prompt:
			// stopping is the operator withdrawing consent, which is allowed,
			// and is not the tool asking for it, which is not.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			res := p.Sync(ctx, "")
			if err := p.Flush(); err != nil {
				return doneMsg{action: action, err: err}
			}
			failed := 0
			for _, r := range res.Results {
				if r.Err != nil {
					failed++
				}
			}
			return doneMsg{action: action, note: fmt.Sprintf(
				"%d item(s), %d failed, %d skipped", len(res.Results), failed, len(res.Skipped))}

		case "replicate":
			results, err := p.Replicate()
			if err != nil {
				return doneMsg{action: action, err: err}
			}
			if err := p.Flush(); err != nil {
				return doneMsg{action: action, err: err}
			}
			wrote, skipped := 0, 0
			for _, r := range results {
				if r.Skipped != "" {
					skipped++
				} else if r.Err == nil {
					wrote++
				}
			}
			return doneMsg{action: action, note: fmt.Sprintf(
				"snapshot written to %d medium/media, %d skipped", wrote, skipped)}

		case "export":
			if err := p.Export(); err != nil {
				return doneMsg{action: action, err: err}
			}
			return doneMsg{action: action, note: "wrote " + p.IndexHTML()}
		}
		return doneMsg{action: action, err: fmt.Errorf("unknown action %q", action)}
	}
}

// ── update ──────────────────────────────────────────────────────────────────

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case loadedMsg:
		m.rows, m.sum = msg.rows, msg.sum
		m.targets, m.pending, m.counts, m.plan = msg.targets, msg.pending, msg.counts, msg.plan
		m.lastErr = msg.err
		return m, nil

	case doneMsg:
		m.busy = ""
		m.lastErr = msg.err
		if msg.err == nil {
			m.lastMsg = msg.action + ": " + msg.note
		}
		return m, m.reload()

	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Modal states first: while a fragment is up or a reason is being typed,
	// the ordinary keys would be surprising.
	if m.adopting != "" {
		switch k.String() {
		case "esc", "enter", "q":
			m.adopting = ""
		}
		return m, nil
	}
	if m.ignoring {
		switch k.String() {
		case "esc":
			m.ignoring, m.ignoreText = false, ""
		case "enter":
			if strings.TrimSpace(m.ignoreText) == "" {
				m.lastErr = fmt.Errorf("an ignore needs a reason")
				return m, nil
			}
			pd, ok := m.currentPending()
			if !ok {
				m.ignoring = false
				return m, nil
			}
			err := m.p.Ignore(pd.CID, m.ignoreText)
			m.ignoring, m.ignoreText = false, ""
			if err != nil {
				m.lastErr = err
				return m, nil
			}
			m.lastMsg = "ignored " + pd.Name
			return m, m.reload()
		case "backspace":
			if n := len(m.ignoreText); n > 0 {
				m.ignoreText = m.ignoreText[:n-1]
			}
		default:
			if s := k.String(); len(s) == 1 {
				m.ignoreText += s
			} else if s == "space" {
				m.ignoreText += " "
			}
		}
		return m, nil
	}

	switch k.String() {
	case "q", "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "tab", "right", "l":
		m.view = (m.view + 1) % 4
	case "shift+tab", "left", "h":
		m.view = (m.view + 3) % 4
	case "1":
		m.view = viewShelf
	case "2":
		m.view = viewMedia
	case "3":
		m.view = viewReview
	case "4":
		m.view = viewPlan
	case "up", "k":
		if m.cursor[m.view] > 0 {
			m.cursor[m.view]--
		}
	case "down", "j":
		if m.cursor[m.view] < m.rowCount()-1 {
			m.cursor[m.view]++
		}
	case "r":
		return m, m.reload()

	// Actions. Each starts real work; none of them waits for anything.
	case "s":
		if m.busy == "" {
			m.busy, m.lastErr = "scan", nil
			return m, m.run("scan")
		}
	case "y":
		if m.busy == "" {
			m.busy, m.lastErr = "sync", nil
			return m, m.run("sync")
		}
	case "R":
		if m.busy == "" {
			m.busy, m.lastErr = "replicate", nil
			return m, m.run("replicate")
		}
	case "e":
		if m.busy == "" {
			m.busy, m.lastErr = "export", nil
			return m, m.run("export")
		}

	// Review verdicts, only meaningful on that view.
	case "a":
		if m.view == viewReview {
			if pd, ok := m.currentPending(); ok {
				m.adopting = m.p.AdoptFragment(pd)
			}
		}
	case "i":
		if m.view == viewReview {
			if _, ok := m.currentPending(); ok {
				m.ignoring, m.ignoreText = true, ""
			}
		}
	case "z":
		if m.view == viewReview {
			if pd, ok := m.currentPending(); ok {
				if err := m.p.SnoozeFor(pd.CID, 30*24*time.Hour); err != nil {
					m.lastErr = err
					return m, nil
				}
				m.lastMsg = "snoozed " + pd.Name + " for 30 days"
				return m, m.reload()
			}
		}
	}
	return m, nil
}

func (m Model) currentPending() (app.Pending, bool) {
	i := m.cursor[viewReview]
	if i < 0 || i >= len(m.pending) {
		return app.Pending{}, false
	}
	return m.pending[i], true
}

func (m Model) rowCount() int {
	switch m.view {
	case viewShelf:
		return len(m.rows)
	case viewMedia:
		return len(m.targets)
	case viewReview:
		return len(m.pending)
	case viewPlan:
		return len(m.plan.Wants)
	}
	return 0
}

var _ = model.Bytes
