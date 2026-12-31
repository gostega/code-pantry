// Package render turns the ledger into the three surfaces: terminal, static
// HTML, and (from M4) a served web UI. Three renderers over one ledger, not
// three code paths.
package render

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
)

// Bytes formats a size for a human deciding what to delete. It lives in model
// because the drivers need it too, and internal/drivers must not depend on this
// package — the dependency direction in docs/design.md is one way.
var Bytes = model.Bytes

// action is the one-word verdict shown against an item: what you should do with
// it when space runs short.
func action(r model.Recoverability) string {
	switch r {
	case model.NotRecoverable:
		return "PROTECT"
	case model.RecoverabilityUnknown:
		return "INVESTIGATE"
	case model.FullyRecoverable:
		return "DISPOSABLE"
	default:
		return "KEEP"
	}
}

// Status writes the terminal view.
func Status(w io.Writer, rows []ledger.Row, sum ledger.Summary, drift []model.Drift, generation int) {
	fmt.Fprintf(w, "code-pantry — %d items, %s tracked\n\n", sum.TotalItems, Bytes(sum.TotalBytes))

	// The headline. Q7: this number is more useful than the size of the archive.
	if sum.UnknownRecoverability.Count > 0 {
		fmt.Fprintf(w, "  ❓ %-28s %8s  %3d items   ← decide these before you need to\n",
			"unknown recoverability", Bytes(sum.UnknownRecoverability.Bytes), sum.UnknownRecoverability.Count)
	}
	fmt.Fprintf(w, "  ⛔ %-28s %8s  %3d items\n",
		"protected — cannot be remade", Bytes(sum.Protected.Bytes), sum.Protected.Count)

	// Absent is not missing. An item on an unplugged drive is fine; an item
	// nobody holds is not. Showing them as one number is how the second gets
	// lost among the first.
	nowhereN, nowhereB, elsewhereN, elsewhereB := presenceSplit(rows)
	if elsewhereN > 0 {
		fmt.Fprintf(w, "  📦 %-28s %8s  %3d %-5s ← on media not attached, not missing\n",
			"present elsewhere", Bytes(elsewhereB), elsewhereN, plural(elsewhereN))
	}
	if nowhereN > 0 {
		fmt.Fprintf(w, "  ✗  %-28s %8s  %3d %-5s ← nobody holds these\n",
			"not held anywhere", Bytes(nowhereB), nowhereN, plural(nowhereN))
	}
	fmt.Fprintln(w)

	fmt.Fprintln(w, "  by classification")
	for _, b := range sum.ByClassification {
		fmt.Fprintf(w, "    %-14s %5d items %10s\n", b.Label, b.Count, Bytes(b.Bytes))
	}
	fmt.Fprintln(w)

	fmt.Fprintln(w, "  by recoverability")
	for _, b := range sum.ByRecoverability {
		if b.Count == 0 {
			continue
		}
		fmt.Fprintf(w, "    %-34s %5d items %10s\n", b.Label, b.Count, Bytes(b.Bytes))
	}
	fmt.Fprintln(w)

	if sum.NoCopyAnywhere > 0 {
		fmt.Fprintf(w, "  ⚠ %d item(s) in the inventory have no copy on any medium — wanted, not held.\n\n",
			sum.NoCopyAnywhere)
	}

	// Items, ordered so the things you would lose come first.
	sorted := append([]ledger.Row(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Recoverability.Disposability() != b.Recoverability.Disposability() {
			return a.Recoverability.Disposability() > b.Recoverability.Disposability()
		}
		return a.Size() > b.Size()
	})

	fmt.Fprintf(w, "  %-12s %-28s %10s  %s\n", "ACTION", "ITEM", "SIZE", "WHERE")
	for _, r := range sorted {
		fmt.Fprintf(w, "  %-12s %-28s %10s  %s\n",
			action(r.Recoverability), truncate(r.Name, 28), Bytes(r.Size()), where(r))
	}

	if len(drift) > 0 {
		fmt.Fprintf(w, "\n  %d entries in inventory.yaml use superseded field names.\n", len(drift))
		fmt.Fprintln(w, "  They are read correctly; the file is yours to edit and the tool will not touch it.")
		fmt.Fprintln(w, "  Run `code-pantry drift` to see them.")
	}
	fmt.Fprintf(w, "\n  ledger generation %d\n", generation)
}

