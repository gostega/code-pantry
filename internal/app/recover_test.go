package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gostega/code-pantry/internal/target"
)

// mirrorPantry is a pantry with one git mirror, and git to change it with.
type mirrorPantry struct {
	*Pantry
	t               *testing.T
	work, shelf, on string // upstream, the pantry's mirror, the stick's
}

func (m mirrorPantry) git(dir string, args ...string) string {
	m.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		m.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (m mirrorPantry) sync() {
	m.t.Helper()
	for _, r := range m.Sync(context.Background(), "").Results {
		if r.Err != nil {
			m.t.Fatal(r.Err)
		}
	}
}

func newMirrorPantry(t *testing.T) mirrorPantry {
	t.Helper()
	base := t.TempDir()
	m := mirrorPantry{t: t, work: t.TempDir(), shelf: filepath.Join(base, "source", "tool.git")}
	m.git(m.work, "init", "-q", "-b", "main")
	write(t, filepath.Join(m.work, "a.txt"), strings.Repeat("some text that packs\n", 200))
	m.git(m.work, "add", "-A")
	m.git(m.work, "commit", "-qm", "one")
	inv := filepath.Join(base, "inv.yaml")
	write(t, inv, "repos:\n  - name: tool\n    kind: source\n    driver: git\n    labels: [src]\n    source:\n      url: "+m.work+"\n")
	p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	m.Pantry = p
	p.Init()
	p.Reconcile()
	m.sync()
	m.on = filepath.Join(addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"src"}}), "source", "tool.git")
	return m
}

// The pantry's mirror rots. The stick has a good one, which may by then be the
// only one there is.
func TestADamagedMirrorDoesNotReplaceAGoodOne(t *testing.T) {
	for what, damage := range map[string]func(m mirrorPantry){
		"a pack cut short": func(m mirrorPantry) {
			packs, _ := filepath.Glob(filepath.Join(m.shelf, "objects", "pack", "*.pack"))
			b := read(m.t, packs[0])
			os.Chmod(packs[0], 0o644)
			write(m.t, packs[0], b[:len(b)-30])
		},
		"bytes changed in a pack": func(m mirrorPantry) {
			packs, _ := filepath.Glob(filepath.Join(m.shelf, "objects", "pack", "*.pack"))
			b := []byte(read(m.t, packs[0]))
			b[len(b)/2] ^= 0xff
			os.Chmod(packs[0], 0o644)
			write(m.t, packs[0], string(b))
			later := time.Now().Add(time.Hour)
			os.Chtimes(packs[0], later, later)
		},
		"HEAD emptied":     func(m mirrorPantry) { write(m.t, filepath.Join(m.shelf, "HEAD"), "") },
		"its refs emptied": func(m mirrorPantry) { write(m.t, filepath.Join(m.shelf, "packed-refs"), "") },
	} {
		t.Run(what, func(t *testing.T) {
			m := newMirrorPantry(t)
			m.git(m.shelf, "repack", "-adq")
			if r := resultFor(t, place(t, m.Pantry), "tool"); r.Action != "copied" {
				t.Fatalf("%+v", r)
			}
			damage(m)
			r := resultFor(t, place(t, m.Pantry), "tool")
			if r.Action != "failed" || !strings.Contains(r.Err.Error(), "pantry's own mirror") {
				t.Errorf("%+v", r)
			}
			m.git(m.on, "fsck", "--full")
			m.git(m.on, "rev-parse", "--verify", "main")
			m.git(t.TempDir(), "clone", "-q", m.on, "c")
		})
	}
}

// With its refs gone altogether, the pantry's mirror still passes fsck, and the
// drive's would be old files inside an item that stays.
func TestAHardMirrorKeepsTheRefsThePantryLost(t *testing.T) {
	m := newMirrorPantry(t)
	place(t, m.Pantry)
	m.git(m.on, "pack-refs", "--all")
	root := filepath.Dir(filepath.Dir(m.on))
	fill, hard := target.FillMirror, target.MirrorHard
	if _, _, err := m.SetTarget(root, TargetChange{Fill: &fill, MirrorPolicy: &hard}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"packed-refs", "refs/heads/main"} {
		os.Remove(filepath.Join(m.shelf, f))
	}
	place(t, m.Pantry)
	m.git(m.on, "rev-parse", "--verify", "main")
}

