package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/target"
)

// A pantry with one curated asset, plus a second medium holding a copy of it.
func pantryWithMedium(t *testing.T) (*Pantry, string, string, string) {
	t.Helper()
	base := t.TempDir()
	inv := filepath.Join(base, "inv.yaml")
	body := `assets:
  - name: proxmox-iso
    kind: asset
    driver: raw
    storage_class: critical-assets
    recoverability: not_recoverable_offline
    source:
      url: https://example.invalid/proxmox.iso
`
	if err := os.WriteFile(inv, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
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

	medium := t.TempDir()
	if _, err := p.AddTarget(medium, AddTargetOptions{ID: "flashusb-a", Label: "blue Sandisk"}); err != nil {
		t.Fatal(err)
	}

	rel := filepath.Join("critical-assets", "proxmox-iso")
	full := filepath.Join(medium, rel)
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(full, "proxmox.iso"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	return p, base, medium, rel
}

func cidOf(t *testing.T, p *Pantry, name string) string {
	t.Helper()
	cid, ok := p.Store.FindByName(name)
	if !ok {
		t.Fatalf("no ledger row for %q", name)
	}
	return cid
}

// AC #1. Presence is recorded against the medium's OWN id, from its marker —
// not against a single implicit local target.
func TestSweepRecordsPresenceAgainstTheTargetsOwnID(t *testing.T) {
	p, _, _, rel := pantryWithMedium(t)

	res, err := p.Sweep()
	if err != nil {
		t.Fatal(err)
	}
	if res.Confirmed == 0 {
		t.Fatalf("nothing was confirmed: %+v", res)
	}
	pr, ok := p.Store.PresenceAt(cidOf(t, p, "proxmox-iso"), "flashusb-a")
	if !ok {
		t.Fatal("the copy on the medium was not recorded against flashusb-a")
	}
	if pr.Path != rel {
		t.Errorf("recorded path %q, want %q", pr.Path, rel)
	}
	if pr.SizeBytes == 0 {
		t.Error("presence should record the size actually found")
	}
}

// AC #2 and AC #3, and AGENTS.md principle 3. This is the test the whole media
// model rests on: unplugging a drive must change nothing about what the ledger
// believes is on it.
func TestOfflineMediumIsSkippedAndItsPresenceSurvives(t *testing.T) {
	p, _, medium, _ := pantryWithMedium(t)

	if _, err := p.Sweep(); err != nil {
		t.Fatal(err)
	}
	cid := cidOf(t, p, "proxmox-iso")
	before, ok := p.Store.PresenceAt(cid, "flashusb-a")
	if !ok {
		t.Fatal("expected a recorded copy before unplugging")
	}

	// Unplug it: the marker goes, and so do the bytes as far as this machine
	// is concerned. Both are gone for exactly the same reason.
	if err := os.RemoveAll(medium); err != nil {
		t.Fatal(err)
	}

	res, err := p.Sweep()
	if err != nil {
		t.Fatal(err)
	}
	if res.Forgotten != 0 {
		t.Errorf("an unreachable medium must never clear a copy, cleared %d", res.Forgotten)
	}
	if len(res.Skipped) == 0 {
		t.Error("an unreachable medium must be reported as skipped, not scanned")
	}
	for _, id := range res.Checked {
		if id == "flashusb-a" {
			t.Error("an unreachable medium must not be counted as checked")
		}
	}

	after, ok := p.Store.PresenceAt(cid, "flashusb-a")
	if !ok {
		t.Fatal("the copy on the unplugged medium was forgotten — absent is not missing")
	}
	if after.SizeBytes != before.SizeBytes || after.Path != before.Path {
		t.Errorf("the recorded copy changed while the medium was away: %+v vs %+v", after, before)
	}

	// And it must read as held, not as a deficit.
	rows, _, err := p.Rows()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Name != "proxmox-iso" {
			continue
		}
		if !r.PresentSomewhere() {
			t.Error("an item on an unplugged drive is still held")
		}
		if r.PresentOnline() {
			t.Error("it is not reachable right now, though")
		}
	}
}

// AC #5. The one case that clears a copy: the medium is in front of us and the
// bytes are not on it.
func TestDeletingFromAnOnlineMediumClearsThatCopy(t *testing.T) {
	p, _, medium, rel := pantryWithMedium(t)

	if _, err := p.Sweep(); err != nil {
		t.Fatal(err)
	}
	cid := cidOf(t, p, "proxmox-iso")
	if _, ok := p.Store.PresenceAt(cid, "flashusb-a"); !ok {
		t.Fatal("expected a recorded copy")
	}

	// Delete the bytes but leave the medium attached and marked.
	if err := os.RemoveAll(filepath.Join(medium, rel)); err != nil {
		t.Fatal(err)
	}
	if !target.IsMarked(medium) {
		t.Fatal("the medium should still be a target")
	}

	res, err := p.Sweep()
	if err != nil {
		t.Fatal(err)
	}
	if res.Forgotten != 1 {
		t.Errorf("expected one copy cleared, got %d (%+v)", res.Forgotten, res)
	}
	if _, ok := p.Store.PresenceAt(cid, "flashusb-a"); ok {
		t.Error("a file deleted from an attached medium must clear that copy")
	}
}

// AC #5 for the pantry itself, which Scan covers rather than Sweep.
func TestDeletingFromThePantryClearsItsCopy(t *testing.T) {
	p, base, _, _ := pantryWithMedium(t)

	dir := filepath.Join(base, "critical-assets", "proxmox-iso")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "proxmox.iso"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	cid := cidOf(t, p, "proxmox-iso")
	if _, ok := p.Store.PresenceAt(cid, p.LocalTargetID); !ok {
		t.Fatal("expected the pantry's own copy to be recorded")
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	res, err := p.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if res.Forgotten != 1 {
		t.Errorf("expected one copy cleared from the pantry, got %d", res.Forgotten)
	}
	if _, ok := p.Store.PresenceAt(cid, p.LocalTargetID); ok {
		t.Error("a file deleted from the pantry must clear its copy")
	}
}

// A path from the ledger is still checked for containment before it is joined
// onto a medium's root. A ledger is a file, and files travel.
func TestPresencePathsCannotEscapeTheMediumRoot(t *testing.T) {
	for _, rel := range []string{"../../etc/passwd", "/etc/passwd", "a/../../b"} {
		if _, ok := containedJoin("/mnt/medium", rel); ok {
			t.Errorf("%q should not resolve inside /mnt/medium", rel)
		}
	}
	for _, rel := range []string{"assets/thing", "critical-assets/x/y"} {
		if _, ok := containedJoin("/mnt/medium", rel); !ok {
			t.Errorf("%q should be allowed", rel)
		}
	}
}

// An unreadable path is not an absent one. Treating a permission error as
// "gone" would clear copies off a medium that still holds them.
func TestUnreadableIsNotAbsent(t *testing.T) {
	p, _, medium, rel := pantryWithMedium(t)
	if _, err := p.Sweep(); err != nil {
		t.Fatal(err)
	}
	cid := cidOf(t, p, "proxmox-iso")

	parent := filepath.Dir(filepath.Join(medium, rel))
	if err := os.Chmod(parent, 0o000); err != nil {
		t.Skip("cannot drop permissions here")
	}
	t.Cleanup(func() { os.Chmod(parent, 0o755) })
	if _, err := os.Stat(filepath.Join(medium, rel)); err == nil {
		t.Skip("running as a user that ignores permissions")
	}

	res, err := p.Sweep()
	if err != nil {
		t.Fatal(err)
	}
	if res.Forgotten != 0 {
		t.Error("an unreadable path must not be treated as a deleted one")
	}
	if _, ok := p.Store.PresenceAt(cid, "flashusb-a"); !ok {
		t.Error("the copy must survive a permission error")
	}
	if len(res.Errors) == 0 {
		t.Error("the failure should be reported, not swallowed")
	}
}

var _ = ledger.Presence{}
