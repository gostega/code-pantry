package app

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A pantry on a filesystem too small to hold what it is being asked to hold.
//
// This is the one test that needs a real, genuinely full filesystem. RLIMIT_FSIZE
// would be easier but produces EFBIG, which is a different errno down a different
// code path — testing the handling of an error the tool will never actually see
// is worse than not testing it.
//
// Three ways to get one, in order of preference:
//
//  1. CODE_PANTRY_SMALL_FS names a small filesystem somebody already mounted.
//     CI uses this, because it can sudo and does not have to guess.
//  2. unshare -Ur -m, which lets an unprivileged user mount a sized tmpfs in a
//     private mount namespace. No daemon, no image, no root, milliseconds.
//     Docker would also work — `--tmpfs /pantry:size=3m`, unprivileged, since
//     the daemon does the mount — but it costs a container start per test and
//     makes `make test` depend on a running daemon.
//  3. Skip. Ubuntu 24.04's AppArmor can block unprivileged user namespaces, so
//     this is a real outcome on real machines and must not fail the suite.
func smallFS(t *testing.T, sizeMB int) string {
	t.Helper()
	if dir := os.Getenv("CODE_PANTRY_SMALL_FS"); dir != "" {
		sub := filepath.Join(dir, fmt.Sprintf("t%d", os.Getpid()))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatalf("CODE_PANTRY_SMALL_FS=%s is not usable: %v", dir, err)
		}
		t.Cleanup(func() { os.RemoveAll(sub) })
		return sub
	}
	t.Skip("no small filesystem available: set CODE_PANTRY_SMALL_FS, " +
		"or run under `unshare -Ur -m` (see inSmallFS)")
	return ""
}

// inSmallFS runs fn inside a private mount namespace holding a sized tmpfs,
// by re-executing this test binary under unshare. Returns the combined output.
//
// The re-exec is what makes it work at all: mounting requires being in the new
// namespace, and a Go test cannot unshare itself once its runtime has threads.
func inSmallFS(t *testing.T, testName string, sizeMB int) (string, bool) {
	t.Helper()
	if os.Getenv("CODE_PANTRY_IN_SMALL_FS") == "1" {
		return "", false // already inside; the caller should just run
	}
	// A real small filesystem was handed to us — CI mounts one, because a
	// runner's kernel may refuse unprivileged user namespaces and a test that
	// silently skips is a test nobody is running. The unshare dance below is
	// the FALLBACK for a developer's machine, not the primary path, and trying
	// it first is what made CI skip the very tests it mounts a tmpfs to
	// guarantee.
	if os.Getenv("CODE_PANTRY_SMALL_FS") != "" {
		return "", false
	}
	if _, err := exec.LookPath("unshare"); err != nil {
		t.Skip("unshare not available")
	}
	self, err := os.Executable()
	if err != nil {
		t.Skip("cannot locate the test binary")
	}
	script := fmt.Sprintf(
		`mkdir -p /tmp/cp-small && mount -t tmpfs -o size=%dm tmpfs /tmp/cp-small && exec "$1" -test.run '^%s$' -test.v`,
		sizeMB, testName)
	cmd := exec.Command("unshare", "-Ur", "-m", "sh", "-c", script, "sh", self)
	cmd.Env = append(os.Environ(),
		"CODE_PANTRY_IN_SMALL_FS=1",
		"CODE_PANTRY_SMALL_FS=/tmp/cp-small")
	out, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(out), "PASS") && !strings.Contains(string(out), "FAIL") {
		// unshare itself refused — AppArmor, a hardened kernel, a container
		// without the capability. Not a failure of the code under test.
		t.Skipf("unprivileged user namespaces unavailable: %v\n%s", err, out)
	}
	return string(out), true
}