// A branch foo that became foo/bar, and the other way round.
func TestABranchThatBecameAFolderDoesNotStopAMirror(t *testing.T) {
	m := newMirrorPantry(t)
	m.git(m.work, "branch", "foo")
	m.git(m.work, "branch", "a/b")
	m.sync()
	place(t, m.Pantry)

	m.git(m.work, "branch", "-D", "foo", "a/b")
	m.git(m.work, "branch", "foo/bar")
	m.git(m.work, "branch", "a")
	m.git(m.work, "commit", "-q", "--allow-empty", "-m", "two")
	m.sync()
	if r := resultFor(t, place(t, m.Pantry), "tool"); r.Action != "updated" {
		t.Fatalf("%+v", r)
	}
	for _, ref := range []string{"main", "foo/bar", "a"} {
		if got, want := m.git(m.on, "rev-parse", "refs/heads/"+ref), m.git(m.work, "rev-parse", "refs/heads/"+ref); got != want {
			t.Errorf("%s is at %s, want %s", ref, got, want)
		}
	}
	m.git(m.on, "fsck", "--full")
	if kept, _ := os.ReadDir(filepath.Join(m.on, "old-refs")); len(kept) != 2 {
		t.Errorf("what was in the way should have been moved aside and kept: %v", kept)
	}
	if r := resultFor(t, place(t, m.Pantry), "tool"); r.Action != "held" {
		t.Errorf("and then it is done: %+v", r)
	}
}

func TestWhatAnEarlierRunLeftHalfWritten(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	place(t, p)
	inside := filepath.Join(dir, "critical-assets", "proxmox-iso", "old-1.0.iso.code-pantry.part")
	orphan := filepath.Join(dir, "assets", "crews", "gone.code-pantry.part", "gone.iso")
	write(t, inside, "half")
	write(t, orphan, "half of something else")
	// Somebody's own, by the names a browser would give them.
	own := []string{
		filepath.Join(dir, "critical-assets", "proxmox-iso", "holiday.txt.part"),
		filepath.Join(dir, "assets", "personal.part", "only-copy.txt"),
	}
	for _, f := range own {
		write(t, f, "mine")
	}

	rep := place(t, p)
	if _, err := os.Stat(inside); err == nil {
		t.Error("half a file is still inside an item")
	}
	read(t, orphan)
	for _, f := range own {
		read(t, f)
	}
	if l := rep.Leftovers; len(l) != 1 || l[0].Path != "assets/crews/gone.code-pantry.part" || l[0].Bytes != 22 {
		t.Errorf("%+v", l)
	}
	if rep.Count("held") != 3 {
		t.Errorf("%+v", rep.Results)
	}
}

func TestAnItemThatChangedItsGroupIsMoved(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	place(t, p)
	p.Close()

	inv := filepath.Join(base, "inv.yaml")
	write(t, inv, strings.Replace(read(t, inv), "  - name: cheap-tarball\n", "  - name: cheap-tarball\n    group: crews\n", 1))
	p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.Reconcile()

	pl, err := p.PlacePlan("")
	if err != nil {
		t.Fatal(err)
	}
	if re, err := p.Rehearse(context.Background(), pl); err != nil || len(re.Updates) != 1 || re.Updates[0].SizeBytes != 0 {
		t.Errorf("the dry run should list it, with nothing to write: %+v %v", re.Updates, err)
	}
	r := resultFor(t, place(t, p), "cheap-tarball")
	if r.Action != "updated" || r.Bytes != 0 || !strings.Contains(r.Note, "moved from assets/cheap-tarball") {
		t.Errorf("%+v", r)
	}
	read(t, filepath.Join(dir, "assets", "crews", "cheap-tarball", "blob"))
	if _, err := os.Stat(filepath.Join(dir, "assets", "cheap-tarball")); err == nil {
		t.Error("the first copy is still there, and nothing knows about it")
	}
	cid, _ := p.Store.FindByName("cheap-tarball")
	if rec, _ := p.Store.PresenceAt(cid, "stick"); rec.Path != "assets/crews/cheap-tarball" || rec.SHA256 == "" {
		t.Errorf("%+v", rec)
	}
	if r := resultFor(t, place(t, p), "cheap-tarball"); r.Action != "held" || r.Note != "" {
		t.Errorf("%+v", r)
	}
}

