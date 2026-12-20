package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #12. A row the inventory no longer lists can be removed without sqlite,
// and one it still lists cannot.
func TestForgetRemovesOnlyWhatTheInventoryDropped(t *testing.T) {
	p, base, medium, rel := pantryWithMedium(t)
	if _, err := p.Sweep(); err != nil {
		t.Fatal(err)
	}

	if _, err := p.Forget("proxmox-iso"); err == nil || !strings.Contains(err.Error(), "still in the inventory") {
		t.Fatalf("an inventoried item was forgettable: %v", err)
	}

	// Drop it from the inventory, as a curator would.
	inv := filepath.Join(base, "inv.yaml")
	if err := os.WriteFile(inv, []byte("assets: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	t.Cleanup(func() { p2.Close() })

	f, err := p2.ForgetPlan("proxmox-iso")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Copies) != 1 || f.Copies[0].TargetID != "flashusb-a" {
		t.Fatalf("the plan should list the copy on flashusb-a, got %+v", f.Copies)
	}
	if _, err := p2.Forget("proxmox-iso"); err != nil {
		t.Fatal(err)
	}
	if _, ok := p2.Store.FindByName("proxmox-iso"); ok {
		t.Fatal("the row is still in the ledger")
	}
	if recs, _ := p2.Store.PresenceOn("flashusb-a"); len(recs) != 0 {
		t.Fatalf("presence survived the forget: %+v", recs)
	}
	if _, err := os.Stat(filepath.Join(medium, rel, "proxmox.iso")); err != nil {
		t.Fatalf("forget touched bytes on the medium: %v", err)
	}
	if _, err := p2.Forget("proxmox-iso"); err == nil {
		t.Fatal("forgetting twice should say there is no such row")
	}
}
