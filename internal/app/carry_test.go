package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/target"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func place(t *testing.T, p *Pantry) PlaceReport {
	t.Helper()
	rep, err := p.Place(context.Background(), PlaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func resultFor(t *testing.T, rep PlaceReport, item string) PlaceResult {
	t.Helper()
	for _, r := range rep.Results {
		if r.Item == item {
			return r
		}
	}
	t.Fatalf("no result for %s in %+v", item, rep.Results)
	return PlaceResult{}
}

const everything = "size >= 0"

func TestPlaceCopiesRecordsAndThenSettles(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	write(t, filepath.Join(dir, "holiday.txt"), "mine")

	rep := place(t, p)
	if rep.Count("copied") != 3 || rep.Count("failed") != 0 {
		t.Fatalf("results: %+v", rep.Results)
	}
	// What could never be made again goes first, and essential before useful.
	if rep.Results[0].Item != "proxmox-iso" || rep.Results[2].Item != "cheap-tarball" {
		t.Errorf("copied in the wrong order: %+v", rep.Results)
	}
	at := filepath.Join("critical-assets", "proxmox-iso", "blob")
	if read(t, filepath.Join(dir, at)) != read(t, filepath.Join(base, at)) {
		t.Error("the bytes on the medium are not the bytes on the shelf")
	}
	cid, _ := p.Store.FindByName("proxmox-iso")
	here, _ := p.Store.PresenceAt(cid, p.LocalTargetID)
	there, ok := p.Store.PresenceAt(cid, "stick")
	if !ok || there.SHA256 == "" || there.SHA256 != here.SHA256 || there.VerifyResult != ledger.VerifyOK {
		t.Errorf("recorded %+v, want the shelf's checksum %s, verified", there, here.SHA256)
	}
	if s := read(t, filepath.Join(dir, "manifests", "ledger.yaml")); !strings.Contains(s, "proxmox-iso") {
		t.Error("the medium's catalogue does not list what was just put on it")
	}
	if read(t, filepath.Join(dir, "holiday.txt")) != "mine" {
		t.Error("somebody else's file was touched")
	}

	if rep := place(t, p); rep.Count("held") != 3 {
		t.Errorf("a second run should find everything there: %+v", rep.Results)
	}
	if v, err := p.Verify(context.Background(), VerifyOptions{Deep: true}); err != nil || len(v.Bad) > 0 {
		t.Errorf("verify disagrees with place: %+v %v", v.Bad, err)
	}
}

func TestPlaceLooksAtTheMediumNotTheLedger(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	place(t, p)
	if err := os.RemoveAll(filepath.Join(dir, "critical-assets")); err != nil {
		t.Fatal(err)
	}
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "copied" {
		t.Errorf("a copy deleted from the medium was %s, want copied again", r.Action)
	}
}

func TestPlaceLeavesReportFrozenAndUnmarkedMediaAlone(t *testing.T) {
	for _, mode := range []target.Mode{target.ModeReport, target.ModeFrozen} {
		p, _ := placePantry(t)
		dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything, Mode: mode})
		rep := place(t, p)
		if left, _ := os.ReadDir(dir); len(left) != 1 || len(rep.Results) != 0 || len(rep.Untouched) != 1 {
			t.Errorf("mode %s: %d entries on the medium, report %+v", mode, len(left), rep)
		}
	}
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	if err := os.Remove(target.MarkerPath(dir)); err != nil {
		t.Fatal(err)
	}
	place(t, p)
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("a medium with no marker was written to: %v", left)
	}
}

func TestPlaceCannotBeLedOffTheMedium(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "critical-assets")); err != nil {
		t.Fatal(err)
	}
	rep := place(t, p)
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Errorf("a link on the medium sent writes outside it: %v", left)
	}
	if r := resultFor(t, rep, "proxmox-iso"); r.Action != "failed" {
		t.Errorf("proxmox-iso: %+v, want failed", r)
	}
	// And the one that does not go through the link is still copied.
	if r := resultFor(t, rep, "cheap-tarball"); r.Action != "copied" {
		t.Errorf("one failure stopped the run: %+v", r)
	}
}

func TestAMediumThatGoesAwayEndsItsRun(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	os.Symlink(t.TempDir(), filepath.Join(dir, "critical-assets")) // so the first item fails
	rep, err := p.Place(context.Background(), PlaceOptions{Result: func(PlaceResult) { os.Remove(target.MarkerPath(dir)) }})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 1 || len(rep.Untouched) != 1 || !rep.Untouched[0].Err {
		t.Errorf("want one failure and then one note that the medium has gone: %+v", rep)
	}
}

