package ledger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gostega/code-pantry/internal/model"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func item(name string, r model.Recoverability) model.Item {
	it := model.Item{Name: name, Recoverability: r}
	it.Normalise()
	return it
}

func TestUpsertIsIdempotentAndKeepsTheCID(t *testing.T) {
	s := open(t)
	it := item("proxmox-ve-iso", model.NotRecoverable)
	if err := s.UpsertItem(it); err != nil {
		t.Fatal(err)
	}
	// Same item again, and again after a rename of everything but the cid.
	it.Notes = "changed"
	if err := s.UpsertItem(it); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected one row after two upserts, got %d", len(rows))
	}
	if rows[0].CID != it.CID {
		t.Error("cid changed across upsert — ADR-0008 says a cid is forever")
	}
	if rows[0].Notes != "changed" {
		t.Error("upsert did not update the row")
	}
}

func TestFindByNameLetsReloadReuseTheCID(t *testing.T) {
	// inventory.yaml carries no cid, so every load mints one. Without this
	// lookup, each run would create a duplicate row for the same thing.
	s := open(t)
	first := item("ventoy", model.SourceNotVerified)
	if err := s.UpsertItem(first); err != nil {
		t.Fatal(err)
	}
	cid, ok := s.FindByName("ventoy")
	if !ok || cid != first.CID {
		t.Fatalf("FindByName = %q,%v; want %q,true", cid, ok, first.CID)
	}
	if _, ok := s.FindByName("never-seen"); ok {
		t.Error("FindByName invented a cid for an unknown name")
	}
}

