package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/target"
)

// attachCmd runs the real command with stdin closed, as a unit does.
func attachCmd(t *testing.T, base string) func(args ...string) (string, error) {
	t.Helper()
	bin, conf := buildBinary(t), t.TempDir()
	return func(args ...string) (string, error) {
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		cmd := exec.CommandContext(ctx, bin, append([]string{"-base", base, "-inventory", filepath.Join(base, "inv.yaml")}, args...)...)
		cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+conf)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	left, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range left {
		out = append(out, e.Name())
	}
	return out
}

func TestAttachDoesWhatTheModeSays(t *testing.T) {
	p, base := placePantry(t)
	dirs := map[target.Mode]string{}
	for _, m := range []target.Mode{target.ModeAuto, target.ModePrompt, target.ModeManual, target.ModeReport, target.ModeFrozen} {
		dirs[m] = addMedium(t, p, string(m), AddTargetOptions{Where: everything, Mode: m, Fill: target.FillMirror, MirrorPolicy: target.MirrorHard})
		write(t, filepath.Join(dirs[m], "holiday.txt"), "sun")
	}
	p.Close()
	run := attachCmd(t, base)
	for m, dir := range dirs {
		out, err := run("attach", dir)
		if err != nil {
			t.Errorf("%s: %v\n%s", m, err, out)
		}
		_, gone := os.Stat(filepath.Join(dir, "holiday.txt"))
		_, filled := os.Stat(filepath.Join(dir, "critical-assets", "proxmox-iso", "blob"))
		if m == target.ModeAuto {
			if gone == nil || filled != nil {
				t.Errorf("auto should have made it exact: %v\n%s", names(t, dir), out)
			}
			continue
		}
		if len(names(t, dir)) != 2 {
			t.Errorf("%s wrote to the medium: %v", m, names(t, dir))
		}
		if says := strings.Contains(out, "WOULD COPY — 3"); says != (m == target.ModePrompt) {
			t.Errorf("%s: listed what it would copy: %v\n%s", m, says, out)
		}
		if says := strings.Contains(out, "place -id prompt"); says != (m == target.ModePrompt) {
			t.Errorf("%s: said how to fill it: %v\n%s", m, says, out)
		}
	}
}

func TestAttachLeavesAloneWhatIsNotOurs(t *testing.T) {
	p, base := placePantry(t)
	ours := addMedium(t, p, "ours", AddTargetOptions{Where: everything, Mode: target.ModeAuto})
	was, err := target.Read(ours)
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	run := attachCmd(t, base)

	armed := target.Marker{CID: model.NewCID(), ID: "theirs", Mode: target.ModeAuto, Fill: target.FillMirror,
		MirrorPolicy: target.MirrorHard, Accepts: target.Accepts{Where: everything}}
	named, pantry := armed, armed
	named.ID, pantry.ID = "ours", "local"
	for what, mark := range map[string]*target.Marker{"no marker": nil, "somebody else's, armed": &armed,
		"somebody else's, with the name of ours": &named, "another pantry": &pantry, "a clone of ours": &was} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "photo.jpg"), "mine")
		n := 1
		if mark != nil {
			if err := target.Write(dir, *mark); err != nil {
				t.Fatal(err)
			}
			n = 2
		}
		out, err := run("attach", dir)
		if err != nil || strings.Count(out, "\n") != 1 {
			t.Errorf("%s: one line and no error, got %v\n%s", what, err, out)
		}
		if got := names(t, dir); len(got) != n {
			t.Errorf("%s was written to: %v", what, got)
		}
	}
	if got := names(t, ours); len(got) != 1 {
		t.Errorf("and ours, which was not the one attached: %v", got)
	}
	if out, err := run("attach", base); err != nil || !strings.Contains(out, "a pantry itself") {
		t.Errorf("the pantry's own disk: %v\n%s", err, out)
	}
}

