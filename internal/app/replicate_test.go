package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/target"
)

func manifestsOf(root string) string { return filepath.Join(root, ManifestsDirName) }

// AC #1 and AC #2: what a replica receives, and what it says about itself.
func TestReplicaReceivesTheThreeFilesAndTheyAnnounceThemselves(t *testing.T) {
	p, _ := placePantry(t)
	medium := addMedium(t, p, "flashusb-a", AddTargetOptions{Label: "blue Sandisk"})

	results, err := p.Replicate()
	if err != nil {
		t.Fatal(err)
	}
	var got *ReplicaResult
	for i := range results {
		if results[i].TargetID == "flashusb-a" {
			got = &results[i]
		}
	}
	if got == nil {
		t.Fatal("the medium was not replicated to")
	}
	if got.Err != nil {
		t.Fatal(got.Err)
	}

	for _, name := range []string{"ledger.yaml", "index.html", "README.txt"} {
		if _, err := os.Stat(filepath.Join(manifestsOf(medium), name)); err != nil {
			t.Errorf("missing %s: %v", name, err)
		}
	}

	snap, err := os.ReadFile(filepath.Join(manifestsOf(medium), "ledger.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(snap)
	// AC #2. The header is written for whoever finds the drive, and every part
	// of it earns its place: what this is, where it came from, and when.
	for _, want := range []string{
		"SNAPSHOT — NOT AUTHORITATIVE",
		"authoritative: false",
		"source_machine:",
		"this_medium: flashusb-a",
		"taken:",
		"generation:",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the snapshot should carry %q:\n%s", want, firstLines(body, 20))
		}
	}

	readme, err := os.ReadFile(filepath.Join(manifestsOf(medium), "README.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// The sentence that matters most: someone finding this in five years must
	// not assume it is the whole pantry.
	if !strings.Contains(string(readme), "NOT the whole pantry") {
		t.Error("the replica README must say this disk is not the whole pantry")
	}

	// The static index has to work with no binary and no network (principle 8).
	index, err := os.ReadFile(filepath.Join(manifestsOf(medium), "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"http://", "https://", "<script src", "<link rel=\"stylesheet\""} {
		if strings.Contains(string(index), forbidden) {
			t.Errorf("the replica's index must be self-contained, found %q", forbidden)
		}
	}
}

// AC #3. The guarantee the whole ADR turns on.
func TestNoDatabaseIsEverWrittenToAReplica(t *testing.T) {
	p, _ := placePantry(t)
	medium := addMedium(t, p, "flashusb-a", AddTargetOptions{})

	if _, err := p.Replicate(); err != nil {
		t.Fatal(err)
	}
	// Not in manifests/, not anywhere on the medium.
	err := filepath.Walk(medium, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.HasSuffix(path, ".db") {
			t.Errorf("a database reached a replica: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// And if one turns up by other means, replication says so rather than
	// leaving it sitting there looking authoritative.
	if err := os.WriteFile(filepath.Join(manifestsOf(medium), "ledger.db"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	results, err := p.Replicate()
	if err != nil {
		t.Fatal(err)
	}
	var complained bool
	for _, r := range results {
		if r.TargetID == "flashusb-a" && r.Err != nil && strings.Contains(r.Err.Error(), "ledger.db") {
			complained = true
		}
	}
	if !complained {
		t.Error("a ledger.db found on a replica must be reported")
	}
	// ...and it is NOT deleted. Nothing deletes except armed hard mirror
	// (AGENTS.md principle 4), and this code path is not that.
	if _, err := os.Stat(filepath.Join(manifestsOf(medium), "ledger.db")); err != nil {
		t.Error("replication must not delete anything, even something that should not be there")
	}
}

// AC #4. Global is the default and describes the whole pantry, because the
// value of carrying a ledger is knowing what you do NOT have with you.
func TestManifestScopeGlobalIsTheDefaultAndDescribesEverything(t *testing.T) {
	p, _ := placePantry(t)
	medium := addMedium(t, p, "flashusb-a", AddTargetOptions{})

	m, err := target.Read(medium)
	if err != nil {
		t.Fatal(err)
	}
	if m.ManifestScope != target.ScopeGlobal {
		t.Fatalf("manifest_scope should default to global, got %q", m.ManifestScope)
	}

	if _, err := p.Replicate(); err != nil {
		t.Fatal(err)
	}
	body := readFile(t, filepath.Join(manifestsOf(medium), "ledger.yaml"))
	if !strings.Contains(body, "scope: global") {
		t.Error("the snapshot should record its scope")
	}
	// Every item, including the ones that are nowhere near this medium.
	for _, name := range []string{"proxmox-iso", "huge-model", "cheap-tarball"} {
		if !strings.Contains(body, name) {
			t.Errorf("a global snapshot must list %q, which is not on this medium", name)
		}
	}
}

func TestManifestScopeLocalDescribesOnlyThisMedium(t *testing.T) {
	p, _ := placePantry(t)
	dir := t.TempDir()
	if _, err := p.AddTarget(dir, AddTargetOptions{ID: "narrow"}); err != nil {
		t.Fatal(err)
	}
	// Rewrite the marker with local scope, keeping its identity.
	m, err := target.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(target.MarkerPath(dir)); err != nil {
		t.Fatal(err)
	}
	m.ManifestScope = target.ScopeLocal
	if err := target.Write(dir, m); err != nil {
		t.Fatal(err)
	}

	// Give it one item.
	cid, ok := p.Store.FindByName("proxmox-iso")
	if !ok {
		t.Fatal("no ledger row")
	}
	if err := p.Store.RecordPresence(ledger.Presence{
		CID: cid, TargetID: "narrow", Path: "critical-assets/proxmox-iso", SizeBytes: 1 << 20,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.Replicate(); err != nil {
		t.Fatal(err)
	}
	body := readFile(t, filepath.Join(manifestsOf(dir), "ledger.yaml"))
	if !strings.Contains(body, "scope: local") {
		t.Error("the snapshot should record its scope")
	}
	if !strings.Contains(body, "proxmox-iso") {
		t.Error("a local snapshot must list what is on this medium")
	}
	if strings.Contains(body, "huge-model") {
		t.Error("a local snapshot must not list items that are elsewhere")
	}
	if !strings.Contains(body, "ON THIS DISK") {
		t.Error("a copy on this medium should be marked as being in the reader's hand")
	}
}

// An unattached medium is skipped. Nothing is written to a drawer.
func TestOfflineMediumIsNotReplicatedTo(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "in-a-drawer", AddTargetOptions{})
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	results, err := p.Replicate()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.TargetID == "in-a-drawer" && r.Skipped == "" {
			t.Errorf("an unattached medium must be skipped, got %+v", r)
		}
	}
}

// A frozen medium is read-only. Verify only, per spec.md §5 — and a snapshot
// is still a write.
func TestFrozenMediumIsNotWrittenTo(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "frozen", AddTargetOptions{Mode: target.ModeFrozen})

	if _, err := p.Replicate(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(manifestsOf(dir)); err == nil {
		t.Error("nothing may be written to a frozen medium, not even a snapshot")
	}
}

// ADR-0011 allows exactly one authoritative medium. A second claiming the role
// is a configuration mistake that would otherwise surface as two disagreeing
// ledgers, months later.
func TestASecondMediumClaimingPantryRoleIsRefused(t *testing.T) {
	p, _ := placePantry(t)
	dir := t.TempDir()
	if _, err := p.AddTarget(dir, AddTargetOptions{ID: "impostor", Role: target.RolePantry}); err != nil {
		t.Fatal(err)
	}
	results, err := p.Replicate()
	if err != nil {
		t.Fatal(err)
	}
	var refused bool
	for _, r := range results {
		if r.TargetID == "impostor" && r.Err != nil {
			refused = true
		}
	}
	if !refused {
		t.Error("a second medium claiming role: pantry must be refused")
	}
}

// The README is prose for a human. Rewriting it every run would churn the
// medium for nothing, and would silently discard an edit someone made.
func TestReplicaReadmeIsNotRewritten(t *testing.T) {
	p, _ := placePantry(t)
	medium := addMedium(t, p, "flashusb-a", AddTargetOptions{})
	if _, err := p.Replicate(); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(manifestsOf(medium), "README.txt")
	if err := os.WriteFile(readme, []byte("edited by hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Replicate(); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, readme); got != "edited by hand\n" {
		t.Error("an existing README must be left alone")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func firstLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

// AC #5 / AIID08, stated at every policy rather than only the dangerous one.
// Without this exemption a hard mirror deletes the manifests it has just
// written, on every run, forever — and silently.
func TestManifestsAreExemptFromPruningAtEveryPolicy(t *testing.T) {
	policies := []struct {
		fill   target.Fill
		policy target.MirrorPolicy
		mode   target.Mode
	}{
		{target.FillMirror, target.MirrorHard, target.ModeAuto},
		{target.FillMirror, target.MirrorSoft, target.ModeManual},
		{target.FillPolicy, "", target.ModeManual},
		{target.FillTopUp, "", target.ModePrompt},
	}
	for i, pol := range policies {
		p, _ := placePantry(t)
		id := "m" + string(rune('a'+i))
		addMedium(t, p, id, AddTargetOptions{Fill: pol.fill, MirrorPolicy: pol.policy, Mode: pol.mode})

		// Replication puts a snapshot there; the ledger then records it, which
		// is exactly the shape that would otherwise make it a removal candidate.
		if _, err := p.Replicate(); err != nil {
			t.Fatal(err)
		}
		for _, rel := range []string{"manifests/ledger.yaml", "manifests/index.html", "manifests/README.txt"} {
			if err := p.Store.RecordPresence(ledger.Presence{
				CID: "snap-" + rel, TargetID: id, Path: rel, SizeBytes: 1024,
			}); err != nil {
				t.Fatal(err)
			}
		}
		pl, err := p.Plan()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range pl.Extras {
			if strings.HasPrefix(e.RelPath, ManifestsDirName) {
				t.Errorf("fill=%s policy=%s: manifests/ became a removal candidate: %+v",
					pol.fill, pol.policy, e)
			}
		}
	}

	// And the rule itself, directly, so it cannot be weakened without noticing.
	for _, rel := range []string{"manifests", "manifests/ledger.yaml", "manifests/deeply/nested"} {
		if !reserved(rel) {
			t.Errorf("%q must be reserved from pruning", rel)
		}
	}
	for _, rel := range []string{"assets/thing", "manifestsX/thing", "critical-assets/manifests"} {
		if reserved(rel) {
			t.Errorf("%q is not reserved and must remain prunable", rel)
		}
	}
}
