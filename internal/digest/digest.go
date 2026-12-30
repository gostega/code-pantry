// Package digest defines the one rule for "what is this item's sha256".
//
// It exists so the raw driver and the scanner cannot drift apart. The driver
// computes a digest as it downloads; the scanner recomputes it later from the
// bytes on disk. If those two used different rules, every scan after a sync
// would rewrite the ledger with a different checksum for a file nobody touched —
// and the ledger would be reporting corruption that never happened.
//
// One function, two callers, no chance of disagreement.
package digest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// File returns the sha256 of one file, as lowercase hex with no prefix.
func File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return Reader(f)
}

// Reader returns the sha256 of everything readable from r.
func Reader(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// NamedSum pairs a file's path within an item with its own sha256.
type NamedSum struct {
	// Name is relative to the item directory, slash-separated, so a digest
	// computed on one machine matches one computed on another.
	Name   string
	SHA256 string
	// Mod is when the file was last written. It is no part of any digest: Holds
	// uses it to guess which files came later.
	Mod time.Time
}

// OfFiles returns the digest for an item made of the given files.
//
// A raw item is a directory holding its files under their upstream names — that
// is the only layout the item's path can be known without asking the network
// first, and it keeps the version in the filename where a human reading the
// drive can see it. So an item generally has several sums and the ledger has one
// column, and this is the rule that reconciles them:
//
//   - exactly one file: that file's own sha256, unchanged. This is the common
//     case, and it is the value a curator can eyeball against the SHA256SUMS
//     file upstream publishes. Wrapping it in a manifest hash would make the
//     one number anybody ever checks by hand unverifiable.
//   - several files: the sha256 of a sorted "<sum>  <name>" manifest, which is
//     stable across filesystems that return directory entries in any order.
//   - none: empty, because an item with no bytes has no checksum, and inventing
//     the digest of the empty manifest would make "nothing here" look verified.
func OfFiles(sums []NamedSum) string {
	switch len(sums) {
	case 0:
		return ""
	case 1:
		return sums[0].SHA256
	}
	ordered := append([]NamedSum(nil), sums...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Name < ordered[j].Name })

	h := sha256.New()
	for _, s := range ordered {
		fmt.Fprintf(h, "%s  %s\n", s.SHA256, s.Name)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// OfDir walks dir and returns the digest of what it holds, by the same rule.
//
// Partial downloads are excluded: they are the raw driver's in-flight state, not
// content, and letting one into the digest would make an item's checksum change
// every time a sync was interrupted.
func OfDir(dir string) (string, error) {
	sums, err := Files(dir)
	if err != nil {
		return "", err
	}
	return OfFiles(sums), nil
}

// Files is the sum of each file OfDir counts.
func Files(dir string) ([]NamedSum, error) {
	var sums []NamedSum
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || IsPartial(path) {
			return err
		}
		sum, err := File(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		s := NamedSum{Name: filepath.ToSlash(rel), SHA256: sum}
		if fi, err := os.Stat(path); err == nil {
			s.Mod = fi.ModTime()
		}
		sums = append(sums, s)
		return nil
	})
	return sums, err
}

// Holds reports whether every file a digest was made from is still there and
// unchanged, whatever has been added since.
//
// A new release lands beside the old one, so an item's digest changes without
// anything being wrong with it. Only the digest was kept, not a sum for each
// file, so this leaves the newest files out one after another until what is left
// gives the recorded digest. The dates only decide what is tried: a match is
// proof whatever they say, and a damaged file can never produce one.
func Holds(files []NamedSum, recorded string) bool {
	left := append([]NamedSum(nil), files...)
	sort.SliceStable(left, func(i, j int) bool { return left[i].Mod.Before(left[j].Mod) })
	for tries := 0; len(left) > 0 && tries < maxTries; tries++ {
		if OfFiles(left) == recorded {
			return true
		}
		left = left[:len(left)-1]
	}
	return false
}

// maxTries bounds Holds on an item of very many files, where each try costs a
// sort. Past it the answer is "cannot tell", which is treated as no.
const maxTries = 2000

// PartialSuffix marks a download in flight. A file carrying it has never been
// verified and may be a fragment.
const PartialSuffix = ".part"

// IsPartial reports whether a path is a download in flight.
func IsPartial(path string) bool { return strings.HasSuffix(path, PartialSuffix) }

// IsHollow reports whether path is a folder with no finished file in it. That is
// what a download that failed leaves behind, and it is not a copy of anything.
// A folder that cannot be read all the way through is not called hollow.
func IsHollow(path string) bool {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	return filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || p != path && IsPartial(p) {
			return nil
		}
		return fs.ErrExist
	}) == nil
}

// Normalise accepts a checksum as a curator would write it — "sha256:<hex>" or
// bare hex — and returns the bare lowercase hex.
//
// Any other algorithm is rejected rather than ignored. A tool that silently
// skips a checksum it cannot parse reports "verified" for a file it never
// checked, which is worse than refusing.
func Normalise(declared string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(declared))
	if s == "" {
		return "", nil
	}
	if alg, rest, found := strings.Cut(s, ":"); found {
		if alg != "sha256" {
			return "", fmt.Errorf("checksum %q: only sha256 is supported", declared)
		}
		s = strings.TrimSpace(rest)
	}
	if len(s) != 64 {
		return "", fmt.Errorf("checksum %q: a sha256 is 64 hex characters, got %d", declared, len(s))
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", fmt.Errorf("checksum %q is not hex", declared)
	}
	return s, nil
}