// where describes an item's copies, keeping the offline/absent distinction that
// ADR-0004 insists on.
//
// The two states this must never blur: "nobody has this" and "it is on a drive
// in a drawer". The second is not a problem, and a tool that renders it like
// one teaches you to ignore the first.
func where(r ledger.Row) string {
	if len(r.Copies) == 0 {
		return "— not held anywhere"
	}
	var online, offline []string
	for _, c := range r.Copies {
		if c.TargetOnline {
			online = append(online, c.TargetID)
		} else {
			label := c.TargetID + " (elsewhere"
			if !c.LastSeen.IsZero() {
				label += ", seen " + c.LastSeen.Format("2006-01-02")
			}
			offline = append(offline, label+")")
		}
	}
	var parts []string
	if len(online) > 0 {
		parts = append(parts, strings.Join(online, ", "))
	}
	parts = append(parts, offline...)
	return strings.Join(parts, " · ")
}

// presenceSplit counts the two states that must never be blurred into one
// another: held nowhere at all, and held only on media that are not attached.
func presenceSplit(rows []ledger.Row) (nowhereN int, nowhereB int64, elsewhereN int, elsewhereB int64) {
	for _, r := range rows {
		switch {
		case !r.PresentSomewhere():
			nowhereN++
			nowhereB += r.Size()
		case !r.PresentOnline():
			elsewhereN++
			elsewhereB += r.Size()
		}
	}
	return
}

// Drift writes the superseded-vocabulary report.
func Drift(w io.Writer, drift []model.Drift) {
	if len(drift) == 0 {
		fmt.Fprintln(w, "inventory.yaml uses current field names throughout.")
		return
	}
	fmt.Fprintf(w, "%d uses of superseded vocabulary in inventory.yaml.\n\n", len(drift))
	fmt.Fprintln(w, "These are read correctly and translated. Nothing is broken.")
	fmt.Fprintln(w, "code-pantry does not rewrite inventory.yaml — it is your decision record,")
	fmt.Fprintln(w, "and editing it is your call (docs/adr/0003).")
	fmt.Fprintln(w)
	current := ""
	for _, d := range drift {
		if d.Item != current {
			fmt.Fprintf(w, "  %s\n", d.Item)
			current = d.Item
		}
		fmt.Fprintf(w, "    %-16s %-34s → %s\n", d.Field, `"`+d.Old+`"`, d.New)
	}
}

// DiscoveryView is a discovery as this package needs it. Declared here rather
// than importing scan so the dependency direction stays one-way: render depends
// on model and ledger, and nothing depends on render.
type DiscoveryView struct {
	RelPath        string
	SizeBytes      int64
	DetectedKind   model.Kind
	Ignored        bool
	SuggestedClass model.StorageClass
	SuggestedRec   model.Recoverability
}

// Discoveries writes the unreviewed report.
func Discoveries(w io.Writer, ds []DiscoveryView) {
	var unreviewed, ignored int
	var unreviewedBytes int64
	for _, d := range ds {
		if d.Ignored {
			ignored++
			continue
		}
		unreviewed++
		unreviewedBytes += d.SizeBytes
	}
	if unreviewed == 0 {
		fmt.Fprintf(w, "Nothing unreviewed. (%d ignored by rule.)\n", ignored)
		return
	}
	fmt.Fprintf(w, "%d unreviewed item(s), %s — unknown commitments of disk space.\n\n",
		unreviewed, Bytes(unreviewedBytes))
	for _, d := range ds {
		if d.Ignored {
			continue
		}
		fmt.Fprintf(w, "  %-44s %10s  looks like: %s\n", truncate(d.RelPath, 44), Bytes(d.SizeBytes), d.DetectedKind)
		fmt.Fprintf(w, "  %-44s %10s  suggested:  %s / %s\n", "", "", d.SuggestedClass, d.SuggestedRec)
	}
	fmt.Fprintf(w, "\n  These are proposals, not decisions. `code-pantry review` walks them.\n")
	if ignored > 0 {
		fmt.Fprintf(w, "  (%d further item(s) matched an ignore rule and are not listed.)\n", ignored)
	}
}

