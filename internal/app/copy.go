package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gostega/code-pantry/internal/digest"
	gitdriver "github.com/gostega/code-pantry/internal/drivers/git"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/target"
)

// The copier puts one item onto one medium.
//
// Three rules shape it, and each is a way a copy can look fine and not be:
//
//   - Every write goes through an os.Root opened on the medium. A symlink on a
//     stick cannot send a write to the system disk, and a drive pulled half way
//     through fails instead of filling the empty mountpoint it leaves behind.
//   - A file is read back FROM THE MEDIUM before it counts. The write call
//     succeeding says the kernel took the bytes, not that the stick kept them.
//   - A new item is built under a .part name and renamed in when it is whole, so
//     an interrupted copy is never mistaken for a held one.
type copier struct {
	// doubt is set for an item verify has found damaged on the medium: size and
	// date say nothing then, so every file is read.
	doubt bool
	root  *os.Root
	// room is how many bytes may still be written, asked for each item because
	// the answer changes with every one. Negative means it cannot be measured.
	room func() int64
	// tick reports bytes of work done: each byte counts once written and once
	// read back. It is called from several goroutines at once.
	tick func(phase string, n int64)
	// begin announces how much work an item turned out to be.
	begin func(total int64)
	// block is the smallest piece of space the medium hands out.
	block int64
}

// spaceFor is how much of the medium files and new folders take up, which is
// more than their sizes: every one of them takes whole blocks.
func (c *copier) spaceFor(files []shelfFile, folders int) int64 {
	block := max(c.block, 1)
	need := int64(folders) * block
	for _, f := range files {
		need += (f.size + block - 1) / block * block
	}
	return need
}

// staging ends the name of everything this puts on a medium before it is whole.
// It says whose it is, because a .part of somebody's own may be there too, and
// clearing up must not take that with it. It still ends in .part, which is what
// scan and verify know to leave out.
const staging = ".code-pantry" + digest.PartialSuffix

// mtimeSlack is how far apart two timestamps may be and still be the same.
// FAT stores even seconds only.
const mtimeSlack = 2 * time.Second

// shelfFile is one file of an item as the pantry holds it.
type shelfFile struct {
	rel  string // slash-separated, relative to the item
	path string
	size int64
	mod  time.Time
	perm fs.FileMode
	// data replaces the file's contents when set: see currentRefs.
	data []byte
}

// shelfItem is everything there is to copy for one item.
type shelfItem struct {
	files []shelfFile
	// dirs are kept as well as files because an empty one can matter: git does
	// not recognise a repository whose refs/ is missing, and in a freshly
	// packed mirror refs/ holds nothing.
	dirs    []string
	single  bool // the item is one file rather than a directory
	git     bool
	size    int64 // as scan measures it, to compare with the ledger
	skipped []string
}

// readShelf lists an item. Anything unreadable fails it: copying the readable
// part of an item and calling it held is how a gap goes unnoticed.
func readShelf(src, name string) (shelfItem, error) {
	var it shelfItem
	fi, err := os.Stat(src)
	if err != nil {
		return it, err
	}
	if !fi.IsDir() {
		it.single, it.size = true, fi.Size()
		it.files = []shelfFile{{rel: name, path: src, size: fi.Size(), mod: fi.ModTime(), perm: fi.Mode().Perm()}}
		return it, nil
	}
	it.git = isBareRepo(src)
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." {
				it.dirs = append(it.dirs, rel)
			}
			return nil
		}
		if digest.IsPartial(p) {
			return nil // a download in flight, never content
		}
		if li, err := d.Info(); err == nil {
			it.size += li.Size()
		}
		// Links are followed, so the copy holds the file itself: FAT and exFAT
		// cannot hold a link, and the ledger's checksum already counts what the
		// link points at.
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			it.skipped = append(it.skipped, rel)
			return nil
		}
		it.files = append(it.files, shelfFile{rel: rel, path: p, size: fi.Size(), mod: fi.ModTime(), perm: fi.Mode().Perm()})
		return nil
	})
	if it.git {
		sort.SliceStable(it.files, func(i, j int) bool { return gitOrder(it.files[i].rel) < gitOrder(it.files[j].rel) })
	}
	return it, err
}