func TestAFullDiskDoesNotCostYouTheLedger(t *testing.T) {
	if out, delegated := inSmallFS(t, "TestAFullDiskDoesNotCostYouTheLedger", 3); delegated {
		if strings.Contains(out, "FAIL") {
			t.Fatalf("failed inside the small filesystem:\n%s", out)
		}
		return
	}
	base := smallFS(t, 3)

	// 5 MB of file, 3 MB of filesystem.
	body := []byte(strings.Repeat("survival kit ", 400000))
	srv := rawServer(t, map[string][]byte{"big.iso": body})
	invPath := filepath.Join(t.TempDir(), "inv.yaml")
	os.WriteFile(invPath, []byte(`assets:
  - name: big-iso
    kind: iso
    driver: raw
    source:
      url: `+srv.URL+`/dl/big.iso
    storage_class: assets
    recoverability: not_recoverable_offline
  - name: second-iso
    kind: iso
    driver: raw
    source:
      url: `+srv.URL+`/dl/big.iso
    storage_class: assets
    recoverability: unknown
`), 0o644)

	p, err := Open(Options{Base: base, InventoryPath: invPath, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.Raw.APIBase = srv.URL
	p.Init()
	p.Reconcile()

	res := p.Sync(context.Background(), "")

	// Principle 7: the disk filling on the first item must not stop the second
	// being attempted and reported.
	if len(res.Results) != 2 {
		t.Errorf("%d item(s) reported; a full disk stopped the run early", len(res.Results))
	}
	var sawENOSPC bool
	for _, r := range res.Results {
		if r.Err == nil {
			continue
		}
		msg := r.Err.Error()
		if !strings.Contains(msg, "no space left on device") {
			continue
		}
		sawENOSPC = true
		// The operator is standing at a full disk. The message has to name the
		// file holding the space and both ways out, or they are hunting for a
		// fragment they do not know exists.
		for _, want := range []string{".part", "delete it", "free space elsewhere"} {
			if !strings.Contains(msg, want) {
				t.Errorf("the out-of-space message never mentions %q:\n  %s", want, msg)
			}
		}
	}
	if !sawENOSPC {
		t.Fatalf("the disk did not actually fill; the test proved nothing: %+v", res.Results)
	}

	// No presence row may claim bytes that never landed.
	rows, _, err := p.Rows()
	if err != nil {
		t.Fatalf("the ledger became unreadable on a full disk: %v", err)
	}
	for _, r := range rows {
		for _, c := range r.Copies {
			if c.SizeBytes > 0 && c.SHA256 == "" {
				continue // a size with no sum is an honest partial observation
			}
			if c.SHA256 != "" && c.SizeBytes == 0 {
				t.Errorf("%s: ledger claims a checksum for bytes that never landed", r.Name)
			}
		}
	}
}

func TestTheLedgerSurvivesEnospcIntact(t *testing.T) {
	// The reassuring half, locked in so it stays true. ADR-0002 chose SQLite
	// plus a text mirror so the pantry stays legible when things are broken; a
	// ledger that corrupted itself the first time a disk filled would defeat
	// the entire premise.
	if out, delegated := inSmallFS(t, "TestTheLedgerSurvivesEnospcIntact", 3); delegated {
		if strings.Contains(out, "FAIL") {
			t.Fatalf("failed inside the small filesystem:\n%s", out)
		}
		return
	}
	base := smallFS(t, 3)
	body := []byte(strings.Repeat("x", 5_000_000))
	srv := rawServer(t, map[string][]byte{"big.iso": body})
	invPath := filepath.Join(t.TempDir(), "inv.yaml")
	os.WriteFile(invPath, []byte(`assets:
  - name: big-iso
    kind: iso
    driver: raw
    source:
      url: `+srv.URL+`/dl/big.iso
    storage_class: assets
    recoverability: not_recoverable_offline
`), 0o644)

	p, err := Open(Options{Base: base, InventoryPath: invPath, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	p.Raw.APIBase = srv.URL
	p.Init()
	p.Reconcile()
	p.Sync(context.Background(), "")
	dbPath := p.LedgerDB()
	p.Close()

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("the ledger cannot be opened after ENOSPC: %v", err)
	}
	defer db.Close()
	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatalf("integrity_check failed to run: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("the ledger was corrupted by a full disk: %s", integrity)
	}
	var items int
	if err := db.QueryRow(`SELECT count(*) FROM items`).Scan(&items); err != nil {
		t.Fatalf("the ledger's contents are unreadable: %v", err)
	}
	if items == 0 {
		t.Error("the ledger lost the item it had recorded before the disk filled")
	}
}
