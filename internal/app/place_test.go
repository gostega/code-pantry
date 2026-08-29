package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/target"
)

const placeInventory = `assets:
  - name: proxmox-iso
    kind: iso
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    bootstrap_role: essential
    labels: [bootstrap]
    source:
      url: https://example.invalid/proxmox.iso
  - name: huge-model
    kind: model
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    source:
      url: https://example.invalid/weights.bin
  - name: cheap-tarball
    kind: archive
    driver: raw
    storage_class: assets
    recoverability: fully_recoverable_offline
    source:
      url: https://example.invalid/thing.tar
`

// placePantry builds a pantry whose three items have real sizes in the ledger,
// because rules over `size` need fact rather than intent.
func placePantry(t *testing.T) (*Pantry, string) {
	t.Helper()
	base := t.TempDir()
	inv := filepath.Join(base, "inv.yaml")
	if err := os.WriteFile(inv, []byte(placeInventory), 0o644); err != nil {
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

	// Give them sizes on the shelf: 1 MiB, 64 MiB, 1 MiB.
	put := func(class, name string, n int) {
		dir := filepath.Join(base, class, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "blob"), make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("critical-assets", "proxmox-iso", 1<<20)
	put("critical-assets", "huge-model", 64<<20)
	put("assets", "cheap-tarball", 1<<20)
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	return p, base
}

func addMedium(t *testing.T, p *Pantry, id string, opts AddTargetOptions) string {
	t.Helper()
	dir := t.TempDir()
	opts.ID = id
	if _, err := p.AddTarget(dir, opts); err != nil {
		t.Fatal(err)
	}
	return dir
}

func wantsFor(pl Plan, targetID string) map[string]Want {
	out := map[string]Want{}
	for _, w := range pl.Wants {
		if w.TargetID == targetID {
			out[w.Item] = w
		}
	}
	return out
}

// AC #1 through the whole stack: a rule on the medium selects items by their
// real fields and real sizes.
func TestRuleOnAMediumSelectsItems(t *testing.T) {
	p, _ := placePantry(t)
	addMedium(t, p, "small-critical", AddTargetOptions{
		Where: "recoverability == not_recoverable_offline && size < 5M",
	})

	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	got := wantsFor(pl, "small-critical")
	if _, ok := got["proxmox-iso"]; !ok {
		t.Error("the 1 MiB irreplaceable item should be selected")
	}
	if _, ok := got["huge-model"]; ok {
		t.Error("the 64 MiB item is over the size limit")
	}
	if _, ok := got["cheap-tarball"]; ok {
		t.Error("a fully recoverable item does not match this rule")
	}
	if r := got["proxmox-iso"].Reason; !strings.HasPrefix(r, "rule:") {
		t.Errorf("the plan should say the rule chose it, got %q", r)
	}
}

// Labels and rules compose: either is sufficient.
func TestLabelsAndRulesCompose(t *testing.T) {
	p, _ := placePantry(t)
	addMedium(t, p, "by-label", AddTargetOptions{Labels: []string{"bootstrap"}})

	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	got := wantsFor(pl, "by-label")
	if w, ok := got["proxmox-iso"]; !ok {
		t.Error("the labelled item should be selected")
	} else if w.Reason != "label bootstrap" {
		t.Errorf("the plan should name the label, got %q", w.Reason)
	}
	if len(got) != 1 {
		t.Errorf("only the labelled item should be selected, got %v", got)
	}
}

// AC #2, end to end: a broken rule stops the marker being read at all, rather
// than leaving a medium that looks configured and accepts nothing.
func TestABrokenRuleIsRefusedWhenTheMarkerIsRead(t *testing.T) {
	dir := t.TempDir()
	body := "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: broken\naccepts:\n  where: \"recoverabilty == unknown\"\n"
	if err := os.WriteFile(target.MarkerPath(dir), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := target.Read(dir)
	if err == nil {
		t.Fatal("a marker with an unparseable rule must be refused")
	}
	if !strings.Contains(err.Error(), "unknown field") {
		t.Errorf("the error should say what is wrong with the rule: %v", err)
	}
}

// AC #4. A pin applies whether or not the medium's policy would have taken it.
func TestPinOverridesPolicy(t *testing.T) {
	base := t.TempDir()
	inv := filepath.Join(base, "inv.yaml")
	body := `assets:
  - name: precious
    kind: file
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    pin: [go-bag]
    source:
      url: https://example.invalid/x
`
	if err := os.WriteFile(inv, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t), CreateDirs: true})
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

	// A medium whose policy accepts nothing at all.
	addMedium(t, p, "go-bag", AddTargetOptions{})

	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	got := wantsFor(pl, "go-bag")
	w, ok := got["precious"]
	if !ok {
		t.Fatal("a pin must place the item even where policy would not")
	}
	if w.Reason != "pinned" {
		t.Errorf("the plan should say it was pinned, got %q", w.Reason)
	}
}

// A pin naming a medium nobody has configured is a copy you believe you have.
func TestPinToAnUnknownMediumIsReportedLoudly(t *testing.T) {
	base := t.TempDir()
	inv := filepath.Join(base, "inv.yaml")
	body := `assets:
  - name: precious
    kind: file
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    pin: [never-configured]
    source:
      url: https://example.invalid/x
`
	if err := os.WriteFile(inv, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t), CreateDirs: true})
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
	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Problems) == 0 {
		t.Fatal("a pin to an unconfigured medium must be reported")
	}
	if !strings.Contains(pl.Problems[0], "never-configured") {
		t.Errorf("the problem should name the medium: %q", pl.Problems[0])
	}
}