func isBareRepo(dir string) bool {
	for _, m := range []string{"HEAD", "objects"} {
		if _, err := os.Stat(filepath.Join(dir, m)); err != nil {
			return false
		}
	}
	return true
}

// gitOrder puts what refs point at in place before the refs, so a repository
// updated part way still opens: packs, then their indexes, then everything else.
func gitOrder(rel string) int {
	switch {
	case !strings.HasPrefix(rel, "objects/"):
		return 2
	case strings.HasSuffix(rel, ".idx"):
		return 1
	}
	return 0
}

// diff sorts an item's files into those the medium needs and those it cannot
// tell about without reading: same size, different date. Neither list includes
// a file that is plainly already there.
func (c *copier) diff(it shelfItem, src, dir string) (todo, unsure []shelfFile, err error) {
	for _, f := range it.files {
		at := path.Join(dir, f.rel)
		fi, err := c.root.Stat(at)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			todo = append(todo, f)
		case it.git && isRef(f.rel) && (errors.Is(err, syscall.ENOTDIR) || (err == nil && fi.IsDir())):
			todo = append(todo, f) // makeWay deals with what is there
		case errors.Is(err, syscall.ENOTDIR):
			return nil, nil, fmt.Errorf("the medium has a file where %s needs a folder. Move or delete that file, and place again", at)
		case err != nil:
			return nil, nil, err
		case fi.IsDir():
			return nil, nil, fmt.Errorf("the medium has a folder where %s is now a file. Move or delete that folder, and place again", at)
		case !fi.Mode().IsRegular():
			return nil, nil, fmt.Errorf("%s on the medium is not a file", at)
		case fi.Size() != f.size:
			todo = append(todo, f)
		case it.git && !strings.HasPrefix(f.rel, "objects/"):
			// A ref is 41 bytes whatever it points at, so size says nothing.
			// These files are small: compare what they say.
			same, err := c.sameBytes(f.path, at)
			if err != nil {
				return nil, nil, err
			}
			if !same {
				todo = append(todo, f)
			}
		case fi.ModTime().Sub(f.mod).Abs() > mtimeSlack || (c.doubt && !it.git):
			unsure = append(unsure, f)
		}
	}
	if it.git {
		refs, err := c.currentRefs(it, src, dir)
		if err != nil {
			return nil, nil, err
		}
		todo = append(todo, refs...)
	}
	return todo, unsure, nil
}

