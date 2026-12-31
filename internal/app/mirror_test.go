package app

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/target"
)

func armed(labels ...string) AddTargetOptions {
	return AddTargetOptions{Labels: labels, Fill: target.FillMirror, MirrorPolicy: target.MirrorHard}
}

// tree is every file and folder on a medium but what the catalogue wrote.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel, _ := filepath.Rel(dir, p); rel != "." && !strings.HasPrefix(rel, "manifests") {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func removedBy(rep PlaceReport) []string {
	var out []string
	for _, r := range rep.Results {
		if r.Action == "removed" {
			out = append(out, r.Path)
		}
	}
	slices.Sort(out)
	return out
}

func rehearse(t *testing.T, p *Pantry) Rehearsal {
	t.Helper()
	pl, err := p.PlacePlan("")
	if err != nil {
		t.Fatal(err)
	}
	re, err := p.Rehearse(context.Background(), pl)
	if err != nil {
		t.Fatal(err)
	}
	return re
}

func mirrorNoteFor(t *testing.T, rep PlaceReport) MirrorNote {
	t.Helper()
	if len(rep.Mirrors) != 1 {
		t.Fatalf("want one note about the mirror: %+v", rep.Mirrors)
	}
	return rep.Mirrors[0]
}

func TestAHardMirrorEndsUpExact(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", armed("bootstrap"))
	place(t, p)
	exact := append(tree(t, dir), "System Volume Information", "System Volume Information/IndexerVolumeGuid")
	slices.Sort(exact)

	extras := []string{
		"README.txt",
		"assets", // an item the policy does not call for
		"critical-assets/proxmox-iso.code-pantry.part", // left by a run that was stopped
		"critical-assets/proxmox-iso/blob.part",        // half of somebody's download
		"critical-assets/proxmox-iso/old",              // a version the pantry has dropped
		"holiday.txt",                                  // nobody has ever recorded this
		"photos",                                       // or these
		"empty folder",                                 //
	}
	slices.Sort(extras)
	write(t, filepath.Join(dir, "assets", "cheap-tarball", "blob"), "tar")
	write(t, filepath.Join(dir, "critical-assets", "proxmox-iso.code-pantry.part", "x"), "x")
	write(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "old", "v1"), "v1")
	write(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "blob.part"), "half")
	write(t, filepath.Join(dir, "holiday.txt"), "sun")
	write(t, filepath.Join(dir, "photos", "2019", "a.jpg"), "a")
	write(t, filepath.Join(dir, "photos", "b.jpg"), "b")
	write(t, filepath.Join(dir, "System Volume Information", "IndexerVolumeGuid"), "windows")
	os.Mkdir(filepath.Join(dir, "empty folder"), 0o755)
	write(t, filepath.Join(dir, "README.txt"), "somebody's own") // ours takes its place

	var said []string
	re := rehearse(t, p)
	for _, e := range re.Remove {
		said = append(said, e.RelPath)
		if e.RelPath == "photos" && (e.Files != 2 || e.SizeBytes != 2) {
			t.Errorf("photos is 2 files of 2 bytes: %+v", e)
		}
	}
	pv, err := p.PreviewAttach("stick")
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, r := range pv.Removals {
		shown = append(shown, r.Why)
	}
	rep := place(t, p)
	if got := read(t, filepath.Join(dir, "README.txt")); got != Signpost {
		t.Errorf("README.txt: %q", got)
	}
	for what, got := range map[string][]string{"dry run": said, "preview": shown, "place": removedBy(rep)} {
		if !slices.Equal(got, extras) {
			t.Errorf("%s: %q\nwant %q", what, got, extras)
		}
	}
	got := tree(t, dir)
	slices.Sort(got)
	if !slices.Equal(got, exact) {
		t.Errorf("the medium holds %q\nwant %q", got, exact)
	}
	if read(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "blob")) != read(t, filepath.Join(base, "critical-assets", "proxmox-iso", "blob")) {
		t.Error("the item itself was damaged")
	}
	if _, err := os.Stat(filepath.Join(dir, "manifests", "index.html")); err != nil {
		t.Error("the catalogue went with the extras")
	}
	on, _ := p.Store.PresenceOn("stick")
	if len(on) != 1 || on[0].SHA256 == "" {
		t.Errorf("the ledger should have the one item left, with its checksum: %+v", on)
	}
	if v, _ := p.Verify(context.Background(), VerifyOptions{Deep: true}); len(v.Bad) != 0 {
		t.Errorf("verify after the removal: %+v", v.Bad)
	}
	if rep := place(t, p); len(removedBy(rep)) != 0 || rep.Count("held") != 1 {
		t.Errorf("a second run should find nothing to do: %+v", rep.Results)
	}
}