func TestAnInterruptedCopyIsNotHeldAndCarriesOn(t *testing.T) {
	p, base := placePantry(t)
	item := filepath.Join(base, "critical-assets", "proxmox-iso")
	// Both over smallFile, so they are written one after the other.
	write(t, filepath.Join(item, "a-first"), strings.Repeat("a", 2<<20))
	write(t, filepath.Join(item, "blob"), strings.Repeat("b", 3<<20))
	p.Accept = "proxmox-iso"
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})

	ctx, cancel := context.WithCancel(context.Background())
	rep, err := p.Place(ctx, PlaceOptions{Progress: func(pr PlaceProgress) {
		if pr.Done > 4<<20 { // the 2 MiB file is written and checked, "blob" is not
			cancel()
		}
	}})
	if err != nil || !rep.Interrupted || rep.Count("failed") != 0 {
		t.Fatalf("report %+v, err %v", rep, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "critical-assets", "proxmox-iso")); err == nil {
		t.Error("half an item is sitting under its real name")
	}
	kept := filepath.Join(dir, "critical-assets", "proxmox-iso.code-pantry.part", "a-first")
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("the finished file was not kept for next time: %v", err)
	}
	r := resultFor(t, place(t, p), "proxmox-iso")
	if r.Action != "copied" || r.Bytes != 3<<20 {
		t.Errorf("%+v, want only the unfinished file written", r)
	}
	if _, err := os.Stat(filepath.Dir(kept)); err == nil {
		t.Error("the .part directory is still there")
	}
}

func TestARottedShelfCopyIsNotSpread(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	place(t, p)
	shelf := filepath.Join(base, "critical-assets", "proxmox-iso", "blob")
	good := read(t, shelf)

	write(t, shelf, "X"+good[1:]) // same size, different bytes, newer date
	later := time.Now().Add(time.Hour)
	os.Chtimes(shelf, later, later)
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "failed" || !strings.Contains(r.Err.Error(), "checksum") {
		t.Errorf("%+v, want a refusal naming the checksum", r)
	}
	if read(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "blob")) != good {
		t.Error("the last good copy was overwritten with the rotted one")
	}

	fresh := addMedium(t, p, "stick2", AddTargetOptions{Labels: []string{"bootstrap"}})
	place(t, p)
	if left, _ := filepath.Glob(filepath.Join(fresh, "critical-assets", "*")); len(left) != 0 {
		t.Errorf("the rotted copy reached a new medium: %v", left)
	}
}

func TestAHandCopyIsComparedByContent(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	good := read(t, filepath.Join(base, "critical-assets", "proxmox-iso", "blob"))
	at := filepath.Join(dir, "critical-assets", "proxmox-iso", "blob")
	old := time.Now().Add(-48 * time.Hour)

	write(t, at, good)
	os.Chtimes(at, old, old)
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "held" {
		t.Errorf("identical bytes under another date: %+v, want held", r)
	}
	write(t, at, "X"+good[1:])
	os.Chtimes(at, old, old)
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "updated" {
		t.Errorf("different bytes at the same size: %+v, want updated", r)
	}
	if read(t, at) != good {
		t.Error("the medium still holds the wrong bytes")
	}
}

func TestANewVersionLandsBesideTheOldOne(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	place(t, p)
	item := filepath.Join(base, "critical-assets", "proxmox-iso")
	write(t, filepath.Join(item, "blob-2"), "version two")
	// A link beside the real file, as `make stage` leaves: FAT cannot hold one.
	if err := os.Symlink("blob-2", filepath.Join(item, "latest")); err != nil {
		t.Fatal(err)
	}
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "updated" {
		t.Fatalf("%+v", r)
	}
	on := filepath.Join(dir, "critical-assets", "proxmox-iso")
	read(t, filepath.Join(on, "blob"))
	fi, err := os.Lstat(filepath.Join(on, "latest"))
	if err != nil || !fi.Mode().IsRegular() || read(t, filepath.Join(on, "latest")) != "version two" {
		t.Errorf("the link should arrive as the file it points at: %v %v", fi, err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	if v, _ := p.Verify(context.Background(), VerifyOptions{Deep: true}); len(v.Bad) > 0 {
		t.Errorf("verify reports damage that is not there: %+v", v.Bad)
	}
}

func TestNoRoomWritesNothing(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}, Reserve: "900T"})
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "no-room" {
		t.Errorf("%+v, want no-room", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "critical-assets")); err == nil {
		t.Error("something was written for an item that does not fit")
	}
	pl, _ := p.PlacePlan("stick")
	if re, err := p.Rehearse(context.Background(), pl); err != nil || len(re.NoRoom) != 1 {
		t.Errorf("the dry run should say so first: %+v %v", re, err)
	}
}

