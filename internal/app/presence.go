package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/gostega/code-pantry/internal/digest"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/target"
)

// SweepResult is what one pass over the attached media learned.
type SweepResult struct {
	// Checked is the media that were actually reachable.
	Checked []string
	// Skipped is the media that were not, with why. Never an error: an
	// unplugged drive is the normal state of most of the pantry.
	Skipped []string
	// Confirmed and Forgotten count presence rows written and removed.
	Confirmed, Forgotten int
	Errors               []error
	// Unseen is attached media that could not be looked at, by id. What the
	// ledger has for them may be out of date.
	Unseen map[string]error
	// Changed is copies whose bytes are no longer the ones recorded.
	Changed []Changed
	// Media is one line per checked medium: how many inventoried items were
	// found on it, and where it looked. A medium with copies in the wrong
	// place must not read the same as a medium that is simply empty.
	Media []MediumSweep
}

// MediumSweep is what one attached medium was found to hold.
type MediumSweep struct {
	ID   string
	Root string
	// Found is how many inventoried items are on it now; Looked is how many
	// paths were checked.
	Found, Looked int
}

// Sweep refreshes presence on every ONLINE target other than the pantry itself.
//
// AGENTS.md principle 3 governs everything here: an offline medium is skipped
// entirely. Not scanned and found empty — SKIPPED. Its recorded presence is
// left exactly as it was, with the date it was last seen, because a drive in a
// drawer still holds what it held. The only thing that clears a copy is looking
// at the medium it is on and not finding it.
func (p *Pantry) Sweep() (SweepResult, error) { return p.sweep("") }

// sweep is Sweep, limited to one medium when only names it.
func (p *Pantry) sweep(only string) (SweepResult, error) {
	var out SweepResult

	views, err := p.Targets()
	if err != nil {
		return out, err
	}
	items := p.Inventory.Items()

	for _, v := range views {
		if only != "" && v.ID != only {
			continue
		}
		if v.ID == p.LocalTargetID {
			// The pantry itself is covered by Scan, which also does discovery.
			continue
		}
		if v.Marker == nil && v.AlwaysConnected {
			continue // not a drive in a drawer: Disconnected reports it
		}
		if v.Marker == nil {
			out.Skipped = append(out.Skipped, fmt.Sprintf("%s (not attached — last seen %s)",
				v.ID, lastSeen(v)))
			continue
		}
		// What an earlier run renamed and could not flush looks finished from
		// here, and might not survive the drive being pulled out. It is not
		// recorded until it would.
		if v.Marker.Writable() {
			if err := flushMedium(v.Marker.Root); err != nil {
				err = fmt.Errorf("%s could not be flushed, so nothing about it was recorded: %w", v.ID, err)
				out.Errors = append(out.Errors, err)
				if out.Unseen == nil {
					out.Unseen = map[string]error{}
				}
				out.Unseen[v.ID] = err
				continue
			}
		}
		got := p.sweepOne(*v.Marker, items)
		out.Media = append(out.Media, MediumSweep{ID: v.ID, Root: v.Marker.Root, Found: got.Confirmed, Looked: looked(p, v.ID, items)})
		out.Checked = append(out.Checked, v.ID)
		out.Confirmed += got.Confirmed
		out.Forgotten += got.Forgotten
		out.Changed = append(out.Changed, got.Changed...)
		out.Errors = append(out.Errors, got.Errors...)
	}
	return out, nil
}

// looked counts the paths sweepOne checks on a medium, for the report. It is
// the same set sweepOne builds: what the ledger records there, plus every
// inventoried item at its shelf path.
func looked(p *Pantry, targetID string, items []model.Item) int {
	seen := map[string]bool{}
	if recorded, err := p.Store.PresenceOn(targetID); err == nil {
		for _, pr := range recorded {
			seen[pr.CID] = true
		}
	}
	for _, it := range items {
		if cid, ok := p.Store.FindByName(it.Name); ok {
			seen[cid] = true
		}
	}
	return len(seen)
}

func lastSeen(v TargetView) string {
	if v.LastSeen.IsZero() {
		return "never"
	}
	return v.LastSeen.Format("2006-01-02")
}