func TestOnlyAnArmedMediumLosesAnything(t *testing.T) {
	for name, opts := range map[string]AddTargetOptions{
		"soft":   {Labels: []string{"bootstrap"}, Fill: target.FillMirror, MirrorPolicy: target.MirrorSoft},
		"policy": {Labels: []string{"bootstrap"}},
		"frozen": {Labels: []string{"bootstrap"}, Fill: target.FillMirror, MirrorPolicy: target.MirrorHard, Mode: target.ModeFrozen},
		"report": {Labels: []string{"bootstrap"}, Fill: target.FillMirror, MirrorPolicy: target.MirrorHard, Mode: target.ModeReport},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := placePantry(t)
			dir := addMedium(t, p, "stick", opts)
			write(t, filepath.Join(dir, "holiday.txt"), "sun")
			if re := rehearse(t, p); len(re.Remove) != 0 {
				t.Errorf("the dry run says it would remove %+v", re.Remove)
			}
			rep := place(t, p)
			read(t, filepath.Join(dir, "holiday.txt"))
			if name == "soft" {
				if f := mirrorNoteFor(t, rep).Flagged; len(f) != 1 || f[0].WouldRemove {
					t.Errorf("a soft mirror should flag it, and not say it would go: %+v", f)
				}
			}
		})
	}
}

// Each of these is a way to be wrong about what is extra. The answer to all of
// them is to remove nothing, and to say so.
func TestAMirrorThatCannotTellRemovesNothing(t *testing.T) {
	for name, arrange := range map[string]func(t *testing.T, p *Pantry, dir string){
		"the policy matches nothing": func(t *testing.T, p *Pantry, dir string) {
			where, none := `name == "tpyo"`, []string{}
			if _, _, err := p.SetTarget(dir, TargetChange{Where: &where, Labels: &none}); err != nil {
				t.Fatal(err)
			}
		},
		"a wanted folder is a link": func(t *testing.T, p *Pantry, dir string) {
			if err := os.Rename(filepath.Join(dir, "critical-assets"), filepath.Join(dir, "real")); err != nil {
				t.Fatal(err)
			}
			os.Symlink("real", filepath.Join(dir, "critical-assets"))
		},
		"the pantry is inside it": func(t *testing.T, p *Pantry, dir string) {
			p.Roots.Assets = filepath.Join(dir, "shelf")
			write(t, filepath.Join(dir, "shelf", "thing"), "x")
		},
		"the inventory is inside it": func(t *testing.T, p *Pantry, dir string) {
			p.InventoryPath = filepath.Join(dir, "inventory.yaml")
			write(t, p.InventoryPath, "")
		},
		"another item has a value that cannot be read": func(t *testing.T, p *Pantry, dir string) {
			p.Inventory.Assets[2].Recoverability = "fully_recoverable_ofline"
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := placePantry(t)
			dir := addMedium(t, p, "stick", armed("bootstrap"))
			place(t, p)
			write(t, filepath.Join(dir, "holiday.txt"), "sun")
			arrange(t, p, dir)
			before := tree(t, dir)
			re := rehearse(t, p)
			if len(re.Remove) != 0 || len(re.Mirrors) != 1 || re.Mirrors[0].Blind == nil {
				t.Errorf("the dry run should say it cannot tell: %+v", re)
			}
			rep := place(t, p)
			if n := mirrorNoteFor(t, rep); n.Blind == nil {
				t.Error("nothing was said about it")
			}
			if after := tree(t, dir); !slices.Equal(before, after) {
				t.Errorf("before %q\nafter  %q", before, after)
			}
		})
	}
}