// A copied mirror has to open, and has to go on being current after the pantry's
// own copy has been fetched into and packed. Neither follows from copying files.
func TestAGitMirrorStaysCurrentOnTheMedium(t *testing.T) {
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	base, work := t.TempDir(), t.TempDir()
	git(work, "init", "-q", "-b", "main")
	git(work, "commit", "-q", "--allow-empty", "-m", "one")

	inv := filepath.Join(base, "inv.yaml")
	write(t, inv, "repos:\n  - name: tool\n    kind: source\n    driver: git\n    labels: [src]\n    source:\n      url: "+work+"\n")
	p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.Init()
	p.Reconcile()
	sync := func() {
		t.Helper()
		for _, r := range p.Sync(context.Background(), "").Results {
			if r.Err != nil {
				t.Fatal(r.Err)
			}
		}
	}
	sync()
	shelf := filepath.Join(base, "source", "tool.git")
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"src"}})
	on := filepath.Join(dir, "source", "tool.git")

	git(shelf, "pack-refs", "--all") // refs/ is now empty
	if r := resultFor(t, place(t, p), "tool"); r.Action != "copied" {
		t.Fatalf("%+v", r)
	}
	if git(on, "rev-parse", "main") != git(work, "rev-parse", "main") {
		t.Fatal("the copy is not at the same commit")
	}
	// Without its refs/ git sees no repository, and no missing file says so.
	if err := os.RemoveAll(filepath.Join(on, "refs")); err != nil {
		t.Fatal(err)
	}
	if r := resultFor(t, place(t, p), "tool"); r.Action != "updated" {
		t.Errorf("a mirror with no refs/ was %s", r.Action)
	}
	git(on, "rev-parse", "main")

	// A fetch leaves a loose ref, which is copied; packing then removes it from
	// the shelf only, and another commit moves the packed value on.
	for _, msg := range []string{"two", "three"} {
		git(work, "commit", "-q", "--allow-empty", "-m", msg)
		sync()
		if msg == "three" {
			git(shelf, "pack-refs", "--all")
		}
		if r := resultFor(t, place(t, p), "tool"); r.Action != "updated" {
			t.Fatalf("after %s: %+v", msg, r)
		}
		if got, want := git(on, "rev-parse", "main"), git(work, "rev-parse", "main"); got != want {
			t.Errorf("after %s the medium shows %s, want %s", msg, got, want)
		}
	}
	git(on, "fsck", "--full")
	if r := resultFor(t, place(t, p), "tool"); r.Action != "held" {
		t.Errorf("nothing changed, yet: %+v", r)
	}
	if v, _ := p.Verify(context.Background(), VerifyOptions{Deep: true}); len(v.Bad) > 0 {
		t.Errorf("verify reports damage that is not there: %+v", v.Bad)
	}
}

