package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	gitdriver "github.com/gostega/code-pantry/internal/drivers/git"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/target"
)

// This file is the one place in the program that removes data (AGENTS.md
// principle 4). It runs only against a medium whose own marker arms it, and it
// asks nothing: the question was answered when the medium was armed (ADR-0008).
//
// It works out what STAYS, and everything else on the medium is extra. That way
// round, a file nobody has ever recorded is seen like any other. Whenever it
// cannot tell what stays, it removes nothing at all from that medium.

// keep is what a medium is meant to hold, as a tree of names.
type keep struct {
	// all means everything from here down stays and is not looked at.
	all bool
	sub map[string]*keep // nil for a file
}

func (k *keep) at(rel string) *keep {
	for _, name := range strings.Split(path.Clean(filepath.ToSlash(rel)), "/") {
		if k.sub == nil {
			k.sub = map[string]*keep{}
		}
		if k.sub[name] == nil {
			k.sub[name] = &keep{}
		}
		k = k.sub[name]
	}
	return k
}

// systemDirs are made by operating systems on any drive they mount, and made
// again as soon as they are gone. They are not the pantry's business.
var systemDirs = []string{
	"lost+found", "System Volume Information", "$RECYCLE.BIN",
	".Trashes", ".Spotlight-V100", ".fseventsd", ".TemporaryItems",
}

// mirrorLook is what looking at one mirror medium found.
type mirrorLook struct {
	Extras []Extra
	// Left is what is not called for and stays anyway, and why.
	Left []string
	// Blind is set when it could not be told what is extra. There are no Extras
	// then, and that must never read as "nothing to remove".
	Blind error
}

// lookAtMirror lists what is on a medium and not called for by it. It changes
// nothing.
//
// settled says whether a wanted item is on the medium as the pantry has it, or
// will be by the time anything is removed. Everything belonging to one that is
// not stays: an old copy, at an old path or half built, may be the best there is.
//
// busy is told what is going on, because a full drive takes a while to look at.
func (p *Pantry) lookAtMirror(ctx context.Context, root *os.Root, m target.Marker, wants []Want, settled func(Want) bool, busy func(PlaceProgress)) mirrorLook {
	doing := func(item, what string) {
		if busy != nil {
			busy(PlaceProgress{TargetID: m.ID, Item: item, Phase: what})
		}
	}
	doing("", "looking for what is extra")
	if err := p.unsafeToMirror(m, wants); err != nil {
		return mirrorLook{Blind: err}
	}
	top := &keep{}
	for _, name := range append([]string{target.MarkerName}, append(reservedDirs, systemDirs...)...) {
		top.at(name).all = true
	}
	if b, err := root.ReadFile(SignpostName); err == nil && string(b) == Signpost {
		top.at(SignpostName).all = true // ours, and not somebody's own
	}
	recorded, err := p.Store.PresenceOn(m.ID)
	if err != nil {
		return mirrorLook{Blind: err}
	}
	recordedAt := map[string]string{} // cid -> path on the medium
	for _, r := range recorded {
		recordedAt[r.CID] = r.Path
	}
	stay := func(rel string) {
		if filepath.IsLocal(rel) {
			top.at(rel).all = true
			top.at(rel + staging).all = true
		}
	}
	// An item the ledger has never heard of is not in the plan either, and must
	// not look unwanted for that.
	for _, it := range p.Inventory.Items() {
		if _, ok := p.Store.FindByName(it.Name); !ok {
			stay(it.RelPath())
		}
	}

	type inside struct {
		w   Want
		it  shelfItem
		src string
		rec ledger.Presence
	}
	items := map[string]inside{} // path on the medium -> the item there
	for _, w := range wants {
		if !filepath.IsLocal(w.RelPath) {
			continue
		}
		src, rec, ok := p.shelfCopy(w)
		var it shelfItem
		if ok {
			it, err = readShelf(src, filepath.Base(w.RelPath))
			ok = err == nil && len(it.files) > 0
		}
		if !ok || !settled(w) {
			stay(w.RelPath)
			if at := recordedAt[w.CID]; at != "" {
				stay(at)
			}
			continue
		}
		rel := path.Clean(filepath.ToSlash(w.RelPath))
		node := top.at(rel)
		if it.single {
			continue
		}
		node.sub = map[string]*keep{}
		for _, d := range it.dirs {
			if n := node.at(d); n.sub == nil {
				n.sub = map[string]*keep{}
			}
		}
		for _, f := range it.files {
			node.at(f.rel)
		}
		for _, s := range it.skipped {
			node.at(s).all = true
		}
		items[rel] = inside{w, it, src, rec}
	}

	l := &looker{root: root, mounts: mountsUnder(m.Root), named: map[string]ledger.Presence{}}
	if fi, err := root.Stat("."); err == nil {
		l.dev = deviceOf(fi)
	}
	for _, r := range recorded {
		l.named[path.Clean(filepath.ToSlash(r.Path))] = r
	}
	l.walk(ctx, ".", top)
	if l.blind != nil {
		return mirrorLook{Blind: l.blind}
	}

	// A leftover inside a wanted item is an old version, unless it is the pantry
	// that has lost a file. Then it is the good copy, and stays.
	out := mirrorLook{Left: l.left}
	sound := map[string]error{}
	for _, e := range l.extras {
		for rel, in := range items {
			if !strings.HasPrefix(e.RelPath, rel+"/") {
				continue
			}
			e.CID, e.Item, e.Inside = in.w.CID, in.w.Item, rel
			if _, asked := sound[rel]; !asked && m.Armed() {
				doing(in.w.Item, "checking the pantry's copy")
				if sound[rel] = p.shelfSound(ctx, in.it, in.src, in.rec); sound[rel] != nil {
					out.Left = append(out.Left, fmt.Sprintf("%s: files the pantry no longer has are kept, because %v", in.w.Item, sound[rel]))
				}
			}
			if sound[rel] != nil {
				e.RelPath = ""
			}
			break
		}
		if e.RelPath == "" {
			continue
		}
		e.TargetID, e.WouldRemove = m.ID, m.Armed()
		out.Extras = append(out.Extras, e)
	}
	if ctx.Err() != nil {
		return mirrorLook{Blind: ctx.Err()}
	}
	p.nameExtras(out.Extras, m.ID, wants)
	sort.Slice(out.Extras, func(i, j int) bool { return out.Extras[i].RelPath < out.Extras[j].RelPath })
	return out
}

