package model

import (
	"fmt"
	"strings"
)

// Source describes where an item comes from. Which fields are meaningful
// depends on the item's Driver.
type Source struct {
	URL         string `yaml:"url,omitempty"`
	FilePattern string `yaml:"file_pattern,omitempty"`
	Files       []string `yaml:"files,omitempty"`
	Image       string `yaml:"image,omitempty"`
}

// Item is one thing in the pantry — repo or asset, curated or discovered.
// See spec.md §4.
type Item struct {
	CID  string `yaml:"cid"`
	Name string `yaml:"name"`

	Kind   Kind   `yaml:"kind"`
	Driver Driver `yaml:"driver"`
	Source Source `yaml:"source,omitempty"`

	Group         string         `yaml:"group,omitempty"`
	StorageClass  StorageClass   `yaml:"storage_class,omitempty"`
	Priority      string         `yaml:"priority,omitempty"`
	BootstrapRole BootstrapRole  `yaml:"bootstrap_role,omitempty"`
	Recoverability Recoverability `yaml:"recoverability,omitempty"`

	// Placement (M2). Labels are hand-applied; copies is "keep in N places";
	// pin names specific targets. All three compose with a target's `where`
	// rules — see spec.md §5.
	Labels []string `yaml:"labels,omitempty"`
	Copies int      `yaml:"copies,omitempty"`
	Pin    []string `yaml:"pin,omitempty"`

	// Capability graph (M3). The audit is a solver over these — ADR-0006.
	Requires []string `yaml:"requires,omitempty"`
	Provides []string `yaml:"provides,omitempty"`

	// SourceRepo links an asset back to the source it could be rebuilt from.
	// It also supplies a URL for an asset that declares none: several entries in
	// the curated inventory carry only a file_pattern, and the release to match
	// it against is the one belonging to the repo named here.
	SourceRepo string `yaml:"source_repo,omitempty"`

	// Checksum is the curator's declared sha256, written "sha256:<hex>" or as
	// bare hex. Intent, not fact: the ledger records what was actually found,
	// and the two disagreeing is information, never something to reconcile
	// silently (AGENTS.md principle 2). It applies to an item that resolves to a
	// single file — a multi-file item has several sums and one declared value
	// cannot describe them.
	Checksum string `yaml:"checksum,omitempty"`

	Classification Classification `yaml:"classification,omitempty"`
	Notes          string         `yaml:"notes,omitempty"`

	// CIDDeclared records that the cid above came from the curated file rather
	// than being minted by Normalise. It is the difference between an identity
	// and a guess at one: a declared cid survives a rename, which is the whole
	// reason ADR-0008 exists, while a minted one is only ever a stand-in until
	// the curator writes the real one down.
	//
	// Set by the loader, not by Normalise — only the loader ever sees the item
	// as the file spelled it, and Normalise has to stay idempotent.
	CIDDeclared bool `yaml:"-"`

	// Legacy carries the pre-rename spellings so the tool can read the maintainer's
	// curated inventory.yaml without rewriting it. See legacy.go.
	Legacy LegacyFields `yaml:",inline"`
}

// Normalise fills in what can be safely derived and returns the item. It never
// overrides a value the human set: an explicit field always wins, because a
// human may have a reason the tool cannot see.
func (it *Item) Normalise() []Drift {
	drift := it.foldLegacy()
	if it.CID == "" {
		it.CID = NewCID()
	}
	if it.Recoverability == "" {
		it.Recoverability = RecoverabilityUnknown
	}
	if it.Classification == "" {
		it.Classification = Managed
	}
	// Driver first: Kind is inferred FROM it, so inferring Kind earlier reads a
	// driver that has not been decided yet and silently falls through to
	// KindFile. (Caught by TestNormaliseFillsBlanksWithoutOverridingChoices.)
	if it.Driver == "" && it.Source.URL != "" && strings.HasSuffix(it.Source.URL, ".git") {
		it.Driver = DriverGit
	}
	if it.Driver == "" {
		it.Driver = DriverRaw
	}
	if it.Kind == "" && it.Driver == DriverGit {
		it.Kind = KindSource
	}
	if it.Kind == "" {
		it.Kind = KindFile
	}
	if it.StorageClass == "" {
		it.StorageClass = DeriveStorageClass(it.Recoverability, it.Kind)
	}
	return drift
}

// Validate reports every problem with the item at once rather than the first,
// so a person fixing an inventory file sees the whole list in one pass.
func (it *Item) Validate() error {
	var problems []string
	add := func(err error) {
		if err != nil {
			problems = append(problems, err.Error())
		}
	}
	if it.Name == "" {
		problems = append(problems, "name is required")
	}
	if it.CID != "" {
		if err := ValidCID(it.CID); err != nil {
			problems = append(problems, fmt.Sprintf("cid %q is malformed", it.CID))
		}
	}
	add(it.Kind.Valid())
	add(it.Driver.Valid())
	add(it.Recoverability.Valid())
	add(it.StorageClass.Valid())
	add(it.Classification.Valid())
	if it.BootstrapRole != "" {
		add(it.BootstrapRole.Valid())
	}
	if it.Copies < 0 {
		problems = append(problems, "copies cannot be negative")
	}
	if len(problems) > 0 {
		return fmt.Errorf("item %q: %s", it.Name, strings.Join(problems, "; "))
	}
	return nil
}

// RelPath is where the item's bytes live beneath a pantry root: its storage
// class directory, then its group, then its name.
func (it *Item) RelPath() string {
	parts := []string{it.StorageClass.Dir()}
	if it.Group != "" {
		parts = append(parts, strings.Split(it.Group, "/")...)
	}
	name := it.Name
	if it.Driver == DriverGit {
		// Bare mirrors by convention carry .git — the spec defaults to
		// mirrors because they preserve branches, tags and remotes for
		// archival use.
		name += ".git"
	}
	return strings.Join(append(parts, name), "/")
}
