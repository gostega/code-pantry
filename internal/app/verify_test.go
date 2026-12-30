package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
)

// verifyPantry gives us an item whose bytes are on the shelf and hashed.
func verifyPantry(t *testing.T) (*Pantry, string, string) {
	t.Helper()
	base := t.TempDir()
	inv := filepath.Join(base, "inv.yaml")
	body := `assets:
  - name: proxmox-iso
    kind: iso
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    source:
      url: https://example.invalid/proxmox.iso
`
	if err := os.WriteFile(inv, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Open(Options{Base: base, InventoryPath: inv,
		ConfigPath: isolatedConfig(t), CreateDirs: true})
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
	dir := filepath.Join(base, "critical-assets", "proxmox-iso")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	blob := filepath.Join(dir, "proxmox.iso")
	if err := os.WriteFile(blob, []byte("the original bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	return p, base, blob
}

func cidFor(t *testing.T, p *Pantry, name string) string {
	t.Helper()
	cid, ok := p.Store.FindByName(name)
	if !ok {
		t.Fatalf("no ledger row for %q", name)
	}
	return cid
}

// AC #1. The baseline: re-read, compare, agree.
func TestVerifyRehashesAndAgrees(t *testing.T) {
	p, _, _ := verifyPantry(t)

	rep, err := p.Verify(context.Background(), VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Checked == 0 {
		t.Fatalf("nothing was checked: %+v", rep)
	}
	if rep.OK != rep.Checked || len(rep.Bad) != 0 {
		t.Errorf("untouched bytes should verify clean: %+v", rep)
	}

	// The outcome is recorded, so the next run can skip it.
	pr, ok := p.Store.PresenceAt(cidFor(t, p, "proxmox-iso"), p.LocalTargetID)
	if !ok {
		t.Fatal("no presence row")
	}
	if pr.VerifyResult != ledger.VerifyOK || pr.VerifiedAt.IsZero() {
		t.Errorf("the verification should be recorded: %+v", pr)
	}
}

// AC #4, and the one that matters most. A mismatch is reported loudly, the
// ledger keeps what it recorded, and nothing is re-fetched or repaired.
func TestAMismatchIsReportedAndNeverRepaired(t *testing.T) {
	p, _, blob := verifyPantry(t)

	cid := cidFor(t, p, "proxmox-iso")
	before, _ := p.Store.PresenceAt(cid, p.LocalTargetID)
	if before.SHA256 == "" {
		t.Fatal("expected a recorded checksum to compare against")
	}

	// Rot the bytes, keeping the length so nothing else notices.
	if err := os.WriteFile(blob, []byte("the corrupted byte"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := p.Verify(context.Background(), VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Bad) != 1 {
		t.Fatalf("expected one discrepancy, got %+v", rep)
	}
	d := rep.Bad[0]
	if d.Result != ledger.VerifyMismatch {
		t.Errorf("expected a mismatch, got %q", d.Result)
	}
	if d.Recorded == d.Found || d.Found == "" {
		t.Errorf("both checksums should be reported and differ: %+v", d)
	}

	// THE RULE: the ledger keeps what it recorded. Overwriting it with what is
	// on the disk now would turn "these bytes changed" into "these bytes are
	// fine", destroying the only evidence that anything happened.
	after, _ := p.Store.PresenceAt(cid, p.LocalTargetID)
	if after.SHA256 != before.SHA256 {
		t.Errorf("verify must not update the recorded checksum: %q became %q",
			before.SHA256, after.SHA256)
	}
	if after.VerifyResult != ledger.VerifyMismatch {
		t.Errorf("the mismatch should be recorded, got %q", after.VerifyResult)
	}

	// And nothing was re-downloaded: the bytes on disk are still the bad ones.
	got, err := os.ReadFile(blob)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "the corrupted byte" {
		t.Error("verify repaired the file — it must never do that")
	}
}

// A known-bad copy stays on the list until it is not bad. One that fell off the
// schedule is one you stop being told about.
func TestAKnownBadCopyIsAlwaysDue(t *testing.T) {
	c := ledger.Presence{VerifiedAt: time.Now().UTC(), VerifyResult: ledger.VerifyMismatch}
	if !dueForVerify(c, model.FullyRecoverable, time.Now().UTC()) {
		t.Error("a copy that failed last time must keep being checked")
	}
	ok := ledger.Presence{VerifiedAt: time.Now().UTC(), VerifyResult: ledger.VerifyOK}
	if dueForVerify(ok, model.FullyRecoverable, time.Now().UTC()) {
		t.Error("a clean disposable copy is not due again immediately")
	}
}

// AC #3. Scrutiny is spent where losing the bytes would hurt.
func TestIrreplaceableItemsAreVerifiedMoreOften(t *testing.T) {
	protect := VerifyInterval(model.NotRecoverable)
	unknown := VerifyInterval(model.RecoverabilityUnknown)
	cheap := VerifyInterval(model.FullyRecoverable)

	if !(protect < unknown && unknown < cheap) {
		t.Errorf("intervals should widen as things get more replaceable: %v %v %v",
			protect, unknown, cheap)
	}

	// And the schedule actually gates a pass.
	now := time.Now().UTC()
	recent := ledger.Presence{VerifiedAt: now.Add(-10 * 24 * time.Hour), VerifyResult: ledger.VerifyOK}
	if !dueForVerify(recent, model.NotRecoverable, now) {
		t.Error("an irreplaceable item checked 10 days ago is due again")
	}
	if dueForVerify(recent, model.FullyRecoverable, now) {
		t.Error("a disposable item checked 10 days ago is not")
	}
	// Never checked is always due, whatever it is.
	if !dueForVerify(ledger.Presence{}, model.FullyRecoverable, now) {
		t.Error("something never verified is always due")
	}
}

// AC #2. --deep ignores both the tier schedule and the hash limit.
func TestDeepIgnoresTheScheduleAndTheHashLimit(t *testing.T) {
	p, _, _ := verifyPantry(t)

	// Verify once so everything is freshly checked and nothing is due.
	if _, err := p.Verify(context.Background(), VerifyOptions{}); err != nil {
		t.Fatal(err)
	}
	rep, err := p.Verify(context.Background(), VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Checked != 0 {
		t.Errorf("a second immediate pass should find nothing due, checked %d", rep.Checked)
	}

	// Deep checks it anyway.
	if rep, err = p.Verify(context.Background(), VerifyOptions{Deep: true}); err != nil {
		t.Fatal(err)
	}
	if rep.Checked == 0 {
		t.Error("--deep must check regardless of the schedule")
	}

	// And regardless of the hash limit: set it below the file size and a
	// normal pass skips, deep does not.
	p.Settings.Scan.HashLimitBytes = 1
	if rep, err = p.Verify(context.Background(), VerifyOptions{}); err != nil {
		t.Fatal(err)
	}
	if rep.Checked != 0 {
		t.Error("a file over the hash limit should be skipped by a normal pass")
	}
	var told bool
	for r := range rep.SkipReason {
		if strings.Contains(r, "--deep") {
			told = true
		}
	}
	if !told {
		t.Errorf("the skip reason should point at --deep: %+v", rep.SkipReason)
	}
	if rep, err = p.Verify(context.Background(), VerifyOptions{Deep: true}); err != nil {
		t.Fatal(err)
	}
	if rep.Checked == 0 {
		t.Error("--deep must ignore the hash limit")
	}
}

// Gone entirely is MISSING; still there but emptied out is a MISMATCH. Different
// words for different problems: one says the ledger points at nothing, the other
// says it points at something that is no longer what it was — and the second is
// the one that means a copy elsewhere might be the only good one left.
func TestGoneIsMissingAndEmptiedIsMismatch(t *testing.T) {
	p, _, blob := verifyPantry(t)

	// A raw item is a DIRECTORY of files. Emptying it leaves the item present
	// and wrong.
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	rep, err := p.Verify(context.Background(), VerifyOptions{Deep: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Bad) != 1 || rep.Bad[0].Result != ledger.VerifyMismatch {
		t.Fatalf("an emptied item directory is a mismatch, got %+v", rep.Bad)
	}

	// Removing the directory itself is missing.
	if err := os.RemoveAll(filepath.Dir(blob)); err != nil {
		t.Fatal(err)
	}
	if rep, err = p.Verify(context.Background(), VerifyOptions{Deep: true}); err != nil {
		t.Fatal(err)
	}
	if len(rep.Bad) != 1 || rep.Bad[0].Result != ledger.VerifyMissing {
		t.Errorf("expected one missing, got %+v", rep.Bad)
	}
}

// AGENTS.md principle 3 again, from the verify side: an unplugged medium is
// skipped, never reported as a problem.
func TestAnOfflineMediumIsSkippedNotFailed(t *testing.T) {
	p, _, _ := verifyPantry(t)

	// A second medium holding a copy, then unplugged.
	medium := t.TempDir()
	if _, err := p.AddTarget(medium, AddTargetOptions{ID: "in-a-drawer"}); err != nil {
		t.Fatal(err)
	}
	cid := cidFor(t, p, "proxmox-iso")
	if err := p.Store.RecordPresence(ledger.Presence{
		CID: cid, TargetID: "in-a-drawer", Path: "critical-assets/proxmox-iso",
		SizeBytes: 18, SHA256: "deadbeef",
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(medium); err != nil {
		t.Fatal(err)
	}

	rep, err := p.Verify(context.Background(), VerifyOptions{Deep: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range rep.Bad {
		if d.TargetID == "in-a-drawer" {
			t.Errorf("an unplugged medium must not produce a discrepancy: %+v", d)
		}
	}
	if rep.Skipped == 0 {
		t.Error("it should have been counted as skipped")
	}
	// ...and its recorded state is untouched.
	pr, ok := p.Store.PresenceAt(cid, "in-a-drawer")
	if !ok || pr.SHA256 != "deadbeef" {
		t.Errorf("the offline copy's record changed: %+v", pr)
	}
}

// Worst first, so stopping a long run half way has still checked the things you
// would most hate to lose.
func TestTheWorstThingsAreCheckedFirst(t *testing.T) {
	base := t.TempDir()
	inv := filepath.Join(base, "inv.yaml")
	body := `assets:
  - name: cheap-thing
    kind: archive
    driver: raw
    storage_class: assets
    recoverability: fully_recoverable_offline
    source: {url: "https://example.invalid/a"}
  - name: precious-thing
    kind: iso
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    source: {url: "https://example.invalid/b"}
`
	if err := os.WriteFile(inv, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Open(Options{Base: base, InventoryPath: inv,
		ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Reconcile(); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ cls, name string }{
		{"assets", "cheap-thing"}, {"critical-assets", "precious-thing"},
	} {
		d := filepath.Join(base, x.cls, x.name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "blob"), []byte(x.name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}

	var order []string
	if _, err := p.Verify(context.Background(), VerifyOptions{Deep: true, Progress: func(_, _ int, name string, _ int64) {
		order = append(order, name)
	}}); err != nil {
		t.Fatal(err)
	}
	if len(order) < 2 {
		t.Fatalf("expected both items checked, got %v", order)
	}
	if order[0] != "precious-thing" {
		t.Errorf("the irreplaceable item should be checked first, got %v", order)
	}
}

// AC #5. A long run must report progress, or it is indistinguishable from a
// wedged one.
func TestProgressIsReportedForEveryCopy(t *testing.T) {
	p, _, _ := verifyPantry(t)
	var calls int
	var sawTotal int
	rep, err := p.Verify(context.Background(), VerifyOptions{Deep: true, Progress: func(done, total int, _ string, _ int64) {
		calls++
		sawTotal = total
		if done > total {
			t.Errorf("progress went past the end: %d/%d", done, total)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if calls != rep.Checked || calls == 0 {
		t.Errorf("expected one progress call per copy, got %d for %d checked", calls, rep.Checked)
	}
	if sawTotal != rep.Checked {
		t.Errorf("progress should know the total up front: %d vs %d", sawTotal, rep.Checked)
	}
}
