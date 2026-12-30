// Package scan walks the pantry roots and reports what is actually there.
//
// Q7: "The scan command shouldn't merely find files. It should identify unknown
// commitments of disk space." So a scan produces two things — presence for items
// the inventory already knows about, and discoveries for everything else.
package scan

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/config"
	"github.com/gostega/code-pantry/internal/digest"
	"github.com/gostega/code-pantry/internal/model"
)

// Found is one file (or one bare git mirror) seen on disk.
type Found struct {
	Path      string
	RelPath   string
	SizeBytes int64
	SHA256    string
	// Files is the sum of each file of a claimed directory that was hashed.
	Files    []digest.NamedSum
	Hashed   bool
	IsGitDir bool
	ModTime  time.Time
}

// Discovery is a Found that no inventory item claims.
//
// ADR-0003 keeps `suggested` strictly separate from the real fields: a proposal
// must never be mistaken for a decision.
type Discovery struct {
	Found
	DetectedKind model.Kind
	Suggested    Suggestion
	Reason       string // set when the file matched an ignore rule
	Ignored      bool
}

// Suggestion is what the tool would guess, offered for a human to accept.
type Suggestion struct {
	Kind           model.Kind
	StorageClass   model.StorageClass
	Recoverability model.Recoverability
}

// Result is one pass over the roots.
type Result struct {
	Claimed     map[string]Found // keyed by item name
	Discoveries []Discovery
	Errors      []error
}

// Options tunes a walk.
type Options struct {
	MinSizeBytes   int64
	HashLimitBytes int64
	Ignore         []config.IgnoreRule
}

// Walk scans one root. Errors on individual files are collected, never fatal:
// one unreadable file must not lose the whole scan (AGENTS.md principle 7).
func Walk(root string, claimedBy map[string]string, opts Options) Result {
	res := Result{Claimed: map[string]Found{}}
	if _, err := os.Stat(root); err != nil {
		// A root that is not there is not an error — it is an offline medium,
		// or a pantry that has not been initialised yet.
		return res
	}

	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			res.Errors = append(res.Errors, err)
			return nil // keep going
		}
		rel, _ := filepath.Rel(root, path)

		if d.IsDir() {
			// A bare git mirror is one item, not a tree of loose objects.
			// Descending into it would produce thousands of meaningless
			// discoveries and hash the same bytes twice.
			//
			// Checked before the claimed-directory case below, because a mirror's
			// path is claimed too and digesting a repository's loose objects
			// would cost a great deal to learn nothing: a git mirror's identity
			// is its refs, not a checksum over its pack files.
			if strings.HasSuffix(path, ".git") {
				f := Found{Path: path, RelPath: rel, IsGitDir: true, SizeBytes: dirSize(path)}
				res.record(f, claimedBy, opts, rel)
				return filepath.SkipDir
			}
			// A raw item is a directory holding its files under their upstream
			// names, so a claimed directory is ONE row. Walking into it would
			// file every asset as a separate unreviewed discovery and leave the
			// item itself looking absent.
			if _, claimed := claimedBy[rel]; claimed && rel != "." {
				if digest.IsHollow(path) {
					return filepath.SkipDir
				}
				f := Found{Path: path, RelPath: rel, SizeBytes: dirSize(path)}
				if opts.HashLimitBytes == 0 || f.SizeBytes <= opts.HashLimitBytes {
					if sums, err := digest.Files(path); err == nil {
						f.Files, f.SHA256, f.Hashed = sums, digest.OfFiles(sums), true
					} else {
						res.Errors = append(res.Errors, err)
					}
				}
				res.record(f, claimedBy, opts, rel)
				return filepath.SkipDir
			}
			return nil
		}
		if digest.IsPartial(path) {
			// An interrupted download, not a commitment of disk space anyone has
			// to decide about. It is the raw driver's working state: the next
			// sync either finishes it or discards it, and until then it has
			// never been verified as anything.
			return nil
		}
		info, err := d.Info()
		if err != nil {
			res.Errors = append(res.Errors, err)
			return nil
		}
		if info.Size() < opts.MinSizeBytes {
			// A discovery report listing every .gitignore buries the 4.7 GB
			// file you actually needed to see.
			return nil
		}
		f := Found{Path: path, RelPath: rel, SizeBytes: info.Size(), ModTime: info.ModTime()}
		if opts.HashLimitBytes == 0 || info.Size() <= opts.HashLimitBytes {
			if sum, err := digest.File(path); err == nil {
				f.SHA256, f.Hashed = sum, true
			} else {
				res.Errors = append(res.Errors, err)
			}
		}
		res.record(f, claimedBy, opts, rel)
		return nil
	})
	return res
}

