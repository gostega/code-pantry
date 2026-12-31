package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/config"
	"github.com/gostega/code-pantry/internal/ledger"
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
	p, err := Open(Options{Base: base, InventoryPath: invPath, ConfigPath: isolatedConfig(t), CreateDirs: true})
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

func TestSyncDoesNotGuessAtAMisspeltDriver(t *testing.T) {
	p := pantry(t, "assets:\n  - name: thing\n    driver: rwa\n    url: http://127.0.0.1:9/thing\n")
	p.Init()
	p.Reconcile()
	res := p.Sync(context.Background(), "")
	if len(res.Results) != 0 || len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], `"rwa"`) {
		t.Errorf("want it skipped by name, got %+v and %q", res.Results, res.Skipped)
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
	p, err := Open(Options{Base: base, ConfigPath: isolatedConfig(t), CreateDirs: false})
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

// rawServer stands in for GitHub so no app test reaches the network.
func rawServer(t *testing.T, assets map[string][]byte) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/", func(w http.ResponseWriter, r *http.Request) {
		type ghAsset struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
			URL  string `json:"browser_download_url"`
		}
		out := struct {
			TagName string    `json:"tag_name"`
			Assets  []ghAsset `json:"assets"`
		}{TagName: "v1.1.17"}
		for name, body := range assets {
			out.Assets = append(out.Assets, ghAsset{
				Name: name, Size: int64(len(body)), URL: srv.URL + "/dl/" + name})
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) {
		body, ok := assets[strings.TrimPrefix(r.URL.Path, "/dl/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestSyncDownloadsARawItemAndPutsItsChecksumInTheLedger(t *testing.T) {
	body := []byte("the actual usable ventoy")
	srv := rawServer(t, map[string][]byte{"ventoy-1.1.17-linux.tar.gz": body})

	inv := `assets:
  - name: ventoy-linux-tarball
    kind: release
    driver: raw
    source:
      url: ` + srv.URL + `/dl/ventoy-1.1.17-linux.tar.gz
    group: infra/boot-media
    storage_class: critical_assets
    recoverability: not_recoverable_offline
`
	p := pantry(t, inv)
	p.Raw.APIBase = srv.URL
	p.Init()
	p.Reconcile()

	res := p.Sync(context.Background(), "")
	if len(res.Results) != 1 || res.Results[0].Err != nil {
		t.Fatalf("sync = %+v", res.Results)
	}
	// The bytes land under the item's storage class and group, with the upstream
	// filename intact.
	want := filepath.Join(p.Settings.Base, "critical-assets", "infra", "boot-media",
		"ventoy-linux-tarball", "ventoy-1.1.17-linux.tar.gz")
	if got, err := os.ReadFile(want); err != nil || string(got) != string(body) {
		t.Fatalf("reading %s: %v", want, err)
	}

	h := sha256.Sum256(body)
	rows, _, _ := p.Rows()
	if len(rows) != 1 {
		t.Fatalf("expected one row, got %d", len(rows))
	}
	if !rows[0].PresentOnline() {
		t.Fatal("the downloaded item is not recorded as present")
	}
	if got := rows[0].Copies[0].SHA256; got != hex.EncodeToString(h[:]) {
		t.Errorf("ledger sha256 = %q, want %q", got, hex.EncodeToString(h[:]))
	}
}

func TestTheDownloadChecksumSurvivesAScanThatDeclinesToHash(t *testing.T) {
	// The reason sync records presence itself rather than leaving it to the scan
	// that follows: scan skips hashing anything over its size limit, so waiting
	// for it would leave the largest items in the pantry with no checksum at all.
	body := []byte("a large iso, notionally")
	srv := rawServer(t, map[string][]byte{"big.iso": body})
	inv := `assets:
  - name: big-iso
    kind: iso
    driver: raw
    source:
      url: ` + srv.URL + `/dl/big.iso
    storage_class: assets
    recoverability: not_recoverable_offline
`
	p := pantry(t, inv)
	p.Raw.APIBase = srv.URL
	// One byte is enough to put every real file over the limit.
	p.Settings.Scan.HashLimitBytes = 1
	p.Init()
	p.Reconcile()
	p.Sync(context.Background(), "")
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}

	h := sha256.Sum256(body)
	rows, _, _ := p.Rows()
	if got := rows[0].Copies[0].SHA256; got != hex.EncodeToString(h[:]) {
		t.Errorf("ledger sha256 = %q; the scan blanked what the download proved", got)
	}
}

func TestARawAssetWithNoURLBorrowsItsSourceRepos(t *testing.T) {
	// ventoy-livecd-iso is written exactly this way in the curated inventory:
	// a file_pattern, no url, and a source_repo naming the repo whose release
	// the pattern is meant to match against.
	items := []model.Item{
		{Name: "ventoy", Source: model.Source{URL: "https://github.com/ventoy/Ventoy.git"}},
		{Name: "ventoy-livecd-iso", SourceRepo: "ventoy",
			Source: model.Source{FilePattern: "ventoy-*-livecd.iso"}},
		{Name: "orphan", SourceRepo: "nothing-by-that-name"},
		{Name: "explicit", SourceRepo: "ventoy",
			Source: model.Source{URL: "https://example.com/direct.iso"}},
	}
	for _, c := range []struct{ item, want string }{
		{"ventoy-livecd-iso", "https://github.com/ventoy/Ventoy.git"},
		{"orphan", ""},
		// An item that states its own URL keeps it: source_repo is a fallback,
		// not an override.
		{"explicit", "https://example.com/direct.iso"},
	} {
		var it model.Item
		for _, candidate := range items {
			if candidate.Name == c.item {
				it = candidate
			}
		}
		if got := rawSourceURL(it, items); got != c.want {
			t.Errorf("rawSourceURL(%s) = %q, want %q", c.item, got, c.want)
		}
	}
}

func TestAFailedRawDownloadIsReportedWithoutFailingTheRun(t *testing.T) {
	// AGENTS.md principle 7, at the run level: the git mirror still syncs even
	// though the raw item's upstream is not there.
	srv := rawServer(t, map[string][]byte{})
	inv := `assets:
  - name: gone
    kind: iso
    driver: raw
    source:
      url: ` + srv.URL + `/dl/not-there.iso
    storage_class: assets
    recoverability: unknown
  - name: also-gone
    kind: iso
    driver: raw
    source:
      url: ` + srv.URL + `/dl/also-not-there.iso
    storage_class: assets
    recoverability: unknown
`
	p := pantry(t, inv)
	p.Raw.APIBase = srv.URL
	p.Init()
	p.Reconcile()

	res := p.Sync(context.Background(), "")
	if len(res.Results) != 2 {
		t.Fatalf("one failure stopped the run: %+v", res.Results)
	}
	for _, r := range res.Results {
		if r.Err == nil {
			t.Errorf("%s: a 404 was reported as success", r.Name)
		}
	}
}

// movementPantry builds a pantry holding one downloaded raw item, and returns a
// function that rewrites the inventory so the item can be moved about.
func movementPantry(t *testing.T, body []byte) (*Pantry, func(inv string)) {
	t.Helper()
	srv := rawServer(t, map[string][]byte{"thing-1.0.iso": body})
	base := t.TempDir()
	invPath := filepath.Join(base, "inv.yaml")

	// A declared cid, as the real inventory.yaml carries. ADR-0008 says it is
	// the identity, so it has to survive everything done to the item below.
	const head = `assets:
  - cid: 01M0V7S977GGHYB36KX006K988
    name: rescue-iso
    kind: iso
    driver: raw
    source:
      url: %s/dl/thing-1.0.iso
`
	rewrite := func(tail string) {
		if err := os.WriteFile(invPath,
			[]byte(fmt.Sprintf(head, srv.URL)+tail), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rewrite("    storage_class: assets\n    recoverability: unknown\n")

	open := func() *Pantry {
		p, err := Open(Options{Base: base, InventoryPath: invPath, ConfigPath: isolatedConfig(t), CreateDirs: true})
		if err != nil {
			t.Fatal(err)
		}
		p.Raw.APIBase = srv.URL
		return p
	}
	p := open()
	t.Cleanup(func() { p.Close() })
	p.Init()
	p.Reconcile()
	if res := p.Sync(context.Background(), ""); res.Results[0].Err != nil {
		t.Fatal(res.Results[0].Err)
	}

	// Reload after each inventory rewrite, the way a fresh command invocation
	// would — holding a stale Inventory in memory would test nothing.
	reload := func(tail string) {
		rewrite(tail)
		inv, err := config.LoadInventory(invPath)
		if err != nil {
			t.Fatal(err)
		}
		p.Inventory = inv
		if _, err := p.Reconcile(); err != nil {
			t.Fatal(err)
		}
	}
	return p, reload
}

func TestReclassifyingAnItemDoesNotDoubleCountOrRefetchIt(t *testing.T) {
	// The bug this was filed for: one 781 KiB file became two ledger rows,
	// 1.5 MiB "tracked", two copies on disk and a duplicate download, because
	// scan matched claims by path and RelPath is derived from storage_class.
	body := []byte(strings.Repeat("iso bytes ", 200))
	p, reload := movementPantry(t, body)

	reload("    storage_class: critical_assets\n    recoverability: not_recoverable_offline\n")
	res, err := p.Scan()
	if err != nil {
		t.Fatal(err)
	}

	if len(res.Discoveries) != 0 {
		t.Errorf("the item's own bytes were re-discovered as somebody else's: %+v", res.Discoveries)
	}
	if len(res.Misplaced) != 1 {
		t.Fatalf("expected one misplacement, got %+v", res.Misplaced)
	}
	m := res.Misplaced[0]
	if m.FoundAt != "assets/rescue-iso" || m.Expected != "critical-assets/rescue-iso" {
		t.Errorf("misplacement = %+v", m)
	}

	rows, sum, err := p.Rows()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected one ledger row, got %d: %+v", len(rows), rows)
	}
	if sum.TotalBytes != int64(len(body)) {
		t.Errorf("total = %d bytes, want %d — the same file counted twice",
			sum.TotalBytes, len(body))
	}

	// And a sync must not fetch a second copy of something already held.
	sync := p.Sync(context.Background(), "")
	if len(sync.Results) != 1 || sync.Results[0].Action != "misplaced" {
		t.Fatalf("sync = %+v, want a single misplaced result", sync.Results)
	}
	if sync.Results[0].Note == "" {
		t.Error("a misplaced result must say which two paths disagree")
	}
	var isos int
	filepath.WalkDir(p.Settings.Base, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".iso") {
			isos++
		}
		return nil
	})
	if isos != 1 {
		t.Errorf("%d copies of the iso on disk; sync downloaded it again", isos)
	}
}

