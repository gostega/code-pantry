package digest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSingleFileItemKeepsTheFilesOwnSum(t *testing.T) {
	// The property that matters: for a one-file item the ledger's checksum is
	// the number upstream publishes, so a curator can check it by eye against a
	// SHA256SUMS file. A manifest hash here would be unverifiable by hand.
	dir := t.TempDir()
	path := filepath.Join(dir, "thing.iso")
	if err := os.WriteFile(path, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	own, err := File(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := OfDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != own {
		t.Errorf("OfDir = %s, want the file's own sum %s", got, own)
	}
}

func TestMultiFileDigestIgnoresWalkOrder(t *testing.T) {
	sums := []NamedSum{
		{Name: "b.img", SHA256: "bbb"},
		{Name: "a.efi", SHA256: "aaa"},
		{Name: "c.tar.gz", SHA256: "ccc"},
	}
	reversed := []NamedSum{sums[2], sums[0], sums[1]}
	if OfFiles(sums) != OfFiles(reversed) {
		t.Error("the digest changed with the order the files were listed in; a " +
			"scan on another filesystem would report corruption that did not happen")
	}
	if OfFiles(sums) == "" {
		t.Error("a multi-file item must still have a digest")
	}
}

func TestNoFilesHasNoDigest(t *testing.T) {
	// Not the hash of the empty manifest: that would make "nothing here" look
	// like something that had been verified.
	if got := OfFiles(nil); got != "" {
		t.Errorf("OfFiles(nil) = %q, want empty", got)
	}
}

func TestPartialDownloadsAreOutsideTheDigest(t *testing.T) {
	// Otherwise an item's checksum changes every time a sync is interrupted.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "thing.iso"), []byte("payload"), 0o644)
	clean, err := OfDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "other.iso"+PartialSuffix), []byte("half"), 0o644)
	withPart, err := OfDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if clean != withPart {
		t.Error("an in-flight download changed the item's digest")
	}
}

func TestNormaliseAcceptsBothSpellingsAndRefusesTheRest(t *testing.T) {
	const hex64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, in := range []string{hex64, "sha256:" + hex64, "SHA256:" + strings.ToUpper(hex64)} {
		got, err := Normalise(in)
		if err != nil {
			t.Fatalf("Normalise(%q): %v", in, err)
		}
		if got != hex64 {
			t.Errorf("Normalise(%q) = %q", in, got)
		}
	}
	// A checksum the tool cannot parse must be an error, never a skipped check:
	// silently ignoring it reports "verified" for a file nobody looked at.
	for _, bad := range []string{"md5:" + hex64, "sha512:" + hex64, "abc", hex64 + "ff", "sha256:nothex" + hex64[6:]} {
		if _, err := Normalise(bad); err == nil {
			t.Errorf("Normalise(%q) was accepted", bad)
		}
	}
	if got, err := Normalise(""); err != nil || got != "" {
		t.Errorf(`Normalise("") = %q, %v; an undeclared checksum is not an error`, got, err)
	}
}
