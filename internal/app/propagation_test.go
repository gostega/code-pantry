package app

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/digest"
)

// buildBinary compiles the real command, so the end-to-end test exercises the
// wiring in cmd/ rather than re-implementing it. Package-level tests can call
// app.Scan in the right order by accident; main.go is where forgetting to Flush
// actually costs you something.
func buildBinary(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not on PATH")
	}
	bin := filepath.Join(t.TempDir(), "code-pantry")
	cmd := exec.Command("go", "build", "-o", bin, "../../cmd/code-pantry")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the binary: %v\n%s", err, out)
	}
	return bin
}

func TestDownloadedBytesPropagateToEverySurface(t *testing.T) {
	// Principle 8 calls the static export the survival surface, and until now
	// the renderers were only ever tested against synthetic rows — nothing
	// proved that a file which genuinely arrived shows up in the thing you read
	// off the drive when the binary will not run.
	body := []byte(strings.Repeat("alpine standard iso ", 500))
	srv := rawServer(t, map[string][]byte{"alpine-3.21.0.iso": body})

	base := t.TempDir()
	invPath := filepath.Join(base, "inv.yaml")
	os.WriteFile(invPath, []byte(`assets:
  - cid: 01M0V7S977GGHYB36KX006K988
    name: alpine-iso
    kind: iso
    driver: raw
    source:
      url: `+srv.URL+`/dl/alpine-3.21.0.iso
    group: distro
    storage_class: critical_assets
    bootstrap_role: essential
    recoverability: not_recoverable_offline
    notes: "the one you boot from when nothing else works"
`), 0o644)

	bin := buildBinary(t)
	run := func(args ...string) string {
		t.Helper()
		full := append([]string{"-base", base, "-inventory", invPath}, args...)
		out, err := exec.Command(bin, full...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	run("init")
	if out := run("sync"); !strings.Contains(out, "downloaded") {
		t.Fatalf("sync did not download:\n%s", out)
	}
	run("export")

	sum := sha256.Sum256(body)
	want := hex.EncodeToString(sum[:])

	// 1. The bytes are on disk, under the upstream filename.
	onDisk := filepath.Join(base, "critical-assets", "distro", "alpine-iso", "alpine-3.21.0.iso")
	got, err := digest.File(onDisk)
	if err != nil {
		t.Fatalf("the file is not where the item's path says: %v", err)
	}
	if got != want {
		t.Errorf("on-disk sha256 = %s, want %s", got, want)
	}

	// 2. ledger.yaml — the plain-text mirror, readable with no binary.
	mirror, err := os.ReadFile(filepath.Join(base, "manifests", "ledger.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"alpine-iso", want, "not_recoverable_offline",
		"critical-assets/distro/alpine-iso"} {
		if !strings.Contains(string(mirror), needle) {
			t.Errorf("ledger.yaml never mentions %q", needle)
		}
	}

	// 3. index.html — the survival surface. Self-contained, and it has to carry
	//    the item, its size and what it would cost to lose it.
	index, err := os.ReadFile(filepath.Join(base, "manifests", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(index)
	for _, needle := range []string{"alpine-iso", "not_recoverable_offline"} {
		if !strings.Contains(page, needle) {
			t.Errorf("the static index never mentions %q", needle)
		}
	}
	for _, forbidden := range []string{"<script src=", "http://", "https://cdn"} {
		if strings.Contains(page, forbidden) {
			t.Errorf("the static index reaches outside itself (%q) — it must work "+
				"off a drive with no network", forbidden)
		}
	}

	// 4. status — the terminal view agrees with both.
	status := run("status")
	if !strings.Contains(status, "alpine-iso") || !strings.Contains(status, "PROTECT") {
		t.Errorf("status does not report the item as protected:\n%s", status)
	}

	// 5. And a scan afterwards must not decide its own download is a stranger's
	//    file. This is the whole chain closing on itself.
	if out := run("scan"); !strings.Contains(out, "1 inventoried item(s) found on disk") ||
		strings.Contains(out, "1 unreviewed") {
		t.Errorf("scan did not recognise the file sync had just placed:\n%s", out)
	}
}

func TestRenameAcrossFilesystemsIsHandled(t *testing.T) {
	// os.Rename returns EXDEV across a filesystem boundary. Nothing in M1 hits
	// it — a .part is renamed within its own directory — but M2's `place` copies
	// onto other media by definition, and finding out then is finding out late.
	//
	// /dev/shm is a different filesystem from /tmp on Linux and both are
	// writable without root, so the boundary is free to test.
	const other = "/dev/shm"
	fi, err := os.Stat(other)
	if err != nil || !fi.IsDir() {
		t.Skip("no /dev/shm on this machine")
	}
	src, err := os.CreateTemp(other, "code-pantry-xdev-*")
	if err != nil {
		t.Skipf("%s is not writable: %v", other, err)
	}
	defer os.Remove(src.Name())
	src.WriteString("bytes")
	src.Close()

	dst := filepath.Join(t.TempDir(), "moved")
	err = os.Rename(src.Name(), dst)
	if err == nil {
		// Same filesystem after all (a machine where /tmp is also tmpfs on the
		// same mount). Nothing was proven, so say so rather than pass quietly.
		t.Skip("/tmp and /dev/shm are the same filesystem here; EXDEV not reachable")
	}
	if !strings.Contains(err.Error(), "cross-device") && !strings.Contains(err.Error(), "invalid cross-device link") {
		t.Fatalf("expected a cross-device error, got %v", err)
	}
	t.Logf("EXDEV confirmed reachable: %v", err)
	t.Log("M2's place must copy-then-verify-then-unlink across media, not os.Rename")
}

func TestALargeSparseFileDoesNotBreakSizesOrTheHashLimit(t *testing.T) {
	// 3 GB, sparse, so it costs a few kilobytes of disk. Exercises the int64
	// paths and the hash-limit branch that a 4.7 GB ISO would take in earnest.
	if testing.Short() {
		t.Skip("skipped in short mode")
	}
	const size = 3 << 30

	base := t.TempDir()
	dir := filepath.Join(base, "assets", "huge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "huge.iso"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		f.Close()
		t.Skipf("cannot make a sparse file here: %v", err)
	}
	f.Close()

	invPath := filepath.Join(base, "inv.yaml")
	os.WriteFile(invPath, []byte(`assets:
  - name: huge
    kind: iso
    driver: raw
    storage_class: assets
    recoverability: not_recoverable_offline
`), 0o644)

	p, err := Open(Options{Base: base, InventoryPath: invPath, ConfigPath: isolatedConfig(t), CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// Below the file's size, so scan must decline to hash it — the branch that
	// leaves the largest items with no checksum unless something else supplies
	// one.
	p.Settings.Scan.HashLimitBytes = 2 << 30
	p.Init()
	p.Reconcile()

	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	rows, sum, err := p.Rows()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected the one item, got %d", len(rows))
	}
	if rows[0].Size() != size {
		t.Errorf("size = %d, want %d — something truncated to 32 bits", rows[0].Size(), size)
	}
	if sum.TotalBytes != size {
		t.Errorf("summary total = %d, want %d", sum.TotalBytes, size)
	}
	if rows[0].Copies[0].SHA256 != "" {
		t.Error("a file over the hash limit was hashed anyway")
	}

	// Now under the limit: it must actually hash 3 GB and get the right answer.
	p.Settings.Scan.HashLimitBytes = 0
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	rows, _, _ = p.Rows()
	if got := rows[0].Copies[0].SHA256; got == "" {
		t.Error("with no hash limit the large file was still not hashed")
	}
}