// currentRefs brings leftover ref files on the medium up to date.
//
// When git packs its refs it deletes refs/heads/main and writes the value into
// packed-refs. The medium still has the old refs/heads/main, a loose ref beats a
// packed one, and so a copy with every new object on it would go on showing the
// old commit, with nothing to say so. Deleting the leftover is not open to us
// (AGENTS.md principle 4), so it is rewritten with the value it should have. A
// ref the pantry no longer has at all is left as it is.
func (c *copier) currentRefs(it shelfItem, src, dir string) ([]shelfFile, error) {
	packed := map[string]string{}
	b, err := os.ReadFile(filepath.Join(src, "packed-refs"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if sum, name, ok := strings.Cut(line, " "); ok && !strings.HasPrefix(line, "#") {
			packed[name] = sum
		}
	}
	loose := map[string]bool{}
	for _, f := range it.files {
		loose[f.rel] = true
	}
	var out []shelfFile
	err = fs.WalkDir(c.root.FS(), path.Join(dir, "refs"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel := strings.TrimPrefix(p, dir+"/")
		if d.IsDir() || loose[rel] || packed[rel] == "" || digest.IsPartial(p) {
			return nil
		}
		want := []byte(packed[rel] + "\n")
		have, err := c.root.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(have, want) {
			out = append(out, shelfFile{rel: rel, data: want, size: int64(len(want)), mod: time.Now(), perm: 0o644})
		}
		return nil
	})
	return out, err
}

func isRef(rel string) bool { return strings.HasPrefix(rel, "refs/") }

// oldRefs is where a mirror on a medium keeps refs that were in the way. git
// takes no notice of it.
const oldRefs = "old-refs"

// makeWay moves refs aside that stop newer ones from being written. A branch foo
// that has become foo/bar leaves a file where a folder has to go, or the other
// way round, and the mirror could never be updated again. They are moved and not
// deleted, because deleting is not open to us here (AGENTS.md principle 4).
//
// back puts them where they were, for a copy that then failed. The mirror was
// whole before it, and should be after. A ref whose place has been taken by a new
// one by then stays aside, and the next run finishes the update.
func (c *copier) makeWay(it shelfItem, todo []shelfFile, dir string) (back func(), err error) {
	type move struct{ from, to string }
	var moves []move
	back = func() {
		for i := len(moves) - 1; i >= 0; i-- {
			c.root.Rename(moves[i].to, moves[i].from)
		}
		c.root.Remove(path.Join(dir, oldRefs)) // refused unless empty
	}
	aside := func(rel string) error {
		if err := c.root.MkdirAll(path.Join(dir, oldRefs), 0o755); err != nil {
			return err
		}
		name := fmt.Sprintf("%s-%d", strings.ReplaceAll(rel, "/", "-"), time.Now().UnixNano())
		m := move{path.Join(dir, rel), path.Join(dir, oldRefs, name)}
		if err := c.root.Rename(m.from, m.to); err != nil {
			return err
		}
		moves = append(moves, m)
		return nil
	}
	for _, f := range todo {
		if !isRef(f.rel) {
			continue
		}
		if fi, err := c.root.Lstat(path.Join(dir, f.rel)); err == nil && fi.IsDir() {
			if err := aside(f.rel); err != nil {
				return back, err
			}
		}
	}
	for _, d := range it.dirs { // parents come first
		if !isRef(d) {
			continue
		}
		if fi, err := c.root.Lstat(path.Join(dir, d)); err == nil && !fi.IsDir() {
			if err := aside(d); err != nil {
				return back, err
			}
		}
	}
	return back, nil
}

// unfinished lists what earlier runs left half written inside an item. None of it
// has ever been a copy of anything, and starting again starts it over.
func (c *copier) unfinished(it shelfItem, dir string) (out []string, size int64, err error) {
	if it.single {
		return nil, 0, nil // its folder is shared with other items
	}
	err = fs.WalkDir(c.root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if p != dir && d.Type().IsRegular() && strings.HasSuffix(p, staging) {
			out = append(out, p)
			if fi, err := d.Info(); err == nil {
				size += fi.Size()
			}
		}
		return nil
	})
	return out, size, err
}

func (c *copier) sameBytes(src, at string) (bool, error) {
	a, err := os.ReadFile(src)
	if err != nil {
		return false, err
	}
	b, err := c.root.ReadFile(at)
	if err != nil {
		return false, err
	}
	return bytes.Equal(a, b), nil
}

// errNoRoom is an item that would not fit. Nothing was written for it.
type errNoRoom struct{ need, room int64 }

func (e errNoRoom) Error() string { return "no room" }

// copied is what placing one item came to.
type copied struct {
	action string // copied | updated | held
	bytes  int64  // written
	sum    string // the item's digest as read from the medium; "" for git
}

// buildDir is where an item's files are put together: in place when the medium
// already has the item, beside it under a .part name when it does not. fresh
// means the second. exists says whether the medium has the item at all.
func (c *copier) buildDir(it shelfItem, dst string) (dir string, fresh, exists bool, err error) {
	if _, err := c.root.Stat(dst); err == nil {
		exists = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", false, false, err
	}
	switch {
	case it.single:
		return path.Dir(dst), false, exists, nil
	case exists:
		return dst, false, true, nil
	}
	dir = dst + staging
	// A link here would have the item built somewhere else on the medium.
	for _, d := range append([]string{"."}, it.dirs...) {
		if fi, err := c.root.Lstat(path.Join(dir, d)); err == nil && !fi.IsDir() {
			return "", false, false, fmt.Errorf("%s on the medium is not a folder", path.Join(dir, d))
		}
	}
	return dir, true, false, nil
}