// MisplacementView is one item whose bytes are not where the inventory now
// places them, adapted for the renderer.
type MisplacementView struct {
	Item, FoundAt, Expected, Matched string
	SizeBytes                        int64
}

// Misplacements reports bytes that did not move when a decision about them did.
//
// It is deliberately loud and deliberately inert. Renaming or reclassifying an
// item is a normal thing to do and costs nothing on disk, but until someone
// moves the files the pantry holds them under a path its own inventory no longer
// names — and the tool will not move them, because principle 4 permits exactly
// one code path to relocate data and this is not it.
func Misplacements(w io.Writer, ms []MisplacementView) {
	if len(ms) == 0 {
		return
	}
	var total int64
	for _, m := range ms {
		total += m.SizeBytes
	}
	fmt.Fprintf(w, "\n  %d item(s) are not where the inventory now places them — %s\n",
		len(ms), Bytes(total))
	fmt.Fprintf(w, "  Nothing was moved. These bytes are held; they are just filed elsewhere.\n\n")
	for _, m := range ms {
		fmt.Fprintf(w, "  %-24s %10s\n", m.Item, Bytes(m.SizeBytes))
		fmt.Fprintf(w, "      on disk at  %s\n", m.FoundAt)
		fmt.Fprintf(w, "      filed under %s\n", m.Expected)
		if m.Matched == "checksum" {
			fmt.Fprintf(w, "      (recognised by checksum, not by the ledger)\n")
		}
	}
	fmt.Fprintf(w, "\n  To adopt the new location, move them yourself:\n")
	for _, m := range ms {
		fmt.Fprintf(w, "    mv %s %s\n", m.FoundAt, m.Expected)
	}
}