// Review of PR 10: four ways a damaged or half-readable shelf copy got past the
// checksum, or a sound one was refused.
func TestTheShelfIsCheckedWholeBeforeItIsSpread(t *testing.T) {
	setup := func(t *testing.T) (p *Pantry, shelf, on string) {
		p, base := placePantry(t)
		shelf = filepath.Join(base, "critical-assets", "proxmox-iso")
		write(t, filepath.Join(shelf, "notes"), "good")
		if _, err := p.Scan(); err != nil {
			t.Fatal(err)
		}
		dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
		place(t, p)
		return p, shelf, filepath.Join(dir, "critical-assets", "proxmox-iso")
	}
	later := time.Now().Add(time.Hour)

	t.Run("one file of two differs on the medium", func(t *testing.T) {
		p, _, on := setup(t)
		write(t, filepath.Join(on, "notes"), "evil") // same size, other date
		os.Chtimes(filepath.Join(on, "notes"), later, later)
		if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "updated" {
			t.Errorf("a sound shelf copy was refused: %+v", r)
		}
		if read(t, filepath.Join(on, "notes")) != "good" {
			t.Error("the medium still has the wrong bytes")
		}
	})
	t.Run("an unreadable entry does not switch the check off", func(t *testing.T) {
		p, shelf, on := setup(t)
		blob := filepath.Join(shelf, "blob")
		b := []byte(read(t, blob))
		b[0] = 'X'
		write(t, blob, string(b))
		os.Chtimes(blob, later, later)
		os.Remove(filepath.Join(shelf, "notes"))
		os.Symlink("gone", filepath.Join(shelf, "notes")) // four bytes, as before
		if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "failed" {
			t.Errorf("%+v, want a refusal", r)
		}
		if read(t, filepath.Join(on, "blob"))[0] == 'X' {
			t.Error("a damaged file replaced a good one")
		}
	})
	t.Run("a link at the temporary name", func(t *testing.T) {
		p, shelf, on := setup(t)
		write(t, filepath.Join(shelf, "notes"), "bad!")
		os.Chtimes(filepath.Join(shelf, "notes"), later, later)
		os.Symlink("notes", filepath.Join(on, "notes.code-pantry.part"))
		if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "failed" {
			t.Errorf("%+v, want a refusal", r)
		}
		if read(t, filepath.Join(on, "notes")) != "good" {
			t.Error("the finished file was written over through the link")
		}
	})
	t.Run("the shelf is on another disk", func(t *testing.T) {
		p, base := placePantry(t)
		moved := filepath.Join(t.TempDir(), "critical")
		if err := os.Rename(filepath.Join(base, "critical-assets"), moved); err != nil {
			t.Fatal(err)
		}
		p.Roots.CriticalAssets = moved
		blob := filepath.Join(moved, "proxmox-iso", "blob")
		write(t, blob, "X"+read(t, blob)[1:])
		dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
		if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "failed" {
			t.Errorf("%+v, want a refusal", r)
		}
		if _, err := os.Stat(filepath.Join(dir, "critical-assets", "proxmox-iso")); err == nil {
			t.Error("the damaged copy reached the medium")
		}
	})
}

func TestARefusedItemTakesBackOnlyItsOwnFiles(t *testing.T) {
	p, base := placePantry(t)
	blob := filepath.Join(base, "critical-assets", "proxmox-iso", "blob")
	write(t, blob, "X"+read(t, blob)[1:])
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	part := filepath.Join(dir, "critical-assets", "proxmox-iso.code-pantry.part")
	write(t, filepath.Join(part, "holiday.txt"), "mine")
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "failed" {
		t.Fatalf("%+v, want a refusal", r)
	}
	if read(t, filepath.Join(part, "holiday.txt")) != "mine" {
		t.Error("somebody else's file went with it")
	}
	if _, err := os.Stat(filepath.Join(part, "blob")); err == nil {
		t.Error("the damaged file was left behind")
	}

	// The same file, already there, was not put there by this run.
	bad := read(t, blob)
	fi, _ := os.Stat(blob)
	write(t, filepath.Join(part, "blob"), bad)
	os.Chtimes(filepath.Join(part, "blob"), fi.ModTime(), fi.ModTime())
	place(t, p)
	read(t, filepath.Join(part, "blob"))
}

