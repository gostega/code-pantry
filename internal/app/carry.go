package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/target"
)

// PlaceOptions says how much of the plan to carry out, and who is watching.
type PlaceOptions struct {
	// TargetID limits the run to one medium. Empty means every attached one.
	TargetID string
	// Progress is called as bytes move. Result is called as each item ends.
	// Both are display: neither can answer back (ADR-0010).
	Progress func(PlaceProgress)
	Result   func(PlaceResult)
}

// PlaceProgress is how far one item has got.
type PlaceProgress struct {
	TargetID, Item string
	// Phase is copying, checking (reading back) or comparing.
	Phase string
	// Done and Total count work rather than size: every byte is written once
	// and read back once. Total is 0 until the amount is known.
	Done, Total int64
}

// PlaceResult is what happened to one item on one medium.
type PlaceResult struct {
	TargetID, Item string
	// Action is copied, updated, held, no-room, not-on-shelf or failed.
	Action   string
	Bytes    int64
	Note     string
	Err      error
	Duration time.Duration
}

// PlaceReport is one run.
type PlaceReport struct {
	Plan    Plan
	Results []PlaceResult
	// Untouched is attached media nothing was written to, and why.
	Untouched []MediumNote
	// Snapshots is the catalogue written to each medium afterwards.
	Snapshots []ReplicaResult
	// Leftovers are unfinished copies nothing will carry on from.
	Leftovers []Leftover
	// Interrupted is set when the run was cancelled part way.
	Interrupted bool
}

// MediumNote is something to say about one medium.
type MediumNote struct {
	TargetID, Root, Why string
	Mode                target.Mode
	Err                 bool
}

// Count returns how many results ended in the given action.
func (r PlaceReport) Count(action string) int {
	n := 0
	for _, x := range r.Results {
		if x.Action == action {
			n++
		}
	}
	return n
}

// PlacePlan is what Place would do, worked out the same way and from the same
// look at the media. It writes nothing to any medium.
func (p *Pantry) PlacePlan(only string) (Plan, error) {
	if only != "" {
		if err := p.knownMedium(only); err != nil {
			return Plan{}, err
		}
	}
	// Look before planning. The ledger may remember a copy that has since been
	// deleted from the drive, or not know about one put there by hand.
	seen, err := p.sweep(only)
	if err != nil {
		return Plan{}, err
	}
	pl, err := p.Plan()
	if err != nil {
		return pl, err
	}
	if only != "" {
		pl = pl.On(only)
	}
	pl.Unseen = seen.Unseen
	return pl, nil
}

func (p *Pantry) knownMedium(id string) error {
	views, err := p.Targets()
	if err != nil {
		return err
	}
	for _, v := range views {
		if v.ID != id {
			continue
		}
		switch {
		case id == p.LocalTargetID:
			return fmt.Errorf("%q is the pantry itself, which is where items are copied from", id)
		case v.Err != nil:
			return v.Err
		case v.Marker == nil:
			return fmt.Errorf("%s is not attached (last seen %s)", id, lastSeen(v))
		}
		return nil
	}
	return fmt.Errorf("no target with id %q — `code-pantry targets` lists them", id)
}

// Place carries the plan out: it copies onto each attached medium what its
// policy calls for and it does not already hold.
//
// It removes nothing, on any medium, whatever its mirror policy. It never asks
// anything either: what a medium takes was decided when it was configured
// (ADR-0008), and reading from stdin here would be a bug.
//
// One failure never fails the run (AGENTS.md principle 7).
func (p *Pantry) Place(ctx context.Context, opts PlaceOptions) (PlaceReport, error) {
	var rep PlaceReport
	pl, err := p.PlacePlan(opts.TargetID)
	if err != nil {
		return rep, err
	}
	rep.Plan = pl

	views, err := p.Targets()
	if err != nil {
		return rep, err
	}
	for _, v := range views {
		if v.ID == p.LocalTargetID || (opts.TargetID != "" && v.ID != opts.TargetID) {
			continue
		}
		if v.Err != nil {
			rep.Untouched = append(rep.Untouched, MediumNote{TargetID: v.ID, Root: v.Root, Why: v.Err.Error(), Err: true})
			continue
		}
		if v.Marker == nil {
			continue
		}
		if note := offLimits(*v.Marker); note != nil {
			rep.Untouched = append(rep.Untouched, *note)
			continue
		}
		if err := pl.Unseen[v.ID]; err != nil {
			rep.Untouched = append(rep.Untouched, MediumNote{TargetID: v.ID, Root: v.Marker.Root, Why: err.Error(), Err: true})
			continue
		}
		var wants []Want
		for _, w := range pl.Wants {
			if w.TargetID == v.ID {
				wants = append(wants, w)
			}
		}
		if note := p.placeOn(ctx, v, inCopyOrder(wants), opts, &rep); note != nil {
			rep.Untouched = append(rep.Untouched, *note)
			continue
		}
		if ctx.Err() == nil && complete(rep.Results, v.ID) {
			if err := p.Store.RecordFilled(v.ID, time.Now()); err != nil {
				return rep, err
			}
		}
		// The catalogue is rewritten even after a cancel: it is small, and a
		// drive about to be pulled should describe what is now on it.
		snaps, err := p.replicate(v.ID)
		if err != nil {
			return rep, err
		}
		rep.Snapshots = append(rep.Snapshots, snaps...)
		if ctx.Err() != nil {
			break
		}
	}
	rep.Interrupted = ctx.Err() != nil
	return rep, nil
}

