package app

import (
	"context"

	"github.com/gostega/code-pantry/internal/target"
)

// PreviewRow is one item the preview has something to say about.
type PreviewRow struct {
	Item      string
	SizeBytes int64
	Why       string
}

// Preview answers "if I plug this medium in right now, what changes?" for one
// medium, with the destructive half first (TASK-29).
//
// It is Plan and Rehearse, the same as `place -dry-run`, so it cannot drift from
// what would actually happen. It touches no network and it changes nothing.
type Preview struct {
	TargetID string
	Online   bool

	// Removals is what an ARMED hard mirror would delete, unattended, on
	// attach. Shown first, always: everything else here is reassurance.
	Removals []PreviewRow
	// Flagged is on the medium and not called for, on a medium that is NOT
	// armed: nothing will touch it, but it is worth knowing about.
	Flagged []PreviewRow

	// Blind is why it could not be told what is extra on a mirror. Nothing would
	// be removed then, which is not the same as nothing being there to remove.
	Blind string
	// LeftHere stays on a mirror although it is not called for, and why.
	LeftHere []string
	// Untouched is why nothing would be written at all, when nothing would.
	Untouched string

	// CopyOn is what would be written, and Skipped what could not be: it would
	// not fit in the free space less the reserve, or is not there to copy.
	CopyOn  []PreviewRow
	Skipped []PreviewRow

	// LeftAlone counts items already present and matching.
	LeftAlone      int
	LeftAloneBytes int64

	// FreeBefore/FreeAfter are the medium's free bytes, measured, before and
	// after carrying the plan out. -1 when the medium has never been measured.
	FreeBefore   int64
	FreeAfter    int64
	ReserveBytes int64
}

// PreviewAttach computes the preview for one medium.
func (p *Pantry) PreviewAttach(targetID string) (Preview, error) {
	pv := Preview{TargetID: targetID, FreeBefore: -1, FreeAfter: -1}

	views, err := p.Targets()
	if err != nil {
		return pv, err
	}
	var view *TargetView
	for i := range views {
		if views[i].ID == targetID {
			view = &views[i]
		}
	}
	if view == nil || view.Marker == nil {
		// The policy lives on the medium and the medium is not here to be
		// asked. Guessing from memory is exactly what TargetView refuses to
		// do, and the preview holds the same line.
		return pv, nil
	}
	pv.Online = true
	pv.ReserveBytes, _ = target.ParseSize(view.Marker.Reserve)

	pl, err := p.Plan()
	if err != nil {
		return pv, err
	}
	pl = pl.On(targetID)
	re, err := p.Rehearse(context.Background(), pl)
	if err != nil {
		return pv, err
	}
	for _, n := range re.Untouched {
		pv.Untouched = n.Why
	}
	for _, e := range Grouped(re.Remove) {
		pv.Removals = append(pv.Removals, extraRow(e))
	}
	flagged := pl.Extras
	for _, n := range re.Mirrors {
		flagged = n.Flagged
		pv.LeftHere = n.Left
		if n.Blind != nil {
			pv.Blind = n.Blind.Error()
		}
	}
	for _, e := range Grouped(flagged) {
		if !e.WouldRemove {
			pv.Flagged = append(pv.Flagged, extraRow(e))
		}
	}

	cannot := map[string]bool{}
	for _, r := range re.NoRoom {
		cannot[r.Item] = true
		pv.Skipped = append(pv.Skipped, PreviewRow{Item: r.Item, SizeBytes: r.Bytes, Why: r.Note})
	}
	for _, r := range re.Problems {
		cannot[r.Item] = true
		pv.Skipped = append(pv.Skipped, PreviewRow{Item: r.Item, Why: r.Err.Error()})
	}
	for _, w := range re.NotOnShelf {
		cannot[w.Item] = true
		pv.Skipped = append(pv.Skipped, PreviewRow{Item: w.Item, Why: "not in the pantry yet"})
	}
	updating := map[string]bool{}
	for _, w := range re.Updates {
		updating[w.Item] = true
		pv.CopyOn = append(pv.CopyOn, PreviewRow{Item: w.Item, SizeBytes: w.SizeBytes, Why: "differs from the pantry's"})
	}
	for _, w := range inCopyOrder(pl.Wants) {
		switch {
		case pv.Untouched != "" || cannot[w.Item] || updating[w.Item]:
		case w.Held:
			pv.LeftAlone++
			pv.LeftAloneBytes += w.SizeBytes
		default:
			pv.CopyOn = append(pv.CopyOn, PreviewRow{Item: w.Item, SizeBytes: w.SizeBytes, Why: w.Reason})
		}
	}

	if capacity, free, err := fsSpace(view.Marker.Root); err == nil && capacity > 0 {
		pv.FreeBefore = free
	} else if !view.SpaceSeen.IsZero() {
		pv.FreeBefore = view.FreeBytes
	}
	if pv.FreeBefore >= 0 {
		pv.FreeAfter = max(pv.FreeBefore-re.Writes[targetID]+re.Frees[targetID], 0)
	}
	return pv, nil
}

func extraRow(e Extra) PreviewRow {
	return PreviewRow{Item: e.Item, SizeBytes: e.SizeBytes, Why: e.RelPath}
}
