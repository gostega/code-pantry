package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
)

func (m Model) View() string {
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

func (m Model) header() string {
	left := styTitle.Render("code-pantry") + styMuted.Render("  "+m.version)
	right := ""
	if m.sum.TotalItems > 0 {
		right = styMuted.Render(fmt.Sprintf("%d items · %s tracked",
			m.sum.TotalItems, model.Bytes(m.sum.TotalBytes)))
	}
	return left + "   " + right
}

func (m Model) tabs() string {
	var parts []string
	for i, name := range viewNames {
		if i == int(m.view) {
			parts = append(parts, styTabOn.Render(fmt.Sprintf("[%d %s]", i+1, name)))
		} else {
			parts = append(parts, styTabOff.Render(fmt.Sprintf(" %d %s ", i+1, name)))
		}
	}
	return strings.Join(parts, " ")
}

func (m Model) footer() string {
	var lines []string

	switch {
	case m.busy != "":
		// Display, not interaction. Nothing here is waiting for the operator;
		// the work is running on its own goroutine (ADR-0010).
		lines = append(lines, styWait.Render("● "+m.busy+" running…  (it will finish whether you watch or not)"))
	case m.lastErr != nil:
		lines = append(lines, styAlarm.Render("! "+m.lastErr.Error()))
	case m.lastMsg != "":
		lines = append(lines, styKeep.Render("✓ "+m.lastMsg))
	}

	keys := "1-4/tab views · ↑↓ move · s scan · y sync · R replicate · e export · r refresh · q quit"
	if m.view == viewReview && len(m.pending) > 0 {
		keys = "a adopt · i ignore · z snooze 30d · " + keys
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
		return styMuted.Render("  No media configured.\n\n" +
			"  code-pantry target add /media/you/DRIVE\n\n" +
			"  A medium with no marker file is never written to — a drive plugged in\n" +
			"  for some other reason cannot be filled by this tool.")
	}
	var b strings.Builder
	b.WriteString(styHeader.Render(fmt.Sprintf("  %-3s %-18s %-22s %-24s %s", "", "ID", "LABEL", "POLICY", "LAST SEEN")))
	b.WriteString("\n")
	for i, t := range m.targets {
		mark, when := styMuted.Render("·"), "never"
		if !t.LastSeen.IsZero() {
			when = t.LastSeen.Format("2006-01-02")
		}
		if t.Online {
			mark, when = styKeep.Render("●"), "here now"
		}
		policy := t.Policy()
		line := fmt.Sprintf("  %-3s %-18s %-22s %-24s %s",
			mark, trunc(t.ID, 18), trunc(t.Label, 22), policy, when)
		b.WriteString(m.rowStyle(i).Render(line))
		b.WriteString("\n")
		if t.Marker != nil && t.Marker.Armed() {
			b.WriteString(styAlarm.Render("      ARMED — deletes anything policy does not call for, unattended"))
			b.WriteString("\n")
		}
		if t.Err != nil {
			b.WriteString(styAlarm.Render("      ! " + t.Err.Error()))
			b.WriteString("\n")
		}
	}
	b.WriteString("\n")
	b.WriteString(styMuted.Render("  ● attached   · in a drawer — its items are PRESENT-ELSEWHERE, never missing"))
	return b.String()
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
			b.WriteString(styAlarm.Render(fmt.Sprintf("  ✗   %-16s %-26s %10s  armed hard mirror would delete",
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
	return b.String()
}

// ── modals ──────────────────────────────────────────────────────────────────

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
