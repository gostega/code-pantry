package scan

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gostega/code-pantry/internal/config"
	"github.com/gostega/code-pantry/internal/digest"
	"github.com/gostega/code-pantry/internal/model"
)

func write(t *testing.T, path string, size int) string {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMissingRootIsNotAnError(t *testing.T) {
	// An absent root is an offline medium or an uninitialised pantry, not a
	// failure. AGENTS.md principle 3.
	res := Walk(filepath.Join(t.TempDir(), "nope"), nil, Options{})
	if len(res.Errors) != 0 {
		t.Errorf("a missing root produced errors: %v", res.Errors)
	}
	if len(res.Discoveries) != 0 {
		t.Error("a missing root produced discoveries")
	}
}

func TestBareGitMirrorIsOneItemNotAThousand(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "infra", "ventoy.git", "HEAD"), 64)
	write(t, filepath.Join(root, "infra", "ventoy.git", "objects", "pack", "p.pack"), 5000)
	write(t, filepath.Join(root, "infra", "ventoy.git", "objects", "pack", "p.idx"), 500)

	res := Walk(root, nil, Options{})
	if len(res.Discoveries) != 1 {
		t.Fatalf("a bare mirror must be one discovery, got %d", len(res.Discoveries))
	}
	d := res.Discoveries[0]
	if !d.IsGitDir || d.DetectedKind != model.KindSource {
		t.Errorf("mirror detected as %s/%v", d.DetectedKind, d.IsGitDir)
	}
	if d.SizeBytes < 5000 {
		t.Errorf("mirror size should aggregate its contents, got %d", d.SizeBytes)
	}
}

func TestTinyFilesAreSkippedSoTheReportStaysReadable(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, ".gitignore"), 12)
	write(t, filepath.Join(root, "big.iso"), 9000)
	res := Walk(root, nil, Options{MinSizeBytes: 4096})
	if len(res.Discoveries) != 1 || res.Discoveries[0].DetectedKind != model.KindISO {
		t.Fatalf("expected only the iso, got %+v", res.Discoveries)
	}
}

func TestClaimedFilesAreNotDiscoveries(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "isos", "proxmox.iso"), 9000)
	write(t, filepath.Join(root, "isos", "mystery.iso"), 9000)

	claimed := map[string]string{filepath.Join("isos", "proxmox.iso"): "proxmox-ve-iso"}
	res := Walk(root, claimed, Options{MinSizeBytes: 1})

	if _, ok := res.Claimed["proxmox-ve-iso"]; !ok {
		t.Error("the inventoried file should be reported as claimed")
	}
	if len(res.Discoveries) != 1 || filepath.Base(res.Discoveries[0].Path) != "mystery.iso" {
		t.Errorf("only the unclaimed file should be a discovery, got %+v", res.Discoveries)
	}
}

func TestIgnoreRulesSuppressWithoutForgetting(t *testing.T) {
	// ADR-0003: an ignored file stays known and sized, it is just unflagged.
	root := t.TempDir()
	write(t, filepath.Join(root, "tmp", "scratch.img"), 9000)
	opts := Options{
		MinSizeBytes: 1,
		Ignore: []config.IgnoreRule{{
			Path: filepath.Join(root, "tmp"), Recursive: true, Reason: "temporary test data",
		}},
	}
	res := Walk(root, nil, opts)
	if len(res.Discoveries) != 1 {
		t.Fatalf("an ignored file must still be discovered, got %d", len(res.Discoveries))
	}
	d := res.Discoveries[0]
	if !d.Ignored {
		t.Error("the file should be marked ignored")
	}
	if d.Reason != "temporary test data" {
		t.Errorf("the reason must survive to the report, got %q", d.Reason)
	}
	if d.SizeBytes == 0 {
		t.Error("an ignored file must keep its size so pressure-plan still knows it costs space")
	}
}