// One letter missing took the only thing that could not be remade out of the
// drive's rule, and the drive's copy went as something it was not meant to have.
func TestAMisspeltValueNeverCostsADriveItsCopy(t *testing.T) { // gh #24
	for _, c := range []struct{ where, field, right, wrong string }{
		{"recoverability == not_recoverable_offline", "recoverability", "not_recoverable_offline", "not_recoverable_ofline"},
		{"bootstrap_role == essential", "bootstrap_role", "essential", "esential"},
		{"kind == iso", "kind", "iso", "isoo"},
		{"class == critical_assets", "storage_class", "critical_assets", "critcal_assets"},
	} {
		t.Run(c.field, func(t *testing.T) {
			base := t.TempDir()
			inv := filepath.Join(base, "inv.yaml")
			entry := func(value string) string {
				fields := map[string]string{"recoverability": "not_recoverable_offline", "bootstrap_role": "essential",
					"kind": "iso", "storage_class": "critical_assets"}
				fields[c.field] = value
				if c.field == "storage_class" && value == c.wrong {
					fields["recoverability"] = "unknown" // or the right class would follow from it
				}
				out := "assets:\n"
				for _, name := range []string{"photos", "other"} {
					out += "  - name: " + name + "\n"
					for k, v := range fields {
						if name == "other" && k == c.field {
							v = c.right
						}
						out += "    " + k + ": " + v + "\n"
					}
				}
				return out
			}
			open := func(value string) *Pantry {
				write(t, inv, entry(value))
				p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t), CreateDirs: true})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { p.Close() })
				if _, err := p.Init(); err != nil {
					t.Fatal(err)
				}
				if _, err := p.Reconcile(); err != nil {
					t.Fatal(err)
				}
				return p
			}
			p := open(c.right)
			write(t, filepath.Join(base, "critical-assets", "photos"), "1998")
			write(t, filepath.Join(base, "critical-assets", "other"), "x")
			if _, err := p.Scan(); err != nil {
				t.Fatal(err)
			}
			opts := armed()
			opts.Where = c.where
			dir := addMedium(t, p, "stick", opts)
			place(t, p)
			at := filepath.Join(dir, "critical-assets", "photos")
			if read(t, at) != "1998" {
				t.Fatal("it should have been copied to begin with")
			}

			p = open(c.wrong)
			if re := rehearse(t, p); len(re.Remove) != 0 {
				t.Errorf("the dry run would remove %+v", re.Remove)
			}
			rep := place(t, p)
			if n := mirrorNoteFor(t, rep); n.Blind == nil || !strings.Contains(n.Blind.Error(), "photos: "+c.field+" "+c.wrong) {
				t.Errorf("it should name the mistake: %v", n.Blind)
			}
			if read(t, at) != "1998" {
				t.Error("the drive lost its copy")
			}

			p = open(c.right)
			if rep := place(t, p); len(rep.Mirrors) != 1 || rep.Mirrors[0].Blind != nil || len(removedBy(rep)) != 0 {
				t.Errorf("once it is right the mirror should be exact again: %+v", rep.Mirrors)
			}
			if read(t, at) != "1998" {
				t.Error("the drive lost its copy after the mistake was put right")
			}
		})
	}
}

func TestAMirrorNeverReachesOutsideItself(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", armed("bootstrap"))
	outside := t.TempDir()
	write(t, filepath.Join(outside, "precious"), "mine")
	write(t, filepath.Join(dir, "junk", "x"), "x")
	os.Symlink(outside, filepath.Join(dir, "link"))
	os.Symlink(outside, filepath.Join(dir, "junk", "link"))
	os.Symlink(filepath.Join(outside, "precious"), filepath.Join(dir, "junk", "file"))
	other := filepath.Join(dir, "other")
	write(t, filepath.Join(other, "deep", "keep"), "theirs")
	if err := target.Write(filepath.Join(other, "deep"), target.Marker{CID: "01J00000000000000000000000", ID: "other"}); err != nil {
		t.Fatal(err)
	}
	rep := place(t, p)
	if got := removedBy(rep); !slices.Equal(got, []string{"junk", "link"}) {
		t.Errorf("removed %q", got)
	}
	read(t, filepath.Join(outside, "precious"))
	read(t, filepath.Join(other, "deep", "keep")) // another medium's marker is in there
	if n := mirrorNoteFor(t, rep); len(n.Left) != 1 {
		t.Errorf("what stayed should be said: %+v", n)
	}
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	for _, at := range []string{".", "..", "../x", "/etc", target.MarkerName, "manifests", "manifests/index.html", "other"} {
		if err := removeTree(context.Background(), root, at); err == nil {
			t.Errorf("%s was removed", at)
		}
	}
}