func TestAttachFollowsADriveToWhereItIsMountedNow(t *testing.T) {
	p, base := placePantry(t)
	was := addMedium(t, p, "stick", AddTargetOptions{Where: everything, Mode: target.ModeAuto})
	p.Close()
	now := filepath.Join(t.TempDir(), "FIELD KIT")
	if err := os.Rename(was, now); err != nil {
		t.Fatal(err)
	}
	if out, err := attachCmd(t, base)("attach", now); err != nil || !strings.Contains(out, "3 copied") {
		t.Errorf("%v\n%s", err, out)
	}
}

// The pantry's disk being away must not make an empty pantry in its place, or
// pass for a drive that needs nothing.
func TestAttachWithoutAPantryFailsAndMakesNothing(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything, Mode: target.ModeAuto})
	p.Close()
	away := filepath.Join(t.TempDir(), "away")
	run := attachCmd(t, base)
	if out, err := run("-base", away, "attach", dir); err == nil || !strings.Contains(out, "no pantry at "+away) {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := os.Stat(away); err == nil {
		t.Error("a pantry was made where there was none")
	}
	if out, err := run("-inventory", filepath.Join(away, "inventory.yaml"), "attach", dir); err == nil || !strings.Contains(out, "no inventory") {
		t.Errorf("%v\n%s", err, out)
	}
	if got := names(t, dir); len(got) != 1 {
		t.Errorf("written to: %v", got)
	}
}

func TestDrivesPluggedInTogether(t *testing.T) {
	p, base := placePantry(t)
	var dirs []string
	for _, id := range []string{"a", "b", "c"} {
		dirs = append(dirs, addMedium(t, p, id, AddTargetOptions{Where: everything, Mode: target.ModeAuto}))
	}
	p.Close()
	run := attachCmd(t, base)
	var wg sync.WaitGroup
	for _, d := range append(dirs, dirs[0]) { // and one of them announced twice
		wg.Go(func() {
			if out, err := run("attach", d); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
	wg.Wait()
	p, err := Open(Options{Base: base, InventoryPath: filepath.Join(base, "inv.yaml"), ConfigPath: isolatedConfig(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, id := range []string{"a", "b", "c"} {
		if got, _ := p.Store.PresenceOn(id); len(got) != 3 {
			t.Errorf("the ledger has %d of 3 on %s", len(got), id)
		}
	}
}

func TestPlaceWaitsItsTurn(t *testing.T) {
	p, _ := placePantry(t)
	addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	release, err := p.oneAtATime(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stop()
	waited := false
	_, err = p.Place(ctx, PlaceOptions{Progress: func(pr PlaceProgress) { waited = waited || strings.HasPrefix(pr.Phase, "waiting") }})
	if !errors.Is(err, context.DeadlineExceeded) || !waited {
		t.Errorf("waited %v, %v", waited, err)
	}
	release()
	place(t, p)
}

func TestADeviceIsFoundWhereverItIsMounted(t *testing.T) {
	info := `22 1 8:1 / / rw - ext4 /dev/sda1 rw
40 22 0:39 / /proc rw - proc proc rw
61 22 8:17 / /media/you/FIELD\040KIT rw,nosuid shared:1 - exfat /dev/sdb1 rw
62 22 0:51 /@ /mnt/b rw - btrfs /dev/mapper/luks-1 rw`
	for dev, want := range map[string]string{"/dev/sdb1": "/media/you/FIELD KIT", "/dev/mapper/luks-1": "/mnt/b", "/dev/sdc1": ""} {
		if got := strings.Join(mountsOf(info, func(s string) bool { return s == dev }), "|"); got != want {
			t.Errorf("%s: %q, want %q", dev, got, want)
		}
	}
	old := MountWait
	MountWait = 10 * time.Millisecond
	defer func() { MountWait = old }()
	for _, dev := range []string{"/dev/null", "/dev/not-there"} {
		if _, err := FindMedium(context.Background(), dev); !errors.Is(err, ErrNotMounted) {
			t.Errorf("%s: %v", dev, err)
		}
	}
}