func TestIgnoreBySHA256(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "dupe.iso"), 4096)
	first := Walk(root, nil, Options{MinSizeBytes: 1})
	sum := first.Discoveries[0].SHA256
	if sum == "" {
		t.Fatal("expected the file to be hashed")
	}
	res := Walk(root, nil, Options{
		MinSizeBytes: 1,
		Ignore:       []config.IgnoreRule{{SHA256: sum, Reason: "duplicate of another ISO"}},
	})
	if !res.Discoveries[0].Ignored {
		t.Error("a sha256 ignore rule did not match")
	}
}

func TestLargeFilesSkipHashingButAreStillFound(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "huge.bin"), 20000)
	res := Walk(root, nil, Options{MinSizeBytes: 1, HashLimitBytes: 1000})
	d := res.Discoveries[0]
	if d.Hashed || d.SHA256 != "" {
		t.Error("a file over the hash limit must not be hashed on a routine scan")
	}
	if d.SizeBytes != 20000 {
		t.Error("it must still be found and sized")
	}
}

func TestDetectKind(t *testing.T) {
	for name, want := range map[string]model.Kind{
		"debian-13.iso":              model.KindISO,
		"qwen-coder-7b.gguf":         model.KindModel,
		"wikipedia_en_all.zim":       model.KindDataset,
		"ventoy-1.1.17-linux.tar.gz": model.KindArchive,
		"docker-ce_27_amd64.deb":     model.KindPackageSet,
		"netboot.xyz.efi":            model.KindRelease,
		"notes.txt":                  model.KindFile,
	} {
		if got := DetectKind(Found{Path: "/x/" + name}); got != want {
			t.Errorf("%s → %s, want %s", name, got, want)
		}
	}
}

func TestSuggestionsLeanPessimisticForBulkyOpaqueThings(t *testing.T) {
	// The two errors are not symmetric: wrongly protecting a file wastes disk,
	// wrongly marking one disposable loses something irreplaceable.
	for _, k := range []model.Kind{model.KindISO, model.KindModel, model.KindDataset} {
		s := suggest(k)
		if s.Recoverability != model.NotRecoverable || s.StorageClass != model.ClassCritical {
			t.Errorf("%s suggested %s/%s; bulky opaque things should be proposed as protected", k, s.Recoverability, s.StorageClass)
		}
	}
	// And anything unclear stays unknown rather than being guessed disposable.
	if s := suggest(model.KindFile); s.Recoverability != model.RecoverabilityUnknown {
		t.Errorf("an unidentified file suggested %q, want unknown", s.Recoverability)
	}
}

func TestSuggestionIsSeparateFromTheRealFields(t *testing.T) {
	// ADR-0003: a proposal must never be mistaken for a decision.
	root := t.TempDir()
	write(t, filepath.Join(root, "mystery.iso"), 9000)
	d := Walk(root, nil, Options{MinSizeBytes: 1}).Discoveries[0]
	if d.Suggested.Recoverability == "" {
		t.Error("expected a suggestion")
	}
	// The Discovery type carries no Recoverability field of its own — the only
	// classification present is inside Suggested. If that ever changes, this
	// test should be revisited along with ADR-0003.
	if d.DetectedKind != model.KindISO {
		t.Errorf("detected kind = %q", d.DetectedKind)
	}
}

func TestUnreadableFileDoesNotLoseTheScan(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; permissions are not enforced")
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "good.iso"), 9000)
	bad := write(t, filepath.Join(root, "bad.iso"), 9000)
	os.Chmod(bad, 0o000)
	t.Cleanup(func() { os.Chmod(bad, 0o644) })

	res := Walk(root, nil, Options{MinSizeBytes: 1})
	if len(res.Errors) == 0 {
		t.Error("the unreadable file should have produced a collected error")
	}
	var sawGood bool
	for _, d := range res.Discoveries {
		if filepath.Base(d.Path) == "good.iso" {
			sawGood = true
		}
	}
	if !sawGood {
		t.Error("one unreadable file must not lose the rest of the scan")
	}
}