// missingDirs is the item's folders the medium lacks. No file says they are
// gone when they are empty, and git needs an empty one.
func (c *copier) missingDirs(it shelfItem, dir string) []string {
	var out []string
	for _, d := range it.dirs {
		if _, err := c.root.Stat(path.Join(dir, d)); errors.Is(err, fs.ErrNotExist) {
			out = append(out, d)
		}
	}
	return out
}

// place makes dst on the medium hold the item at src.
func (c *copier) place(ctx context.Context, it shelfItem, src, dst string, recorded ledger.Presence) (copied, error) {
	dst = filepath.ToSlash(dst)
	dir, fresh, exists, err := c.buildDir(it, dst)
	if err != nil {
		return copied{}, err
	}
	was := "copied"
	if exists {
		was = "updated"
	}
	// First, for the room they take.
	parts, _, err := c.unfinished(it, dir)
	if err != nil {
		return copied{}, err
	}
	for _, p := range parts {
		if err := c.root.Remove(p); err != nil {
			return copied{}, err
		}
	}

	todo, unsure, err := c.diff(it, src, dir)
	if err != nil {
		return copied{}, err
	}
	sums := map[string]string{}
	compare := func(files []shelfFile) error {
		for _, f := range files {
			a, err := c.hashShelf(ctx, f)
			if err != nil {
				return err
			}
			b, err := c.hashMedium(ctx, path.Join(dir, f.rel), "comparing")
			if err != nil {
				return err
			}
			if a != b {
				todo = append(todo, f)
				continue
			}
			sums[f.rel] = a
			// The same bytes under another date: a hand copy. Setting the date
			// saves reading it again next time, and failing to costs only that.
			_ = c.root.Chtimes(path.Join(dir, f.rel), f.mod, f.mod)
		}
		return nil
	}
	if err := compare(unsure); err != nil {
		return copied{}, err
	}
	// Once a plain item turns out to be changing, every file is compared by
	// content and not only the doubtful ones. Its checksum is about to be
	// checked and recorded, and a file that had rotted on the medium at the same
	// size and date would otherwise be recorded as correct. The same goes for a
	// half-built item left by an earlier run.
	if fresh || (len(todo) > 0 && !it.git) {
		var rest []shelfFile
		for _, f := range minus(it.files, todo) {
			if sums[f.rel] == "" {
				rest = append(rest, f)
			}
		}
		if err := compare(rest); err != nil {
			return copied{}, err
		}
	}
	if len(todo) == 0 && !fresh {
		missing := c.missingDirs(it, dir)
		for _, d := range missing {
			if err := c.root.MkdirAll(path.Join(dir, d), 0o755); err != nil {
				return copied{}, err
			}
		}
		if len(missing) == 0 || !it.git {
			return copied{action: "held"}, nil
		}
		return copied{action: was}, nil
	}
	if it.git {
		sort.SliceStable(todo, func(i, j int) bool { return gitOrder(todo[i].rel) < gitOrder(todo[j].rel) })
	}

	if err := c.tooBig(todo); err != nil {
		return copied{}, err
	}
	if err := c.sameName(it); err != nil {
		return copied{}, err
	}
	if it.git {
		// A mirror has no recorded checksum to go by, so git is asked. Damage
		// here would otherwise replace the good copy it was made from.
		switch err := gitdriver.Check(ctx, src); {
		case errors.Is(err, gitdriver.ErrNoGit) && fresh:
			// Better an unchecked copy than none, where there is nothing to lose.
		case ctx.Err() != nil:
			return copied{}, ctx.Err()
		case err != nil:
			return copied{}, fmt.Errorf("the pantry's own mirror could not be shown to be sound, so it was not copied, "+
				"and the medium keeps what it has: %w", err)
		}
	}
	var size int64
	for _, f := range todo {
		size += f.size
	}
	need := c.spaceFor(todo, len(c.missingDirs(it, dir)))
	if room := c.room(); room >= 0 && need > room {
		return copied{}, errNoRoom{need, room}
	}
	c.begin(2 * size)
	made := []string{} // folders that were not there before, for unbuild
	landed := false    // set once every new file has its final name
	if it.git && !fresh {
		back, err := c.makeWay(it, todo, dir)
		defer func() {
			if landed {
				return
			}
			for i := len(made) - 1; i >= 0; i-- { // a new folder may be where a ref was
				c.root.Remove(made[i]) // refused unless empty
			}
			back()
		}()
		if err != nil {
			return copied{}, err
		}
	}

	for _, d := range append([]string{"."}, it.dirs...) {
		if _, err := c.root.Lstat(path.Join(dir, d)); errors.Is(err, fs.ErrNotExist) {
			made = append(made, path.Join(dir, d))
		}
		if err := c.root.MkdirAll(path.Join(dir, d), 0o755); err != nil {
			return copied{}, err
		}
	}

	// Into an item already on the medium, nothing is renamed until every new
	// file has landed and been checked, so a failure leaves the old copy as it
	// was. These .part files have never been a copy of anything, and are the
	// only thing this removes.
	var waiting []shelfFile
	if !fresh {
		waiting = append(waiting, todo...)
	}
	defer func() {
		for _, f := range waiting {
			c.root.Remove(path.Join(dir, f.rel) + staging)
		}
	}()
	if err := c.writeAll(ctx, todo, dir, fresh, sums); err != nil {
		return copied{}, err
	}

	if !it.git {
		if err := checkShelf(it, sums, recorded); err != nil {
			if fresh {
				c.unbuild(todo, made, dir)
			}
			return copied{}, err
		}
	}

	out := copied{action: was, bytes: size}
	if fresh {
		if err := c.root.MkdirAll(path.Dir(dst), 0o755); err != nil {
			return copied{}, err
		}
		if err := c.root.Rename(dir, dst); err != nil {
			return copied{}, err
		}
		dir = dst
	} else {
		for len(waiting) > 0 {
			at := path.Join(dir, waiting[0].rel)
			if err := c.root.Rename(at+staging, at); err != nil {
				return copied{}, err
			}
			waiting = waiting[1:]
		}
	}
	landed = true
	c.syncDirs(dst, it)
	if err := syncMedium(c.root); err != nil {
		return copied{}, fmt.Errorf("the medium did not take everything it was given: %w", err)
	}

	if it.single {
		out.sum = sums[it.files[0].rel]
	} else if !it.git {
		if out.sum, err = c.digest(ctx, dst, sums); err != nil {
			return copied{}, err
		}
	}
	return out, nil
}