func TestAbsentTargetMeansPresentElsewhereNotMissing(t *testing.T) {
	// ADR-0004 / AGENTS.md principle 3. This is the invariant that stops the
	// tool from re-downloading everything the moment a drive is unplugged.
	s := open(t)
	it := item("qwen-coder-7b", model.NotRecoverable)
	if err := s.UpsertItem(it); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTarget(model.NewCID(), "portable-hdd-1", "black 4TB", "", false); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordPresence(Presence{
		CID: it.CID, TargetID: "portable-hdd-1",
		Path: "critical-assets/qwen-coder-7b.gguf", SizeBytes: 4_700_000_000,
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows()
	if err != nil {
		t.Fatal(err)
	}
	r := rows[0]
	if !r.PresentSomewhere() {
		t.Error("an item on an unplugged drive must still count as present somewhere")
	}
	if r.PresentOnline() {
		t.Error("an item on an unplugged drive must not count as reachable")
	}
	if r.Copies[0].TargetOnline {
		t.Error("copy on an offline target reported as online")
	}
}

func TestOnlineTargetIsReachable(t *testing.T) {
	s := open(t)
	it := item("ventoy-linux-tarball", model.NotRecoverable)
	s.UpsertItem(it)
	s.UpsertTarget(model.NewCID(), "linux-2tb-assets", "internal 2TB", "/mnt/data/code-pantry", true)
	s.RecordPresence(Presence{CID: it.CID, TargetID: "linux-2tb-assets", Path: "x", SizeBytes: 19_000_000})
	rows, _ := s.Rows()
	if !rows[0].PresentOnline() {
		t.Error("a copy on a mounted target must be reachable")
	}
}

func TestRowsAreOrderedByCIDSoTheMirrorDiffsCleanly(t *testing.T) {
	s := open(t)
	for _, n := range []string{"c", "a", "b"} {
		s.UpsertItem(item(n, model.RecoverabilityUnknown))
		time.Sleep(2 * time.Millisecond) // distinct ULID timestamps
	}
	rows, _ := s.Rows()
	for i := 1; i < len(rows); i++ {
		if rows[i-1].CID >= rows[i].CID {
			t.Fatal("rows must come back ordered by cid")
		}
	}
}

func TestSummaryHeadlineIsUnknownRecoverability(t *testing.T) {
	s := open(t)
	add := func(name string, r model.Recoverability, size int64) {
		it := item(name, r)
		s.UpsertItem(it)
		s.UpsertTarget(model.NewCID(), "t", "", "", true)
		s.RecordPresence(Presence{CID: it.CID, TargetID: "t", Path: name, SizeBytes: size})
	}
	add("mystery.iso", model.RecoverabilityUnknown, 4_700_000_000)
	add("proxmox.iso", model.NotRecoverable, 1_500_000_000)
	add("docs.tar.gz", model.FullyRecoverable, 12_000_000)

	rows, _ := s.Rows()
	sum := Summarise(rows)

	if sum.UnknownRecoverability.Bytes != 4_700_000_000 {
		t.Errorf("headline unknown bytes = %d, want 4700000000", sum.UnknownRecoverability.Bytes)
	}
	if sum.Protected.Bytes != 1_500_000_000 {
		t.Errorf("protected bytes = %d", sum.Protected.Bytes)
	}
	if sum.TotalItems != 3 {
		t.Errorf("total items = %d", sum.TotalItems)
	}
	// Every recoverability class gets a line even at zero, so the report shape
	// is stable and a reader can find the line they want.
	if len(sum.ByRecoverability) != len(model.Recoverabilities) {
		t.Errorf("expected a bucket per class, got %d", len(sum.ByRecoverability))
	}
}

func TestWantedItemsAreCountedSeparatelyFromOfflineOnes(t *testing.T) {
	s := open(t)
	held := item("held", model.NotRecoverable)
	s.UpsertItem(held)
	s.UpsertTarget(model.NewCID(), "off", "", "", false)
	s.RecordPresence(Presence{CID: held.CID, TargetID: "off", Path: "p", SizeBytes: 1})
	s.UpsertItem(item("wanted", model.NotRecoverable))

	rows, _ := s.Rows()
	sum := Summarise(rows)
	if sum.NoCopyAnywhere != 1 {
		t.Errorf("NoCopyAnywhere = %d, want 1 — an item on an offline drive is held, not wanted", sum.NoCopyAnywhere)
	}
}

func TestMirrorIsWrittenAndSaysWhatItIs(t *testing.T) {
	s := open(t)
	it := item("proxmox-ve-iso", model.NotRecoverable)
	s.UpsertItem(it)
	s.UpsertTarget(model.NewCID(), "flashusb-a", "blue Sandisk", "", false)
	s.RecordPresence(Presence{CID: it.CID, TargetID: "flashusb-a", Path: "critical-assets/proxmox.iso", SizeBytes: 1500})

	rows, _ := s.Rows()
	gen, _ := s.Bump()
	path := filepath.Join(t.TempDir(), "manifests", "ledger.yaml")
	if err := WriteMirror(path, rows, gen); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{
		"proxmox-ve-iso",
		"not_recoverable_offline",
		"PRESENT-ELSEWHERE", // the offline copy must read as held, not lost
		"never read back",   // the mirror must explain its own status
		"generation: 1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("mirror is missing %q", want)
		}
	}
}

func TestMirrorSurvivesBeingRewritten(t *testing.T) {
	s := open(t)
	s.UpsertItem(item("a", model.FullyRecoverable))
	rows, _ := s.Rows()
	dir := t.TempDir()
	path := filepath.Join(dir, "ledger.yaml")
	for i := 0; i < 3; i++ {
		if err := WriteMirror(path, rows, i+1); err != nil {
			t.Fatal(err)
		}
	}
	// No .tmp left behind — a rename-based write must clean up after itself.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Error("a temporary mirror file was left behind")
		}
	}
}

func TestGenerationCounterAdvances(t *testing.T) {
	s := open(t)
	if s.Generation() != 0 {
		t.Errorf("fresh ledger generation = %d, want 0", s.Generation())
	}
	for want := 1; want <= 3; want++ {
		got, err := s.Bump()
		if err != nil {
			t.Fatal(err)
		}
		if got != want || s.Generation() != want {
			t.Fatalf("Bump = %d, Generation = %d, want %d", got, s.Generation(), want)
		}
	}
}

func TestPantryReadmeTellsAStrangerWhatToSaveFirst(t *testing.T) {
	// The README is the last line of defence: someone holding this disk with no
	// binary and no context. It must name the directories and give the deletion
	// order in plain prose.
	for _, want := range []string{
		"critical-assets/", "source/", "assets/", "manifests/",
		"git clone", "delete these first", "delete these last",
		"not a synonym for unimportant",
	} {
		if !strings.Contains(PantryReadme, want) {
			t.Errorf("pantry README is missing %q", want)
		}
	}
}