// nameExtras gives extras the name the ledger has for them, and says which are
// the last copy it knows of.
func (p *Pantry) nameExtras(extras []Extra, targetID string, wants []Want) {
	rows, err := p.Store.Rows()
	if err != nil {
		return // names are decoration
	}
	byCID := map[string]ledger.Row{}
	for _, r := range rows {
		byCID[r.CID] = r
	}
	wanted := map[string]bool{}
	for _, w := range wants {
		wanted[w.CID] = true // an old path of something that is staying
	}
	for i := range extras {
		e := &extras[i]
		r, known := byCID[e.CID]
		if e.Item == "" {
			e.Item = r.Name
		}
		if e.Item == "" {
			e.Item = path.Base(e.RelPath)
		}
		e.OnlyCopy = known && !wanted[e.CID] && len(r.Copies) == 1 && r.Copies[0].TargetID == targetID
	}
}

// unsafeToMirror says why nothing may be removed from a medium at all.
func (p *Pantry) unsafeToMirror(m target.Marker, wants []Want) error {
	if len(wants) == 0 {
		// A rule with a typing mistake in it, or an inventory that was not
		// found, reads exactly like "this drive should be empty".
		return errors.New("its policy calls for nothing in this inventory, so removing the rest would empty it")
	}
	// A misspelt value can take an item out of a drive's rule. It would then look
	// like something the drive is not meant to have, and its copy be removed.
	for _, m := range p.Inventory.Mistakes() {
		if m.Unsettles {
			return fmt.Errorf("the inventory has a mistake in it (%s), so what belongs on it is not certain", m.Short())
		}
	}
	inside := map[string]string{
		p.Settings.Base: "the pantry itself", p.ConfigPath: "the settings file", p.InventoryPath: "the inventory",
		p.Roots.Source: "part of the pantry", p.Roots.Assets: "part of the pantry", p.Roots.CriticalAssets: "part of the pantry",
	}
	if home, err := os.UserHomeDir(); err == nil {
		inside[home] = "your home folder"
	}
	if exe, err := os.Executable(); err == nil {
		inside[exe] = "this program"
	}
	root, err := filepath.EvalSymlinks(m.Root)
	if err != nil {
		return err
	}
	if root, err = filepath.Abs(root); err != nil {
		return err
	}
	for at, what := range inside {
		if at == "" {
			continue
		}
		if real, err := filepath.EvalSymlinks(at); err == nil {
			at = real
		}
		if at, err = filepath.Abs(at); err != nil {
			return err
		}
		if at == root || root == string(filepath.Separator) || hasPrefixDir(at, root) {
			return fmt.Errorf("%s is inside it", what)
		}
	}
	return nil
}