// offLimits says why place writes nothing to a medium, or nil when it may.
func offLimits(m target.Marker) *MediumNote {
	switch {
	case !m.Writable():
		return &MediumNote{TargetID: m.ID, Root: m.Root, Mode: m.Mode, Why: "its mode is " + string(m.Mode)}
	case m.Role == target.RolePantry:
		return &MediumNote{TargetID: m.ID, Root: m.Root, Err: true,
			Why: "it claims role: pantry, and only one medium may be the pantry (docs/adr/0011)"}
	}
	return nil
}

// openMedium opens a medium to be written to, and reads its marker again through
// what was opened. A drive pulled out since its marker was read leaves an empty
// folder on the system disk that opens perfectly well.
func openMedium(was target.Marker) (*os.Root, target.Marker, error) {
	root, err := os.OpenRoot(was.Root)
	if err != nil {
		return nil, was, err
	}
	m, err := target.RequireIn(root)
	if err == nil && (m.CID != was.CID || m.ID != was.ID) {
		err = fmt.Errorf("%s no longer holds %q as it was a moment ago", was.Root, was.ID)
	}
	if err != nil {
		root.Close()
		return nil, was, err
	}
	return root, m, nil
}

// flushMedium is syncMedium for a medium that has not been opened. It is a
// variable so that a test can have it fail.
var flushMedium = func(at string) error {
	root, err := os.OpenRoot(at)
	if err != nil {
		return err
	}
	defer root.Close()
	return syncMedium(root)
}

// complete reports whether every item wanted on a medium is on it.
func complete(results []PlaceResult, id string) bool {
	for _, r := range results {
		if r.TargetID == id && r.Action != "copied" && r.Action != "updated" && r.Action != "held" {
			return false
		}
	}
	return true
}

// placeOn copies the wanted items onto one medium. It returns a note when the
// medium could not be used, or went away part way.
func (p *Pantry) placeOn(ctx context.Context, v TargetView, wants []Want, opts PlaceOptions, rep *PlaceReport) *MediumNote {
	// The marker is asked again here, right before writing, because that is
	// where the safety property has to hold (AGENTS.md principle 6).
	root, m, err := openMedium(*v.Marker)
	if err != nil {
		return &MediumNote{TargetID: v.ID, Root: v.Marker.Root, Why: err.Error(), Err: true}
	}
	defer root.Close()
	if note := offLimits(m); note != nil {
		return note // changed since the plan was made
	}
	reserve, _ := target.ParseSize(m.Reserve)

	for _, w := range wants {
		if ctx.Err() != nil {
			return nil
		}
		r := p.placeOne(ctx, root, reserve, w, wants, opts.Progress)
		if ctx.Err() != nil && r.Err != nil {
			return nil // stopped, not failed: the next run carries on from here
		}
		rep.Results = append(rep.Results, r)
		if opts.Result != nil {
			opts.Result(r)
		}
		if r.Err != nil {
			// Forty items failing one after another because the drive was pulled
			// out is one event, not forty.
			if now, err := target.Read(m.Root); err != nil || now.CID != m.CID {
				return &MediumNote{TargetID: v.ID, Root: m.Root, Err: true,
					Why: "it went away part way through. What was copied before that is recorded"}
			}
		}
	}
	rep.Leftovers = append(rep.Leftovers, leftovers(root, m.ID, wants)...)
	return nil
}

