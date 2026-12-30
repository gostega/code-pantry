package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gostega/code-pantry/internal/drivers"
	"github.com/gostega/code-pantry/internal/ledger"
)

func scanned(t *testing.T, p *Pantry) ScanResult {
	t.Helper()
	res, err := p.Scan()
	if err != nil || len(res.Errors) > 0 {
		t.Fatal(err, res.Errors)
	}
	return res
}

// gh #12: a scan took whatever it found as the correct file, and place then
// carried the damage onto the drives.
func TestAScanDoesNotBlessADamagedFile(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, blob string){
		"cut short": func(t *testing.T, blob string) {
			if err := os.Truncate(blob, 1000); err != nil {
				t.Fatal(err)
			}
		},
		"changed at the same size and date": func(t *testing.T, blob string) {
			fi, _ := os.Stat(blob)
			write(t, blob, "ROT!"+read(t, blob)[4:])
			os.Chtimes(blob, fi.ModTime(), fi.ModTime())
		},
		"replaced by something bigger": func(t *testing.T, blob string) {
			write(t, blob, strings.Repeat("<html>", 1<<19))
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, base := placePantry(t)
			dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
			place(t, p)
			blob := filepath.Join(base, "critical-assets", "proxmox-iso", "blob")
			good := read(t, blob)
			damage(t, blob)

			for range 2 { // the second night must say it again
				if res := scanned(t, p); len(res.Changed) != 1 || res.Changed[0].Item != "proxmox-iso" {
					t.Fatalf("the scan reported %+v", res.Changed)
				}
			}
			addMedium(t, p, "new", AddTargetOptions{Labels: []string{"bootstrap"}})
			for _, r := range place(t, p).Results {
				if r.TargetID == "new" && r.Action != "failed" {
					t.Errorf("the damaged file reached a new stick: %+v", r)
				}
			}
			if read(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "blob")) != good {
				t.Error("the good copy on the stick was replaced")
			}
			if v, _ := p.Verify(context.Background(), VerifyOptions{Deep: true}); len(v.Bad) != 1 {
				t.Errorf("verify no longer sees it: %+v", v.Bad)
			}

			// Mended from the stick, it is simply right again.
			write(t, blob, good)
			if res := scanned(t, p); len(res.Changed) != 0 {
				t.Errorf("a mended file is still reported: %+v", res.Changed)
			}
			cid, _ := p.Store.FindByName("proxmox-iso")
			if pr, _ := p.Store.PresenceAt(cid, p.LocalTargetID); pr.VerifyResult != ledger.VerifyOK {
				t.Errorf("the mended copy is still marked %q", pr.VerifyResult)
			}
		})
	}
}

func TestAnAcceptedChangeGoesOut(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	place(t, p)
	write(t, filepath.Join(base, "critical-assets", "proxmox-iso", "blob"), "my edit")
	write(t, filepath.Join(base, "assets", "cheap-tarball", "blob"), "not mine")
	p.Accept = "proxmox-iso"
	if res := scanned(t, p); len(res.Changed) != 1 || res.Changed[0].Item != "cheap-tarball" {
		t.Errorf("accepting one item should accept that one only: %+v", res.Changed)
	}
	p.Accept = ""
	if res := scanned(t, p); len(res.Changed) != 1 {
		t.Errorf("an accepted change is reported again: %+v", res.Changed)
	}
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "updated" {
		t.Errorf("%+v", r)
	}
	if read(t, filepath.Join(dir, "critical-assets", "proxmox-iso", "blob")) != "my edit" {
		t.Error("the accepted change did not reach the stick")
	}
}

// What sync and `make stage` do must not look like damage.
func TestAVersionAddedBesideAnotherNeedsNoAccepting(t *testing.T) {
	p, base := placePantry(t)
	item := filepath.Join(base, "critical-assets", "proxmox-iso")
	for i, name := range []string{"blob-2", "a-3"} { // in no useful name order
		write(t, filepath.Join(item, name), name)
		later := time.Now().Add(time.Duration(i+1) * time.Hour)
		os.Chtimes(filepath.Join(item, name), later, later)
		if res := scanned(t, p); len(res.Changed) != 0 {
			t.Errorf("%s added: %+v", name, res.Changed)
		}
	}
	// ...but not when the older file has gone bad in the meantime.
	write(t, filepath.Join(item, "z-4"), "four")
	write(t, filepath.Join(item, "blob-2"), "BLOB-2")
	if res := scanned(t, p); len(res.Changed) != 1 {
		t.Errorf("damage under cover of a new version: %+v", res.Changed)
	}
}

