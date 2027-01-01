package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/model"
)

// ADR-0003, AGENTS.md principle 1: there must be no way to write
// inventory.yaml. This is the structural guarantee, checked structurally.
//
// settings.go DOES marshal, and legitimately: settings are preferences about
// behaviour, not a decision record with prose reasons in it, so nothing is lost
// when the tool rewrites them. config.go is the file that holds the curated
// inventory's types, and it is the one that must never learn to serialise.
// Keeping the allowance to a named file rather than dropping the check is the
// point — a marshaller appearing in a third file still fails.
func TestNothingMarshalsTheCuratedInventory(t *testing.T) {
	const mayMarshalSettings = "./settings.go"

	out, _ := exec.Command("grep", "-rn", "-e", "yaml.Marshal", "-e", "yaml.NewEncoder", ".").Output()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" || strings.Contains(line, "_test.go") {
			continue
		}
		file, _, _ := strings.Cut(line, ":")
		if file != mayMarshalSettings {
			t.Errorf("config must never serialise the curated inventory (ADR-0003): %s", line)
			continue
		}
		// Even in settings.go, what is marshalled must be settings. An
		// Inventory reaching an encoder through this door would satisfy the
		// filename check and break the principle.
		for _, forbidden := range []string{"Inventory", "inv", "Item", "Repos", "Assets"} {
			if strings.Contains(line, forbidden) {
				t.Errorf("settings.go may marshal Settings and nothing else (ADR-0003): %s", line)
			}
		}
	}
}

// The other half of the same guarantee: no method may make an Inventory
// self-serialising behind the package's back.
func TestInventoryHasNoMarshaller(t *testing.T) {
	var inv any = &Inventory{}
	if _, ok := inv.(interface{ MarshalYAML() (any, error) }); ok {
		t.Error("Inventory must not implement MarshalYAML (ADR-0003)")
	}
	var it any = &model.Item{}
	if _, ok := it.(interface{ MarshalYAML() (any, error) }); ok {
		t.Error("model.Item must not implement MarshalYAML (ADR-0003)")
	}
}

func TestLoadInventoryReadsTheRealRepoFile(t *testing.T) {
	// The actual inventory.yaml in this repo is the fixture that matters: if
	// the loader cannot read the maintainer's curated file, nothing else is worth much.
	path := filepath.Join("..", "..", "inventory.yaml")
	if _, err := os.Stat(path); err != nil {
		t.Skip("no inventory.yaml at repo root")
	}
	inv, err := LoadInventory(path)
	if err != nil {
		t.Fatalf("cannot load the repo's own inventory.yaml: %v", err)
	}
	items := inv.Items()
	if len(items) == 0 {
		t.Fatal("expected the curated inventory to contain items")
	}
	for _, e := range inv.Mistakes() {
		t.Errorf("repo inventory.yaml does not validate: %v", e)
	}
	// Every item must come out with a cid and a resolved class, since the
	// hand-written file carries neither.
	for _, it := range items {
		if it.CID == "" {
			t.Errorf("item %q got no cid", it.Name)
		}
		if err := it.StorageClass.Valid(); err != nil {
			t.Errorf("item %q: %v", it.Name, err)
		}
	}
}

// The example the README's quick start copies must load and validate, or the
// first thing a new user does fails.
func TestTheExampleInventoryLoads(t *testing.T) {
	inv, err := LoadInventory(filepath.Join("..", "..", "examples", "inventory.yaml"))
	if err != nil {
		t.Fatalf("examples/inventory.yaml does not load: %v", err)
	}
	if len(inv.Items()) < 2 {
		t.Fatalf("expected a git item and a raw item, got %d items", len(inv.Items()))
	}
	for _, e := range inv.Mistakes() {
		t.Errorf("examples/inventory.yaml does not validate: %v", e)
	}
}