// shelfSound says whether the pantry's copy of an item can be trusted to define
// what the item is.
func (p *Pantry) shelfSound(ctx context.Context, it shelfItem, src string, rec ledger.Presence) error {
	if it.git {
		if err := gitdriver.Check(ctx, src); err != nil {
			return fmt.Errorf("the pantry's mirror does not check out: %w", err)
		}
		return nil
	}
	if rec.SHA256 == "" {
		if rec.SizeBytes == it.size {
			return nil
		}
		return errors.New("the pantry's copy has changed since the last scan and has no checksum to judge it by")
	}
	c := &copier{tick: func(string, int64) {}}
	sums := map[string]string{}
	for _, f := range it.files {
		sum, err := c.hashShelf(ctx, f)
		if err != nil {
			return err
		}
		sums[f.rel] = sum
	}
	return checkShelf(it, sums, rec)
}

// looker walks a medium beside a keep tree.
type looker struct {
	root   *os.Root
	dev    uint64
	mounts map[string]bool // paths other filesystems are mounted at
	named  map[string]ledger.Presence
	extras []Extra
	left   []string
	blind  error
}

func (l *looker) cannotTell(format string, args ...any) {
	if l.blind == nil {
		l.blind = fmt.Errorf(format, args...)
	}
}

func (l *looker) walk(ctx context.Context, dir string, want *keep) {
	if l.blind != nil || ctx.Err() != nil {
		return
	}
	names, err := listDir(l.root, dir)
	if err != nil {
		l.cannotTell("%s cannot be listed: %v", dir, err)
		return
	}
	stays := map[string]*keep{}
	there := map[string]bool{}
	for _, n := range names {
		there[n] = true
		if k := want.sub[n]; k != nil {
			stays[n] = k
		}
	}
	for name, k := range want.sub {
		if there[name] {
			continue
		}
		// FAT ignores case and drops a trailing dot, and a Mac writes é as two
		// characters. The file is there under another spelling, and taking that
		// for an extra would remove what was copied a moment ago.
		fi, err := l.root.Lstat(path.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) || isBadName(err) {
			continue
		}
		found := false
		if err == nil {
			for _, n := range names {
				if other, err := l.root.Lstat(path.Join(dir, n)); err == nil && os.SameFile(fi, other) {
					stays[n], found = k, true
				}
			}
		}
		if !found {
			l.cannotTell("%s is there, and the drive lists it under a name that cannot be matched to it", path.Join(dir, name))
			return
		}
	}

	for _, n := range names {
		at := path.Join(dir, n)
		fi, err := l.root.Lstat(at)
		if err != nil {
			l.cannotTell("%s cannot be looked at: %v", at, err)
			return
		}
		k := stays[n]
		switch {
		case k == nil:
			l.extra(ctx, at, fi)
		case fi.Mode()&fs.ModeSymlink != 0:
			// What it points at may be elsewhere on the drive, looking unwanted.
			l.cannotTell("%s is a link, so what it needs cannot be told from what is extra", at)
			return
		case k.all:
		case k.sub != nil && !fi.IsDir():
			l.extra(ctx, at, fi) // a file where a folder belongs
		case k.sub != nil && !l.elsewhere(at, fi):
			l.walk(ctx, at, k)
		}
	}
}

