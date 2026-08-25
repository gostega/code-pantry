package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/model"
)

func pantry(t *testing.T, inventory string) *Pantry {
	t.Helper()
	base := t.TempDir()
	invPath := ""
	if inventory != "" {
		invPath = filepath.Join(base, "inv.yaml")
		if err := os.WriteFile(invPath, []byte(inventory), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := Open(Options{Base: base, InventoryPath: invPath, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

func TestInitCreatesTheIdentifiableRootWithAReadme(t *testing.T) {
	// Q14 asked for the folder to be identifiable. The README is what makes it
	// identifiable to a human rather than only to the tool.
	p := pantry(t, "")
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"source", "assets", "critical-assets", "manifests"} {
		if fi, err := os.Stat(filepath.Join(p.Settings.Base, d)); err != nil || !fi.IsDir() {
			t.Errorf("missing directory %s", d)
		}
	}
	b, err := os.ReadFile(filepath.Join(p.Settings.Base, "README.txt"))
	if err != nil {
		t.Fatal("no README.txt at the pantry root")
	}
	if !strings.Contains(string(b), "delete these first") {
		t.Error("the README must tell a stranger what to delete first")
	}
}

func TestInitIsIdempotent(t *testing.T) {
	p := pantry(t, "")
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(p.Settings.Base, "README.txt")
	os.WriteFile(readme, []byte("EDITED BY HAND"), 0o644)

	made, err := p.Init()
	if err != nil {
		t.Fatal(err)
	}
	if len(made) != 0 {
		t.Errorf("a second init created things: %v", made)
	}
	b, _ := os.ReadFile(readme)
	if string(b) != "EDITED BY HAND" {
		t.Error("init overwrote a README the user had edited")
	}
}

func TestReconcileReusesCIDsAcrossRuns(t *testing.T) {
	// inventory.yaml carries no cids, so every load mints one. Without reuse,
	// each run would create a duplicate ledger row and a fresh cid — breaking
	// ADR-0008.
	inv := "repos:\n  - name: thing\n    url: https://example.com/thing.git\n"
	p := pantry(t, inv)
	if _, err := p.Reconcile(); err != nil {
		t.Fatal(err)
	}
	rows, _, _ := p.Rows()
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	first := rows[0].CID

	if _, err := p.Reconcile(); err != nil {
		t.Fatal(err)
	}
	rows, _, _ = p.Rows()
	if len(rows) != 1 {
		t.Fatalf("reconcile duplicated the row: %d rows", len(rows))
	}
	if rows[0].CID != first {
		t.Error("cid changed across reconcile — ADR-0008 says a cid is forever")
	}
}

func TestScanRecordsDiscoveriesInTheLedger(t *testing.T) {
	// The ledger is FACT: a file is present whether or not anyone has ruled on
	// it. Leaving discoveries out makes the headline unknown-recoverability
	// figure permanently zero, which is the number Q7 says matters most.
	p := pantry(t, "")
	p.Init()
	os.WriteFile(filepath.Join(p.Roots.CriticalAssets, "mystery.iso"), make([]byte, 9000), 0o644)

	res, err := p.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Discoveries) != 1 {
		t.Fatalf("expected 1 discovery, got %d", len(res.Discoveries))
	}
	rows, sum, _ := p.Rows()
	if len(rows) != 1 {
		t.Fatalf("the discovery did not reach the ledger: %d rows", len(rows))
	}
	if rows[0].Classification != model.Unreviewed {
		t.Errorf("a discovery must be unreviewed, got %q", rows[0].Classification)
	}
	if rows[0].Recoverability != model.RecoverabilityUnknown {
		t.Errorf("the ledger must record unknown, not the suggestion: got %q", rows[0].Recoverability)
	}
	if sum.UnknownRecoverability.Bytes != 9000 {
		t.Errorf("headline unknown bytes = %d, want 9000", sum.UnknownRecoverability.Bytes)
	}
}

func TestRescanningDoesNotDuplicateDiscoveries(t *testing.T) {
	p := pantry(t, "")
	p.Init()
	os.WriteFile(filepath.Join(p.Roots.Assets, "thing.bin"), make([]byte, 9000), 0o644)
	for i := 0; i < 3; i++ {
		if _, err := p.Scan(); err != nil {
			t.Fatal(err)
		}
	}
	rows, _, _ := p.Rows()
	if len(rows) != 1 {
		t.Fatalf("three scans produced %d rows; a rescan must update, not duplicate", len(rows))
	}
}

func TestDiscoveryPathIsRelativeToTheBaseNotTheRoot(t *testing.T) {
	// So a discovery's identity survives a root being repointed at another disk.
	p := pantry(t, "")
	p.Init()
	os.WriteFile(filepath.Join(p.Roots.CriticalAssets, "x.iso"), make([]byte, 9000), 0o644)
	res, _ := p.Scan()
	if got := res.Discoveries[0].RelPath; got != filepath.Join("critical-assets", "x.iso") {
		t.Errorf("RelPath = %q, want critical-assets/x.iso", got)
	}
}

func TestInventoriedFileIsNotAlsoADiscovery(t *testing.T) {
	inv := `assets:
  - name: proxmox-ve-iso
    kind: asset
    class: iso
    destination: critical_assets
    recoverability: not_recoverable_offline
`
	p := pantry(t, inv)
	p.Init()
	p.Reconcile()
	os.WriteFile(filepath.Join(p.Roots.CriticalAssets, "proxmox-ve-iso"), make([]byte, 9000), 0o644)

	res, err := p.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if res.Claimed != 1 {
		t.Errorf("the inventoried file should be claimed, got %d", res.Claimed)
	}
	if len(res.Discoveries) != 0 {
		t.Errorf("a claimed file must not also be a discovery: %+v", res.Discoveries)
	}
	rows, _, _ := p.Rows()
	if len(rows) != 1 || !rows[0].PresentOnline() {
		t.Errorf("expected one present item, got %+v", rows)
	}
}

func TestSyncSkipsDeferredDriversWithoutFailing(t *testing.T) {
	// ADR-0005: a deferred driver is a roadmap entry, not an error.
	inv := `assets:
  - name: ollama-image
    kind: asset
    class: docker_image
    image: ollama/ollama:latest
    destination: assets
    recoverability: unknown
`
	p := pantry(t, inv)
	p.Init()
	p.Reconcile()
	res := p.Sync(context.Background(), "")
	if len(res.Results) != 0 {
		t.Errorf("no implemented driver should have run: %+v", res.Results)
	}
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], "not implemented") {
		t.Errorf("expected a clear skip message, got %v", res.Skipped)
	}
}

func TestSyncClonesAndRecordsPresence(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	up := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-qm", "one", "--allow-empty"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = up
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	p := pantry(t, "repos:\n  - name: tiny\n    url: "+up+"\n    group: test\n")
	p.Init()
	p.Reconcile()

	res := p.Sync(context.Background(), "")
	if len(res.Results) != 1 || res.Results[0].Err != nil {
		t.Fatalf("sync = %+v", res.Results)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	rows, _, _ := p.Rows()
	if len(rows) != 1 {
		t.Fatalf("expected the mirror to be the only row, got %d: %+v", len(rows), rows)
	}
	if !rows[0].PresentOnline() {
		t.Error("the cloned mirror should be recorded as present")
	}
}

func TestReadOnlyCommandOnAMissingPantryDoesNotCreateIt(t *testing.T) {
	// Pointing at an unmounted medium must report that, not quietly create an
	// empty pantry on the mountpoint.
	base := filepath.Join(t.TempDir(), "not-mounted")
	p, err := Open(Options{Base: base, CreateDirs: false})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if !p.Ephemeral {
		t.Error("a missing pantry must open ephemerally")
	}
	if _, err := os.Stat(base); err == nil {
		t.Error("a read-only command created the pantry directory")
	}
	if err := p.Flush(); err != nil {
		t.Errorf("flushing an ephemeral pantry should be a no-op: %v", err)
	}
}

func TestBaseOverrideReportsPinnedRootsRatherThanSilentlyDiverging(t *testing.T) {
	inv := `storage:
  roots:
    source: /srv/offline/source
repos:
  - name: x
    url: https://example.com/x.git
`
	p := pantry(t, inv)
	if len(p.RootNotes) == 0 {
		t.Fatal("overriding base while the inventory pins a root must be reported")
	}
	var found bool
	for _, n := range p.RootNotes {
		if n.Field == "source" && n.InventorySays == "/srv/offline/source" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a note about the pinned source root, got %+v", p.RootNotes)
	}
	if p.Roots.Source == "/srv/offline/source" {
		t.Error("-base must win over a pinned root, not be ignored")
	}
}

func TestDiscoveredFileSaysItIsGeneratedAndHowToPromote(t *testing.T) {
	p := pantry(t, "")
	p.Init()
	os.WriteFile(filepath.Join(p.Roots.Assets, "y.bin"), make([]byte, 9000), 0o644)
	res, _ := p.Scan()
	if err := p.WriteDiscovered(res); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p.DiscoveredYAML())
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{
		"GENERATED", "Safe to delete", "classification: unreviewed",
		"suggested:", "does not write inventory.yaml",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("inventory.discovered.yaml is missing %q", want)
		}
	}
}