// Small files are written several at a time. Desktops mount FAT with `flush`,
// which makes the kernel wait a tenth of a second whenever a written file is
// closed: a git mirror of 900 small files took a minute and a half one by one.
// The waits overlap, so sixteen at once take a sixteenth of that. A large file
// spends its time moving bytes, and two at once would only compete.
const (
	smallFile    = 1 << 20
	smallWriters = 16
)

// writeAll writes and checks every file, filling sums. For a new item each one
// is settled under its own name as it is finished, so that an interrupted run
// has something to carry on from.
func (c *copier) writeAll(ctx context.Context, files []shelfFile, dir string, fresh bool, sums map[string]string) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var mu sync.Mutex
	one := func(f shelfFile) {
		if ctx.Err() != nil {
			return
		}
		sum, err := c.write(ctx, f, path.Join(dir, f.rel))
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			sums[f.rel] = sum
			if fresh {
				at := path.Join(dir, f.rel)
				err = c.root.Rename(at+staging, at)
			}
		}
		if err != nil {
			cancel(err) // the first one is the reason; the rest are its echo
		}
	}

	var wg sync.WaitGroup
	small := make(chan shelfFile)
	for range smallWriters {
		wg.Go(func() {
			for f := range small {
				one(f)
			}
		})
	}
	for _, f := range files {
		if f.size <= smallFile {
			small <- f
		}
	}
	close(small)
	wg.Wait()
	for _, f := range files {
		if f.size > smallFile {
			one(f)
		}
	}
	return context.Cause(ctx)
}