func TestANewItemIsNotBuiltThroughALink(t *testing.T) {
	p, base := placePantry(t)
	write(t, filepath.Join(base, "critical-assets", "proxmox-iso", "sub", "f"), "shelf")
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	write(t, filepath.Join(dir, "photos", "f"), "mine")
	part := filepath.Join(dir, "critical-assets", "proxmox-iso.code-pantry.part")
	if err := os.MkdirAll(part, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Symlink("../../photos", filepath.Join(part, "sub"))
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "failed" {
		t.Errorf("%+v, want a refusal", r)
	}
	if read(t, filepath.Join(dir, "photos", "f")) != "mine" {
		t.Error("a file elsewhere on the medium was replaced through the link")
	}
}

func TestAnotherDriveOfTheSameNameIsNotOurs(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	place(t, p)
	for _, n := range []string{"assets", "critical-assets", "manifests", SignpostName, target.MarkerName} {
		os.RemoveAll(filepath.Join(dir, n))
	}
	if err := target.Write(dir, target.Marker{CID: model.NewCID(), ID: "stick", Accepts: target.Accepts{Where: everything}}); err != nil {
		t.Fatal(err)
	}
	rep := place(t, p)
	if len(rep.Results) != 0 || len(rep.Untouched) != 1 || !rep.Untouched[0].Err {
		t.Errorf("%+v", rep)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("somebody else's drive was written to: %v", left)
	}
	if got, _ := p.Store.PresenceOn("stick"); len(got) != 3 {
		t.Errorf("the ledger has %d of 3 copies left for ours", len(got))
	}
}

func TestAnEmptyMountpointIsNotTheMedium(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	m, err := target.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(target.MarkerPath(dir)) // pulled out since its marker was read
	if _, err := p.replicateTo(m, nil, "host"); err == nil {
		t.Error("the catalogue was written to the folder the drive had been mounted on")
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestTheCatalogueCannotBeLedOffTheMedium(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	outside := t.TempDir()
	write(t, filepath.Join(outside, "index.html"), "theirs")
	if err := os.Symlink(outside, filepath.Join(dir, "manifests")); err != nil {
		t.Fatal(err)
	}
	rep := place(t, p)
	if len(rep.Snapshots) != 1 || rep.Snapshots[0].Err == nil {
		t.Errorf("the catalogue should be reported as not written: %+v", rep.Snapshots)
	}
	if left, _ := os.ReadDir(outside); len(left) != 1 || read(t, filepath.Join(outside, "index.html")) != "theirs" {
		t.Error("a link on the medium sent the catalogue outside it")
	}
}

func TestAMediumPulledOutWhileBeingLookedAtKeepsItsRecord(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	place(t, p)
	m, err := target.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	// What an unplugged drive leaves is its empty mountpoint, or another drive.
	other := t.TempDir()
	if err := target.Write(other, target.Marker{CID: model.NewCID(), ID: "stick"}); err != nil {
		t.Fatal(err)
	}
	for _, now := range []string{t.TempDir(), other} {
		m.Root = now
		if got := p.sweepOne(m, p.Inventory.Items()); got.Forgotten != 0 || len(got.Errors) != 1 {
			t.Errorf("forgot %d copies that are still on the drive, errors %v", got.Forgotten, got.Errors)
		}
	}
	if got, _ := p.Store.PresenceOn("stick"); len(got) != 3 {
		t.Errorf("the ledger has %d of 3 copies left", len(got))
	}
}

func TestTheRehearsalKnowsWhatPlaceWouldDo(t *testing.T) {
	p, base := placePantry(t)
	write(t, filepath.Join(base, "critical-assets", "proxmox-iso", "a"), strings.Repeat("a", 2<<20))
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	addMedium(t, p, "still", AddTargetOptions{Where: everything, Mode: target.ModeFrozen})
	// Two of the three megabytes are there from a run that was stopped.
	part := filepath.Join(dir, "critical-assets", "proxmox-iso.code-pantry.part", "a")
	write(t, part, strings.Repeat("a", 2<<20))
	fi, _ := os.Stat(filepath.Join(base, "critical-assets", "proxmox-iso", "a"))
	os.Chtimes(part, fi.ModTime(), fi.ModTime())
	reserve := "900T" // no room for anything, so that it says how much it needs
	if _, _, err := p.SetTarget(dir, TargetChange{Reserve: &reserve}); err != nil {
		t.Fatal(err)
	}
	pl, err := p.PlacePlan("")
	if err != nil {
		t.Fatal(err)
	}
	re, err := p.Rehearse(context.Background(), pl)
	if err != nil {
		t.Fatal(err)
	}
	if len(re.NoRoom) != 1 || re.NoRoom[0].Bytes != 1<<20 {
		t.Errorf("only 1 MiB is left to write: %+v", re.NoRoom)
	}
	if len(re.Untouched) != 1 || re.Untouched[0].TargetID != "still" {
		t.Errorf("a frozen medium is not something place would write to: %+v", re.Untouched)
	}
}

func TestNamesThatDifferOnlyByCaseAreFound(t *testing.T) {
	a, b, clash := foldClash([]shelfFile{{rel: "README"}, {rel: "docs/x"}, {rel: "readme"}})
	if !clash || a != "README" || b != "readme" {
		t.Errorf("got %q %q %v", a, b, clash)
	}
	if _, _, clash := foldClash([]shelfFile{{rel: "a/x"}, {rel: "b/x"}}); clash {
		t.Error("the same name in two folders is not a clash")
	}
}

// The command itself, with stdin closed: it finishes, asks nothing, and -id
// means one medium with and without -dry-run.
func TestPlaceCommandAsksNothing(t *testing.T) {
	p, base := placePantry(t)
	one := addMedium(t, p, "one", AddTargetOptions{Where: everything, Fill: target.FillMirror, MirrorPolicy: target.MirrorHard})
	two := addMedium(t, p, "two", AddTargetOptions{Where: everything})
	p.Close()
	bin := buildBinary(t)
	run := func(args ...string) (string, error) {
		cmd := exec.Command(bin, append([]string{"-base", base, "-inventory", filepath.Join(base, "inv.yaml")}, args...)...)
		cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+t.TempDir())
		cmd.Stdin = nil // /dev/null: any read ends at once, any prompt fails
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := run("place", "-dry-run", "-id", "one")
	if err != nil || !strings.Contains(out, "WOULD COPY — 3 item(s)") || strings.Contains(out, "two") {
		t.Errorf("dry run of one medium: %v\n%s", err, out)
	}
	if left, _ := os.ReadDir(one); len(left) != 1 {
		t.Errorf("a dry run wrote to the medium: %v", left)
	}
	if out, err = run("place", "-id", "one"); err != nil || !strings.Contains(out, "3 copied") {
		t.Errorf("%v\n%s", err, out)
	}
	if left, _ := os.ReadDir(two); len(left) != 1 {
		t.Errorf("place -id one wrote to two: %v", left)
	}
	if out, err = run("export", "-html"); err == nil || strings.Count(out, "\n") != 1 || !strings.Contains(out, "-html") {
		t.Errorf("a mistyped flag should get one line naming it: %v\n%s", err, out)
	}
	if out, err = run("-h"); err != nil || !strings.Contains(out, "Commands:") {
		t.Errorf("-h should print the usage and succeed: %v\n%s", err, out)
	}
	// The armed one again, with something on it nobody has recorded.
	write(t, filepath.Join(one, "holiday.txt"), "sun")
	if out, err = run("place", "-dry-run", "-id", "one"); err != nil || !strings.Contains(out, "WOULD REMOVE — 1 item(s)") || !strings.Contains(out, "holiday.txt") {
		t.Errorf("%v\n%s", err, out)
	}
	read(t, filepath.Join(one, "holiday.txt"))
	if out, err = run("place", "-id", "one"); err != nil || !strings.Contains(out, "1 removed from hard mirrors") {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(one, "holiday.txt")); err == nil {
		t.Error("it is still there")
	}
	if out, err = run("place", "-dry-run", "-id", "one"); err != nil || !strings.Contains(out, "looked through, and nothing would be removed") {
		t.Errorf("having looked and found nothing has to be said: %v\n%s", err, out)
	}
	// Nothing a medium in mode frozen is told about may read as if it will happen.
	if out, err = run("target", "set", two, "-mode", "frozen", "-yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err = run("place", "-dry-run", "-id", "two"); err != nil || strings.Contains(out, "WOULD COPY") || !strings.Contains(out, "its mode is frozen") {
		t.Errorf("dry run of a frozen medium: %v\n%s", err, out)
	}
	// A medium left without its catalogue is not a finished one.
	os.RemoveAll(filepath.Join(one, "manifests"))
	write(t, filepath.Join(one, "manifests"), "a file where the folder goes")
	if out, err = run("place", "-id", "one"); err == nil || !strings.Contains(out, "catalogue not written") {
		t.Errorf("a missing catalogue did not reach the exit code: %v\n%s", err, out)
	}
	if out, err = run("place", "-id", "nope"); err == nil {
		t.Errorf("an unknown medium was accepted:\n%s", out)
	}
}

// What the marker says is asked again when the medium is opened, and that is
// what counts.
func TestAMarkerChangedSinceItWasReadIsTheOneThatCounts(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	was, err := target.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := func(change func(*target.Marker)) {
		m := was
		change(&m)
		os.Remove(target.MarkerPath(dir))
		if err := target.Write(dir, m); err != nil {
			t.Fatal(err)
		}
	}
	now(func(m *target.Marker) { m.ManifestScope = target.ScopeLocal })
	if _, err := p.replicateTo(was, nil, "host"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dir, "manifests", "ledger.yaml")); !strings.Contains(got, "scope: local") {
		t.Errorf("the catalogue went by the old scope:\n%s", got)
	}
	now(func(m *target.Marker) { m.Role = target.RolePantry })
	if _, err := p.replicateTo(was, nil, "host"); err == nil {
		t.Error("written to a medium that now claims to be the pantry")
	}
	now(func(m *target.Marker) { m.ID = "renamed" })
	if root, _, err := openMedium(was); err == nil {
		root.Close()
		t.Error("copies would have been recorded under a name the drive no longer has")
	}
}
