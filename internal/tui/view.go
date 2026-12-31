package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
)

// View puts the screen on the terminal's alternate one, so that what was there
// before comes back when the program ends.
func (m Model) View() tea.View {
	content := m.screen()
	// A screen that is too long for the terminal loses its top. Left to itself the
	// library cuts the bottom off, where the command line and the warnings are.
	if n := strings.Count(content, "\n") + 1 - m.height; m.height > 0 && n > 0 {
		content = strings.SplitN(content, "\n", n+1)[n]
	}
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

func (m Model) screen() string {
	if m.quitting {
		return ""
	}
	var b strings.Builder

	b.WriteString(m.header())
	b.WriteString("\n")
	b.WriteString(m.tabs())
	b.WriteString("\n\n")

	switch {
	case m.adopting != "":
		b.WriteString(m.adoptView())
	case m.ignoring:
		b.WriteString(m.ignoreView())
	case m.inspecting:
		b.WriteString(m.inspectView())
	case m.preview != nil:
		b.WriteString(m.previewView())
	default:
		switch m.view {
		case viewShelf:
			b.WriteString(m.shelfView())
		case viewMedia:
			b.WriteString(m.mediaView())
		case viewReview:
			b.WriteString(m.reviewView())
		case viewPlan:
			b.WriteString(m.planView())
		}
	}

	b.WriteString("\n")
	b.WriteString(m.footer())
	return b.String()
}

// lineWidth is the width chrome draws to. Narrow terminals get narrow rules;
// nothing here may wrap or the whole screen staggers.
func (m Model) lineWidth() int {
	if m.width >= 40 {
		return m.width
	}
	return 40
}

// header is the masthead: what machine this is, which build, and when now is.
// Every serious console of the era put those three facts in the same corner
// of every screen, because the screen might be photographed, transcribed or
// simply trusted — and a display that does not say when it was true is a
// display that cannot be quoted.
func (m Model) header() string {
	left := styTitle.Render("CODE-PANTRY") + styMuted.Render(" · OFFLINE READINESS INVENTORY")
	right := styMuted.Render(m.version+" · ") + styRow.Render(m.now.Format("02 Jan 15:04"))

	pad := m.lineWidth() - lipgloss.Width(left) - lipgloss.Width(right)
	if pad < 1 {
		pad = 1
	}
	line := left + strings.Repeat(" ", pad) + right
	rule := styRule.Render(strings.Repeat("═", m.lineWidth()))
	return line + "\n" + rule
}

func (m Model) tabs() string {
	var parts []string
	for i, name := range viewNames {
		label := fmt.Sprintf(" %d %s ", i+1, strings.ToUpper(name))
		if i == int(m.view) {
			parts = append(parts, styTabOn.Render(label))
		} else {
			parts = append(parts, styTabOff.Render(label))
		}
	}
	row := strings.Join(parts, " ")
	if m.sum.TotalItems > 0 {
		right := styMuted.Render(fmt.Sprintf("%d ITEMS · %s TRACKED",
			m.sum.TotalItems, model.Bytes(m.sum.TotalBytes)))
		pad := m.lineWidth() - lipgloss.Width(row) - lipgloss.Width(right)
		if pad >= 1 {
			row += strings.Repeat(" ", pad) + right
		}
	}
	return row
}

func (m Model) footer() string {
	var lines []string
	lines = append(lines, styRule.Render(strings.Repeat("─", m.lineWidth())))
	if m.mistakes > 0 {
		lines = append(lines, styAlarm.Render("! "+countOf(m.mistakes, "MISTAKE")+" IN THE INVENTORY — LISTED WHEN YOU QUIT"))
	}

	switch {
	case m.cmdMode:
		lines = append(lines, styRow.Render("> "+m.cmdText)+styKeep.Render("▊")+
			styMuted.Render("   ⏎ RUN · ESC CANCEL"))
	case m.busy != "":
		// Display, not interaction. Nothing here is waiting for the operator;
		// the work is running on its own goroutine (ADR-0010).
		lines = append(lines, styWait.Render("● "+strings.ToUpper(m.busy)+" IN PROGRESS — IT WILL FINISH WHETHER YOU WATCH OR NOT"))
	case m.lastErr != nil:
		lines = append(lines, styAlarm.Render("! "+m.lastErr.Error()))
	case m.lastMsg != "":
		lines = append(lines, styKeep.Render(m.lastMsg))
	default:
		lines = append(lines, styKeep.Render("READY.")+styMuted.Render("▊"))
	}

	// Two legends: the full one, and one that fits an 80-column glass. The
	// era's machines were 80 columns wide and their designers made every
	// screen fit anyway; wrapping the hint line would be the tell.
	keys := "1-4 SCREEN · ↑↓ SELECT · S SCAN · Y SYNC · R REPLICATE · E EXPORT · : COMMAND · Q QUIT"
	if m.width > 0 && m.width < 96 {
		keys = "1-4 SCREEN · ↑↓ · S/Y/R/E ACTIONS · : COMMAND · Q QUIT"
	}
	switch {
	case m.adopting != "" || m.preview != nil || m.inspecting:
		keys = "ESC BACK"
	case m.ignoring:
		keys = "⏎ SAVE · ESC CANCEL"
	case m.cmdMode:
		keys = "TYPE A COMMAND — HELP LISTS THEM"
	case m.view == viewMedia && len(m.targets) > 0:
		keys = "⏎ PREVIEW ATTACH · " + keys
	case m.view == viewReview && len(m.pending) > 0:
		keys = fmt.Sprintf("A ADOPT · I IGNORE · Z SNOOZE %dD · V VIEW · ", m.snoozeDays()) + keys
	}
	lines = append(lines, styMuted.Render(keys))
	return strings.Join(lines, "\n")
}

// ── views ───────────────────────────────────────────────────────────────────

func (m Model) shelfView() string {
	if len(m.rows) == 0 {
		return styMuted.Render("  Nothing on the shelf yet. Press s to scan, or y to sync what the inventory asks for.")
	}
	var b strings.Builder
	b.WriteString(styHeader.Render(fmt.Sprintf("  %-12s %-30s %10s  %s", "ACTION", "ITEM", "SIZE", "WHERE")))
	b.WriteString("\n")
	for i, r := range m.rows {
		if i >= m.visibleRows() {
			b.WriteString(styMuted.Render(fmt.Sprintf("  … %d more\n", len(m.rows)-i)))
			break
		}
		line := fmt.Sprintf("  %-12s %-30s %10s  %s",
			actionFor(r.Recoverability), trunc(r.Name, 30), model.Bytes(r.Size()), whereOf(r))
		b.WriteString(m.rowStyle(i).Render(line))
		b.WriteString("\n")
	}
	return b.String()
}

func (m Model) mediaView() string {
	if len(m.targets) == 0 {
		return styMuted.Render("  NO MEDIA CONFIGURED.\n\n" +
			"  code-pantry target add /media/you/DRIVE\n\n" +
			"  A medium with no marker file is never written to — a drive plugged in\n" +
			"  for some other reason cannot be filled by this tool.")
	}
	var b strings.Builder
	b.WriteString(styHeader.Render(fmt.Sprintf("  %-3s %-18s %-24s %s", "", "MEDIUM", "POLICY", "LAST SEEN")))
	b.WriteString("\n")
	for i, t := range m.targets {
		mark, when := styMuted.Render("·"), "never"
		if !t.LastSeen.IsZero() {
			when = t.LastSeen.Format("2006-01-02")
		}
		if t.Online {
			mark, when = styKeep.Render("●"), "HERE NOW"
		} else if t.AlwaysConnected {
			mark, when = styAlarm.Render("✗"), "NOT CONNECTED, SINCE "+when
		}
		line := fmt.Sprintf("  %-3s %-18s %-24s %s",
			mark, trunc(t.ID, 18), t.Policy(), when)
		b.WriteString(m.rowStyle(i).Render(line))
		b.WriteString("\n")

		// The space bar, one line per medium (TASK-28's terminal form). The
		// characters differ per band as well as the colours, so the picture
		// survives a pipe and a monochrome console.
		if d, ok := m.spaceFor(t.ID); ok {
			b.WriteString("      " + m.spaceBar(d, m.lineWidth()-16))
			b.WriteString("\n")
		}
		if t.Marker != nil && t.Marker.Armed() {
			b.WriteString("      " + styArmed.Render(" ARMED ") +
				styAlarm.Render(" deletes anything policy does not call for, unattended"))
			b.WriteString("\n")
		}
		if t.Err != nil {
			b.WriteString(styAlarm.Render("      ! " + t.Err.Error()))
			b.WriteString("\n")
		}
	}

	// The full legend belongs to the selected medium: one bar per medium keeps
	// the screen scannable, one legend at a time keeps it readable.
	if t, ok := m.currentTarget(); ok {
		if d, ok := m.spaceFor(t.ID); ok {
			b.WriteString("\n")
			b.WriteString(m.spaceLegend(d))
		}
	}

	b.WriteString("\n")
	b.WriteString(styMuted.Render("  ● ATTACHED   · IN A DRAWER — its items are PRESENT-ELSEWHERE, never missing"))
	return b.String()
}

// spaceBar draws one medium's space as a strip of characters:
//
//	█ managed (coloured by band) · ▓ waiting on you · ▒ outside · space free
//
// following the terminal rendering the maintainer approved in the TASK-28 mockup.
func (m Model) spaceBar(d app.DeviceSpace, width int) string {
	if d.Measured.IsZero() || d.CapacityBytes <= 0 {
		return styMuted.Render("[ NEVER MEASURED — attach it once to learn its shape ]")
	}
	// The label after the bar costs ~26 columns, more when offline; the bar
	// yields to it. A strip that wraps is a picture of nothing.
	inner := width - 32
	if inner > 60 {
		inner = 60
	}
	if inner < 20 {
		inner = 20
	}

	type slice struct {
		bytes int64
		ch    string
		sty   lipgloss.Style
	}
	slices := []slice{
		{d.Protect.Bytes, "█", styBandProtect},
		{d.Keep.Bytes, "█", styBandKeep},
		{d.Disposable.Bytes, "█", styBandDisposable},
		{d.Waiting.Bytes + d.Ignored.Bytes, "▓", styBandWaiting},
		{max64(d.OutsideBytes, 0), "▒", styBandOutside},
	}

	var bar strings.Builder
	used := 0
	for _, s := range slices {
		n := int(float64(inner) * float64(s.bytes) / float64(d.CapacityBytes))
		if s.bytes > 0 && n == 0 {
			n = 1 // present must be visible: a byte-thin band still exists
		}
		if used+n > inner {
			n = inner - used
		}
		bar.WriteString(s.sty.Render(strings.Repeat(s.ch, n)))
		used += n
	}
	if used < inner {
		bar.WriteString(styMuted.Render(strings.Repeat("·", inner-used)))
	}

	label := fmt.Sprintf("  %s · %s FREE", bytesOf(d.CapacityBytes), bytesOf(d.FreeBytes))
	out := styRule.Render("[") + bar.String() + styRule.Render("]") + styMuted.Render(label)
	if !d.Online {
		out += styWait.Render("  LAST KNOWN " + strings.ToUpper(d.Measured.Format("02 Jan")))
	}
	return out
}

// spaceLegend is the selected medium's bands in words, with the two counts the
// persona work ranked highest: sole copies, and overdue verification.
func (m Model) spaceLegend(d app.DeviceSpace) string {
	var b strings.Builder
	title := "  SELECTED: " + d.TargetID + " "
	b.WriteString(styHeader.Render(title))
	if n := m.lineWidth() - lipgloss.Width(title) - 2; n > 0 {
		b.WriteString(styRule.Render(strings.Repeat("─", n)))
	}
	b.WriteString("\n")
	if d.Measured.IsZero() {
		b.WriteString(styMuted.Render("  never measured — its shape is unknown, which is not the same as empty\n"))
		return b.String()
	}

	row := func(sty lipgloss.Style, ch, label string, band app.SpaceBand, note string) {
		if band.Bytes == 0 && band.Items == 0 {
			return
		}
		line := fmt.Sprintf("  %s %-24s %10s  %s", sty.Render(ch), label, bytesOf(band.Bytes), countOf(band.Items, "ITEM"))
		if note != "" {
			line += styMuted.Render("  " + note)
		}
		b.WriteString(styRow.Render("") + line + "\n")
	}
	row(styBandProtect, "█", "CANNOT BE REMADE", d.Protect, "")
	row(styBandKeep, "█", "KEEP IF POSSIBLE", d.Keep, "")
	row(styBandDisposable, "█", "SAFE TO DISCARD FIRST", d.Disposable, "spend this band first")
	waitNote := ""
	if d.NeverReviewed > 0 {
		waitNote = fmt.Sprintf("← %d never reviewed", d.NeverReviewed)
	}
	row(styBandWaiting, "▓", "WAITING ON YOU", d.Waiting, waitNote)
	row(styBandWaiting, "▓", "IGNORED, WITH REASONS", d.Ignored, "")
	if d.OutsideBytes > 0 {
		b.WriteString(fmt.Sprintf("  %s %-24s %10s  %s\n", styBandOutside.Render("▒"),
			"OUTSIDE THE PANTRY", bytesOf(d.OutsideBytes), styMuted.Render("not ours; never walked")))
	}
	b.WriteString(fmt.Sprintf("  %s %-24s %10s\n", styMuted.Render("·"), "FREE", bytesOf(d.FreeBytes)))

	if d.SoleItems > 0 {
		verb := "EXIST"
		if d.SoleItems == 1 {
			verb = "EXISTS"
		}
		b.WriteString(styAlarm.Render(fmt.Sprintf("  ! %s HERE %s ON NO OTHER MEDIA (%s)",
			countOf(d.SoleItems, "ITEM"), verb, bytesOf(d.SoleBytes))) + "\n")
	}
	if d.NeverVerified > 0 {
		b.WriteString(styWait.Render(fmt.Sprintf("  ! %s NEVER VERIFIED",
			countOf(d.NeverVerified, "ITEM"))) + "\n")
	}
	if d.OverdueVerify > 0 {
		b.WriteString(styWait.Render(fmt.Sprintf("  ! %s LAST VERIFIED OVER 6 MONTHS AGO",
			countOf(d.OverdueVerify, "ITEM"))) + "\n")
	}
	return b.String()
}

// countOf writes "1 ITEM" and "4 ITEMS" — the machine may be from 1977, but
// it was built by people who cared, and those people pluralised.
func countOf(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %sS", n, noun)
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (m Model) reviewView() string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("  %s pending · %s · %d snoozed · %d ignored\n\n",
		styTitle.Render(fmt.Sprint(m.counts.Pending)),
		model.Bytes(m.counts.PendingBytes), m.counts.Snoozed, m.counts.Ignored))

	if len(m.pending) == 0 {
		b.WriteString(styKeep.Render("  Nothing unreviewed. Every commitment of disk space has been ruled on."))
		return b.String()
	}
	b.WriteString(styHeader.Render(fmt.Sprintf("  %-42s %10s  %s", "FOUND AT", "SIZE", "MEDIUM")))
	b.WriteString("\n")
	for i, pd := range m.pending {
		if i >= m.visibleRows() {
			b.WriteString(styMuted.Render(fmt.Sprintf("  … %d more\n", len(m.pending)-i)))
			break
		}
		line := fmt.Sprintf("  %-42s %10s  %s",
			trunc(pd.Path, 42), model.Bytes(pd.SizeBytes), pd.TargetID)
		b.WriteString(m.rowStyle(i).Render(line))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(styMuted.Render("  Largest first: the question is what is eating the disk and whether you can lose it."))
	return b.String()
}

func (m Model) planView() string {
	var copyable, waiting int
	for _, w := range m.plan.Wants {
		if w.Held {
			continue
		}
		if w.Online {
			copyable++
		} else {
			waiting++
		}
	}
	var b strings.Builder
	if copyable == 0 && waiting == 0 && len(m.plan.Extras) == 0 {
		b.WriteString(styKeep.Render("  Every attached medium already holds what its policy asks for."))
	} else {
		b.WriteString(styHeader.Render(fmt.Sprintf("  %-3s %-16s %-26s %10s  %s", "", "MEDIUM", "ITEM", "SIZE", "WHY")))
		b.WriteString("\n")
		shown := 0
		for i, w := range m.plan.Wants {
			if w.Held {
				continue
			}
			if shown >= m.visibleRows() {
				break
			}
			mark := styMuted.Render("·")
			if w.Online {
				mark = styKeep.Render("→")
			}
			line := fmt.Sprintf("  %-3s %-16s %-26s %10s  %s",
				mark, trunc(w.TargetID, 16), trunc(w.Item, 26), model.Bytes(w.SizeBytes), w.Reason)
			b.WriteString(m.rowStyle(i).Render(line))
			b.WriteString("\n")
			shown++
		}
		for _, e := range m.plan.Extras {
			if !e.WouldRemove {
				continue
			}
			b.WriteString(styAlarm.Render(fmt.Sprintf("  ✗   %-16s %-26s %10s  armed hard mirror deletes this",
				trunc(e.TargetID, 16), trunc(e.Item, 26), model.Bytes(e.SizeBytes))))
			b.WriteString("\n")
		}
	}
	for _, s := range m.plan.Shortfalls {
		b.WriteString(styWait.Render(fmt.Sprintf("  %s %s\n", s.Item, s.Describe())))
		b.WriteString(styMuted.Render(fmt.Sprintf("      %s\n", s.Reason)))
	}
	for _, pr := range m.plan.Problems {
		b.WriteString(styAlarm.Render("  ! " + pr + "\n"))
	}
	b.WriteString("\n")
	b.WriteString(styMuted.Render("  → attached, would copy now   · waiting on a medium that is not here"))
	b.WriteString("\n")
	b.WriteString(styMuted.Render("  Nothing here has happened. Carrying a plan out is a separate step."))
	b.WriteString("\n")
	b.WriteString(styMuted.Render("  Extras here are only those the ledger has recorded. The attach preview looks at the drive itself."))
	return b.String()
}

// ── modals ──────────────────────────────────────────────────────────────────

// previewView answers "if I plug this medium in right now, what changes?" —
// the removal list first, because it is the destructive half and hard mirror
// never asks at use time (TASK-29). Everything after it is reassurance.
func (m Model) previewView() string {
	pv := m.preview
	lines := []string{styTitle.Render("ATTACH PREVIEW — " + pv.TargetID), ""}

	if !pv.Online {
		lines = append(lines,
			styMuted.Render("This medium is in a drawer. Its policy lives in its own marker file,"),
			styMuted.Render("and a drawer cannot be asked — so there is nothing to preview, and"),
			styMuted.Render("nothing to worry about: its items are PRESENT-ELSEWHERE, never missing."),
			"",
			styMuted.Render("esc to go back"),
		)
		return styBox.Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
	}

	if pv.Untouched != "" {
		lines = append(lines, styWait.Render("Nothing would be written or removed: "+pv.Untouched), "")
	}
	if pv.Blind != "" {
		lines = append(lines, styAlarm.Render("CANNOT TELL WHAT IS EXTRA, so nothing would be removed:"),
			styAlarm.Render("  "+pv.Blind), "")
	}
	for _, l := range pv.LeftHere {
		lines = append(lines, styWait.Render("  stays, though not called for: "+l))
	}
	if len(pv.Removals) > 0 {
		lines = append(lines, styAlarm.Render("WOULD REMOVE — armed hard mirror, unattended:"))
		for _, r := range pv.Removals {
			lines = append(lines, styAlarm.Render(fmt.Sprintf("  ✗ %-30s %10s", trunc(r.Item, 30), bytesOf(r.SizeBytes)))+
				styMuted.Render("  "+trunc(r.Why, 30)))
		}
		lines = append(lines, "")
	}
	for _, f := range pv.Flagged {
		lines = append(lines, styWait.Render(fmt.Sprintf("  ~ %-30s %10s", trunc(f.Item, 30), bytesOf(f.SizeBytes)))+
			styMuted.Render("  not called for; policy is not hard, so it stays"))
	}
	if len(pv.Flagged) > 0 {
		lines = append(lines, "")
	}
	if len(pv.CopyOn) > 0 {
		lines = append(lines, styKeep.Render("WOULD COPY ON:"))
		for _, c := range pv.CopyOn {
			lines = append(lines, styKeep.Render(fmt.Sprintf("  → %-30s %10s", trunc(c.Item, 30), bytesOf(c.SizeBytes)))+
				styMuted.Render("  "+trunc(c.Why, 30)))
		}
		lines = append(lines, "")
	}
	if len(pv.Skipped) > 0 {
		lines = append(lines, styWait.Render("COULD NOT BE COPIED:"))
		for _, s := range pv.Skipped {
			lines = append(lines, styWait.Render(fmt.Sprintf("  · %-30s %10s", trunc(s.Item, 30), bytesOf(s.SizeBytes)))+
				styMuted.Render("  "+s.Why))
		}
		lines = append(lines, "")
	}
	if len(pv.Removals) == 0 && len(pv.CopyOn) == 0 && len(pv.Skipped) == 0 && len(pv.Flagged) == 0 && pv.Blind == "" && pv.Untouched == "" {
		lines = append(lines, styKeep.Render("Nothing would change. The medium already holds what its policy asks for."), "")
	}
	if pv.LeftAlone > 0 {
		lines = append(lines, styMuted.Render(fmt.Sprintf("LEFT ALONE: %d item(s), %s — present and matching",
			pv.LeftAlone, bytesOf(pv.LeftAloneBytes))))
	}
	if pv.FreeBefore >= 0 {
		free := fmt.Sprintf("FREE %s → %s", bytesOf(pv.FreeBefore), bytesOf(pv.FreeAfter))
		if pv.ReserveBytes > 0 {
			free += fmt.Sprintf("  (reserve %s honoured)", bytesOf(pv.ReserveBytes))
		}
		lines = append(lines, styMuted.Render(free))
	}
	lines = append(lines, "",
		styMuted.Render("Nothing here has happened. This is a reading, not a step —"),
		styMuted.Render("and nothing about it gates the mirror when it runs for real."),
		"",
		styMuted.Render("esc to go back"))
	return styBox.Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

func (m Model) adoptView() string {
	// Built line by line and joined left. Rendering a multi-line string through
	// one lipgloss style pads it as a block, which right-shifts the short lines
	// — and a right-shifted YAML fragment is one nobody can paste.
	lines := []string{
		styMuted.Render("Paste this into inventory.yaml under `assets:`. code-pantry does not write"),
		styMuted.Render("that file — it is your decision record, and the reasons in it are the most"),
		styMuted.Render("valuable part of it (docs/adr/0003)."),
		"",
	}
	lines = append(lines, strings.Split(strings.TrimRight(m.adopting, "\n"), "\n")...)
	lines = append(lines,
		"",
		styMuted.Render("The recoverability line is the one that matters. Everything else is a guess"),
		styMuted.Render("you can correct; that one is the whole reason the entry exists."),
		"",
		styMuted.Render("esc to go back"),
	)
	return styBox.Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

// inspectView is V on a discovery: everything the ledger knows about it, so
// the verdict can be reached without leaving the loop. Display only — the
// verdicts stay on their own keys.
func (m Model) inspectView() string {
	pd, ok := m.currentPending()
	if !ok {
		return styMuted.Render("  nothing selected")
	}
	row := func(label, value string) string {
		return styMuted.Render(fmt.Sprintf("  %-12s", label)) + styRow.Render(value)
	}
	sha := pd.SHA256
	if sha == "" {
		sha = "not hashed — over the scan limit; verify --deep will read it"
	}
	first := "unknown"
	if !pd.FirstSeen.IsZero() {
		first = pd.FirstSeen.Format("2006-01-02")
	}
	last := "unknown"
	if !pd.LastSeen.IsZero() {
		last = pd.LastSeen.Format("2006-01-02")
	}
	lines := []string{
		styTitle.Render("DISCOVERY — " + pd.Name),
		"",
		row("PATH", pd.Path),
		row("SIZE", bytesOf(pd.SizeBytes)),
		row("SHA256", sha),
		row("MEDIUM", pd.TargetID),
		row("FIRST SEEN", first),
		row("LAST SEEN", last),
		"",
		styMuted.Render("Nothing has been decided about this. The verdicts are the same keys as"),
		styMuted.Render("the list: a adopt (a fragment to paste, never a write) · i ignore, with"),
		styMuted.Render("a reason · z snooze. esc to go back."),
	}
	return styBox.Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

func (m Model) ignoreView() string {
	pd, _ := m.currentPending()
	lines := []string{
		styTitle.Render("Ignore " + pd.Path),
		"",
		styMuted.Render("Why? An ignore with no reason is indistinguishable from an oversight the"),
		styMuted.Render("moment you have forgotten writing it."),
		"",
		"  " + styRow.Render(m.ignoreText) + styKeep.Render("▌"),
		"",
		styMuted.Render("enter to save · esc to cancel"),
	}
	return styBox.Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

// ── helpers ─────────────────────────────────────────────────────────────────

func (m Model) rowStyle(i int) lipgloss.Style {
	if i == m.cursor[m.view] {
		return styRowOn
	}
	return styRow
}

func (m Model) visibleRows() int {
	n := m.height - 12
	if m.mistakes > 0 {
		n-- // it has a line of its own above the prompt
	}
	if n < 5 {
		return 5
	}
	return n
}

func actionFor(r model.Recoverability) string {
	switch r {
	case model.NotRecoverable:
		return "PROTECT"
	case model.RecoverabilityUnknown:
		return "INVESTIGATE"
	case model.FullyRecoverable:
		return "DISPOSABLE"
	}
	return "KEEP"
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 1 {
		return s[:n]
	}
	return s[:n-1] + "…"
}

// whereOf names an item's copies, keeping the distinction AGENTS.md principle 3
// insists on: an item on an unplugged drive is held, not lost.
func whereOf(r ledger.Row) string {
	if len(r.Copies) == 0 {
		return styMuted.Render("— not held anywhere")
	}
	var online, elsewhere []string
	for _, c := range r.Copies {
		if c.TargetOnline {
			online = append(online, c.TargetID)
		} else {
			elsewhere = append(elsewhere, c.TargetID+" (elsewhere)")
		}
	}
	return strings.Join(append(online, elsewhere...), " · ")
}