// tooBig refuses a file the medium's filesystem cannot hold at any free space.
func (c *copier) tooBig(files []shelfFile) error {
	limit := maxFileSize(c.root.Name())
	for _, f := range files {
		if limit > 0 && f.size > limit {
			return explain(syscall.EFBIG, f.rel)
		}
	}
	return nil
}

func minus(all, some []shelfFile) []shelfFile {
	drop := map[string]bool{}
	for _, f := range some {
		drop[f.rel] = true
	}
	var out []shelfFile
	for _, f := range all {
		if !drop[f.rel] {
			out = append(out, f)
		}
	}
	return out
}

// checkShelf compares what was read off the shelf with what the ledger recorded
// for it, before a copy is put in place. A shelf copy that has rotted must not
// be carried onto the media that exist to survive it.
//
// A new version sitting beside an old one, which no scan has seen yet, is not
// evidence of anything wrong: the recorded files are still there to be found.
func checkShelf(it shelfItem, sums map[string]string, recorded ledger.Presence) error {
	if recorded.SHA256 == "" {
		return nil
	}
	if len(it.skipped) > 0 {
		// The recorded checksum covers the file that cannot be read, so nothing
		// can be said about the ones that can.
		return fmt.Errorf("the pantry's own copy has %s, which cannot be read, so its checksum cannot be checked "+
			"and it was not copied. Mend or remove that file and place again", it.skipped[0])
	}
	named := make([]digest.NamedSum, 0, len(it.files))
	for _, f := range it.files {
		named = append(named, digest.NamedSum{Name: f.rel, SHA256: sums[f.rel], Mod: f.mod})
	}
	if digest.Holds(named, recorded.SHA256) {
		return nil
	}
	return errors.New("the pantry's own copy no longer matches its recorded checksum, so it was not copied. " +
		"If you changed it yourself, `scan -accept` with its name records the change. If you did not, it is damaged, " +
		"and another drive may hold a good copy: `verify -deep` checks every one")
}

// unbuild takes back a new item that turned out not to be fit to keep: the files
// this run wrote, and the folders it made. Anything else was there before it,
// even where it has the same name and contents.
func (c *copier) unbuild(wrote []shelfFile, made []string, dir string) {
	for _, f := range wrote {
		c.root.Remove(path.Join(dir, f.rel))
	}
	for i := len(made) - 1; i >= 0; i-- { // parents come first
		c.root.Remove(made[i]) // refused unless empty
	}
}

// sameName refuses an item two of whose files would be one file on this medium,
// before either is written over the other.
func (c *copier) sameName(it shelfItem) error {
	a, b, clash := foldClash(it.files)
	if clash && c.ignoresCase() {
		return fmt.Errorf("%s and %s are the same name on this medium, which ignores upper and lower case", a, b)
	}
	return nil
}

func foldClash(files []shelfFile) (string, string, bool) {
	seen := map[string]string{}
	for _, f := range files {
		key := strings.ToLower(f.rel)
		if other, ok := seen[key]; ok {
			return other, f.rel, true
		}
		seen[key] = f.rel
	}
	return "", "", false
}

// ignoresCase asks the medium for its own marker by the wrong name. It needs no
// writing, and every medium that is written to has one.
func (c *copier) ignoresCase() bool {
	_, err := c.root.Lstat(strings.ToUpper(target.MarkerName))
	return err == nil
}

// write copies one file to at.part, flushes it, and reads it back from the
// medium. It returns the sha256 both sides agree on.
func (c *copier) write(ctx context.Context, f shelfFile, at string) (string, error) {
	part := at + staging
	want, err := c.stream(ctx, f, part)
	if err == nil {
		var got string
		got, err = c.hashMedium(ctx, part, "checking")
		if err == nil && got != want {
			err = fmt.Errorf("%s read back differently from what was written. The medium may be failing", at)
		}
	}
	if err != nil {
		c.root.Remove(part)
		return "", explain(err, at)
	}
	if err := c.root.Chtimes(part, f.mod, f.mod); err != nil {
		c.root.Remove(part)
		return "", err
	}
	return want, nil
}

