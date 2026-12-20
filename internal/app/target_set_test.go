package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/target"
)

func strp(s string) *string { return &s }

// #15. A second `target add` only refreshes the path, so changing what an
// armed medium takes needs its own command — and the refusal has to say so.
func TestAddOnAnExistingTargetPointsAtTargetSet(t *testing.T) {
	p, _, medium, _ := pantryWithMedium(t)
	_, err := p.AddTarget(medium, AddTargetOptions{Where: "size < 1G"})
	if err == nil || !strings.Contains(err.Error(), "target set") {
		t.Fatalf("want an error naming target set, got %v", err)
	}
}

func TestTargetSetChangesPolicyAndKeepsIdentity(t *testing.T) {
	p, _, medium, _ := pantryWithMedium(t)
	before, _ := target.Read(medium)

	pl, err := p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Wants) != 0 {
		t.Fatalf("a medium with no policy should be planned nothing, got %+v", pl.Wants)
	}
	if len(pl.Notes) != 1 || !strings.Contains(pl.Notes[0], "flashusb-a takes nothing by policy") {
		t.Fatalf("want a note that flashusb-a takes nothing, got %q", pl.Notes)
	}

	_, after, err := p.SetTarget(medium, TargetChange{Where: strp("recoverability == not_recoverable_offline")})
	if err != nil {
		t.Fatal(err)
	}
	if after.CID != before.CID || after.ID != before.ID || after.Created != before.Created {
		t.Fatalf("identity changed: %+v -> %+v", before, after)
	}
	if after.Label != "blue Sandisk" {
		t.Fatalf("a field not named in the change was altered: label %q", after.Label)
	}
	if after.Accepts.Where != "recoverability == not_recoverable_offline" {
		t.Fatalf("where not written: %q", after.Accepts.Where)
	}

	pl, err = p.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Wants) != 1 || pl.Wants[0].TargetID != "flashusb-a" {
		t.Fatalf("after target set the item should be planned for flashusb-a, got %+v", pl.Wants)
	}
	if len(pl.Notes) != 0 {
		t.Fatalf("the medium has a policy now, but still noted: %q", pl.Notes)
	}

	// "" clears, which is how a rule is taken away again.
	if _, after, err = p.SetTarget(medium, TargetChange{Where: strp("")}); err != nil {
		t.Fatal(err)
	}
	if after.Accepts.Where != "" {
		t.Fatalf("where not cleared: %q", after.Accepts.Where)
	}
}

func TestTargetSetRefusesABrokenRuleAndLeavesTheMarker(t *testing.T) {
	p, _, medium, _ := pantryWithMedium(t)
	if _, _, err := p.SetTarget(medium, TargetChange{Where: strp("colour == blue")}); err == nil {
		t.Fatal("an unknown field in -where was accepted")
	}
	m, err := target.Read(medium)
	if err != nil {
		t.Fatal(err)
	}
	if m.Accepts.Where != "" {
		t.Fatalf("a refused change was written anyway: %q", m.Accepts.Where)
	}
}

func TestTargetSetRefusesAMediumThatIsNotATarget(t *testing.T) {
	p, _, _, _ := pantryWithMedium(t)
	_, _, err := p.SetTarget(t.TempDir(), TargetChange{Label: strp("x")})
	if err == nil || !strings.Contains(err.Error(), "target add") {
		t.Fatalf("want a refusal pointing at target add, got %v", err)
	}
}

func TestTargetSetOffMirrorDropsTheMirrorPolicy(t *testing.T) {
	p, _, _, _ := pantryWithMedium(t)
	medium := t.TempDir()
	if _, err := p.AddTarget(medium, AddTargetOptions{ID: "mirror-1",
		Fill: target.FillMirror, MirrorPolicy: target.MirrorHard, Mode: target.ModeAuto}); err != nil {
		t.Fatal(err)
	}
	fill := target.FillPolicy
	_, after, err := p.SetTarget(medium, TargetChange{Fill: &fill})
	if err != nil {
		t.Fatal(err)
	}
	if after.MirrorPolicy != "" || after.Armed() {
		t.Fatalf("moving off fill: mirror left %q behind (armed=%v)", after.MirrorPolicy, after.Armed())
	}
}

// #16. A copy counts at its shelf path from the medium's root. The report must
// tell "found it" from "looked and it was not where I look".
func TestSweepSaysWhatEachMediumHolds(t *testing.T) {
	p, _, _, rel := pantryWithMedium(t)

	// A second medium with the same copy one folder down, the way it was
	// copied by hand in the field.
	nested := t.TempDir()
	if _, err := p.AddTarget(nested, AddTargetOptions{ID: "fieldkit1"}); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(nested, "pantry", rel)
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(full, "proxmox.iso"), make([]byte, 64), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := p.Sweep()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]MediumSweep{}
	for _, m := range res.Media {
		got[m.ID] = m
	}
	if m := got["flashusb-a"]; m.Found != 1 || m.Looked != 1 {
		t.Fatalf("flashusb-a: want 1 of 1, got %+v", m)
	}
	if m := got["fieldkit1"]; m.Found != 0 || m.Looked != 1 {
		t.Fatalf("fieldkit1: want 0 of 1 (copy is under pantry/), got %+v", m)
	}
}
