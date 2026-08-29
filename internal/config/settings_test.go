package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The resolution order is the whole point of AC #1: one ladder, no surprises.
func TestResolveSettingsPathOrder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv(ConfigEnv, "")

	xdgDefault := filepath.Join(home, ".config", "code-pantry", "settings.yaml")

	got, src := ResolveSettingsPath("")
	if got != xdgDefault || src != SourceXDG {
		t.Errorf("with nothing set: got %q via %q, want %q via XDG", got, src, xdgDefault)
	}

	t.Setenv(ConfigEnv, "/tmp/from-env.yaml")
	if got, src = ResolveSettingsPath(""); got != "/tmp/from-env.yaml" || src != SourceEnv {
		t.Errorf("%s must beat XDG: got %q via %q", ConfigEnv, got, src)
	}

	if got, src = ResolveSettingsPath("/tmp/from-flag.yaml"); got != "/tmp/from-flag.yaml" || src != SourceFlag {
		t.Errorf("the flag must beat everything: got %q via %q", got, src)
	}

	custom := filepath.Join(home, "elsewhere")
	t.Setenv("XDG_CONFIG_HOME", custom)
	t.Setenv(ConfigEnv, "")
	want := filepath.Join(custom, "code-pantry", "settings.yaml")
	if got, _ = ResolveSettingsPath(""); got != want {
		t.Errorf("XDG_CONFIG_HOME ignored: got %q, want %q", got, want)
	}
}

// A relative XDG_CONFIG_HOME is invalid per the basedir spec. Resolving it
// against the working directory would make which config is in play depend on
// where you happened to cd, which is exactly the confusion this ladder exists
// to end.
func TestRelativeXDGIsIgnored(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(ConfigEnv, "")
	t.Setenv("XDG_CONFIG_HOME", "relative/path")

	got, _ := ResolveSettingsPath("")
	want := filepath.Join(home, ".config", "code-pantry", "settings.yaml")
	if got != want {
		t.Errorf("relative XDG_CONFIG_HOME was honoured: got %q, want %q", got, want)
	}
}

// AC #6. Nobody has configured anything yet is the state every new install is
// in; it must not be an error.
func TestMissingConfigIsNormal(t *testing.T) {
	s, err := LoadSettings(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatalf("a missing settings file must not be an error: %v", err)
	}
	if s.Base != Defaults().Base {
		t.Errorf("expected default base, got %q", s.Base)
	}
	if s, err = LoadSettings(""); err != nil || s.Base != Defaults().Base {
		t.Errorf("an unresolvable settings path must give defaults: %v %q", err, s.Base)
	}
}