// A drive hands out whole blocks, so small files take far more than their sizes.
func TestRoomIsCountedInBlocks(t *testing.T) {
	c := &copier{block: 128 << 10}
	files := []shelfFile{{size: 2000}, {size: 0}, {size: 128 << 10}, {size: 128<<10 + 1}}
	if got := c.spaceFor(files, 2) / (128 << 10); got != 1+0+1+2+2 {
		t.Errorf("%d blocks", got)
	}
}

func TestAMarkerThatStartsClaimingToBeThePantryStopsTheCopy(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	views, err := p.Targets()
	if err != nil {
		t.Fatal(err)
	}
	pl, err := p.PlacePlan("stick")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := target.Read(dir)
	m.Role = target.RolePantry
	os.Remove(target.MarkerPath(dir))
	if err := target.Write(dir, m); err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.ID != "stick" {
			continue
		}
		var rep PlaceReport
		if note := p.fill(context.Background(), v, pl.Wants, PlaceOptions{}, &rep); note == nil || !note.Err || len(rep.Results) != 0 {
			t.Errorf("%+v %+v", note, rep.Results)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("written to: %v", left)
	}
}

func TestTheCommandToCopyByHandCanBePasted(t *testing.T) {
	p, base := placePantry(t)
	dir := filepath.Join(t.TempDir(), "MY STICK")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AddTarget(dir, AddTargetOptions{ID: "by-hand", Where: everything, Mode: target.ModeReport}); err != nil {
		t.Fatal(err)
	}
	p.Close()
	cmd := exec.Command(buildBinary(t), "-base", base, "-inventory", filepath.Join(base, "inv.yaml"), "place")
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), " '"+dir+"/'\n") {
		t.Errorf("the drive's path should be one word: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "Nothing to copy") {
		t.Errorf("there is something to copy, by hand:\n%s", out)
	}
}

// Refs are moved out of the way before the new ones are written. If that then
// fails, the mirror has to be what it was.
func TestAFailedUpdatePutsRefsBack(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	m := newMirrorPantry(t)
	m.git(m.work, "branch", "foo")
	m.sync()
	place(t, m.Pantry)
	before := m.git(m.on, "show-ref")

	m.git(m.work, "branch", "-D", "foo")
	m.git(m.work, "branch", "foo/bar")
	write(t, filepath.Join(m.work, "b.txt"), "more")
	m.git(m.work, "add", "-A")
	m.git(m.work, "commit", "-qm", "two")
	m.sync()
	objects := filepath.Join(m.on, "objects")
	var shut []string
	filepath.WalkDir(objects, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			shut = append(shut, p)
		}
		return nil
	})
	for _, d := range shut {
		os.Chmod(d, 0o555)
	}
	r := resultFor(t, place(t, m.Pantry), "tool")
	for _, d := range shut {
		os.Chmod(d, 0o755)
	}
	if r.Action != "failed" {
		t.Fatalf("the test needs the copy to fail: %+v", r)
	}
	if after := m.git(m.on, "show-ref"); after != before {
		t.Errorf("the mirror was\n%s\nand is now\n%s", before, after)
	}
	if _, err := os.Stat(filepath.Join(m.on, "old-refs")); err == nil {
		t.Error("an empty old-refs was left")
	}
	if r := resultFor(t, place(t, m.Pantry), "tool"); r.Action != "updated" {
		t.Errorf("and then it can be updated: %+v", r)
	}
}

