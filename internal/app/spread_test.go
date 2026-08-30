package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/target"
)

// photoPantry is the maintainer's example: one irreplaceable file, redundancy 3.
func photoPantry(t *testing.T, spread string) *Pantry {
	t.Helper()
	base := t.TempDir()
	inv := filepath.Join(base, "inv.yaml")
	body := `assets:
  - name: wedding-photos
    kind: file
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    labels: [precious]
    copies: 3
` + spread + `    source:
      url: https://example.invalid/photos.tar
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
	return p
}

func addKind(t *testing.T, p *Pantry, id string, kind target.MediumKind, location string) {
	t.Helper()
	dir := t.TempDir()
	if _, err := p.AddTarget(dir, AddTargetOptions{
		ID: id, Labels: []string{"precious"}, MediumKind: kind, Location: location,
	}); err != nil {
		t.Fatal(err)
	}
}

func shortfallOn(pl Plan, item, constraint string) (Shortfall, bool) {
	for _, s := range pl.Shortfalls {
		if s.Item == item && s.Constraint == constraint {
			return s, true
		}
	}
	return Shortfall{}, false
}

// AC #4. The default must not change meaning: somebody who typed copies: 3
// before this existed asked for three targets and still gets three targets.
func TestCopiesWithoutSpreadIsUnchanged(t *testing.T) {
	p := photoPantry(t, "")

	addKind(t, p, "stick-a", target.KindUSB, "drawer")
	addKind(t, p, "stick-b", target.KindUSB, "drawer")
	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	s, ok := shortfallOn(pl, "wedding-photos", "")
	if !ok {
		t.Fatalf("two media cannot satisfy copies: 3, expected a count shortfall: %+v", pl.Shortfalls)
	}
	if s.Want != 3 || s.Have != 2 {
		t.Errorf("got %+v, want 3/2", s)
	}
	if got := s.Describe(); got != "wants 3 copies, would have 2" {
		t.Errorf("a plain count should read plainly, got %q", got)
	}

	// A third stick satisfies it — three copies, one failure mode, and that is
	// exactly what was asked for.
	addKind(t, p, "stick-c", target.KindUSB, "drawer")
	if pl, err = p.Plan(); err != nil {
		t.Fatal(err)
	}
	if len(pl.Shortfalls) != 0 {
		t.Errorf("three targets satisfy a bare copies: 3, got %+v", pl.Shortfalls)
	}
}

// AC #5, and the case the maintainer raised: "3x different usbs would be fine" for one
// person and not for another. With spread asked for, it is not fine.
func TestThreeUSBSticksAreNotThreeFailureModes(t *testing.T) {
	p := photoPantry(t, "    spread: [medium_kind]\n")

	addKind(t, p, "stick-a", target.KindUSB, "drawer")
	addKind(t, p, "stick-b", target.KindUSB, "drawer")
	addKind(t, p, "stick-c", target.KindUSB, "drawer")

	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	s, ok := shortfallOn(pl, "wedding-photos", "medium_kind")
	if !ok {
		t.Fatalf("three USB sticks must not satisfy spread: [medium_kind]: %+v", pl.Shortfalls)
	}
	if s.Have != 1 {
		t.Errorf("three sticks are one distinct kind, got Have=%d", s.Have)
	}
	// AC #3: the message has to name the constraint, or it is indistinguishable
	// from "you need more drives" — which would send you to buy a fourth stick.
	if got := s.Describe(); !strings.Contains(got, "medium_kind") {
		t.Errorf("the shortfall must name what was not met, got %q", got)
	}
	if !strings.Contains(s.Reason, "share a medium_kind") {
		t.Errorf("the reason should say what they share, got %q", s.Reason)
	}

	// A stick, a disc and a printout: three copies AND three ways of failing.
	p2 := photoPantry(t, "    spread: [medium_kind]\n")
	addKind(t, p2, "stick", target.KindUSB, "drawer")
	addKind(t, p2, "disc", target.KindOptical, "drawer")
	addKind(t, p2, "printout", target.KindPaper, "folder")
	if pl, err = p2.Plan(); err != nil {
		t.Fatal(err)
	}
	if len(pl.Shortfalls) != 0 {
		t.Errorf("three distinct kinds satisfy the spread, got %+v", pl.Shortfalls)
	}
}

// The fire case. Three different kinds of medium in one room still burn together.
func TestSpreadOnLocationCatchesTheFireCase(t *testing.T) {
	p := photoPantry(t, "    spread: [location]\n")
	addKind(t, p, "stick", target.KindUSB, "home-desk")
	addKind(t, p, "disc", target.KindOptical, "home-desk")
	addKind(t, p, "hdd", target.KindHDD, "home-desk")

	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := shortfallOn(pl, "wedding-photos", "location"); !ok {
		t.Fatalf("three media in one room are one location: %+v", pl.Shortfalls)
	}
}

// A medium with no location recorded is UNKNOWN, not "the same room as every
// other silent one". Treating unknown as shared would invent a failure nobody
// has, and the report would nag about a constraint that is actually met.
func TestUnrecordedLocationIsUnknownNotShared(t *testing.T) {
	p := photoPantry(t, "    spread: [location]\n")
	addKind(t, p, "a", target.KindUSB, "")
	addKind(t, p, "b", target.KindUSB, "")
	addKind(t, p, "c", target.KindUSB, "")

	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := shortfallOn(pl, "wedding-photos", "location"); ok {
		t.Errorf("three unknown locations are not known to be one: %+v", s)
	}
}

// AC #6. A spread naming a field nothing can answer is a constraint that
// silently never binds — the same failure a broken `where` rule would be.
func TestSpreadOnAnUnknownFieldIsRefused(t *testing.T) {
	it := model.Item{
		Name: "x", Kind: model.KindFile, Driver: model.DriverRaw,
		StorageClass: model.ClassAssets, Recoverability: model.NotRecoverable,
		Copies: 3, Spread: []string{"colour"},
	}
	err := it.Validate()
	if err == nil {
		t.Fatal("a spread on an unknown field must be refused")
	}
	if !strings.Contains(err.Error(), "medium_kind") {
		t.Errorf("the error should list what IS allowed: %v", err)
	}
}

// Spreading one copy across anything is a request that cannot mean something.
func TestSpreadNeedsMoreThanOneCopy(t *testing.T) {
	it := model.Item{
		Name: "x", Kind: model.KindFile, Driver: model.DriverRaw,
		StorageClass: model.ClassAssets, Recoverability: model.NotRecoverable,
		Copies: 1, Spread: []string{"medium_kind"},
	}
	if err := it.Validate(); err == nil {
		t.Fatal("spread with copies: 1 must be refused")
	}
}

// AC #1. The kinds are a closed set — an unrecognised one is refused rather
// than defaulted, like every other value in a marker.
func TestMediumKindIsValidated(t *testing.T) {
	dir := t.TempDir()
	body := "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\nmedium_kind: floppy\n"
	if err := os.WriteFile(target.MarkerPath(dir), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := target.Read(dir); err == nil {
		t.Fatal("an unrecognised medium_kind must be refused")
	}

	// Absent means "other" — a marker written before the field existed is
	// still valid, and does not become a claim about what the drive is.
	plain := t.TempDir()
	if err := os.WriteFile(target.MarkerPath(plain),
		[]byte("cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := target.Read(plain)
	if err != nil {
		t.Fatal(err)
	}
	if m.MediumKind != target.KindOther {
		t.Errorf("an absent medium_kind should read as %q, got %q", target.KindOther, m.MediumKind)
	}
}

// One list, two packages. model cannot import target without pointing the
// dependency the wrong way, so the lists are asserted equal instead.
func TestSpreadFieldListsAgree(t *testing.T) {
	if len(model.SpreadFields) != len(target.SpreadFields) {
		t.Fatalf("model=%v target=%v", model.SpreadFields, target.SpreadFields)
	}
	for i := range model.SpreadFields {
		if model.SpreadFields[i] != target.SpreadFields[i] {
			t.Errorf("field %d: model=%q target=%q", i,
				model.SpreadFields[i], target.SpreadFields[i])
		}
	}
	// ...and every one of them must actually be answerable by a marker.
	m := target.Marker{MediumKind: target.KindUSB, Location: "drawer"}
	for _, f := range model.SpreadFields {
		if _, ok := m.SpreadValue(f); !ok {
			t.Errorf("a marker cannot answer spread field %q", f)
		}
	}
}