func TestAGoodCopyIsNotAnExtraWhenThePantryLostIts(t *testing.T) {
	setup := func(t *testing.T) (*Pantry, string, string) {
		p, base := placePantry(t)
		shelf := filepath.Join(base, "critical-assets", "proxmox-iso")
		write(t, filepath.Join(shelf, "notes"), "good")
		scanned(t, p)
		dir := addMedium(t, p, "stick", armed("bootstrap"))
		place(t, p)
		write(t, filepath.Join(dir, "holiday.txt"), "sun")
		return p, shelf, dir
	}
	t.Run("one file of an item", func(t *testing.T) {
		p, shelf, dir := setup(t)
		os.Remove(filepath.Join(shelf, "notes"))
		scanned(t, p) // which must not settle it either
		rep := place(t, p)
		read(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "notes"))
		if got := removedBy(rep); !slices.Equal(got, []string{"holiday.txt"}) {
			t.Errorf("removed %q", got)
		}
		p.Accept = "proxmox-iso" // now somebody says it was meant
		scanned(t, p)
		if got := removedBy(place(t, p)); !slices.Equal(got, []string{"critical-assets/proxmox-iso/notes"}) {
			t.Errorf("after accepting, removed %q", got)
		}
	})
	t.Run("the whole item", func(t *testing.T) {
		p, shelf, dir := setup(t)
		os.RemoveAll(shelf)
		scanned(t, p)
		place(t, p)
		read(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "notes"))
	})
	t.Run("damaged, and the drive has it at an old path", func(t *testing.T) {
		p, shelf, dir := setup(t)
		old := filepath.Join(dir, "critical-assets", "was-here")
		if err := os.Rename(filepath.Join(dir, "critical-assets", "proxmox-iso"), old); err != nil {
			t.Fatal(err)
		}
		cid := cidFor(t, p, "proxmox-iso")
		pr, _ := p.Store.PresenceAt(cid, "stick")
		pr.Path = "critical-assets/was-here"
		if err := p.Store.RecordPresence(pr); err != nil {
			t.Fatal(err)
		}
		// Something is at the new path already, so it cannot just be moved there.
		write(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "blob"), "older")
		good := read(t, filepath.Join(shelf, "blob"))
		write(t, filepath.Join(shelf, "blob"), "X"+good[1:])
		if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "failed" {
			t.Fatalf("%+v", r)
		}
		read(t, filepath.Join(old, "blob"))
		// Mended, it arrives at its new path, and only then does the old one go.
		write(t, filepath.Join(shelf, "blob"), good)
		if got := removedBy(place(t, p)); !slices.Equal(got, []string{"critical-assets/was-here"}) {
			t.Errorf("removed %q", got)
		}
		if pr, ok := p.Store.PresenceAt(cid, "stick"); !ok || pr.Path != filepath.Join("critical-assets", "proxmox-iso") {
			t.Errorf("recorded at %q (%v)", pr.Path, ok)
		}
	})
}