func TestUnknownFieldIsAnError(t *testing.T) {
	// A typo'd key in the file that decides what survives a disk squeeze must
	// not be silently discarded.
	dir := t.TempDir()
	p := filepath.Join(dir, "inv.yaml")
	os.WriteFile(p, []byte("repos:\n  - name: x\n    recoverabilty: unknown\n"), 0o644)
	if _, err := LoadInventory(p); err == nil {
		t.Fatal("a misspelled field must be rejected, not ignored")
	}
}

func TestIgnoreRuleRequiresAReason(t *testing.T) {
	if err := (IgnoreRule{Path: "/tmp/x"}).Validate(); err == nil {
		t.Error("an ignore with no reason is indistinguishable from an oversight")
	}
	if err := (IgnoreRule{Path: "/tmp/x", Reason: "test data"}).Validate(); err != nil {
		t.Errorf("a reasoned ignore must be accepted: %v", err)
	}
	if err := (IgnoreRule{Reason: "no target"}).Validate(); err == nil {
		t.Error("an ignore matching nothing must be rejected")
	}
}

func TestRootsResolveKeepsClassesSeparateOnOneDisk(t *testing.T) {
	r := Roots{}.Resolve("/mnt/data/code-pantry")
	if r.Source != "/mnt/data/code-pantry/source" ||
		r.Assets != "/mnt/data/code-pantry/assets" ||
		r.CriticalAssets != "/mnt/data/code-pantry/critical-assets" ||
		r.Manifests != "/mnt/data/code-pantry/manifests" {
		t.Fatalf("default layout is wrong: %+v", r)
	}
	// A configured root must survive, so critical assets can be repointed at a
	// portable drive without a data-model change.
	r2 := Roots{CriticalAssets: "/media/user/portable/critical"}.Resolve("/mnt/data/code-pantry")
	if r2.CriticalAssets != "/media/user/portable/critical" {
		t.Errorf("an explicit root must not be overwritten, got %q", r2.CriticalAssets)
	}
	if r2.Source != "/mnt/data/code-pantry/source" {
		t.Errorf("other roots should still default, got %q", r2.Source)
	}
}

func TestRootsForEachClass(t *testing.T) {
	r := Roots{}.Resolve("/p")
	for c, want := range map[model.StorageClass]string{
		model.ClassSource:   "/p/source",
		model.ClassAssets:   "/p/assets",
		model.ClassCritical: "/p/critical-assets",
	} {
		if got := r.For(c); got != want {
			t.Errorf("%s → %q, want %q", c, got, want)
		}
	}
	// Manifests must not be scanned for content, or the ledger discovers itself.
	for _, p := range r.Content() {
		if p == r.Manifests {
			t.Error("manifests must not be a content root")
		}
	}
}

func TestMissingSettingsIsNormal(t *testing.T) {
	s, err := LoadSettings(filepath.Join(t.TempDir(), "absent.yaml"))
	if err != nil {
		t.Fatalf("a missing settings file must not be an error: %v", err)
	}
	if s.Audit.Mode != "report" {
		t.Errorf("default audit mode must be report, got %q", s.Audit.Mode)
	}
	if s.Placement.IncludeDependencies {
		t.Error("include_dependencies must default false")
	}
}

func TestSettingsDefaultsAreTheDocumentedOnes(t *testing.T) {
	d := Defaults()
	if d.Audit.OnUnmetRequirement != "register" {
		t.Errorf("on_unmet_requirement default = %q, spec says register", d.Audit.OnUnmetRequirement)
	}
	if d.Base != "/mnt/data/code-pantry" {
		t.Errorf("base default = %q, Q14 says /mnt/data/code-pantry", d.Base)
	}
}

func TestBadSettingsValueIsRejected(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.yaml")
	os.WriteFile(p, []byte("audit:\n  mode: obliterate\n"), 0o644)
	if _, err := LoadSettings(p); err == nil {
		t.Fatal("an unknown audit mode must be rejected")
	}
}

func TestPartialSettingsGetDefaults(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.yaml")
	os.WriteFile(p, []byte("audit:\n  mode: downgrade\n"), 0o644)
	s, err := LoadSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Audit.Mode != "downgrade" {
		t.Errorf("explicit value lost: %q", s.Audit.Mode)
	}
	if s.Audit.OnUnmetRequirement != "register" {
		t.Errorf("unset value should default to register, got %q", s.Audit.OnUnmetRequirement)
	}
}