// AC #3. copies: N is satisfied by any N distinct media, and short of that it
// is reported as a configuration gap rather than as work to schedule.
func TestCopiesIsSatisfiedByAnyNDistinctMedia(t *testing.T) {
	base := t.TempDir()
	inv := filepath.Join(base, "inv.yaml")
	body := `assets:
  - name: precious
    kind: file
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    labels: [keepme]
    copies: 3
    source:
      url: https://example.invalid/x
`
	if err := os.WriteFile(inv, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t), CreateDirs: true})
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

	// One accepting medium: three copies asked for, two available (it and the
	// pantry would hold it — but the pantry has no bytes yet, so one).
	addMedium(t, p, "one", AddTargetOptions{Labels: []string{"keepme"}})
	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Shortfalls) != 1 {
		t.Fatalf("expected a shortfall with one medium, got %+v", pl.Shortfalls)
	}
	if pl.Shortfalls[0].Want != 3 {
		t.Errorf("the shortfall should carry the number asked for: %+v", pl.Shortfalls[0])
	}

	// Three accepting media: satisfied, and no medium is special.
	addMedium(t, p, "two", AddTargetOptions{Labels: []string{"keepme"}})
	addMedium(t, p, "three", AddTargetOptions{Labels: []string{"keepme"}})
	pl, err = p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Shortfalls) != 0 {
		t.Errorf("three accepting media satisfy copies: 3, got %+v", pl.Shortfalls)
	}
	n := 0
	for _, w := range pl.Wants {
		if w.Item == "precious" {
			n++
		}
	}
	if n != 3 {
		t.Errorf("expected the item planned onto 3 media, got %d", n)
	}
}

// AC #5. An unattached medium never produces a deficit.
func TestOfflineMediumProducesNoDeficit(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "in-a-drawer", AddTargetOptions{Labels: []string{"bootstrap"}})

	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Deficits()) == 0 {
		t.Fatal("an attached medium missing its items is a deficit")
	}

	// Unplug it.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	pl, err = p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range pl.Deficits() {
		if d.TargetID == "in-a-drawer" {
			t.Error("an unattached medium must never produce a deficit")
		}
	}
}

// AIID08 / ADR-0011: manifests/ is never a removal candidate, at any policy.
// Without this a hard mirror deletes the manifests it has just written.
func TestManifestsAreNeverAnExtra(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "armed", AddTargetOptions{
		Fill: target.FillMirror, MirrorPolicy: target.MirrorHard, Mode: target.ModeAuto,
	})
	_ = dir

	// Pretend replication has already put a snapshot there.
	if err := p.Store.RecordPresence(ledgerPresence("some-cid", "armed", "manifests/ledger.yaml", 2048)); err != nil {
		t.Fatal(err)
	}
	// ...and something that genuinely is an extra.
	if err := p.Store.RecordPresence(ledgerPresence("other-cid", "armed", "assets/stray", 4096)); err != nil {
		t.Fatal(err)
	}

	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range pl.Extras {
		if strings.HasPrefix(e.RelPath, "manifests") {
			t.Errorf("manifests/ must never be a removal candidate: %+v", e)
		}
	}
	var sawStray bool
	for _, e := range pl.Extras {
		if e.RelPath == "assets/stray" {
			sawStray = true
			if !e.WouldRemove {
				t.Error("an armed hard mirror would remove a genuine extra")
			}
		}
	}
	if !sawStray {
		t.Error("a genuine extra should still be reported")
	}
}

// A soft mirror flags extras and never removes them.
func TestSoftMirrorNeverRemoves(t *testing.T) {
	p, _ := placePantry(t)
	addMedium(t, p, "soft", AddTargetOptions{Fill: target.FillMirror, MirrorPolicy: target.MirrorSoft})
	if err := p.Store.RecordPresence(ledgerPresence("stray-cid", "soft", "assets/stray", 4096)); err != nil {
		t.Fatal(err)
	}
	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range pl.Extras {
		if e.TargetID == "soft" && e.WouldRemove {
			t.Error("a soft mirror flags extras and never removes them")
		}
	}
}

// AC #6. Planning is planning: it must not move, delete or write a byte.
func TestPlanChangesNothingOnDisk(t *testing.T) {
	p, base := placePantry(t)
	dir := addMedium(t, p, "medium", AddTargetOptions{Labels: []string{"bootstrap"}})

	before := treeOf(t, dir)
	baseBefore := treeOf(t, filepath.Join(base, "critical-assets"))

	if _, err := p.Plan(); err != nil {
		t.Fatal(err)
	}

	if got := treeOf(t, dir); got != before {
		t.Errorf("planning touched the medium:\n%s\nvs\n%s", got, before)
	}
	if got := treeOf(t, filepath.Join(base, "critical-assets")); got != baseBefore {
		t.Error("planning touched the pantry")
	}
}

func treeOf(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		b.WriteString(rel)
		if !info.IsDir() {
			b.WriteString(" ")
			b.WriteString(info.Mode().String())
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func ledgerPresence(cid, targetID, path string, size int64) ledger.Presence {
	return ledger.Presence{CID: cid, TargetID: targetID, Path: path, SizeBytes: size}
}
