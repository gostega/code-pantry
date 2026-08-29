package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/config"
)

// AC #3. Which config file is in play is the question behind most of an
// afternoon lost to a setting that appeared not to take effect, so the pantry
// has to be able to answer it.
func TestOpenReportsWhichConfigItUsed(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "settings.yaml")
	p, err := Open(Options{Base: t.TempDir(), ConfigPath: cfg, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	if p.ConfigPath != cfg {
		t.Errorf("ConfigPath = %q, want %q", p.ConfigPath, cfg)
	}
	if p.ConfigSource != config.SourceFlag {
		t.Errorf("ConfigSource = %q, want %q", p.ConfigSource, config.SourceFlag)
	}
}

// AC #4 at the level that matters: not just that Resolve refuses, but that a
// real pantry opened against an inventory pinning the ledger elsewhere still
// puts ledger.db on the disk it describes — and says that it disregarded the
// pin rather than doing it silently.
func TestLedgerStaysOnThePantryEvenWhenTheInventoryPinsItAway(t *testing.T) {
	base := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "off-the-disk")

	inv := filepath.Join(base, "inv.yaml")
	body := "storage:\n  roots:\n    manifests: " + elsewhere + "\n"
	if err := os.WriteFile(inv, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	want := filepath.Join(base, "manifests", "ledger.db")
	if p.LedgerDB() != want {
		t.Errorf("the ledger was relocated: got %q, want %q", p.LedgerDB(), want)
	}
	if _, err := os.Stat(elsewhere); err == nil {
		t.Errorf("nothing should have been created at the pinned location %q", elsewhere)
	}

	var told bool
	for _, n := range p.RootNotes {
		if n.Field == "manifests" {
			told = true
		}
	}
	if !told {
		t.Error("disregarding a pinned manifests root must be reported, not silent")
	}
}

// AC #2 and AC #5 together: init writes down where the pantry is, and a run
// against a named pantry writes it under that name rather than flattening it
// back to a single implied shelf.
func TestInitWritesSettingsRecordingTheBase(t *testing.T) {
	base := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "nested", "settings.yaml")

	p, err := Open(Options{Base: base, ConfigPath: cfg, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	wrote, err := p.WriteSettingsFile()
	if err != nil || !wrote {
		t.Fatalf("init should have written settings: wrote=%v err=%v", wrote, err)
	}
	p.Close()

	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), base) {
		t.Errorf("settings do not record the pantry base %q:\n%s", base, b)
	}

	// Second run: never overwrite. The file may have been hand-edited, and
	// running init twice must not be how you discover that.
	p2, err := Open(Options{Base: base, ConfigPath: cfg, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close()
	if wrote, err := p2.WriteSettingsFile(); wrote || err != nil {
		t.Errorf("existing settings must be left alone: wrote=%v err=%v", wrote, err)
	}
}

func TestOpenSelectsTheNamedPantry(t *testing.T) {
	home, goBag := t.TempDir(), t.TempDir()
	cfg := filepath.Join(t.TempDir(), "settings.yaml")
	body := "default_pantry: home\npantries:\n" +
		"  home: {base: " + home + "}\n" +
		"  go-bag: {base: " + goBag + "}\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := Open(Options{ConfigPath: cfg, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Settings.Base != home || p.Settings.ActivePantry() != "home" {
		t.Errorf("default pantry not used: %q at %q", p.Settings.ActivePantry(), p.Settings.Base)
	}
	p.Close()

	p, err = Open(Options{ConfigPath: cfg, Pantry: "go-bag", CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.Settings.Base != goBag {
		t.Errorf("-pantry go-bag opened %q", p.Settings.Base)
	}
	if p.LedgerDB() != filepath.Join(goBag, "manifests", "ledger.db") {
		t.Errorf("each pantry keeps its own ledger: %q", p.LedgerDB())
	}
}

// -base is a per-run override of whichever pantry was selected, not a
// replacement for selecting one. Both flags together must mean "that pantry,
// temporarily over there" rather than one of them being quietly dropped.
func TestBaseOverridesTheSelectedPantry(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "settings.yaml")
	elsewhere := t.TempDir()
	body := "pantries:\n  home: {base: /nonexistent/home}\n  go-bag: {base: /nonexistent/bag}\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := Open(Options{ConfigPath: cfg, Pantry: "go-bag", Base: elsewhere, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.Settings.Base != elsewhere {
		t.Errorf("-base did not override: %q", p.Settings.Base)
	}
	if p.Settings.ActivePantry() != "go-bag" {
		t.Errorf("the selected pantry was lost: %q", p.Settings.ActivePantry())
	}
}

// A -pantry naming something unconfigured must fail loudly. Falling back to a
// default would write to a different shelf than the one asked for.
func TestUnknownPantryIsRefused(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(cfg, []byte("pantries:\n  home: {base: /tmp/home}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, err := Open(Options{ConfigPath: cfg, Pantry: "typo", CreateDirs: false}); err == nil {
		p.Close()
		t.Fatal("expected Open to refuse an unconfigured pantry name")
	}
}
