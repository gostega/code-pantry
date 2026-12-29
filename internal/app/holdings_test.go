package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func versionOn(t *testing.T, p *Pantry, item, medium string) string {
	t.Helper()
	pr, ok := p.Store.PresenceAt(cidFor(t, p, item), medium)
	if !ok {
		t.Fatalf("%s is not recorded on %s", item, medium)
	}
	return pr.Version
}

func setShelfVersion(t *testing.T, p *Pantry, item, v string) {
	t.Helper()
	if err := p.Store.SetVersion(cidFor(t, p, item), p.LocalTargetID, v); err != nil {
		t.Fatal(err)
	}
}

func TestACopyKeepsTheVersionItWasMadeFrom(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	setShelfVersion(t, p, "proxmox-iso", "v8.2")
	place(t, p)
	if v := versionOn(t, p, "proxmox-iso", "stick"); v != "v8.2" {
		t.Fatalf("the copy is recorded as %q", v)
	}

	// The shelf moves on. Until place runs again the stick has the old one.
	write(t, filepath.Join(base, "critical-assets", "proxmox-iso", "blob-9"), "newer")
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	if v := versionOn(t, p, "proxmox-iso", p.LocalTargetID); v != "" {
		t.Errorf("bytes that changed are still called %q", v)
	}
	setShelfVersion(t, p, "proxmox-iso", "v9.0")
	if _, err := p.Sweep(); err != nil {
		t.Fatal(err)
	}
	if v := versionOn(t, p, "proxmox-iso", "stick"); v != "v8.2" {
		t.Errorf("looking at the stick changed what it holds to %q", v)
	}
	place(t, p)
	if v := versionOn(t, p, "proxmox-iso", "stick"); v != "v9.0" {
		t.Errorf("after place the stick is recorded as %q", v)
	}
	page := read(t, filepath.Join(dir, "manifests", "index.html"))
	for _, want := range []string{"v9.0", "critical-assets/proxmox-iso/", "blob-9"} {
		if !strings.Contains(page, want) {
			t.Errorf("the stick's page does not say %q", want)
		}
	}
	if y := read(t, filepath.Join(dir, "manifests", "ledger.yaml")); !strings.Contains(y, `- "blob-9"`) || !strings.Contains(y, `version: "v9.0"`) {
		t.Errorf("the stick's ledger.yaml names neither file nor version:\n%s", y)
	}
}

func TestAHandCopyIsKnownByItsBytes(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	setShelfVersion(t, p, "proxmox-iso", "v8.2")
	rel := filepath.Join("critical-assets", "proxmox-iso", "blob")
	write(t, filepath.Join(dir, rel), read(t, filepath.Join(base, rel)))
	if _, err := p.Sweep(); err != nil {
		t.Fatal(err)
	}
	if v := versionOn(t, p, "proxmox-iso", "stick"); v != "v8.2" {
		t.Errorf("the same bytes copied by hand are recorded as %q", v)
	}
}

// The date a drive was brought up to date must not move because its list was
// rewritten, or a stale stick passes for a fresh one.
func TestOnlyACompletePlaceBringsADriveUpToDate(t *testing.T) {
	p, base := placePantry(t)
	addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	filled := func() time.Time {
		tg, _, err := p.Store.TargetByID("stick")
		if err != nil {
			t.Fatal(err)
		}
		return tg.FilledAt
	}
	if _, err := p.Replicate(); err != nil || !filled().IsZero() {
		t.Fatalf("writing the list counted as filling the drive (%v)", err)
	}
	hidden := filepath.Join(base, "aside")
	shelf := filepath.Join(base, "assets", "cheap-tarball")
	if err := os.Rename(shelf, hidden); err != nil {
		t.Fatal(err)
	}
	if place(t, p); !filled().IsZero() {
		t.Error("a run that left something out counted as filling the drive")
	}
	if err := os.Rename(hidden, shelf); err != nil {
		t.Fatal(err)
	}
	if place(t, p); filled().IsZero() {
		t.Error("a run that left nothing out did not count")
	}
}

func TestTheTopOfADriveSaysWhereToLook(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Labels: []string{"bootstrap"}})
	own := addMedium(t, p, "own", AddTargetOptions{Labels: []string{"bootstrap"}})
	write(t, filepath.Join(own, "README.txt"), "my notes")
	place(t, p)
	if got := read(t, filepath.Join(dir, "README.txt")); !strings.Contains(got, "manifests/index.html") {
		t.Errorf("%q", got)
	}
	if read(t, filepath.Join(own, "README.txt")) != "my notes" {
		t.Error("somebody's own README was replaced")
	}
}