func (r *Result) record(f Found, claimedBy map[string]string, opts Options, rel string) {
	if name, ok := claimedBy[rel]; ok {
		r.Claimed[name] = f
		return
	}
	d := Discovery{Found: f, DetectedKind: DetectKind(f)}
	if rule, ok := matchIgnore(f, opts.Ignore); ok {
		d.Ignored, d.Reason = true, rule.Reason
	}
	d.Suggested = suggest(d.DetectedKind)
	r.Discoveries = append(r.Discoveries, d)
}

func matchIgnore(f Found, rules []config.IgnoreRule) (config.IgnoreRule, bool) {
	for _, r := range rules {
		if r.SHA256 != "" && f.SHA256 != "" && strings.EqualFold(r.SHA256, f.SHA256) {
			return r, true
		}
		if r.Path == "" {
			continue
		}
		if r.Recursive && strings.HasPrefix(f.Path, strings.TrimSuffix(r.Path, "/")+"/") {
			return r, true
		}
		if f.Path == r.Path || f.RelPath == r.Path {
			return r, true
		}
	}
	return config.IgnoreRule{}, false
}

// DetectKind guesses what a file is from its name. Deliberately conservative:
// a wrong guess presented as a suggestion is cheap, but the guess must never
// become the item's actual Kind without a human accepting it (ADR-0003).
func DetectKind(f Found) model.Kind {
	if f.IsGitDir {
		return model.KindSource
	}
	name := strings.ToLower(filepath.Base(f.Path))
	switch {
	case strings.HasSuffix(name, ".iso"):
		return model.KindISO
	case strings.HasSuffix(name, ".gguf"), strings.HasSuffix(name, ".safetensors"),
		strings.HasSuffix(name, ".ckpt"), strings.HasSuffix(name, ".pt"):
		return model.KindModel
	case strings.HasSuffix(name, ".zim"):
		return model.KindDataset
	case strings.HasSuffix(name, ".deb"), strings.HasSuffix(name, ".rpm"),
		strings.HasSuffix(name, ".whl"), strings.HasSuffix(name, ".apk"):
		return model.KindPackageSet
	case strings.HasSuffix(name, ".tar"), strings.HasSuffix(name, ".tar.gz"),
		strings.HasSuffix(name, ".tgz"), strings.HasSuffix(name, ".zip"),
		strings.HasSuffix(name, ".xz"), strings.HasSuffix(name, ".zst"):
		return model.KindArchive
	case strings.HasSuffix(name, ".appimage"), strings.HasSuffix(name, ".exe"),
		strings.HasSuffix(name, ".efi"), strings.HasSuffix(name, ".kpxe"),
		strings.HasSuffix(name, ".img"):
		return model.KindRelease
	}
	return model.KindFile
}

// suggest proposes a classification for a discovery.
//
// The proposal for anything bulky and opaque leans pessimistic —
// not_recoverable_offline — because the cost of the two errors is not
// symmetric: wrongly protecting a file wastes disk, wrongly marking one
// disposable loses something irreplaceable.
func suggest(k model.Kind) Suggestion {
	switch k {
	case model.KindISO, model.KindModel, model.KindDataset:
		return Suggestion{Kind: k, StorageClass: model.ClassCritical, Recoverability: model.NotRecoverable}
	case model.KindSource:
		return Suggestion{Kind: k, StorageClass: model.ClassSource, Recoverability: model.SourceNotVerified}
	default:
		return Suggestion{Kind: k, StorageClass: model.ClassAssets, Recoverability: model.RecoverabilityUnknown}
	}
}

func dirSize(root string) int64 {
	var total int64
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || digest.IsPartial(path) {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