// extra records one thing that is not called for, with everything in it.
func (l *looker) extra(ctx context.Context, at string, fi fs.FileInfo) {
	e := Extra{RelPath: at}
	if why := l.measure(ctx, at, fi, &e); why != "" {
		l.left = append(l.left, fmt.Sprintf("%s: %s", at, why))
		return
	}
	if r, ok := l.named[at]; ok {
		e.CID = r.CID
	}
	l.extras = append(l.extras, e)
}

// measure adds up what is at a path, or says why it has to stay.
func (l *looker) measure(ctx context.Context, at string, fi fs.FileInfo, e *Extra) string {
	if ctx.Err() != nil {
		return "stopped"
	}
	if !fi.IsDir() {
		e.Files++
		e.SizeBytes += fi.Size()
		return ""
	}
	if l.elsewhere(at, fi) {
		return "another disk is mounted in it"
	}
	names, err := listDir(l.root, at)
	if err != nil {
		return "it cannot be listed: " + err.Error()
	}
	for _, n := range names {
		if n == target.MarkerName {
			return "it is a pantry medium of its own"
		}
		sub, err := l.root.Lstat(path.Join(at, n))
		if err != nil {
			return "it cannot be looked at: " + err.Error()
		}
		if why := l.measure(ctx, path.Join(at, n), sub, e); why != "" {
			return why
		}
	}
	return ""
}

func (l *looker) elsewhere(at string, fi fs.FileInfo) bool {
	return l.mounts[at] || deviceOf(fi) != l.dev
}

func listDir(root *os.Root, dir string) ([]string, error) {
	f, err := root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

// prune removes from an armed medium what it is not meant to hold, and reports
// how much it removed.
func (p *Pantry) prune(ctx context.Context, root *os.Root, m target.Marker, wants []Want, opts PlaceOptions, rep *PlaceReport) int {
	look := p.lookAtMirror(ctx, root, m, wants, rep.settled, opts.Progress)
	if ctx.Err() != nil {
		return 0
	}
	rep.mirrored(m, look)

	removed := 0
	changed := map[string]bool{}
	for _, e := range look.Extras {
		if ctx.Err() != nil {
			break
		}
		// Asked before every single one. The drive may have been swapped or
		// disarmed since the last.
		now, err := target.Require(m.Root)
		if err != nil || now.CID != m.CID || !now.Armed() {
			rep.Untouched = append(rep.Untouched, MediumNote{TargetID: m.ID, Root: m.Root, Err: true,
				Why: "it went away, or is no longer armed, part way through removing what is extra. The rest was left"})
			break
		}
		start := time.Now()
		if opts.Progress != nil {
			opts.Progress(PlaceProgress{TargetID: m.ID, Item: e.RelPath, Phase: "removing"})
		}
		r := PlaceResult{TargetID: m.ID, Item: e.Item, Path: e.RelPath, Inside: e.Inside, Action: "removed", Bytes: e.SizeBytes}
		if err := removeTree(ctx, root, e.RelPath); err != nil {
			if ctx.Err() != nil {
				break
			}
			r.Action, r.Err = "not-removed", err
		} else {
			removed++
			if e.Inside != "" {
				changed[e.CID] = true
			} else if err := p.forgetUnder(m.ID, e.RelPath); err != nil {
				r.Note = "it is gone, but the ledger could not be updated: " + err.Error() + ". `scan` will record it"
			}
		}
		r.Duration = time.Since(start)
		rep.Results = append(rep.Results, r)
		if opts.Result != nil {
			opts.Result(r)
		}
	}
	// An item that lost its old versions is now what the pantry has. One that was
	// recorded at an old path, and lost that, is where it belongs.
	for _, w := range wants {
		at, known := p.Store.PresenceAt(w.CID, m.ID)
		if changed[w.CID] || (rep.settled(w) && (!known || at.Path != w.RelPath)) {
			if err := p.rerecord(m, w); err != nil {
				rep.Untouched = append(rep.Untouched, MediumNote{TargetID: m.ID, Root: m.Root, Err: true,
					Why: fmt.Sprintf("%s: the ledger could not be updated: %v", w.Item, err)})
			}
		}
	}
	return removed
}

// removeTree removes one thing and everything in it, through the medium's root,
// so that no name and no link can lead it elsewhere. A link is removed and what
// it points at is not.
//
// It looks again at each folder as it comes to it. The list it was called from
// may be minutes old on a slow drive.
func removeTree(ctx context.Context, root *os.Root, at string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if at == "." || !filepath.IsLocal(at) || reserved(at) || at == target.MarkerName {
		return fmt.Errorf("%s is never removed", at)
	}
	fi, err := root.Lstat(at)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return root.Remove(at)
	}
	top, err := root.Stat(".")
	if err != nil {
		return err
	}
	if deviceOf(fi) != deviceOf(top) || mountsUnder(root.Name())[at] {
		return fmt.Errorf("another disk is mounted at %s", at)
	}
	names, err := listDir(root, at)
	if err != nil {
		return err
	}
	for _, n := range names {
		if n == target.MarkerName {
			return fmt.Errorf("%s is a pantry medium of its own", at)
		}
	}
	var first error
	for _, n := range names {
		// One file that will not go is no reason to leave the others.
		if err := removeTree(ctx, root, path.Join(at, n)); err != nil && first == nil {
			first = err
		}
	}
	if first != nil {
		return first
	}
	return root.Remove(at)
}