func TestDisarmingPartWayStopsTheRemoval(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", armed("bootstrap"))
	for _, n := range []string{"a", "b", "c"} {
		write(t, filepath.Join(dir, n), n)
	}
	soft := target.MirrorSoft
	rep, err := p.Place(context.Background(), PlaceOptions{Result: func(r PlaceResult) {
		if r.Path == "a" {
			if _, _, err := p.SetTarget(dir, TargetChange{MirrorPolicy: &soft}); err != nil {
				t.Error(err)
			}
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := removedBy(rep); !slices.Equal(got, []string{"a"}) {
		t.Errorf("removed %q", got)
	}
	if len(rep.Untouched) != 1 || !rep.Untouched[0].Err {
		t.Errorf("stopping early has to be said: %+v", rep.Untouched)
	}
}

func TestStoppingBeforeTheEndRemovesNothing(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", armed("bootstrap"))
	write(t, filepath.Join(dir, "holiday.txt"), "sun")
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := p.Place(ctx, PlaceOptions{Progress: func(PlaceProgress) { cancel() }}); err != nil {
		t.Fatal(err)
	}
	read(t, filepath.Join(dir, "holiday.txt"))
}

// A full drive: nothing fits until the extras have gone.
func TestRemovingMakesRoomForWhatDidNotFit(t *testing.T) {
	if out, delegated := inSmallFS(t, "TestRemovingMakesRoomForWhatDidNotFit", 3); delegated {
		if !strings.Contains(out, "--- PASS") {
			t.Fatalf("in the small filesystem:\n%s", out)
		}
		return
	}
	dir := filepath.Join(smallFS(t, 3), "stick")
	p, _ := placePantry(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := armed("bootstrap")
	opts.ID = "stick"
	if _, err := p.AddTarget(dir, opts); err != nil {
		t.Fatal(err)
	}
	_, free, err := fsSpace(dir)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "big"), strings.Repeat("x", int(free-(1<<19))))
	if re := rehearse(t, p); len(re.NoRoom) != 0 || len(re.Remove) != 1 {
		t.Errorf("the dry run should count the space the extra gives back: %+v", re)
	}
	rep := place(t, p)
	if r := resultFor(t, rep, "proxmox-iso"); r.Action != "copied" || rep.Count("no-room") != 0 {
		t.Errorf("%+v", rep.Results)
	}
}

func TestAnotherDiskMountedInsideAMirrorIsLeftAlone(t *testing.T) {
	if out, delegated := inSmallFS(t, "TestAnotherDiskMountedInsideAMirrorIsLeftAlone", 8); delegated {
		if !strings.Contains(out, "--- PASS") && !strings.Contains(out, "--- SKIP") {
			t.Fatalf("in the small filesystem:\n%s", out)
		}
		return
	}
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", armed("bootstrap"))
	same, disk := t.TempDir(), filepath.Join(smallFS(t, 8), "disk") // one shares the medium's device number
	write(t, filepath.Join(same, "f"), "same")
	write(t, filepath.Join(disk, "f"), "disk")
	for name, from := range map[string]string{"junk/same": same, "junk2/disk": disk} {
		at := filepath.Join(dir, name)
		if err := os.MkdirAll(at, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("mount", "--bind", from, at).CombinedOutput(); err != nil {
			t.Skipf("cannot mount here: %s", out)
		}
		defer exec.Command("umount", at).Run()
	}
	rep := place(t, p)
	read(t, filepath.Join(same, "f"))
	read(t, filepath.Join(disk, "f"))
	if n := mirrorNoteFor(t, rep); len(n.Left) != 2 || len(removedBy(rep)) != 0 {
		t.Errorf("%+v, removed %q", n, removedBy(rep))
	}
}

func TestMountpointsAreReadFromTheKernelsList(t *testing.T) {
	const info = `36 35 98:0 / / rw - ext4 /dev/a rw
40 36 98:1 / /media/me/BIG\040STICK rw - vfat /dev/b rw
41 40 98:2 / /media/me/BIG\040STICK/in\040side rw - ext4 /dev/c rw
42 36 98:3 / /media/me/BIG\040STICK2 rw - ext4 /dev/d rw
`
	got := mountsIn(info, "/media/me/BIG STICK")
	if len(got) != 1 || !got["in side"] {
		t.Errorf("%v", got)
	}
}

func TestAPolicyThatMatchesNothingIsSaid(t *testing.T) { // gh #14
	p, _ := placePantry(t)
	addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"all"}})
	pl, err := p.PlacePlan("stick")
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Notes) != 1 || !strings.Contains(pl.Notes[0], "label all") || !strings.Contains(pl.Notes[0], "size >= 0") {
		t.Errorf("%q", pl.Notes)
	}
	addMedium(t, p, "master", AddTargetOptions{Where: "size >= 0"})
	if pl, _ = p.PlacePlan("master"); len(pl.Wants) != 3 || len(pl.Notes) != 0 {
		t.Errorf("the rule the README gives for everything took %d of 3: %q", len(pl.Wants), pl.Notes)
	}
}

func TestManyLeftoversInOneItemAreOneLine(t *testing.T) {
	var in []Extra
	for range 9 {
		in = append(in, Extra{TargetID: "s", Item: "src", Inside: "source/src.git", RelPath: "x", Files: 1, SizeBytes: 2})
	}
	in = append(in, Extra{TargetID: "s", Item: "holiday", RelPath: "holiday", Files: 1})
	if got := Grouped(in); len(got) != 2 || got[0].Files != 9 || got[0].SizeBytes != 18 || got[1].Item != "holiday" {
		t.Errorf("%+v", got)
	}
}