func (p *Pantry) placeOne(ctx context.Context, root *os.Root, reserve int64, w Want, wants []Want, progress func(PlaceProgress)) (r PlaceResult) {
	start := time.Now()
	r = PlaceResult{TargetID: w.TargetID, Item: w.Item}
	defer func() { r.Duration = time.Since(start) }()
	fail := func(err error) PlaceResult {
		r.Action, r.Err = "failed", err
		return r
	}
	// RelPath is built from the inventory, whose names nobody has checked for
	// "..". os.Root would refuse it too; this says why.
	if !filepath.IsLocal(w.RelPath) || reserved(w.RelPath) {
		return fail(fmt.Errorf("%q is not a path an item can be copied to", w.RelPath))
	}

	src, recorded, ok := p.shelfCopy(w)
	if !ok {
		r.Action = "not-on-shelf"
		return r
	}
	it, err := readShelf(src, filepath.Base(w.RelPath))
	if err != nil {
		return fail(err)
	}
	if len(it.files) == 0 {
		r.Action = "not-on-shelf"
		return r
	}
	for _, s := range it.skipped {
		r.Note = fmt.Sprintf("left out %s, which is not a file or points at nothing", s)
	}

	from, moved := p.movedFrom(root, w, wants)
	if moved {
		if err := p.move(root, from, w); err != nil {
			return fail(fmt.Errorf("moving it from %s: %w", from, err))
		}
		r.Note = "moved from " + from
	} else if from != "" {
		r.Note = "the medium also has it at " + from + ", where it used to belong. Delete that one by hand"
	}

	var mu sync.Mutex // small files are written several at a time
	pr := PlaceProgress{TargetID: w.TargetID, Item: w.Item}
	on, _ := p.Store.PresenceAt(w.CID, w.TargetID)
	c := &copier{
		doubt: on.VerifyResult.Bad(),
		root:  root,
		block: fsBlock(root.Name()),
		room: func() int64 {
			capacity, free, err := fsSpace(root.Name())
			if err != nil || capacity == 0 {
				return -1
			}
			return max(free-reserve, 0)
		},
		begin: func(total int64) { pr.Done, pr.Total = 0, total },
		tick: func(phase string, n int64) {
			mu.Lock()
			defer mu.Unlock()
			pr.Phase = phase
			if phase != "comparing" {
				pr.Done += n
			}
			if progress != nil {
				progress(pr)
			}
		},
	}
	done, err := c.place(ctx, it, src, w.RelPath, recorded)
	var full errNoRoom
	switch {
	case errors.As(err, &full):
		r.Action, r.Bytes = "no-room", full.need
		r.Note = fmt.Sprintf("needs %s, and there is room for %s", model.Bytes(full.need), model.Bytes(full.room))
		if reserve > 0 {
			r.Note += fmt.Sprintf(" with %s kept free", model.Bytes(reserve))
		}
		return r
	case err != nil:
		return fail(err)
	}
	r.Action, r.Bytes = done.action, done.bytes
	switch {
	case done.action != "held":
		err = p.recordPlaced(root.Name(), w, it.git, done.sum)
	case moved:
		r.Action = "updated"
	}
	if err == nil {
		// Either way the medium now holds what the shelf holds.
		err = p.Store.SetVersion(w.CID, w.TargetID, p.shelfVersion(w.CID))
	}
	if err != nil {
		r.Note = "it is on the medium, but the ledger could not be updated: " + err.Error() + ". `scan` will record it"
	}
	return r
}

// movedFrom is where a medium has an item that now belongs somewhere else, after
// its group or class was changed. moved says whether it can simply be moved
// there: copying it again would take twice the room, and leave a copy behind
// that nothing knows about.
func (p *Pantry) movedFrom(root *os.Root, w Want, wants []Want) (from string, moved bool) {
	rec, known := p.Store.PresenceAt(w.CID, w.TargetID)
	from = filepath.ToSlash(rec.Path)
	if !known || from == "" || from == filepath.ToSlash(w.RelPath) || !filepath.IsLocal(from) || reserved(from) {
		return "", false
	}
	if _, err := root.Lstat(from); err != nil {
		return "", false
	}
	for _, o := range wants { // somebody else's place now, or around it
		at := filepath.ToSlash(o.RelPath)
		if o.CID != w.CID && (at == from || hasPrefixDir(at, from) || hasPrefixDir(from, at)) {
			return "", false
		}
	}
	if _, err := root.Lstat(w.RelPath); !errors.Is(err, fs.ErrNotExist) || hasPrefixDir(filepath.ToSlash(w.RelPath), from) {
		return from, false
	}
	return from, true
}

