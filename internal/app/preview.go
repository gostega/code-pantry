package app

import (
	"github.com/gostega/code-pantry/internal/model"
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
// It is computed FROM Plan() — the same placement resolution sync and mirror
// use — so it cannot drift from what would actually happen. It touches no
// network and it changes nothing: the fit arithmetic against free space is
// presentation over the plan, not a second resolver.
type Preview struct {
	TargetID string
	Online   bool

	// Removals is what an ARMED hard mirror would delete, unattended, on
	// attach. Shown first, always: everything else here is reassurance.
	Removals []PreviewRow
	// Flagged is on the medium and not called for, on a medium that is NOT
	// armed: nothing will touch it, but it is worth knowing about.
	Flagged []PreviewRow

	// CopyOn is what would be written, and Skipped what would not fit against
	// the medium's free space less its reserve.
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

	for _, e := range pl.Extras {
		if e.TargetID != targetID {
			continue
		}
		row := PreviewRow{Item: e.Item, SizeBytes: e.SizeBytes, Why: e.RelPath}
		if e.WouldRemove {
			pv.Removals = append(pv.Removals, row)
		} else {
			pv.Flagged = append(pv.Flagged, row)
		}
	}

	// Fit is judged against measured free space. Removals count as room only
	// under an armed hard mirror, because only there do they actually happen.
	free := int64(-1)
	if cap, f, err := fsSpace(view.Marker.Root); err == nil && cap > 0 {
		free = f
	} else if !view.SpaceSeen.IsZero() {
		free = view.FreeBytes
	}
	room := int64(-1)
	if free >= 0 {
		pv.FreeBefore = free
		room = free - pv.ReserveBytes
		if view.Marker.Armed() {
			for _, r := range pv.Removals {
				room += r.SizeBytes
			}
		}
	}

	for _, w := range pl.Wants {
		if w.TargetID != targetID {
			continue
		}
		if w.Held {
			pv.LeftAlone++
			pv.LeftAloneBytes += w.SizeBytes
			continue
		}
		row := PreviewRow{Item: w.Item, SizeBytes: w.SizeBytes, Why: w.Reason}
		if room >= 0 && w.SizeBytes > room {
			row.Why = "no room: needs " + model.Bytes(w.SizeBytes) + " against " + model.Bytes(room) + " left"
			pv.Skipped = append(pv.Skipped, row)
			continue
		}
		if room >= 0 {
			room -= w.SizeBytes
		}
		pv.CopyOn = append(pv.CopyOn, row)
	}

	if pv.FreeBefore >= 0 {
		pv.FreeAfter = room + pv.ReserveBytes
	}
	return pv, nil
}
