package app

import (
	"os"
	"time"

	"github.com/gostega/code-pantry/internal/model"
)

// SpaceBand is one slice of a medium: how many bytes, over how many items.
type SpaceBand struct {
	Bytes int64
	Items int
}

func (b *SpaceBand) add(size int64) { b.Bytes += size; b.Items++ }

// DeviceSpace is one medium's space, banded the way TASK-28 settled it: solid
// bands for everything the pantry inventories, arithmetic for what it has
// never walked, and a measured figure for free — never a guess.
//
// The banding rule is the pressure-plan rule: what decides whether space is
// reclaimable is recoverability, so that is what the occupied band divides by.
type DeviceSpace struct {
	TargetID string
	Label    string
	Online   bool

	// CapacityBytes and FreeBytes are what statfs said, at Measured. For an
	// offline medium they are the LAST-KNOWN figures with their date — absent
	// is not missing, and a drive in a drawer is not an empty chart. Measured
	// zero means the medium has never been measured at all, and the renderers
	// must say so rather than draw a zero-length disk.
	CapacityBytes int64
	FreeBytes     int64
	Measured      time.Time

	// The occupied bands. Protect cannot be remade; Keep could be, with work;
	// Disposable is the band you spend first. Waiting is everything nobody has
	// ruled on — the headline, per Q7 — and NeverReviewed says how much of it
	// has never even been looked at (the rest is curated with recoverability
	// unset, which is a different job: editing inventory.yaml, not review).
	Protect       SpaceBand
	Keep          SpaceBand
	Disposable    SpaceBand
	Waiting       SpaceBand
	NeverReviewed int

	// Ignored is bytes somebody deliberately ruled out of curation. Usually
	// small; rendered only when it is not zero.
	Ignored SpaceBand

	// OutsideBytes is capacity minus free minus everything above: files on the
	// same filesystem the pantry has never walked and never will. -1 when
	// there is no capacity figure to do the arithmetic with. Never negative
	// otherwise — statfs and the ledger can disagree slightly and a negative
	// slice of a disk is not a thing.
	OutsideBytes int64

	// SoleItems counts items on this medium that exist on NO other medium,
	// and SoleBytes their size. The single highest-value number on the panel:
	// a checksum without a second copy is a bereavement notice.
	SoleItems int
	SoleBytes int64

	// NeverVerified counts copies here that `verify` has never checked, and
	// OverdueVerify those it last checked over six months ago. Both are
	// shown, separately: a checksum with no date beside it is not evidence,
	// but "not verified in over 6 months" said of a pantry made this morning
	// is untrue, and a status line that is untrue trains people to ignore it.
	NeverVerified int
	OverdueVerify int
}

// Accounted is every byte the pantry can name on this medium.
func (d DeviceSpace) Accounted() int64 {
	return d.Protect.Bytes + d.Keep.Bytes + d.Disposable.Bytes +
		d.Waiting.Bytes + d.Ignored.Bytes
}

// verifyOverdue is how stale a verification may be before it stops counting
// as evidence. Six months is the practice interval for spinning disk.
const verifyOverdue = 183 * 24 * time.Hour

// Spaces measures every medium the pantry knows about.
//
// An ONLINE medium is measured with statfs, and the figures are written to the
// ledger as last-known. An OFFLINE medium answers with the figures recorded
// the last time it was here, carrying their date — principle 3: an unreachable
// target never reads as empty, and never triggers anything.
func (p *Pantry) Spaces() ([]DeviceSpace, error) {
	views, err := p.Targets()
	if err != nil {
		return nil, err
	}
	rows, _, err := p.Rows()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()

	out := make([]DeviceSpace, 0, len(views))
	for _, v := range views {
		d := DeviceSpace{TargetID: v.ID, Label: v.Label, Online: v.Online,
			CapacityBytes: v.CapacityBytes, FreeBytes: v.FreeBytes, Measured: v.SpaceSeen}

		if v.Online {
			root := v.Root
			if v.Marker != nil && v.Marker.Root != "" {
				root = v.Marker.Root
			}
			if v.ID == p.LocalTargetID {
				root = p.localSpaceRoot()
			}
			if cap, free, err := fsSpace(root); err == nil && cap > 0 {
				d.CapacityBytes, d.FreeBytes, d.Measured = cap, free, now
				if err := p.Store.RecordTargetSpace(v.ID, cap, free); err != nil {
					return nil, err
				}
			}
			// A statfs failure is logged by silence here rather than failing
			// the run — principle 7 — and the last-known figures stand.
		}

		for _, r := range rows {
			for _, c := range r.Copies {
				if c.TargetID != v.ID {
					continue
				}
				switch {
				case r.Classification == model.Unreviewed:
					d.Waiting.add(c.SizeBytes)
					d.NeverReviewed++
				case r.Classification == model.Ignored:
					d.Ignored.add(c.SizeBytes)
				case r.Recoverability == model.RecoverabilityUnknown:
					d.Waiting.add(c.SizeBytes)
				case r.Recoverability == model.NotRecoverable:
					d.Protect.add(c.SizeBytes)
				case r.Recoverability == model.FullyRecoverable:
					d.Disposable.add(c.SizeBytes)
				default:
					d.Keep.add(c.SizeBytes)
				}
				if len(r.Copies) == 1 {
					d.SoleItems++
					d.SoleBytes += c.SizeBytes
				}
				switch {
				case c.VerifiedAt.IsZero():
					d.NeverVerified++
				case now.Sub(c.VerifiedAt) > verifyOverdue:
					d.OverdueVerify++
				}
			}
		}

		d.OutsideBytes = -1
		if d.CapacityBytes > 0 {
			if outside := d.CapacityBytes - d.FreeBytes - d.Accounted(); outside > 0 {
				d.OutsideBytes = outside
			} else {
				d.OutsideBytes = 0
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// localSpaceRoot is a path on the pantry's own filesystem to measure. Any of
// the roots will do; the first that exists is the answer.
func (p *Pantry) localSpaceRoot() string {
	for _, r := range []string{p.Roots.Manifests, p.Roots.Assets, p.Roots.CriticalAssets, p.Roots.Source} {
		if r == "" {
			continue
		}
		if _, err := os.Stat(r); err == nil {
			return r
		}
	}
	return p.Roots.Manifests
}
