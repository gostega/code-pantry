package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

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
	spaces  []app.DeviceSpace

	// now drives the header clock. A terminal that shows the time is a
	// terminal someone can leave a note against — "the sync ran at 03:12" —
	// and every serious console of the era carried one.
	now time.Time

	// busy names the action currently running, empty when idle. Actions run on
	// their own goroutine and never read input; this is display only.
	busy    string
	lastMsg string
	lastErr error

	// Review interaction state.
	adopting   string // the YAML fragment being shown, empty when not
	ignoring   bool
	ignoreText string
	inspecting bool // the metadata modal for the selected discovery

	// Media interaction state: the attach preview for one medium (TASK-29).
	preview    *app.Preview
	previewFor string

	// The command line. `:` opens it, the way every editor and monitor of the
	// era had a place you typed a word and the machine did the thing. It runs
	// exactly the actions the hotkeys run — no second implementation.
	cmdMode bool
	cmdText string

	// mistakes is how many values in the inventory could not be read.
	mistakes int

	quitting bool
}

// New builds the model over an already-open pantry.
func New(p *app.Pantry, version string) Model {
	return Model{p: p, version: version, cursor: map[view]int{}, now: time.Now(), mistakes: len(p.Inventory.Mistakes())}
}

func (m Model) Init() tea.Cmd { return tea.Batch(m.reload(), tickClock()) }

// tickClock advances the header clock. Once a minute: the clock is there to
// timestamp what you are looking at, not to count seconds at you.
func tickClock() tea.Cmd {
	return tea.Tick(time.Minute, func(t time.Time) tea.Msg { return clockMsg(t) })
}

type clockMsg time.Time

// ── messages ────────────────────────────────────────────────────────────────

type loadedMsg struct {
	rows    []ledger.Row
	sum     ledger.Summary
	targets []app.TargetView
	pending []app.Pending
	counts  app.ReviewCounts
	plan    app.Plan
	spaces  []app.DeviceSpace
	err     error
}

type previewMsg struct {
	pv  app.Preview
	err error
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
		if out.spaces, err = p.Spaces(); err != nil {
			out.err = err
			return out
		}
		return out
	}
}

// loadPreview computes the attach preview for one medium, off the goroutine.
func (m Model) loadPreview(targetID string) tea.Cmd {
	p := m.p
	return func() tea.Msg {
		pv, err := p.PreviewAttach(targetID)
		return previewMsg{pv: pv, err: err}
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
			note := fmt.Sprintf(
				"%d claimed, %d discoveries, %d copies confirmed on other media, %d cleared",
				res.Claimed, len(res.Discoveries), sw.Confirmed, res.Forgotten+sw.Forgotten)
			if n := len(res.Changed) + len(sw.Changed); n > 0 {
				note = fmt.Sprintf("%d COPIES HAVE CHANGED since they were recorded — `code-pantry scan` lists them; ", n) + note
			}
			return doneMsg{action: action, note: note}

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
		m.spaces = msg.spaces
		m.lastErr = msg.err
		return m, nil

	case previewMsg:
		if msg.err != nil {
			m.lastErr, m.preview = msg.err, nil
			return m, nil
		}
		pv := msg.pv
		m.preview = &pv
		return m, nil

	case clockMsg:
		m.now = time.Time(msg)
		return m, tickClock()

	case doneMsg:
		m.busy = ""
		m.lastErr = msg.err
		if msg.err == nil {
			m.lastMsg = msg.action + ": " + msg.note
		}
		return m, m.reload()

	case tea.KeyPressMsg:
		return m.key(msg)
	}
	return m, nil
}

// keyName is what a key is called here. Where the terminal can tell them apart, the
// library also names a held shift, and the keys of the number pad by their names.
// Somebody typing "FOO BAR" may still hold shift at the space.
func keyName(k tea.KeyPressMsg) string {
	switch k.Code {
	case tea.KeyKpDecimal:
		return "."
	case tea.KeyKpDivide:
		return "/"
	case tea.KeyKpMultiply:
		return "*"
	case tea.KeyKpMinus:
		return "-"
	case tea.KeyKpPlus:
		return "+"
	case tea.KeyKpEqual:
		return "="
	case tea.KeyKpComma:
		return ","
	}
	switch s := k.String(); s {
	case "shift+space", "shift+backspace", "shift+enter", "shift+esc":
		return strings.TrimPrefix(s, "shift+")
	default:
		return s
	}
}