// forgetUnder clears the ledger's record of what was at or below a path.
func (p *Pantry) forgetUnder(targetID, rel string) error {
	copies, err := p.Store.PresenceOn(targetID)
	if err != nil {
		return err
	}
	for _, c := range copies {
		at := path.Clean(filepath.ToSlash(c.Path))
		if at == rel || strings.HasPrefix(at, rel+"/") {
			if err := p.Store.ForgetPresence(c.CID, targetID); err != nil {
				return err
			}
		}
	}
	return nil
}

// rerecord writes down an item whose leftovers have just been removed. Its files
// are the pantry's, so its checksum is too. Nothing has read them back as a
// whole, so it does not count as verified.
func (p *Pantry) rerecord(m target.Marker, w Want) error {
	shelf, _ := p.Store.PresenceAt(w.CID, p.LocalTargetID)
	size, err := sizeOf(filepath.Join(m.Root, w.RelPath))
	if err != nil {
		return err
	}
	if err := p.Store.ForgetPresence(w.CID, m.ID); err != nil {
		return err
	}
	return p.Store.RecordPresence(ledger.Presence{CID: w.CID, TargetID: m.ID, Path: w.RelPath,
		SizeBytes: size, SHA256: shelf.SHA256, Version: shelf.Version})
}

// isBadName reports an error that means the filesystem could not hold a file of
// that name, so there is none.
func isBadName(err error) bool {
	return errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENAMETOOLONG)
}

// MirrorNote is what there was to say about one mirror medium besides what was
// copied and removed.
type MirrorNote struct {
	TargetID, Root string
	Armed          bool
	// Flagged is extra and stays, because the medium is not armed.
	Flagged []Extra
	// Left stays although it is not called for, and says why.
	Left []string
	// Blind is why it could not be told what is extra. Nothing was removed.
	Blind error
}

func mirrorNote(m target.Marker, look mirrorLook) MirrorNote {
	n := MirrorNote{TargetID: m.ID, Root: m.Root, Armed: m.Armed(), Left: look.Left, Blind: look.Blind}
	if !m.Armed() {
		n.Flagged = look.Extras
	}
	return n
}

// mirrored notes the latest look at a medium, in place of an earlier one.
func (r *PlaceReport) mirrored(m target.Marker, look mirrorLook) {
	for i := range r.Mirrors {
		if r.Mirrors[i].TargetID == m.ID {
			r.Mirrors[i] = mirrorNote(m, look)
			return
		}
	}
	r.Mirrors = append(r.Mirrors, mirrorNote(m, look))
}
