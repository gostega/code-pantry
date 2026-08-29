package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/target"
)

func newPantry(t *testing.T) (*Pantry, string) {
	t.Helper()
	base := t.TempDir()
	p, err := Open(Options{Base: base, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	return p, base
}

// init gives the pantry's own medium a marker, so the disk describes itself the
// same way every other medium does.
func TestInitMarksThePantryAsItsOwnTarget(t *testing.T) {
	p, base := newPantry(t)

	m, err := target.Read(base)
	if err != nil {
		t.Fatalf("init should have written a marker: %v", err)
	}
	if m.Role != target.RolePantry {
		t.Errorf("the pantry is the authoritative medium, got role %q", m.Role)
	}
	if m.Armed() {
		t.Error("initialising a shelf must not also arm it")
	}
	if p.LocalTargetID != m.ID {
		t.Errorf("LocalTargetID %q should come from the marker %q", p.LocalTargetID, m.ID)
	}

	// A second init is a no-op, not a second identity.
	before := m.CID
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	after, err := target.Read(base)
	if err != nil {
		t.Fatal(err)
	}
	if after.CID != before {
		t.Errorf("a cid is forever: %q became %q", before, after.CID)
	}
}

// A pantry that existed before markers already has a target row, and every
// presence record points at it. The marker must adopt that identity rather than
// minting a second one.
func TestInitAdoptsTheLedgersExistingTargetCID(t *testing.T) {
	base := t.TempDir()
	p, err := Open(Options{Base: base, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	// Stand in for a pre-marker pantry: a target row under the old id, no marker.
	const oldCID = "01JQ8ZM4P8QRST5UVWXYZ0124"
	if err := p.Store.UpsertTarget(oldCID, "local", "pantry base", base, true); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	m, err := target.Read(base)
	if err != nil {
		t.Fatal(err)
	}
	if m.CID != oldCID {
		t.Errorf("the marker minted a new identity %q instead of adopting %q", m.CID, oldCID)
	}
}

// AC #4. Two media claiming one id would fold into one ledger row, and every
// presence record would then be a lie about which disk the bytes are on.
func TestTargetIDCollisionIsRefusedNotMerged(t *testing.T) {
	p, _ := newPantry(t)

	first, second := t.TempDir(), t.TempDir()
	if _, err := p.AddTarget(first, AddTargetOptions{ID: "flashusb-a"}); err != nil {
		t.Fatal(err)
	}
	_, err := p.AddTarget(second, AddTargetOptions{ID: "flashusb-a"})
	if err == nil {
		t.Fatal("a colliding target id must be refused")
	}
	if !strings.Contains(err.Error(), "already taken") {
		t.Errorf("the refusal should say what is wrong: %v", err)
	}
	// And nothing may have been written to the second medium.
	if target.IsMarked(second) {
		t.Error("the refused medium must not have been marked")
	}

	// The same collision arriving through RegisterTarget — a marker turning up
	// on a drive, rather than one being created — is refused too.
	err = p.RegisterTarget(target.Marker{
		CID: "01JQ8ZM4P8QRST5UVWXYZ0199", ID: "flashusb-a", Root: second,
	})
	if err == nil {
		t.Fatal("registering a second medium under a known id must be refused")
	}
}

// AC #6. The same stick is /media/user/UNTITLED here and /run/media/j/UNTITLED
// there; a ledger keyed on that would invent a new medium every time someone
// used a different laptop.
func TestMountPathIsNotIdentity(t *testing.T) {
	p, _ := newPantry(t)

	here := t.TempDir()
	m, err := p.AddTarget(here, AddTargetOptions{ID: "flashusb-a", Label: "blue Sandisk"})
	if err != nil {
		t.Fatal(err)
	}

	// Move the medium: same marker, different mountpoint.
	there := t.TempDir()
	b, err := os.ReadFile(target.MarkerPath(here))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target.MarkerPath(there), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(target.MarkerPath(here)); err != nil {
		t.Fatal(err)
	}

	moved, err := target.Read(there)
	if err != nil {
		t.Fatal(err)
	}
	if moved.CID != m.CID {
		t.Errorf("identity did not travel with the medium: %q vs %q", moved.CID, m.CID)
	}
	if err := p.RegisterTarget(moved); err != nil {
		t.Fatalf("the same medium at a new path must be recognised, not refused: %v", err)
	}

	got, found, err := p.Store.TargetByID("flashusb-a")
	if err != nil || !found {
		t.Fatal(err)
	}
	if got.Root != there {
		t.Errorf("the remembered path should follow the medium: %q", got.Root)
	}
	if got.CID != m.CID {
		t.Errorf("the cid must not have changed: %q", got.CID)
	}
}

// AC #1. Most of the pantry is unplugged most of the time, so a listing that
// showed only what is mounted would answer a question nobody asked.
func TestTargetsListsOnlineAndOfflineMedia(t *testing.T) {
	p, _ := newPantry(t)

	here := t.TempDir()
	if _, err := p.AddTarget(here, AddTargetOptions{ID: "attached"}); err != nil {
		t.Fatal(err)
	}
	gone := t.TempDir()
	if _, err := p.AddTarget(gone, AddTargetOptions{ID: "in-a-drawer"}); err != nil {
		t.Fatal(err)
	}
	// Unplug it.
	if err := os.Remove(target.MarkerPath(gone)); err != nil {
		t.Fatal(err)
	}

	views, err := p.Targets()
	if err != nil {
		t.Fatal(err)
	}
	state := map[string]bool{}
	for _, v := range views {
		state[v.ID] = v.Online
	}
	if len(views) < 3 {
		t.Fatalf("expected the pantry plus two media, got %d", len(views))
	}
	if !state["attached"] {
		t.Error("an attached medium should be online")
	}
	if state["in-a-drawer"] {
		t.Error("an absent medium should be offline")
	}
	// Absent is not missing: it is still listed, and it still has a last-seen.
	var found bool
	for _, v := range views {
		if v.ID == "in-a-drawer" {
			found = true
			if v.LastSeen.IsZero() {
				t.Error("an offline medium must keep the date it was last seen")
			}
			if v.Policy() != "—" {
				t.Errorf("policy for an offline medium is not knowable, got %q", v.Policy())
			}
		}
	}
	if !found {
		t.Error("an offline medium must still be listed")
	}
}

// AC #3, at the level a caller sees it.
func TestRequireWritableRefusesAnUnmarkedMedium(t *testing.T) {
	p, _ := newPantry(t)

	plain := t.TempDir()
	if _, err := p.RequireWritable(plain); err == nil {
		t.Fatal("an unmarked medium must be refused for writes")
	}
	if _, err := os.ReadDir(plain); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(plain); len(entries) != 0 {
		t.Error("the refused medium must be left untouched")
	}

	marked := t.TempDir()
	if _, err := p.AddTarget(marked, AddTargetOptions{ID: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.RequireWritable(marked); err != nil {
		t.Errorf("a marked, writable medium must be accepted: %v", err)
	}
}

// Adding a medium that is already a target is the ordinary case for removable
// media turning up at a new mountpoint. It must refresh, never re-mint.
func TestAddingAnExistingTargetDoesNotMintASecondIdentity(t *testing.T) {
	p, _ := newPantry(t)

	dir := t.TempDir()
	first, err := p.AddTarget(dir, AddTargetOptions{ID: "flashusb-a"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := p.AddTarget(dir, AddTargetOptions{ID: "something-else"})
	if err == nil {
		t.Fatal("expected a message saying it is already a target")
	}
	if again.CID != first.CID {
		t.Errorf("the existing identity must be reported back: %q vs %q", again.CID, first.CID)
	}
}

func TestAddTargetRefusesAFile(t *testing.T) {
	p, _ := newPantry(t)
	f := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AddTarget(f, AddTargetOptions{ID: "t"}); err == nil {
		t.Fatal("a file is not a medium")
	}
}

func TestSuggestedIDIsAlwaysValid(t *testing.T) {
	for _, in := range []string{"/media/user/UNTITLED", "/mnt/My Drive!", "/", "/media/user/Ünïcödé"} {
		if got := suggestID(in); !target.ValidID(got) {
			t.Errorf("suggestID(%q) = %q, which is not a valid id", in, got)
		}
	}
}