// sweepOne checks one attached medium for the items the ledger believes are on
// it, plus every inventoried item, each at its shelf path (Item.RelPath, the
// path from the pantry base) taken from the medium's ROOT. A copy counts only
// where `place -paths` puts it; one under a subfolder is not found, which is
// why the scan report says where it looked.
//
// It does not walk the medium looking for surprises. Extras on a target are the
// mirror policy's business, not presence's, and a full walk of every attached
// drive on every run is a cost nobody asked for. What this answers is narrower
// and is the question the ledger needs: of the things we think are here, which
// actually are?
func (p *Pantry) sweepOne(medium target.Marker, items []model.Item) (out SweepResult) {
	root, targetID := medium.Root, medium.ID

	// Everything the ledger currently believes is on this medium, so that a
	// copy which has gone is noticed rather than merely not re-confirmed.
	recorded, err := p.Store.PresenceOn(targetID)
	if err != nil {
		out.Errors = append(out.Errors, err)
		return out
	}
	paths := map[string]string{} // cid -> relative path to look at
	for _, pr := range recorded {
		paths[pr.CID] = pr.Path
	}
	sums := map[string]string{}
	sizes := map[string]int64{}
	for _, pr := range recorded {
		sums[pr.CID] = pr.SHA256
		sizes[pr.CID] = pr.SizeBytes
	}
	// Curated items carry a cid minted on load — inventory.yaml holds no cids,
	// because ADR-0003 keeps the tool out of that file. Identity lives in the
	// ledger, so the lookup has to go through it; using the item's own cid here
	// would record presence against an identity nothing else refers to.
	names := map[string]string{}
	for _, it := range items {
		cid, ok := p.Store.FindByName(it.Name)
		if !ok {
			continue
		}
		names[cid] = it.Name
		if _, seen := paths[cid]; !seen {
			paths[cid] = it.RelPath()
		}
	}

	for cid, rel := range paths {
		if rel == "" {
			continue
		}
		// The relative path comes from the ledger, which is ours; the root
		// comes from a mounted medium. Containment is checked anyway, because
		// "ours" is a property of the database file, and the database file
		// lives on a disk somebody else could have handed us.
		full, ok := containedJoin(root, rel)
		if !ok {
			out.Errors = append(out.Errors, fmt.Errorf("refusing to look outside %s for %q", root, rel))
			continue
		}
		size, err := sizeOf(full)
		if err == nil && digest.IsHollow(full) {
			err = fs.ErrNotExist
		}
		switch {
		case err == nil:
			pr := ledger.Presence{
				CID: cid, TargetID: targetID, Path: rel, SizeBytes: size,
			}
			// Re-checksumming every file on every attached drive is not
			// something anyone will wait for. An unchanged size keeps the sum
			// we already have; `verify` is what proves bytes.
			if size == sizes[cid] {
				pr.SHA256 = sums[cid]
			} else if p.Settings.Scan.HashLimitBytes == 0 || size <= p.Settings.Scan.HashLimitBytes {
				if sum, err := checksumOf(full); err == nil {
					pr.SHA256 = sum
				}
			}
			// The same bytes as the pantry's are the same version, however they
			// got here.
			shelf, _ := p.Store.PresenceAt(cid, p.LocalTargetID)
			if pr.SHA256 != "" && pr.SHA256 == shelf.SHA256 {
				pr.Version = shelf.Version
			}
			changed, err := p.observe(names[cid], seen{at: pr, full: full, assumed: size == sizes[cid], git: isBareRepo(full), trusted: shelf.SHA256, expect: shelf.SizeBytes})
			if err != nil {
				out.Errors = append(out.Errors, err)
				continue
			}
			if changed != nil {
				out.Changed = append(out.Changed, *changed)
			}
			out.Confirmed++
		case errors.Is(err, fs.ErrNotExist):
			// The medium is in front of us and the bytes are not on it. This
			// is the one case that clears a copy.
			if _, had := sizes[cid]; had {
				// ...unless it has just been unplugged, and this is the empty
				// folder it was mounted on. Asked again for each one, because it
				// can happen at any point, and once is enough to stop.
				if m, err := target.Read(root); err != nil || m.CID != medium.CID {
					out.Errors = append(out.Errors, fmt.Errorf(
						"%s went away while it was being looked at. What the ledger had for it is kept", targetID))
					return out
				}
				if err := p.Store.ForgetPresence(cid, targetID); err != nil {
					out.Errors = append(out.Errors, err)
					continue
				}
				out.Forgotten++
			}
		default:
			// One failure never fails the run (AGENTS.md principle 7). A
			// permission error on one path is not a reason to declare a whole
			// drive empty, so the copy is left recorded.
			out.Errors = append(out.Errors, err)
		}
	}
	return out
}

// containedJoin joins rel onto root and refuses anything that escapes it.
//
// Nothing read off removable media is ever used to build a path (see
// internal/target), and this is the belt to that pair of braces: even a path
// from our own ledger is checked, because a ledger is a file and files travel.
func containedJoin(root, rel string) (string, bool) {
	if filepath.IsAbs(rel) {
		return "", false
	}
	full := filepath.Join(root, rel)
	cleanRoot := filepath.Clean(root)
	if full != cleanRoot && !hasPrefixDir(full, cleanRoot) {
		return "", false
	}
	return full, true
}

func hasPrefixDir(path, dir string) bool {
	if len(path) <= len(dir) {
		return false
	}
	return path[:len(dir)] == dir && path[len(dir)] == filepath.Separator
}

// sizeOf reports the size of a file, or of a directory tree for a raw item held
// as a directory of files under their upstream names.
func sizeOf(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if !fi.IsDir() {
		return fi.Size(), nil
	}
	var total int64
	err = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // one unreadable entry does not fail the whole item
		}
		if d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

func checksumOf(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		return digest.OfDir(path)
	}
	return digest.File(path)
}

// forgetVanishedLocal clears presence on the PANTRY for curated items whose
// bytes are no longer there.
//
// Scan records what it found; without this, what it stopped finding would
// linger forever, and an item deleted from the shelf would keep reporting as
// held. The pantry is by definition online whenever this runs, which is what
// makes clearing safe here (AC #5) and unsafe anywhere an offline medium could
// be involved.
func (p *Pantry) forgetVanishedLocal(foundCIDs map[string]bool) (int, error) {
	recorded, err := p.Store.PresenceOn(p.LocalTargetID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, pr := range recorded {
		if foundCIDs[pr.CID] {
			continue
		}
		full, ok := containedJoin(p.Settings.Base, pr.Path)
		if !ok {
			continue
		}
		if _, err := os.Stat(full); err == nil && !digest.IsHollow(full) {
			// Still there, just not claimed by this scan — a discovery, or an
			// item whose classification moved. Not our business to forget.
			continue
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			continue // unreadable is not absent
		}
		if err := p.Store.ForgetPresence(pr.CID, p.LocalTargetID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