// The same, when it is the last step that fails: a new file that has been written
// and cannot be given its name.
func TestAFailedRenamePutsRefsBack(t *testing.T) {
	m := newMirrorPantry(t)
	m.git(m.work, "branch", "foo")
	m.sync()
	place(t, m.Pantry)
	before := m.git(m.on, "show-ref")
	m.git(m.work, "branch", "-D", "foo")
	m.git(m.work, "branch", "foo/bar")
	write(t, filepath.Join(m.work, "b.txt"), "more")
	m.git(m.work, "add", "-A")
	m.git(m.work, "commit", "-qm", "two")
	m.sync()

	var blocked string
	rep, err := m.Place(context.Background(), PlaceOptions{Progress: func(PlaceProgress) {
		filepath.WalkDir(filepath.Join(m.on, "objects"), func(p string, d os.DirEntry, err error) error {
			if err == nil && blocked == "" && strings.HasSuffix(p, staging) {
				blocked = strings.TrimSuffix(p, staging)
				os.MkdirAll(filepath.Join(blocked, "in the way"), 0o755)
			}
			return nil
		})
	}})
	if err != nil {
		t.Fatal(err)
	}
	if r := resultFor(t, rep, "tool"); r.Action != "failed" || blocked == "" {
		t.Fatalf("the test needs a rename to fail: %+v, blocked %q", r, blocked)
	}
	os.RemoveAll(blocked)
	if after := m.git(m.on, "show-ref"); after != before {
		t.Errorf("the mirror was\n%s\nand is now\n%s", before, after)
	}
	if r := resultFor(t, place(t, m.Pantry), "tool"); r.Action != "updated" {
		t.Errorf("and then it can be updated: %+v", r)
	}
	m.git(m.on, "fsck", "--full")
}

// A medium that will not flush is not one to believe, or to write to.
func TestAMediumThatCannotBeFlushedIsLeftAlone(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything, Fill: target.FillMirror, MirrorPolicy: target.MirrorHard})
	write(t, filepath.Join(dir, "holiday.txt"), "sun")
	// There by its name, and perhaps only in memory.
	write(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "blob"), read(t, filepath.Join(base, "critical-assets", "proxmox-iso", "blob")))
	real := flushMedium
	flushMedium = func(string) error { return errors.New("input/output error") }
	defer func() { flushMedium = real }()

	pl, err := p.PlacePlan("")
	if err != nil {
		t.Fatal(err)
	}
	re, err := p.Rehearse(context.Background(), pl)
	if err != nil {
		t.Fatal(err)
	}
	rep := place(t, p)
	for what, notes := range map[string][]MediumNote{"dry run": re.Untouched, "place": rep.Untouched} {
		if len(notes) != 1 || !notes[0].Err || !strings.Contains(notes[0].Why, "input/output error") {
			t.Errorf("%s: %+v", what, notes)
		}
	}
	if len(rep.Results) != 0 {
		t.Errorf("copied anyway: %+v", rep.Results)
	}
	if _, err := os.Stat(filepath.Join(dir, "assets")); err == nil {
		t.Error("something was written")
	}
	if on, _ := p.Store.PresenceOn("stick"); len(on) != 0 {
		t.Errorf("something was recorded: %+v", on)
	}
	read(t, filepath.Join(dir, "holiday.txt")) // it is armed, and nothing is removed either
	if len(re.Remove) != 0 {
		t.Errorf("the dry run would remove %+v", re.Remove)
	}
	flushMedium = real
	if rep := place(t, p); rep.Count("copied") == 0 || len(rep.Untouched) != 0 {
		t.Errorf("once it flushes: %+v", rep)
	}
}

