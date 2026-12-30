package digest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestHoldsFindsTheRecordedFilesAmongNewerOnes(t *testing.T) {
	at := func(n int) time.Time { return time.Unix(int64(n), 0) }
	a := NamedSum{Name: "z", SHA256: strings.Repeat("a", 64), Mod: at(1)}
	b := NamedSum{Name: "m", SHA256: strings.Repeat("b", 64), Mod: at(2)}
	c := NamedSum{Name: "a", SHA256: strings.Repeat("c", 64), Mod: at(3)}
	bad := a
	bad.SHA256 = strings.Repeat("d", 64)
	for name, tc := range map[string]struct {
		files    []NamedSum
		recorded []NamedSum
		want     bool
	}{
		"unchanged":           {[]NamedSum{a, b}, []NamedSum{a, b}, true},
		"one added":           {[]NamedSum{c, b, a}, []NamedSum{a, b}, true},
		"two added to one":    {[]NamedSum{c, b, a}, []NamedSum{a}, true},
		"one gone":            {[]NamedSum{a}, []NamedSum{a, b}, false},
		"damaged":             {[]NamedSum{bad}, []NamedSum{a}, false},
		"damaged, with a new": {[]NamedSum{bad, b}, []NamedSum{a}, false},
	} {
		if got := Holds(tc.files, OfFiles(tc.recorded)); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if Holds(nil, "") {
		t.Error("nothing at all proves nothing")
	}
}

func TestAFolderWithNoFinishedFileIsHollow(t *testing.T) {
	dir := t.TempDir()
	put := func(rel string) string {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	put("parts/deep/a.iso.part")
	put("held/deep/a.iso")
	os.MkdirAll(filepath.Join(dir, "empty/deep"), 0o755)
	os.Symlink(filepath.Join(dir, "held"), filepath.Join(dir, "link"))
	os.Symlink(filepath.Join(dir, "empty"), filepath.Join(dir, "link to empty"))
	for name, want := range map[string]bool{
		"parts": true, "empty": true, "link to empty": true, "held": false, "link": false,
		"held/deep/a.iso": false, "parts/deep/a.iso.part": false, "nothing": false,
	} {
		if got := IsHollow(filepath.Join(dir, name)); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if os.Getuid() != 0 {
		shut := filepath.Join(dir, "shut")
		os.Mkdir(shut, 0)
		defer os.Chmod(shut, 0o755)
		if IsHollow(shut) {
			t.Error("a folder that cannot be read is not known to be empty")
		}
	}
}