func writeSettings(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// AC #5, in its stronger form: multiple pantries are a feature, not merely
// unforeclosed.
func TestSelectPantry(t *testing.T) {
	p := writeSettings(t, `
default_pantry: home
pantries:
  home:
    base: /mnt/data/code-pantry
    label: the 2TB internal
  go-bag:
    base: /media/user/UNTITLED/code-pantry
`)
	s, err := LoadSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Base != "" {
		t.Errorf("a file naming pantries must not also get a default base, got %q", s.Base)
	}

	sel, err := s.Select("")
	if err != nil {
		t.Fatal(err)
	}
	if sel.Base != "/mnt/data/code-pantry" || sel.ActivePantry() != "home" {
		t.Errorf("default_pantry not honoured: %q %q", sel.ActivePantry(), sel.Base)
	}

	sel, err = s.Select("go-bag")
	if err != nil {
		t.Fatal(err)
	}
	if sel.Base != "/media/user/UNTITLED/code-pantry" {
		t.Errorf("named pantry not selected: %q", sel.Base)
	}

	if _, err = s.Select("nonexistent"); err == nil {
		t.Error("selecting an unconfigured pantry must fail, not fall back")
	} else if !strings.Contains(err.Error(), "go-bag") {
		t.Errorf("the error should list what IS configured: %v", err)
	}
}

// Several shelves and no default is not guessed at: picking alphabetically
// would mean the shelf you write to changes when you add one.
func TestSeveralPantriesNoDefaultIsRefused(t *testing.T) {
	p := writeSettings(t, `
pantries:
  a: {base: /tmp/a}
  b: {base: /tmp/b}
`)
	s, err := LoadSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Select(""); err == nil {
		t.Fatal("expected a refusal when several pantries have no default")
	}
}

func TestOnePantryNeedsNoDefault(t *testing.T) {
	p := writeSettings(t, "pantries:\n  only: {base: /tmp/only}\n")
	s, err := LoadSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	sel, err := s.Select("")
	if err != nil {
		t.Fatalf("one pantry needs no default: %v", err)
	}
	if sel.Base != "/tmp/only" {
		t.Errorf("got %q", sel.Base)
	}
}

// base: and pantries: are two ways to say the same thing; a file with both
// leaves "which shelf am I writing to?" as a precedence puzzle.
func TestBaseAndPantriesTogetherAreRefused(t *testing.T) {
	p := writeSettings(t, "base: /tmp/one\npantries:\n  other: {base: /tmp/two}\n")
	if _, err := LoadSettings(p); err == nil {
		t.Fatal("expected settings carrying both base: and pantries: to be refused")
	}
}

func TestDefaultPantryMustExist(t *testing.T) {
	p := writeSettings(t, "default_pantry: missing\npantries:\n  home: {base: /tmp/home}\n")
	if _, err := LoadSettings(p); err == nil {
		t.Fatal("default_pantry naming an unconfigured pantry must be refused")
	}
}

// A typo'd key that is silently discarded is the "setting appeared not to take
// effect" bug, and it is invisible.
func TestUnknownSettingsKeyIsRefused(t *testing.T) {
	p := writeSettings(t, "base: /tmp/x\nscna:\n  min_size_bytes: 10\n")
	if _, err := LoadSettings(p); err == nil {
		t.Fatal("a misspelled settings key must be an error, not a silent no-op")
	}
}

func TestWriteSettingsRoundTrips(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "nested", "settings.yaml")
	s := Defaults()
	s.Base = "/mnt/data/somewhere"
	if err := WriteSettings(p, s); err != nil {
		t.Fatal(err)
	}
	back, err := LoadSettings(p)
	if err != nil {
		t.Fatalf("the file we just wrote does not load: %v", err)
	}
	if back.Base != s.Base {
		t.Errorf("base did not survive the round trip: %q", back.Base)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// The header is the whole reason a human opening this file knows which of
	// the two YAML files they are looking at.
	if !strings.Contains(string(b), "adr/0003") {
		t.Error("written settings should say, in the file, that inventory.yaml is the one the tool never writes")
	}
	if err := WriteSettings(p, s); err == nil {
		t.Error("WriteSettings must refuse to overwrite: the file may have been hand-edited")
	}
}

// AC #4, and the reason ADR-0002 exists: the three content roots are
// relocatable, the ledger is not. Move the ledger off the disk and the disk
// becomes unreadable alone — which is the failure the whole tool exists to
// avoid.
func TestLedgerCannotBeRelocated(t *testing.T) {
	pinned := Roots{
		Source:         "/somewhere/else/source",
		Assets:         "/somewhere/else/assets",
		CriticalAssets: "/somewhere/else/critical",
		Manifests:      "/somewhere/else/manifests",
	}
	got := pinned.Resolve("/mnt/data/code-pantry")

	if got.Manifests != "/mnt/data/code-pantry/manifests" {
		t.Errorf("a pinned manifests root was obeyed: got %q, want <base>/manifests", got.Manifests)
	}
	// The other three must still be honoured, or this stops being a carve-out
	// for the ledger and becomes a config model that ignores its own file.
	if got.Source != pinned.Source || got.Assets != pinned.Assets || got.CriticalAssets != pinned.CriticalAssets {
		t.Errorf("content roots must stay relocatable: %+v", got)
	}
}

func TestBlankRootsResolveUnderBase(t *testing.T) {
	got := Roots{}.Resolve("/base")
	want := Roots{
		Source:         "/base/source",
		Assets:         "/base/assets",
		CriticalAssets: "/base/critical-assets",
		Manifests:      "/base/manifests",
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
