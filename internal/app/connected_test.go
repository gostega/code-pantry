package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/target"
)

// unplug takes a medium away and returns what puts it back. What is left is what
// a mountpoint is without its drive: an empty folder.
func unplug(t *testing.T, dir string) (plug func()) {
	t.Helper()
	aside := dir + "-unplugged"
	if err := os.Rename(dir, aside); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(dir, 0o755)
	return func() {
		t.Helper()
		os.RemoveAll(dir)
		if err := os.Rename(aside, dir); err != nil {
			t.Fatal(err)
		}
	}
}

func disconnected(t *testing.T, p *Pantry) []Disconnected {
	t.Helper()
	gone, err := p.Disconnected()
	if err != nil {
		t.Fatal(err)
	}
	return gone
}

func TestADriveThatShouldAlwaysBeConnected(t *testing.T) {
	p, _ := placePantry(t)
	desk := addMedium(t, p, "desk", AddTargetOptions{Where: everything, Label: "Desk disk", AlwaysConnected: true})
	bag := addMedium(t, p, "bag", AddTargetOptions{Where: everything})
	place(t, p)
	if gone := disconnected(t, p); len(gone) != 0 {
		t.Fatalf("it is here: %+v", gone)
	}
	had, _ := p.Store.PresenceOn("desk")

	plug := unplug(t, desk)
	unplug(t, bag)
	gone := disconnected(t, p)
	if len(gone) != 1 || gone[0].ID != "desk" || gone[0].Name() != "Desk disk" || gone[0].LastSeen.IsZero() || !strings.Contains(gone[0].Why, desk) {
		t.Fatalf("only the one that is set: %+v", gone)
	}

	// It is no longer skipped, and the other one still is.
	sw, err := p.Sweep()
	if err != nil {
		t.Fatal(err)
	}
	if len(sw.Skipped) != 1 || !strings.HasPrefix(sw.Skipped[0], "bag ") {
		t.Errorf("skipped %q", sw.Skipped)
	}

	// The error is about the drive. What is on it is not lost, wanted again or
	// forgotten.
	place(t, p)
	pl, err := p.PlacePlan("")
	if err != nil {
		t.Fatal(err)
	}
	if d := pl.Deficits(); len(d) != 0 {
		t.Errorf("a drive that is away has no deficits: %+v", d)
	}
	if now, _ := p.Store.PresenceOn("desk"); len(now) != len(had) || len(had) == 0 {
		t.Errorf("%d copies were on record, and now %d", len(had), len(now))
	}

	plug()
	if gone := disconnected(t, p); len(gone) != 0 {
		t.Errorf("back again: %+v", gone)
	}
}

// A dead drive must not raise errors for ever, and it is not here to be asked.
func TestTheSettingCanBeTurnedOffWhileTheDriveIsAway(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "desk", AddTargetOptions{})
	on, off := true, false
	marker, err := os.Stat(target.MarkerPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.SetTarget(dir, TargetChange{AlwaysConnected: &on}); err != nil {
		t.Fatal(err)
	}
	if now, err := os.Stat(target.MarkerPath(dir)); err != nil || !os.SameFile(now, marker) || !now.ModTime().Equal(marker.ModTime()) {
		t.Error("the marker has nothing to do with it, and was rewritten")
	}
	// Other changes, and seeing it again, leave the setting alone.
	label := "Desk"
	if _, _, err := p.SetTarget(dir, TargetChange{Label: &label}); err != nil {
		t.Fatal(err)
	}
	if all, _ := p.AlwaysConnected(); len(all) != 1 {
		t.Fatalf("%+v", all)
	}
	unplug(t, dir)
	if gone := disconnected(t, p); len(gone) != 1 {
		t.Fatalf("%+v", gone)
	}
	if err := p.SetAlwaysConnected("desk", off); err != nil {
		t.Fatal(err)
	}
	if gone := disconnected(t, p); len(gone) != 0 {
		t.Errorf("%+v", gone)
	}
	for _, id := range []string{"nobody", p.LocalTargetID} {
		if err := p.SetAlwaysConnected(id, on); err == nil {
			t.Errorf("%s was accepted", id)
		}
	}
}

func TestWhatIsAtTheMountpointHasToBeTheDrive(t *testing.T) {
	for name, change := range map[string]func(dir string){
		"another medium": func(dir string) {
			os.Remove(target.MarkerPath(dir))
			target.Write(dir, target.Marker{CID: "01J00000000000000000000000", ID: "desk"})
		},
		"a marker that cannot be read": func(dir string) { os.WriteFile(target.MarkerPath(dir), []byte("\x00\x00"), 0o644) },
		"no folder at all":             func(dir string) { os.RemoveAll(dir) },
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := placePantry(t)
			dir := addMedium(t, p, "desk", AddTargetOptions{AlwaysConnected: true})
			change(dir)
			if gone := disconnected(t, p); len(gone) != 1 || gone[0].Why == "" {
				t.Errorf("%+v", gone)
			}
		})
	}
}

// Pulled out without being unmounted, a drive is still mounted for a while, and
// its marker can still be read from memory.
func TestAMountWhoseDiskHasGone(t *testing.T) {
	mounts := parseMounts(strings.Join([]string{
		`22 1 8:1 / / rw - ext4 /dev/sda1 rw`,
		`23 22 8:17 / /media/me/A\040B rw - vfat /dev/sdb1 rw`,
		`24 22 8:33 / /media/me/over rw - vfat /dev/sdc1 rw`,
		`25 24 8:49 / /media/me/over rw - vfat /dev/sdd1 rw`,
		`26 22 0:44 / /srv/net rw - nfs host:/x rw`,
		`27 22 0:50 / /btr rw - btrfs /dev/sde1 rw`,
		`28 22 259:2 / /odd rw - ext4 /dev/root rw`,
		`29 22 broken`,
	}, "\n"))
	here := map[string]bool{"/dev/sda1": true, "/dev/sdd1": true, "/dev/sde1": true, "/sys/dev/block/259:2": true}
	for dir, want := range map[string]struct {
		at   string
		gone bool
	}{
		"/media/me/A B":        {"/media/me/A B", true},
		"/media/me/A B/pantry": {"/media/me/A B", true},
		"/media/me/A Bee":      {"/", false},
		"/media/me/over":       {"/media/me/over", false}, // the later one is on top
		"/srv/net/x":           {"/srv/net", false},
		"/btr":                 {"/btr", false}, // its number is no disk's
		"/odd":                 {"/odd", false}, // its name is no file's
	} {
		m, ok := mountOf(mounts, filepath.Clean(dir))
		if gone := deviceGone(m, func(p string) bool { return here[p] }); !ok || m.at != want.at || gone != want.gone {
			t.Errorf("%s: on %q, gone %v", dir, m.at, gone)
		}
	}
}