func (p *Pantry) move(root *os.Root, from string, w Want) error {
	if err := root.MkdirAll(filepath.Dir(w.RelPath), 0o755); err != nil {
		return err
	}
	if err := root.Rename(from, w.RelPath); err != nil {
		return err
	}
	rec, _ := p.Store.PresenceAt(w.CID, w.TargetID)
	if err := syncMedium(root); err != nil {
		return err // the next look at the medium finds it, wherever it ended up
	}
	rec.Path = w.RelPath
	return p.Store.RecordPresence(rec)
}

// Leftover is an unfinished copy on a medium that no run will carry on from.
type Leftover struct {
	TargetID string
	Path     string // from the top of the medium
	Bytes    int64
}

// leftovers finds unfinished copies of things the medium is no longer to have.
// They are only named: what they belong to is a guess.
func leftovers(root *os.Root, id string, wants []Want) []Leftover {
	mine := map[string]bool{}
	for _, w := range wants {
		at := filepath.ToSlash(w.RelPath)
		mine[at], mine[at+staging] = true, true
	}
	var out []Leftover
	for _, class := range []model.StorageClass{model.ClassSource, model.ClassAssets, model.ClassCritical} {
		fs.WalkDir(root.FS(), class.Dir(), func(at string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // looking is all this does
			}
			if mine[at] {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(at, staging) {
				return nil
			}
			l := Leftover{TargetID: id, Path: at}
			fs.WalkDir(root.FS(), at, func(_ string, d fs.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() {
					if fi, err := d.Info(); err == nil {
						l.Bytes += fi.Size()
					}
				}
				return nil
			})
			out = append(out, l)
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		})
	}
	return out
}

func (p *Pantry) shelfVersion(cid string) string {
	pr, _ := p.Store.PresenceAt(cid, p.LocalTargetID)
	return pr.Version
}

// recordPlaced writes the new copy into the ledger as it was read from the
// medium.
func (p *Pantry) recordPlaced(root string, w Want, git bool, sum string) error {
	size, err := sizeOf(filepath.Join(root, w.RelPath))
	if err != nil {
		return err
	}
	if git {
		// A mirror's identity is its refs, so it carries no checksum. Recording
		// "no checksum" keeps an earlier one, though, and one from before this
		// update would make verify report damage that is not there.
		if err := p.Store.ForgetPresence(w.CID, w.TargetID); err != nil {
			return err
		}
	}
	if err := p.Store.RecordPresence(ledger.Presence{
		CID: w.CID, TargetID: w.TargetID, Path: w.RelPath, SizeBytes: size, SHA256: sum,
	}); err != nil {
		return err
	}
	if git {
		return nil
	}
	return p.Store.RecordVerification(w.CID, w.TargetID, ledger.VerifyOK, time.Now().UTC())
}

// shelfCopy finds an item's bytes in the pantry: where the ledger last saw them,
// which after a rename is not where the inventory says they belong, or else
// where they belong.
func (p *Pantry) shelfCopy(w Want) (string, ledger.Presence, bool) {
	rec, known := p.Store.PresenceAt(w.CID, p.LocalTargetID)
	if known && rec.Path != "" {
		for _, at := range p.shelfPaths(rec.Path) {
			if _, err := os.Stat(at); err == nil {
				return at, rec, true
			}
		}
	}
	for _, at := range p.shelfPaths(w.RelPath) {
		if _, err := os.Stat(at); err == nil {
			return at, ledger.Presence{}, true
		}
	}
	return "", rec, false
}

// shelfPaths is where a path on the shelf may be: under the pantry base, or
// under a content root that has been moved to another disk.
func (p *Pantry) shelfPaths(rel string) []string {
	var out []string
	if at, ok := containedJoin(p.Settings.Base, rel); ok {
		out = append(out, at)
	}
	for _, class := range []model.StorageClass{model.ClassSource, model.ClassAssets, model.ClassCritical} {
		if rest, ok := strings.CutPrefix(filepath.ToSlash(rel), class.Dir()+"/"); ok {
			if at, ok := containedJoin(p.Roots.For(class), rest); ok {
				out = append(out, at)
			}
		}
	}
	return out
}