func (m Model) key(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := keyName(k)
	// Modal states first: while a fragment is up or a reason is being typed,
	// the ordinary keys would be surprising.
	if m.adopting != "" {
		switch key {
		case "esc", "enter", "q":
			m.adopting = ""
		}
		return m, nil
	}
	if m.preview != nil {
		switch key {
		case "esc", "enter", "q":
			m.preview, m.previewFor = nil, ""
		}
		return m, nil
	}
	if m.inspecting {
		switch key {
		case "esc", "enter", "q", "v":
			m.inspecting = false
		}
		return m, nil
	}
	if m.cmdMode {
		switch key {
		case "esc":
			m.cmdMode, m.cmdText = false, ""
		case "enter":
			m.cmdMode = false
			cmd := m.runCommand(strings.TrimSpace(m.cmdText))
			m.cmdText = ""
			return m, cmd
		case "backspace":
			if n := len(m.cmdText); n > 0 {
				m.cmdText = m.cmdText[:n-1]
			}
		default:
			if len(key) == 1 {
				m.cmdText += key
			} else if key == "space" {
				m.cmdText += " "
			}
		}
		return m, nil
	}
	if m.ignoring {
		switch key {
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
			if len(key) == 1 {
				m.ignoreText += key
			} else if key == "space" {
				m.ignoreText += " "
			}
		}
		return m, nil
	}

	switch key {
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
	case ":":
		m.cmdMode, m.cmdText = true, ""
		return m, nil
	case "enter":
		// On the media screen, enter answers "if I plug this in right now,
		// what changes?" for the selected medium (TASK-29). Nothing happens;
		// the preview is a reading, not an action.
		if m.view == viewMedia {
			if t, ok := m.currentTarget(); ok {
				m.previewFor = t.ID
				return m, m.loadPreview(t.ID)
			}
		}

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
				days := m.snoozeDays()
				if err := m.p.SnoozeFor(pd.CID, time.Duration(days)*24*time.Hour); err != nil {
					m.lastErr = err
					return m, nil
				}
				m.lastMsg = fmt.Sprintf("snoozed %s for %d days", pd.Name, days)
				return m, m.reload()
			}
		}
	case "v":
		if m.view == viewReview {
			if _, ok := m.currentPending(); ok {
				m.inspecting = true
			}
		}
	}
	return m, nil
}

// runCommand is the command line doing what the hotkeys do, plus three words
// that are older than the aesthetic. It holds no logic: every real command
// dispatches into the same run() the hotkeys use.
func (m *Model) runCommand(text string) tea.Cmd {
	switch strings.ToLower(text) {
	case "":
		return nil
	case "scan", "sync", "replicate", "export":
		action := strings.ToLower(text)
		if m.busy != "" {
			m.lastErr = fmt.Errorf("%s is already running", m.busy)
			return nil
		}
		m.busy, m.lastErr = action, nil
		return m.run(action)
	case "refresh":
		return m.reload()
	case "shelf", "media", "review", "plan":
		for i, name := range viewNames {
			if strings.EqualFold(name, text) {
				m.view = view(i)
			}
		}
		return nil
	case "quit", "exit", "bye":
		m.quitting = true
		return tea.Quit

	// Colossal Cave Adventure, 1976. If you know, you know; if you do not,
	// nothing here will ever tell you. That is the whole etiquette of it.
	case "xyzzy":
		m.lastMsg, m.lastErr = "NOTHING HAPPENS.", nil
		return nil
	case "plugh":
		m.lastMsg, m.lastErr = `A HOLLOW VOICE SAYS "PLUGH".`, nil
		return nil
	case "llama":
		// For the operator who asked for the Winamp of it all.
		m.lastMsg, m.lastErr = "IT REALLY WHIPS THE LLAMA'S ASS.", nil
		return nil

	case "help", "?":
		m.lastMsg, m.lastErr = "COMMANDS: SCAN · SYNC · REPLICATE · EXPORT · REFRESH · SHELF · MEDIA · REVIEW · PLAN · QUIT", nil
		return nil
	}
	// RT-11's voice for this, which said everything in one character.
	m.lastErr = fmt.Errorf("?%s IS NOT A COMMAND — TRY HELP", strings.ToUpper(text))
	return nil
}

// snoozeDays is the configured "not now" period — settings, defaulted to 30.
func (m Model) snoozeDays() int {
	if d := m.p.Settings.Review.SnoozeDays; d > 0 {
		return d
	}
	return 30
}

func (m Model) currentTarget() (app.TargetView, bool) {
	i := m.cursor[viewMedia]
	if i < 0 || i >= len(m.targets) {
		return app.TargetView{}, false
	}
	return m.targets[i], true
}

// spaceFor finds the measured space for one medium, if any.
func (m Model) spaceFor(id string) (app.DeviceSpace, bool) {
	for _, d := range m.spaces {
		if d.TargetID == id {
			return d, true
		}
	}
	return app.DeviceSpace{}, false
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