// On a mirror, what is in the wrong place would otherwise be an extra: removed,
// and copied all over again.
func TestAMirrorMovesAnItemRatherThanRemovingIt(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything, Fill: target.FillMirror, MirrorPolicy: target.MirrorHard})
	place(t, p)
	p.Close()
	inv := filepath.Join(base, "inv.yaml")
	write(t, inv, strings.Replace(read(t, inv), "  - name: cheap-tarball\n", "  - name: cheap-tarball\n    group: crews\n", 1))
	p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.Reconcile()
	pl, err := p.PlacePlan("")
	if err != nil {
		t.Fatal(err)
	}
	if re, err := p.Rehearse(context.Background(), pl); err != nil || len(re.Remove) != 0 || len(re.Updates) != 1 {
		t.Errorf("the dry run would remove %+v and update %+v, %v", re.Remove, re.Updates, err)
	}
	rep := place(t, p)
	if r := resultFor(t, rep, "cheap-tarball"); r.Action != "updated" || r.Bytes != 0 || rep.Count("removed") != 0 {
		t.Errorf("%+v", rep.Results)
	}
	read(t, filepath.Join(dir, "assets", "crews", "cheap-tarball", "blob"))
}

// Damage that leaves the size and the date as they were. Nothing but reading the
// whole mirror finds it.
func TestVerifyFindsADamagedMirrorAndPlaceMendsIt(t *testing.T) {
	m := newMirrorPantry(t)
	m.git(m.shelf, "repack", "-adq")
	scanned(t, m.Pantry)
	place(t, m.Pantry)
	verify := func() VerifyReport {
		t.Helper()
		rep, err := m.Verify(context.Background(), VerifyOptions{Deep: true})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	if rep := verify(); rep.OK != 2 || len(rep.Bad) != 0 || rep.Skipped != 0 {
		t.Fatalf("one in the pantry and one on the stick, both sound: %+v", rep)
	}
	if rep, _ := m.Verify(context.Background(), VerifyOptions{}); rep.Checked != 0 {
		t.Errorf("neither is due again so soon: %+v", rep)
	}

	config := read(t, filepath.Join(m.on, "config"))
	m.git(m.on, "config", "fsck.skipList", "/nonexistent")
	if rep := verify(); rep.OK != 2 {
		t.Errorf("a drive's own git settings are not to be used: %+v", rep.Bad)
	}
	write(t, filepath.Join(m.on, "config"), config)

	rot := func(mirror string) {
		packs, _ := filepath.Glob(filepath.Join(mirror, "objects", "pack", "*.pack"))
		fi, err := os.Stat(packs[0])
		if err != nil {
			t.Fatal(err)
		}
		b := []byte(read(t, packs[0]))
		b[len(b)/2] ^= 0xff
		os.Chmod(packs[0], 0o644)
		write(t, packs[0], string(b))
		os.Chtimes(packs[0], fi.ModTime(), fi.ModTime())
	}
	rot(m.on)
	if r := resultFor(t, place(t, m.Pantry), "tool"); r.Action != "held" {
		t.Fatalf("place alone cannot see it: %+v", r)
	}
	rep := verify()
	if len(rep.Bad) != 1 || rep.Bad[0].TargetID != "stick" || rep.Bad[0].Err == nil || rep.OK != 1 || len(rep.Errors) != 0 {
		t.Fatalf("%+v", rep)
	}
	if r := resultFor(t, place(t, m.Pantry), "tool"); r.Action != "updated" {
		t.Errorf("place should mend it: %+v", r)
	}
	if rep := verify(); rep.OK != 2 {
		t.Errorf("mended: %+v", rep)
	}

	// The pantry's own, which place then does not spread.
	rot(m.shelf)
	if rep := verify(); len(rep.Bad) != 1 || rep.Bad[0].TargetID != m.LocalTargetID {
		t.Errorf("%+v", rep)
	}
	if r := resultFor(t, place(t, m.Pantry), "tool"); r.Action != "held" {
		t.Errorf("%+v", r)
	}
	m.git(m.on, "fsck", "--full")
}

// A pass that is stopped says nothing about what it had not finished.
func TestAStoppedVerifyIsNotAVerdict(t *testing.T) {
	m := newMirrorPantry(t)
	scanned(t, m.Pantry)
	place(t, m.Pantry)
	ctx, stop := context.WithCancel(context.Background())
	rep, err := m.Verify(ctx, VerifyOptions{Deep: true, Progress: func(done, _ int, _ string, _ int64) {
		if done == 2 {
			stop()
		}
	}})
	if err != nil || !rep.Interrupted || rep.Checked != 1 || len(rep.Bad) != 0 {
		t.Errorf("%+v, %v", rep, err)
	}
}

func TestAMachineWithoutGitDoesNotJudgeAMirror(t *testing.T) {
	m := newMirrorPantry(t)
	scanned(t, m.Pantry)
	t.Setenv("PATH", t.TempDir())
	rep, err := m.Verify(context.Background(), VerifyOptions{Deep: true})
	if err != nil || rep.Checked != 0 || rep.Skipped != 1 || len(rep.Bad) != 0 {
		t.Errorf("%+v, %v", rep, err)
	}
}

// Pulled out in the middle, a drive has nothing on it as far as anyone can tell.
func TestADriveThatLeavesDuringVerifyIsNotJudged(t *testing.T) {
	m := newMirrorPantry(t)
	scanned(t, m.Pantry)
	place(t, m.Pantry)
	root := filepath.Dir(filepath.Dir(m.on))
	cid, _ := m.Store.FindByName("tool")
	was, _ := m.Store.PresenceAt(cid, "stick")
	verify := func(leaveAt int, leave func()) VerifyReport {
		t.Helper()
		rep, err := m.Verify(context.Background(), VerifyOptions{Deep: true, Progress: func(done, _ int, _ string, _ int64) {
			if done == leaveAt {
				leave()
			}
		}})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	for name, leave := range map[string]func(){
		"unplugged": func() { os.Rename(root, root+"-away"); os.Mkdir(root, 0o755) },
		"another drive in its place": func() {
			os.Rename(root, root+"-away")
			os.Mkdir(root, 0o755)
			write(t, target.MarkerPath(root), "id: other\ncid: 01J00000000000000000000000\n")
		},
	} {
		for at := 1; at <= 2; at++ { // whichever of the two copies comes first
			rep := verify(at, leave)
			os.RemoveAll(root)
			os.Rename(root+"-away", root)
			if len(rep.Bad) != 0 {
				t.Errorf("%s: %+v", name, rep.Bad)
			}
			if rep.OK == 1 && (len(rep.Errors) != 1 || rep.Checked != 1 || rep.Skipped != 1) {
				t.Errorf("%s: %+v", name, rep)
			}
			if now, _ := m.Store.PresenceAt(cid, "stick"); now.VerifyResult.Bad() || now.Path != was.Path {
				t.Errorf("%s: recorded as %q", name, now.VerifyResult)
			}
		}
	}
	os.RemoveAll(filepath.Join(root, "source"))
	if rep := verify(0, nil); len(rep.Bad) != 1 || rep.Bad[0].Result != "missing" {
		t.Errorf("a drive that is here and has lost it: %+v", rep)
	}
}

func TestACheckThatCouldNotBeMadeIsNotRecorded(t *testing.T) {
	m := newMirrorPantry(t)
	scanned(t, m.Pantry)
	place(t, m.Pantry)
	t.Setenv("TMPDIR", filepath.Join(m.on, "nowhere"))
	rep, err := m.Verify(context.Background(), VerifyOptions{Deep: true})
	if err != nil || rep.OK != 1 || len(rep.Bad) != 0 || len(rep.Errors) != 1 || rep.Checked != 1 {
		t.Errorf("%+v, %v", rep, err)
	}
	cid, _ := m.Store.FindByName("tool")
	if now, _ := m.Store.PresenceAt(cid, "stick"); now.VerifyResult != "" {
		t.Errorf("recorded as %q", now.VerifyResult)
	}
}
