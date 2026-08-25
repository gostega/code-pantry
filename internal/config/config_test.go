package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/model"
)

// ADR-0003, AGENTS.md principle 1: there must be no way to write
// inventory.yaml. This is the structural guarantee, checked structurally —
// nothing in the package may marshal an Inventory.
func TestNothingMarshalsTheCuratedInventory(t *testing.T) {
	out, _ := exec.Command("grep", "-rn", "-e", "yaml.Marshal", "-e", "yaml.NewEncoder", ".").Output()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" || strings.Contains(line, "_test.go") {
			continue
		}
		t.Errorf("config must never serialise the curated inventory (ADR-0003): %s", line)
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
	for _, e := range inv.Validate() {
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

func TestRepoInventoryDriftIsReportedNotRepaired(t *testing.T) {
	path := filepath.Join("..", "..", "inventory.yaml")
	if _, err := os.Stat(path); err != nil {
		t.Skip("no inventory.yaml at repo root")
	}
	inv, err := LoadInventory(path)
	if err != nil {
		t.Fatal(err)
	}
	items, drift := inv.ItemsWithDrift()
	if len(drift) == 0 {
		t.Fatal("the curated file uses pre-rename vocabulary; drift must be reported")
	}
	t.Logf("%d drift notes from the curated inventory:", len(drift))
	for _, d := range drift {
		t.Logf("  %s", d)
	}
	// Whatever the file says, every loaded item must end up valid.
	for _, it := range items {
		if err := it.Validate(); err != nil {
			t.Errorf("item did not translate to a valid record: %v", err)
		}
	}
	// And the file on disk must be untouched.
	before, _ := os.ReadFile(path)
	inv.Items()
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("loading the inventory modified it — ADR-0003 forbids this")
	}
}