// Targets writes the medium list: what the pantry spans, and which of it is
// actually here.
//
// Offline media are listed, prominently, because that is the question this
// table exists to answer — most of the pantry is in a drawer, and "when did I
// last have this drive in my hand" is what you need on the day you are looking
// for something. An offline medium is never an error and never a deficit
// (spec.md §5, absent ≠ missing).
func Targets(w io.Writer, views []TargetRow) {
	if len(views) == 0 {
		fmt.Fprintln(w, "no media are configured yet.")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "  code-pantry target add /media/you/DRIVE     make a medium part of the pantry")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "A medium with no marker file is never written to. That is deliberate:")
		fmt.Fprintln(w, "a drive plugged in for some other reason cannot be filled by this tool.")
		return
	}

	online := 0
	for _, v := range views {
		if v.Online {
			online++
		}
	}
	fmt.Fprintf(w, "code-pantry — %d medium/media, %d online\n\n", len(views), online)
	fmt.Fprintf(w, "  %-3s %-20s %-24s %-28s %s\n", "", "ID", "LABEL", "POLICY", "LAST SEEN")
	for _, v := range views {
		mark := "·"
		when := v.LastSeen
		if v.Online {
			mark = "●"
			when = "here now"
		} else if v.Always {
			mark = "✗"
		}
		fmt.Fprintf(w, "  %-3s %-20s %-24s %-28s %s\n", mark, v.ID, truncate(v.Label, 24), v.Policy, when)
		if v.Root != "" {
			fmt.Fprintf(w, "      %s\n", v.Root)
		}
		if v.Err != "" {
			fmt.Fprintf(w, "      ! %s\n", v.Err)
		}
		if v.Always && v.Online {
			fmt.Fprintln(w, "      always connected")
		} else if v.Always {
			fmt.Fprintln(w, "      NOT CONNECTED, and it should always be")
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  ● online    · not attached — its items are PRESENT-ELSEWHERE, never missing")
}

// TargetRow is one line of the medium list, flattened so that render depends on
// nothing above it.
type TargetRow struct {
	ID       string
	Label    string
	Root     string
	Policy   string
	LastSeen string
	Online   bool
	Err      string
	// Always is a medium that is meant to stay connected.
	Always bool
}

func plural(n int) string {
	if n == 1 {
		return "item"
	}
	return "items"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 1 {
		return s[:n]
	}
	return s[:n-1] + "…"
}

// PlanRow is one line of a placement plan, flattened so render depends on
// nothing above it.
type PlanRow struct {
	Item      string
	TargetID  string
	RelPath   string
	SizeBytes int64
	Reason    string
	Held      bool
	Online    bool
}

// PlanExtra is something on a medium that its policy does not call for.
type PlanExtra struct {
	Item        string
	TargetID    string
	RelPath     string
	SizeBytes   int64
	WouldRemove bool
	Files       int
	OnlyCopy    bool
}

func inIt(files int) string {
	if files < 2 {
		return ""
	}
	return fmt.Sprintf("  (%d files)", files)
}

// PlanShortfall is an item that cannot reach the number of copies it asks for.
type PlanShortfall struct {
	Item       string
	Want, Have int
	// Describe already reads as a sentence — "wants 3 distinct medium_kind,
	// would have 2" — because a bare pair of numbers cannot say which of the
	// two things went wrong: too few media, or too few DIFFERENT media.
	Describe string
	Reason   string
}

// Plan writes what placement would do, and — when this is a dry run — says
// plainly that it did none of it.
//
// The reason column is the point of the whole view. "Why is this 4 GB file
// going on my go-bag drive" is the question a placement plan exists to answer,
// and a plan that cannot answer it is one nobody will trust enough to let run
// unattended.
func Plan(w io.Writer, wants []PlanRow, extras []PlanExtra, short []PlanShortfall, problems, notes []string, dryRun bool) {
	var copyable []PlanRow
	var waiting []PlanRow
	for _, r := range wants {
		switch {
		case r.Held:
			// Already there. Nothing to do, and not worth a line.
		case r.Online:
			copyable = append(copyable, r)
		default:
			waiting = append(waiting, r)
		}
	}

	if len(problems) > 0 {
		fmt.Fprintln(w, "PROBLEMS")
		for _, p := range problems {
			fmt.Fprintln(w, "  !", p)
		}
		fmt.Fprintln(w)
	}

	if len(notes) > 0 {
		fmt.Fprintln(w, "NOTE")
		for _, n := range notes {
			fmt.Fprintln(w, "  ·", n)
		}
		fmt.Fprintln(w)
	}

	switch {
	case len(copyable) == 0 && len(notes) > 0:
		fmt.Fprintln(w, "Nothing to copy under the policies the attached media have now.")
	case len(copyable) == 0:
		fmt.Fprintln(w, "Nothing to copy: every attached medium already holds what its policy asks for.")
	default:
		var total int64
		fmt.Fprintf(w, "WOULD COPY — %d item(s)\n\n", len(copyable))
		for _, r := range copyable {
			total += r.SizeBytes
			fmt.Fprintf(w, "  → %-14s %-28s %9s   %s\n",
				r.TargetID, truncate(r.Item, 28), Bytes(r.SizeBytes), r.Reason)
			fmt.Fprintf(w, "      %s\n", r.RelPath)
		}
		fmt.Fprintf(w, "\n  %s in total. Each path is from the pantry base, and goes at the same\n", Bytes(total))
		fmt.Fprintln(w, "  path from the medium's root.")
	}

	if len(waiting) > 0 {
		fmt.Fprintf(w, "\nWAITING ON A MEDIUM — %d item(s)\n\n", len(waiting))
		fmt.Fprintln(w, "  These belong on media that are not attached. Not a deficit:")
		fmt.Fprintln(w, "  plug the medium in and they become one line of work each.")
		fmt.Fprintln(w)
		for _, r := range waiting {
			fmt.Fprintf(w, "  · %-14s %-28s %9s   %s\n",
				r.TargetID, truncate(r.Item, 28), Bytes(r.SizeBytes), r.Reason)
			fmt.Fprintf(w, "      %s\n", r.RelPath)
		}
	}

	if len(extras) > 0 {
		var removing []PlanExtra
		var flagging []PlanExtra
		for _, e := range extras {
			if e.WouldRemove {
				removing = append(removing, e)
			} else {
				flagging = append(flagging, e)
			}
		}
		if len(removing) > 0 {
			var total int64
			fmt.Fprintf(w, "\nWOULD REMOVE — %d item(s)\n\n", len(removing))
			fmt.Fprintln(w, "  These media are armed as hard mirrors: `place` deletes whatever their policy")
			fmt.Fprintln(w, "  does not call for, and asks nothing. That is what arming them meant. To stop")
			fmt.Fprintln(w, "  it: code-pantry target set <mountpoint> -mirror soft")
			fmt.Fprintln(w)
			for _, e := range removing {
				total += e.SizeBytes
				fmt.Fprintf(w, "  ✗ %-14s %-28s %9s   %s%s\n",
					e.TargetID, truncate(e.Item, 28), Bytes(e.SizeBytes), e.RelPath, inIt(e.Files))
				if e.OnlyCopy {
					fmt.Fprintln(w, "      the only copy the ledger knows of")
				}
			}
			fmt.Fprintf(w, "\n  %s would be deleted\n", Bytes(total))
		}
		if len(flagging) > 0 {
			fmt.Fprintf(w, "\nEXTRAS, FLAGGED ONLY — %d item(s)\n\n", len(flagging))
			for _, e := range flagging {
				fmt.Fprintf(w, "  ? %-14s %-28s %9s   %s%s\n",
					e.TargetID, truncate(e.Item, 28), Bytes(e.SizeBytes), e.RelPath, inIt(e.Files))
			}
		}
	}

	if len(short) > 0 {
		fmt.Fprintf(w, "\nNOT ENOUGH COPIES — %d item(s)\n\n", len(short))
		fmt.Fprintln(w, "  These cannot reach the redundancy they ask for. That is a configuration")
		fmt.Fprintln(w, "  gap, not work to schedule: nothing will fix it by running.")
		fmt.Fprintln(w)
		for _, s := range short {
			fmt.Fprintf(w, "  %-28s %s\n", truncate(s.Item, 28), s.Describe)
			fmt.Fprintf(w, "  %-28s   %s\n", "", s.Reason)
		}
	}

	if dryRun {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Dry run. No medium was changed.")
	}
}

// TargetDeficits writes the per-medium shortfall summary that status carries.
// ONLINE media only: an unattached medium is not a deficit, it is a drawer.
func TargetDeficits(w io.Writer, wants []PlanRow) {
	byTarget := map[string]int{}
	bytesBy := map[string]int64{}
	var order []string
	for _, r := range wants {
		if !r.Online || r.Held {
			continue
		}
		if _, seen := byTarget[r.TargetID]; !seen {
			order = append(order, r.TargetID)
		}
		byTarget[r.TargetID]++
		bytesBy[r.TargetID] += r.SizeBytes
	}
	if len(order) == 0 {
		return
	}
	sort.Strings(order)
	fmt.Fprintln(w, "\n  attached media missing what their policy asks for")
	for _, id := range order {
		fmt.Fprintf(w, "    %-20s %3d %-5s %10s   run `code-pantry place` to see the plan\n",
			id, byTarget[id], plural(byTarget[id]), Bytes(bytesBy[id]))
	}
}