func TestRepoInventoryIsCleanAndIsNotModifiedByLoading(t *testing.T) {
	// The curated file was migrated off the pre-rename vocabulary on 2026-08-25,
	// so it should now load with no drift at all. Legacy translation itself is
	// covered by fixtures in model/legacy_test.go — this test guards the real
	// file, and the two things it must be: clean, and untouched.
	path := filepath.Join("..", "..", "inventory.yaml")
	if _, err := os.Stat(path); err != nil {
		t.Skip("no inventory.yaml at repo root")
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	inv, err := LoadInventory(path)
	if err != nil {
		t.Fatal(err)
	}
	items, drift := inv.ItemsWithDrift()
	for _, d := range drift {
		t.Errorf("the curated inventory has drifted back to superseded vocabulary: %s", d)
	}
	if len(items) == 0 {
		t.Fatal("expected the curated inventory to contain items")
	}
	for _, it := range items {
		if err := it.Validate(); err != nil {
			t.Errorf("item does not validate: %v", err)
		}
		// Every curated item now carries its own cid, so identity survives a
		// rename rather than being re-derived from the name (ADR-0008).
		if !it.CIDDeclared {
			t.Errorf("item %q has no cid in the curated file", it.Name)
		}
	}

	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("loading the inventory modified it — ADR-0003 forbids this")
	}
}

func TestCuratedCIDsAreStableAcrossLoads(t *testing.T) {
	// A cid written into the curated file must be the one that reaches the
	// ledger. If Normalise were to remint it, the correlation key ADR-0007
	// depends on would change every run.
	path := filepath.Join("..", "..", "inventory.yaml")
	if _, err := os.Stat(path); err != nil {
		t.Skip("no inventory.yaml at repo root")
	}
	first, err := LoadInventory(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadInventory(path)
	if err != nil {
		t.Fatal(err)
	}
	a, b := first.Items(), second.Items()
	for i := range a {
		if a[i].CID != b[i].CID {
			t.Errorf("%s: cid changed between loads (%s → %s)", a[i].Name, a[i].CID, b[i].CID)
		}
	}
}

func TestEveryMistakeIsReportedAtOnceAndTheRestStillLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inv.yaml")
	os.WriteFile(path, []byte(`repos:
  - name: tool
    driver: gti
    url: https://github.com/x/tool
assets:
  - name: photos
    recoverability: not_recoverable_ofline
  - recoverability: unknown
  - name: sound
    recoverability: not_recoverable_offline
  - name: sound
  - name: letters
    cid: 01M0V7S977GGHYB36KX006K988
  - name: diary
    cid: 01M0V7S977GGHYB36KX006K988
  - name: maps
    cid: 01M0V7S977GGHYB36KX006K989
ignore:
  - path: tmp
`), 0o644)
	inv, err := LoadInventory(path)
	if err != nil {
		t.Fatalf("a misspelt value must not stop the file from loading: %v", err)
	}
	var got []string
	for _, m := range inv.Mistakes() {
		got = append(got, m.Item+"/"+m.Field)
	}
	want := []string{"/name", "letters/cid", "diary/cid", "tool/driver", "photos/recoverability", "sound/name", "/ignore"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	items := inv.Items()
	if len(items) != 7 {
		t.Fatalf("only the item with no name is left out: %+v", items)
	}
	if at := items[0].RelPath(); at != "source/tool.git" {
		t.Errorf("a repo with a misspelt driver is still a repo: %s", at)
	}
	if items[1].Recoverability != model.RecoverabilityUnknown {
		t.Errorf("photos is %q, want unknown", items[1].Recoverability)
	}
	if a, b, c := items[4], items[5], items[6]; a.CID == b.CID || a.CIDDeclared || b.CIDDeclared || !c.CIDDeclared {
		t.Errorf("a shared cid belongs to neither, and another's stands: %+v", items[4:])
	}
}