func TestRenamingAnItemKeepsItsDeclaredCID(t *testing.T) {
	// ADR-0008: a cid is forever, and the point of writing one down is that the
	// item stays identifiable after a rename. Matching by name instead minted a
	// fresh cid and orphaned the bytes and the history together.
	p, reload := movementPantry(t, []byte(strings.Repeat("x", 5000)))
	before, _, err := p.Rows()
	if err != nil {
		t.Fatal(err)
	}
	original := before[0].CID

	reload("    storage_class: assets\n    recoverability: unknown\n    notes: renamed\n")
	// Same file, new name.
	inv := p.Inventory
	inv.Assets[0].Name = "rescue-image"
	if _, err := p.Reconcile(); err != nil {
		t.Fatal(err)
	}
	rows, _, err := p.Rows()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("the rename created a second ledger row: %d rows", len(rows))
	}
	if rows[0].CID != original {
		t.Errorf("cid changed on rename: %s -> %s", original, rows[0].CID)
	}
	if rows[0].Name != "rescue-image" {
		t.Errorf("name = %q, want rescue-image", rows[0].Name)
	}
}

func TestRegroupingAnItemIsReportedNotActedOn(t *testing.T) {
	// Principle 4: nothing in this program relocates data on its own initiative.
	// A YAML field changing must never move gigabytes.
	p, reload := movementPantry(t, []byte(strings.Repeat("y", 5000)))
	reload("    storage_class: assets\n    recoverability: unknown\n    group: infra/boot-media\n")

	res, err := p.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Misplaced) != 1 {
		t.Fatalf("expected the regroup to be reported, got %+v", res.Misplaced)
	}
	if res.Misplaced[0].Expected != "assets/infra/boot-media/rescue-iso" {
		t.Errorf("expected path = %q", res.Misplaced[0].Expected)
	}
	// The bytes are exactly where they were. The tool moved nothing.
	if _, err := os.Stat(filepath.Join(p.Settings.Base, "assets", "rescue-iso")); err != nil {
		t.Error("the tool relocated the item's bytes by itself")
	}
}