func TestAnObservationWithNoChecksumKeepsTheOneAlreadyRecorded(t *testing.T) {
	// Plenty of honest observations have nothing to say about a checksum: scan
	// skips hashing anything over its size limit, and a routine sync does not
	// re-read a file it decided to retain. Treating "I did not look" as "there
	// is no checksum" would strip the sums off the largest and least replaceable
	// items in the pantry — exactly the ones worth having a sum for.
	s := open(t)
	it := model.Item{CID: model.NewCID(), Name: "proxmox-ve-iso",
		Kind: model.KindISO, Driver: model.DriverRaw,
		StorageClass: model.ClassCritical, Recoverability: model.NotRecoverable,
		Classification: model.Managed}
	if err := s.UpsertItem(it); err != nil {
		t.Fatal(err)
	}
	const known = "ab12cd34"
	if err := s.RecordPresence(Presence{CID: it.CID, TargetID: "local",
		Path: "critical-assets/proxmox-ve-iso", SizeBytes: 1503238553, SHA256: known}); err != nil {
		t.Fatal(err)
	}
	// A later scan sees the same file, declines to hash it, and says so by
	// leaving the checksum blank.
	if err := s.RecordPresence(Presence{CID: it.CID, TargetID: "local",
		Path: "critical-assets/proxmox-ve-iso", SizeBytes: 1503238553}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(rows[0].Copies) != 1 {
		t.Fatalf("expected one item with one copy, got %+v", rows)
	}
	if got := rows[0].Copies[0].SHA256; got != known {
		t.Errorf("sha256 = %q, want the previously recorded %q", got, known)
	}
}

func TestANewChecksumStillReplacesTheOldOne(t *testing.T) {
	// The guard above must not turn into "checksums are write-once": a file that
	// genuinely changed has to be recordable.
	s := open(t)
	it := model.Item{CID: model.NewCID(), Name: "thing", Kind: model.KindFile,
		Driver: model.DriverRaw, StorageClass: model.ClassAssets,
		Recoverability: model.RecoverabilityUnknown, Classification: model.Managed}
	s.UpsertItem(it)
	s.RecordPresence(Presence{CID: it.CID, TargetID: "local", Path: "assets/thing", SHA256: "old"})
	s.RecordPresence(Presence{CID: it.CID, TargetID: "local", Path: "assets/thing", SHA256: "new"})

	rows, _ := s.Rows()
	if got := rows[0].Copies[0].SHA256; got != "new" {
		t.Errorf("sha256 = %q, want new", got)
	}
}

// A pantry made by an older build has to go on opening.
func TestALedgerFromBeforeVersionsOpensAndGainsThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.UpsertTarget("T", "stick", "", "/x", true)
	s.RecordPresence(Presence{CID: "C", TargetID: "stick", Path: "assets/x", SizeBytes: 5, SHA256: "abc"})
	for _, q := range []string{"ALTER TABLE presence DROP COLUMN version", "ALTER TABLE targets DROP COLUMN filled_at",
		"ALTER TABLE targets DROP COLUMN always_connected"} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if pr, ok := s.PresenceAt("C", "stick"); !ok || pr.SHA256 != "abc" || pr.Version != "" {
		t.Errorf("the recorded copy did not survive: %+v", pr)
	}
	if err := s.SetVersion("C", "stick", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFilled("stick", time.Now()); err != nil {
		t.Fatal(err)
	}
	if tg, _, _ := s.TargetByID("stick"); tg.FilledAt.IsZero() {
		t.Error("the new column does not hold a date")
	}
	if tg, _, _ := s.TargetByID("stick"); tg.AlwaysConnected {
		t.Error("an old drive is not suddenly one that must stay connected")
	}
	if err := s.SetAlwaysConnected("stick", true); err != nil {
		t.Fatal(err)
	}
	s.UpsertTarget("T", "stick", "", "/y", false)
	if all, err := s.Targets(); err != nil || len(all) != 1 || !all[0].AlwaysConnected {
		t.Errorf("%+v, %v", all, err)
	}
}

// Older builds wrote a misspelt value down as it was, and every renderer took it
// for something that might be remade.
func TestAnUnreadableRecoverabilityIsUnknown(t *testing.T) {
	s := open(t)
	it := item("photos", model.NotRecoverable)
	it.Recoverability = "not_recoverable_ofline"
	if err := s.UpsertItem(it); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows()
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].Recoverability != model.RecoverabilityUnknown || Summarise(rows).UnknownRecoverability.Count != 1 {
		t.Errorf("got %q", rows[0].Recoverability)
	}
}
