package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gostega/code-pantry/internal/target"
)

// TASK-28 AC #3: free space and capacity are measured, never inferred from
// what the ledger happens to know.
func TestSpacesMeasureTheAttachedMedium(t *testing.T) {
	p := pantry(t, "")
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}

	spaces, err := p.Spaces()
	if err != nil {
		t.Fatal(err)
	}
	var local *DeviceSpace
	for i := range spaces {
		if spaces[i].TargetID == p.LocalTargetID {
			local = &spaces[i]
		}
	}
	if local == nil {
		t.Fatal("the pantry's own medium should appear in Spaces()")
	}
	if !local.Online {
		t.Error("the pantry base is attached by definition")
	}
	// No assumptions about how big the filesystem is — CI mounts small ones —
	// only that the figures are real and coherent.
	if local.CapacityBytes <= 0 {
		t.Errorf("capacity must be measured, got %d", local.CapacityBytes)
	}
	if local.FreeBytes < 0 || local.FreeBytes > local.CapacityBytes {
		t.Errorf("free %d must fit inside capacity %d", local.FreeBytes, local.CapacityBytes)
	}
	if local.Measured.IsZero() {
		t.Error("a measured medium must carry the time it was measured")
	}
	if local.OutsideBytes < 0 {
		t.Error("with capacity measured, outside-the-pantry must be computable")
	}
}

// TASK-28 AC #6: an offline medium shows its last-known figures with the date,
// never a zero — absent is not missing.
func TestOfflineMediumKeepsLastKnownSpaceFigures(t *testing.T) {
	p := pantry(t, "")
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	m, err := p.AddTarget(root, AddTargetOptions{ID: "flashusb-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Spaces(); err != nil { // measures it while attached
		t.Fatal(err)
	}

	// Unplug it: the marker is gone from the path the ledger remembers.
	if err := os.Remove(filepath.Join(root, target.MarkerName)); err != nil {
		t.Fatal(err)
	}

	spaces, err := p.Spaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range spaces {
		if d.TargetID != m.ID {
			continue
		}
		if d.Online {
			t.Fatal("the medium should read offline once its marker is unreachable")
		}
		if d.CapacityBytes <= 0 || d.Measured.IsZero() {
			t.Errorf("offline figures must be last-known with a date, got capacity=%d measured=%v",
				d.CapacityBytes, d.Measured)
		}
		return
	}
	t.Fatal("the offline medium should still be listed")
}

// The bands follow what has been decided about each item: unreviewed bytes are
// WAITING ON YOU, and bytes nobody could remake are PROTECT.
func TestSpaceBandsFollowTheReviewState(t *testing.T) {
	p := pantry(t, `assets:
  - name: precious
    kind: iso
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    source:
      url: https://example.invalid/p.iso
`)
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Reconcile(); err != nil {
		t.Fatal(err)
	}

	// The curated item's bytes, plus a stranger the scan will discover.
	dir := filepath.Join(p.Settings.Base, "critical-assets", "precious")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "precious.iso"), make([]byte, 2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	junk := filepath.Join(p.Settings.Base, "assets", "mystery")
	if err := os.MkdirAll(junk, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(junk, "blob.bin"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}

	spaces, err := p.Spaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range spaces {
		if d.TargetID != p.LocalTargetID {
			continue
		}
		if d.Protect.Items != 1 || d.Protect.Bytes < 2<<20 {
			t.Errorf("the not_recoverable item belongs in PROTECT, got %+v", d.Protect)
		}
		if d.Waiting.Items != 1 || d.NeverReviewed != 1 {
			t.Errorf("the discovery belongs in WAITING ON YOU as never-reviewed, got %+v (never=%d)",
				d.Waiting, d.NeverReviewed)
		}
		if d.SoleItems < 2 {
			t.Errorf("both items exist on no other medium, got sole=%d", d.SoleItems)
		}
		return
	}
	t.Fatal("no local medium in Spaces()")
}

// TASK-29 AC #7/#14: nothing about the preview blocks, gates or prompts the
// execute paths — it only reads. Asserted structurally: PreviewAttach on an
// offline medium returns an empty preview rather than an error, and a preview
// against the attached pantry names copy-on work without doing any of it.
func TestPreviewReadsAndNeverActs(t *testing.T) {
	p := pantry(t, "")
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}

	pv, err := p.PreviewAttach("no-such-medium")
	if err != nil {
		t.Fatalf("previewing an absent medium must be an empty answer, not an error: %v", err)
	}
	if pv.Online {
		t.Error("an unknown medium cannot read as online")
	}

	root := t.TempDir()
	if _, err := p.AddTarget(root, AddTargetOptions{ID: "preview-me"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	pv, err = p.PreviewAttach("preview-me")
	if err != nil {
		t.Fatal(err)
	}
	if !pv.Online {
		t.Error("an attached medium should preview as online")
	}
	if pv.FreeBefore <= 0 {
		t.Error("the preview should carry measured free space for an attached medium")
	}
	after, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Error("a preview wrote to the medium — it must only read")
	}
}