func TestBytesAreRecognisedByChecksumWhenTheLedgerHasForgotten(t *testing.T) {
	// The path that survives a ledger rebuilt from scratch against an existing
	// disk: no presence row remains to recognise the old location by, so the
	// only handle left is the checksum.
	body := []byte(strings.Repeat("z", 6000))
	p, reload := movementPantry(t, body)

	sum := sha256.Sum256(body)
	// Rebuild the ledger's knowledge as though only the checksum survived:
	// record the item at a path that no longer exists, as a stale memory.
	reload("    storage_class: critical_assets\n    recoverability: not_recoverable_offline\n")
	rows, _, _ := p.Rows()
	if err := p.Store.RecordPresence(ledger.Presence{
		CID: rows[0].CID, TargetID: p.LocalTargetID,
		Path: "critical-assets/somewhere-else", SHA256: hex.EncodeToString(sum[:]),
	}); err != nil {
		t.Fatal(err)
	}
	res, err := p.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Discoveries) != 0 {
		t.Errorf("bytes with a known checksum were filed as unreviewed: %+v", res.Discoveries)
	}
	if len(res.Misplaced) == 0 {
		t.Fatal("the checksum match was not reported as a misplacement")
	}
}

func TestMovingTheBytesYourselfResolvesTheMisplacement(t *testing.T) {
	// The report has to be actionable, and acting on it has to end it.
	p, reload := movementPantry(t, []byte(strings.Repeat("w", 5000)))
	reload("    storage_class: critical_assets\n    recoverability: not_recoverable_offline\n")
	if res, _ := p.Scan(); len(res.Misplaced) != 1 {
		t.Fatalf("setup: expected a misplacement, got %+v", res.Misplaced)
	}
	os.MkdirAll(filepath.Join(p.Settings.Base, "critical-assets"), 0o755)
	if err := os.Rename(
		filepath.Join(p.Settings.Base, "assets", "rescue-iso"),
		filepath.Join(p.Settings.Base, "critical-assets", "rescue-iso")); err != nil {
		t.Fatal(err)
	}
	res, err := p.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Misplaced) != 0 {
		t.Errorf("still misplaced after the move: %+v", res.Misplaced)
	}
	if len(res.Discoveries) != 0 {
		t.Errorf("the moved bytes became a discovery: %+v", res.Discoveries)
	}
	rows, _, _ := p.Rows()
	if rows[0].Copies[0].Path != "critical-assets/rescue-iso" {
		t.Errorf("ledger path = %q, want the new location", rows[0].Copies[0].Path)
	}
}

// isolatedConfig gives a test its own settings path.
//
// Without it Open falls through the resolution ladder to
// $XDG_CONFIG_HOME/code-pantry/settings.yaml — which on a developer's machine
// is a real file. A test suite that reads whatever the person running it
// happens to have configured passes or fails for reasons that are not in the
// repository.
func isolatedConfig(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "settings.yaml")
}
