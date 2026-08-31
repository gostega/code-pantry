package model

import "fmt"

// Legacy field and value names from the original spec, before the storage-class
// and recoverability model settled.
//
// These are accepted, translated, and reported — never rewritten. ADR-0003
// forbids the tool from writing inventory.yaml, so "just migrate the file" is
// not available, and it should not be: the curated inventory is the maintainer's decision
// record and it is his to edit. The tool's job is to read what is actually there
// and say clearly what has drifted.

// LegacyFields holds the pre-rename spellings. They are decoded from the same
// YAML as their modern equivalents and folded in by Normalise.
type LegacyFields struct {
	// Destination was renamed storage_class.
	Destination string `yaml:"destination,omitempty"`
	// Class was a single axis conflating what a thing is with how it is
	// obtained; ADR-0005 split it into kind and driver.
	Class string `yaml:"class,omitempty"`

	// Source fields used to sit at the top level of an item.
	URL         string   `yaml:"url,omitempty"`
	FilePattern string   `yaml:"file_pattern,omitempty"`
	Files       []string `yaml:"files,omitempty"`
	Image       string   `yaml:"image,omitempty"`

	// ExpectedAssetClasses is a curator's note about what assets an item will
	// probably need alongside it. Carried through unchanged — it predates the
	// requires/provides graph and is not the same thing: it is a reminder to a
	// human, not a claim the audit can check.
	ExpectedAssetClasses []string `yaml:"expected_asset_classes,omitempty"`

	// BuildRecipe and Reason were free-text companions to rebuild_status.
	BuildRecipe string `yaml:"build_recipe,omitempty"`
	Reason      string `yaml:"reason,omitempty"`
}

// legacyRecoverability maps superseded values onto the five that survive.
//
// The rebuild_status enum was renamed to recoverability because, as the spec
// put it, "not everything is built — some things are downloaded, exported,
// restored, installed, or regenerated". The mapping below is that rename.
var legacyRecoverability = map[string]Recoverability{
	"buildable_from_cached_source":     FullyRecoverable,
	"buildable_if_toolchain_available": RecoverableWithToolchain,
	"theoretically_buildable":          SourceNotVerified,
	"cannot_build_locally":             NotRecoverable,
}

// legacyKind maps the old `kind:` values, which described the item's role in the
// file rather than what it was.
var legacyKind = map[string]Kind{
	"source_repo": KindSource,
	"asset":       "", // resolved from Class instead
}

// legacyClass maps the old single `class:` axis onto a Kind. The obtaining half
// of the old value becomes a Driver separately.
var legacyClass = map[string]Kind{
	"iso":              KindISO,
	"release_binary":   KindRelease,
	"docker_image":     KindImageSet,
	"model_weights":    KindModel,
	"language_runtime": KindRuntime,
	"docs":             KindDocumentation,
	"documentation":    KindDocumentation,
	"binary":           KindRelease,
	"dataset":          KindDataset,
	"archive":          KindArchive,
	"file":             KindFile,
}

// legacyClassDriver is the obtaining half of the old class axis. Only image
// classes imply a non-raw driver; everything else is a plain download.
var legacyClassDriver = map[string]Driver{
	"docker_image": DriverOCI,
}

// Drift is one instance of superseded vocabulary found in a curated file.
// Collected rather than logged so that `status` can report the whole set once,
// and so a caller that does not care can ignore it.
type Drift struct {
	Item  string
	Field string
	Old   string
	New   string
}

func (d Drift) String() string {
	return fmt.Sprintf("%s: %s %q is the old spelling of %q", d.Item, d.Field, d.Old, d.New)
}

// foldLegacy translates superseded spellings into the current model, returning
// what it changed. Modern fields always win: if both are present the legacy one
// is dropped, because the curator writing a modern field meant it.
func (it *Item) foldLegacy() []Drift {
	var drift []Drift
	note := func(field, old, new string) {
		drift = append(drift, Drift{Item: it.Name, Field: field, Old: old, New: new})
	}

	if it.StorageClass == "" && it.Legacy.Destination != "" {
		it.StorageClass = StorageClass(it.Legacy.Destination)
		note("destination", it.Legacy.Destination, "storage_class")
	}

	// `kind: asset` said nothing about what the thing was; the real answer was
	// in `class:`. Clear it so the class mapping below can speak.
	if k, ok := legacyKind[string(it.Kind)]; ok {
		old := string(it.Kind)
		it.Kind = k
		if k == "" {
			note("kind", old, "kind from class")
		} else {
			note("kind", old, string(k))
			if it.Driver == "" {
				it.Driver = DriverGit
			}
		}
	}

	if it.Legacy.Class != "" {
		if k, ok := legacyClass[it.Legacy.Class]; ok {
			if it.Kind == "" {
				it.Kind = k
				note("class", it.Legacy.Class, string(k))
			}
			if d, ok := legacyClassDriver[it.Legacy.Class]; ok && it.Driver == "" {
				it.Driver = d
			}
		}
	}

	if r, ok := legacyRecoverability[string(it.Recoverability)]; ok {
		note("recoverability", string(it.Recoverability), string(r))
		it.Recoverability = r
	}

	// Source fields that used to sit at the top level.
	if it.Source.URL == "" && it.Legacy.URL != "" {
		it.Source.URL = it.Legacy.URL
	}
	if it.Source.FilePattern == "" && it.Legacy.FilePattern != "" {
		it.Source.FilePattern = it.Legacy.FilePattern
	}
	if len(it.Source.Files) == 0 && len(it.Legacy.Files) > 0 {
		it.Source.Files = it.Legacy.Files
	}
	if it.Source.Image == "" && it.Legacy.Image != "" {
		it.Source.Image = it.Legacy.Image
		if it.Driver == "" {
			it.Driver = DriverOCI
		}
	}
	if it.Notes == "" && it.Legacy.Reason != "" {
		it.Notes = it.Legacy.Reason
	}
	return drift
}