func (c *copier) stream(ctx context.Context, f shelfFile, part string) (string, error) {
	var in io.Reader = bytes.NewReader(f.data)
	if f.data == nil {
		file, err := os.Open(f.path)
		if err != nil {
			return "", err
		}
		defer file.Close()
		in = file
	}
	// Writable whatever the original was: git keeps packs read-only, and a
	// read-only file on FAT cannot be replaced later.
	//
	// Always a new file. Opening whatever is at that name would follow a link,
	// and one pointing at the finished file would have it written over before
	// anything was checked.
	if err := c.root.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	out, err := c.root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, f.perm|0o200)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(plain{out}, h), &counted{ctx, in, func(n int64) { c.tick("copying", n) }}, make([]byte, 1<<20))
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != f.size {
		err = fmt.Errorf("%s changed while it was being copied", f.path)
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

// hashMedium reads a file from the medium itself rather than from the copy the
// kernel keeps in memory, which would agree with what was written however badly
// the medium had stored it.
func (c *copier) hashMedium(ctx context.Context, at, phase string) (string, error) {
	f, err := c.root.Open(at)
	if err != nil {
		return "", err
	}
	defer f.Close()
	dropCache(f)
	return digest.Reader(&counted{ctx, f, func(n int64) { c.tick(phase, n) }})
}

func (c *copier) hashShelf(ctx context.Context, f shelfFile) (string, error) {
	file, err := os.Open(f.path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return digest.Reader(&counted{ctx, file, func(int64) {}})
}

// digest is digest.OfDir for an item on the medium, reusing the sums already
// read from it. An older version kept beside the new one is part of the item
// and is counted, exactly as scan and verify count it.
func (c *copier) digest(ctx context.Context, dir string, known map[string]string) (string, error) {
	var sums []digest.NamedSum
	err := fs.WalkDir(c.root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || digest.IsPartial(p) {
			return err
		}
		rel := strings.TrimPrefix(p, dir+"/")
		sum, ok := known[rel]
		if !ok {
			if sum, err = c.hashMedium(ctx, p, "comparing"); err != nil {
				return err
			}
		}
		sums = append(sums, digest.NamedSum{Name: rel, SHA256: sum})
		return nil
	})
	return digest.OfFiles(sums), err
}

// syncDirs flushes the directory entries a rename changed. Some filesystems
// refuse, and the rename has happened either way.
func (c *copier) syncDirs(dst string, it shelfItem) {
	dirs := []string{path.Dir(dst)}
	if !it.single {
		dirs = append(dirs, dst)
		for _, d := range it.dirs {
			dirs = append(dirs, path.Join(dst, d))
		}
	}
	for _, d := range dirs {
		if f, err := c.root.Open(d); err == nil {
			f.Sync()
			f.Close()
		}
	}
}

// explain turns the errors a copy onto removable media actually meets into
// something that says what to do.
func explain(err error, at string) error {
	switch {
	case errors.Is(err, syscall.EFBIG):
		return fmt.Errorf("%s is too big for this medium's filesystem. FAT32 holds no file of 4 GiB or more; exFAT does", at)
	case errors.Is(err, syscall.ENOSPC):
		return fmt.Errorf("the medium filled up while writing %s", at)
	case errors.Is(err, syscall.EINVAL):
		return fmt.Errorf("%s: %w. The medium's filesystem may not allow that name", at, err)
	}
	return err
}

// counted is a reader that can be cancelled and says how far it has got.
type counted struct {
	ctx  context.Context
	r    io.Reader
	tick func(int64)
}

func (c *counted) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(b)
	c.tick(int64(n))
	return n, err
}

// plain hides a file's other methods, so that io.Copy uses the buffer it was
// given and progress arrives in steps rather than all at once.
type plain struct{ io.Writer }