func TestAClaimedRawItemDirectoryIsOneRow(t *testing.T) {
	// A raw item is a directory holding its files under their upstream names.
	// Walking into it would file every asset as a separate unreviewed discovery
	// and leave the item itself looking absent from its own pantry.
	root := t.TempDir()
	item := filepath.Join(root, "boot", "netbootxyz-boot-artifacts")
	write(t, filepath.Join(item, "netboot.xyz.iso"), 9000)
	write(t, filepath.Join(item, "netboot.xyz.efi"), 5000)
	write(t, filepath.Join(item, "menus.tar.gz"), 6000)

	claims := map[string]string{"boot/netbootxyz-boot-artifacts": "netbootxyz-boot-artifacts"}
	res := Walk(root, claims, Options{})

	if len(res.Discoveries) != 0 {
		t.Errorf("a claimed item's files became %d discoveries: %+v",
			len(res.Discoveries), res.Discoveries)
	}
	f, ok := res.Claimed["netbootxyz-boot-artifacts"]
	if !ok {
		t.Fatalf("the item was not recorded as present: %+v", res.Claimed)
	}
	if f.SizeBytes != 20000 {
		t.Errorf("size = %d, want the whole directory's 20000", f.SizeBytes)
	}
	if f.SHA256 == "" {
		t.Error("a claimed directory needs a digest, or the ledger has no checksum for it")
	}
}

func TestAClaimedSingleFileItemDigestsToTheFilesOwnSum(t *testing.T) {
	// The number a curator can check by hand against upstream's SHA256SUMS.
	root := t.TempDir()
	item := filepath.Join(root, "iso", "proxmox-ve-iso")
	os.MkdirAll(item, 0o755)
	os.WriteFile(filepath.Join(item, "proxmox-ve.iso"), []byte("iso bytes"), 0o644)

	res := Walk(root, map[string]string{"iso/proxmox-ve-iso": "proxmox-ve-iso"}, Options{})
	own, err := digest.File(filepath.Join(item, "proxmox-ve.iso"))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Claimed["proxmox-ve-iso"].SHA256; got != own {
		t.Errorf("digest = %s, want the file's own sum %s", got, own)
	}
}

func TestPartialDownloadsAreNotCommitmentsOfDiskSpace(t *testing.T) {
	// A .part file is the raw driver's working state: the next sync either
	// finishes it or discards it, and until then it has never been verified as
	// anything. Reporting it as an unreviewed discovery would ask the curator to
	// rule on a fragment.
	root := t.TempDir()
	write(t, filepath.Join(root, "big.iso.part"), 9000)
	write(t, filepath.Join(root, "real.iso"), 9000)

	res := Walk(root, nil, Options{})
	if len(res.Discoveries) != 1 {
		t.Fatalf("expected only the finished iso, got %d: %+v", len(res.Discoveries), res.Discoveries)
	}
	if filepath.Base(res.Discoveries[0].Path) != "real.iso" {
		t.Errorf("discovered %s", res.Discoveries[0].Path)
	}
}

func TestAGitMirrorIsNotDigestedEvenWhenClaimed(t *testing.T) {
	// A mirror's identity is its refs, not a checksum over its pack files, and
	// hashing one on every scan would cost a great deal to learn nothing.
	root := t.TempDir()
	write(t, filepath.Join(root, "ventoy.git", "HEAD"), 64)
	write(t, filepath.Join(root, "ventoy.git", "objects", "pack", "p.pack"), 5000)

	res := Walk(root, map[string]string{"ventoy.git": "ventoy"}, Options{})
	f, ok := res.Claimed["ventoy"]
	if !ok {
		t.Fatal("the mirror was not recorded as present")
	}
	if !f.IsGitDir {
		t.Error("a claimed mirror lost its git-directory handling")
	}
	if f.SHA256 != "" {
		t.Error("a git mirror was hashed")
	}
}
