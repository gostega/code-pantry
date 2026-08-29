package app

import (
	"os"
	"path/filepath"
	"testing"
)

// An item with a nested group lives several directories down, and its whole
// directory is one claimed row. Getting this wrong files every file inside it
// as a separate unreviewed discovery and leaves the item itself looking absent
// — which is how the same gigabytes get counted twice and then downloaded
// again.
func TestGroupedItemIsClaimedNotDiscovered(t *testing.T) {
	base := t.TempDir()
	inv := filepath.Join(base, "inv.yaml")
	body := `assets:
  - name: ventoy-linux-tarball
    kind: release
    driver: raw
    group: infra/boot-media
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    source:
      url: https://example.invalid/x.tar.gz
`
	if err := os.WriteFile(inv, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Open(Options{Base: base, InventoryPath: inv, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Reconcile(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "critical-assets", "infra", "boot-media", "ventoy-linux-tarball")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.tar.gz"), make([]byte, 500000), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := p.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if res.Claimed != 1 {
		t.Errorf("a grouped item's directory should be claimed, got Claimed=%d Discoveries=%d",
			res.Claimed, len(res.Discoveries))
		for _, d := range res.Discoveries {
			t.Logf("discovery: %s", d.RelPath)
		}
	}
}