func TestADriveCopyThatChangedIsNotTheNewTruth(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	place(t, p)
	on := filepath.Join(dir, "critical-assets", "proxmox-iso", "blob")
	for _, limit := range []int64{0, 10} { // hashed, and over the limit
		p.Settings.Scan.HashLimitBytes = limit
		if err := os.Truncate(on, 1000); err != nil {
			t.Fatal(err)
		}
		sw, err := p.Sweep()
		if err != nil || len(sw.Changed) != 1 || sw.Changed[0].TargetID != "stick" {
			t.Errorf("limit %d: %+v %v", limit, sw.Changed, err)
		}
		if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "updated" {
			t.Errorf("place should mend it: %+v", r)
		}
		if sw, _ := p.Sweep(); len(sw.Changed) != 0 {
			t.Errorf("limit %d: mended and still reported: %+v", limit, sw.Changed)
		}
	}
	// A newer version copied to both by hand is the same on both, so it stands.
	p.Settings.Scan.HashLimitBytes = 0
	shelf := filepath.Join(base, "critical-assets", "proxmox-iso", "blob")
	write(t, shelf, "v2")
	write(t, on, "v2")
	p.Accept = "proxmox-iso"
	scanned(t, p)
	p.Accept = ""
	if sw, _ := p.Sweep(); len(sw.Changed) != 0 {
		t.Errorf("a drive that matches the pantry was reported: %+v", sw.Changed)
	}
}

func TestSyncingANewReleaseIsNotReportedAsDamage(t *testing.T) {
	p, base := placePantry(t)
	dest := filepath.Join(base, "critical-assets", "proxmox-iso")
	it := p.Inventory.Items()[0]
	for _, i := range p.Inventory.Items() {
		if i.Name == "proxmox-iso" {
			it = i
		}
	}
	p.Settings.Scan.HashLimitBytes = 10 // as for an ISO: too big to read each time
	write(t, filepath.Join(dest, "blob-v2"), "a whole new release")
	later := time.Now().Add(time.Hour)
	os.Chtimes(filepath.Join(dest, "blob-v2"), later, later)
	size, _ := sizeOf(dest)
	if err := p.recordSynced(it, drivers.Result{SizeBytes: size, Version: "v2"}); err != nil {
		t.Fatal(err)
	}
	if res := scanned(t, p); len(res.Changed) != 0 {
		t.Errorf("%+v", res.Changed)
	}
	cid, _ := p.Store.FindByName("proxmox-iso")
	pr, _ := p.Store.PresenceAt(cid, p.LocalTargetID)
	if pr.Version != "v2" || pr.SizeBytes != size {
		t.Errorf("recorded %+v, want v2 at %d bytes", pr, size)
	}
	if v, _ := p.Verify(context.Background(), VerifyOptions{Deep: true}); len(v.Bad) != 0 {
		t.Errorf("the recorded checksum does not cover both versions: %+v", v.Bad)
	}
}

// Looking at a drive reads names and sizes. That is no answer to a verify that
// read the bytes and found them wrong.
func TestADamagedDriveCopyStaysMarkedUntilItIsMended(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	place(t, p)
	on := filepath.Join(dir, "critical-assets", "proxmox-iso", "blob")
	good := read(t, on)
	fi, _ := os.Stat(on)
	write(t, on, "ROT!"+good[4:])
	os.Chtimes(on, fi.ModTime(), fi.ModTime())
	cid, _ := p.Store.FindByName("proxmox-iso")
	marked := func() bool { pr, _ := p.Store.PresenceAt(cid, "stick"); return pr.VerifyResult.Bad() }

	if v, _ := p.Verify(context.Background(), VerifyOptions{Deep: true}); len(v.Bad) != 1 {
		t.Fatalf("%+v", v.Bad)
	}
	if _, err := p.Sweep(); err != nil || !marked() {
		t.Errorf("a look at the drive cleared what verify had found (%v)", err)
	}
	if r := resultFor(t, place(t, p), "proxmox-iso"); r.Action != "updated" || read(t, on) != good {
		t.Errorf("place should mend it: %+v", r)
	}
	if marked() {
		t.Error("mended, and still marked")
	}
}