// Rehearsal is what a plan alone cannot say about carrying itself out: it takes
// looking at the files on both sides.
type Rehearsal struct {
	// Updates are items already on a medium that differ from the shelf, or
	// whose dates do, which place settles by reading them.
	Updates []Want
	// NoRoom would not fit, given what is copied before them.
	NoRoom []PlaceResult
	// Problems could not be looked at.
	Problems []PlaceResult
	// Untouched is media place would write nothing to, and why.
	Untouched []MediumNote
	// NotOnShelf are wanted and not in the pantry to be copied.
	NotOnShelf []Want
}

// Rehearse looks at the files a plan is about. It writes nothing anywhere.
func (p *Pantry) Rehearse(pl Plan) (Rehearsal, error) {
	var out Rehearsal
	views, err := p.Targets()
	if err != nil {
		return out, err
	}
	for _, v := range views {
		if v.Marker == nil || v.ID == p.LocalTargetID {
			continue
		}
		var wants []Want
		for _, w := range inCopyOrder(pl.Wants) {
			if w.TargetID == v.ID {
				wants = append(wants, w)
			}
		}
		if len(wants) == 0 {
			continue
		}
		if note := offLimits(*v.Marker); note != nil {
			out.Untouched = append(out.Untouched, *note)
			continue
		}
		if err := pl.Unseen[v.ID]; err != nil {
			out.Untouched = append(out.Untouched, MediumNote{TargetID: v.ID, Root: v.Marker.Root, Why: err.Error(), Err: true})
			continue
		}
		root, err := os.OpenRoot(v.Marker.Root)
		if err != nil {
			out.Untouched = append(out.Untouched, MediumNote{TargetID: v.ID, Root: v.Marker.Root, Why: err.Error(), Err: true})
			continue
		}
		c := &copier{root: root, block: fsBlock(v.Marker.Root)}
		room := int64(-1)
		if capacity, free, err := fsSpace(v.Marker.Root); err == nil && capacity > 0 {
			reserve, _ := target.ParseSize(v.Marker.Reserve)
			room = max(free-reserve, 0)
		}
		for _, w := range wants {
			src, _, ok := p.shelfCopy(w)
			var it shelfItem
			if ok {
				it, err = readShelf(src, filepath.Base(w.RelPath))
			}
			if !ok || (err == nil && len(it.files) == 0) {
				if !w.Held {
					out.NotOnShelf = append(out.NotOnShelf, w)
				}
				continue
			}
			var todo, unsure []shelfFile
			var dirs []string
			var dir string
			from, moved := p.movedFrom(root, w, wants)
			at := filepath.ToSlash(w.RelPath)
			if moved {
				at = from
			}
			if err == nil {
				// Where place would build it, so that what an interrupted run
				// has already finished is not counted again.
				dir, _, _, err = c.buildDir(it, at)
			}
			if err == nil {
				// place clears these away before it needs the room.
				var spare int64
				if _, spare, err = c.unfinished(it, dir); room >= 0 {
					room += spare
				}
			}
			if err == nil {
				todo, unsure, err = c.diff(it, src, dir)
			}
			if err == nil {
				err = c.tooBig(todo)
			}
			if err == nil {
				err = c.sameName(it)
			}
			dirs = c.missingDirs(it, dir)
			if err != nil {
				out.Problems = append(out.Problems, PlaceResult{TargetID: v.ID, Item: w.Item, Action: "failed", Err: err})
				continue
			}
			var size int64
			for _, f := range todo {
				size += f.size
			}
			need := c.spaceFor(todo, len(dirs))
			switch {
			case room >= 0 && need > room:
				out.NoRoom = append(out.NoRoom, PlaceResult{TargetID: v.ID, Item: w.Item, Action: "no-room", Bytes: need,
					Note: fmt.Sprintf("needs %s, and there would be room for %s", model.Bytes(need), model.Bytes(room))})
				continue
			case w.Held && (moved || len(todo)+len(unsure) > 0 || (it.git && len(dirs) > 0)):
				w.SizeBytes = size
				out.Updates = append(out.Updates, w)
			}
			if room >= 0 {
				room -= need
			}
		}
		root.Close()
	}
	return out, nil
}
