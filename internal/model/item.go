package model

import (
	"errors"
	"strings"
)

// Source describes where an item comes from. Which fields are meaningful
// depends on the item's Driver.
type Source struct {
	URL         string   `yaml:"url,omitempty"`
	FilePattern string   `yaml:"file_pattern,omitempty"`
	Files       []string `yaml:"files,omitempty"`
	Image       string   `yaml:"image,omitempty"`
}

// Item is one thing in the pantry — repo or asset, curated or discovered.
// See spec.md §4.
type Item struct {
	CID  string `yaml:"cid"`
	Name string `yaml:"name"`

	Kind   Kind   `yaml:"kind"`
	Driver Driver `yaml:"driver"`
	Source Source `yaml:"source,omitempty"`

	Group          string         `yaml:"group,omitempty"`
	StorageClass   StorageClass   `yaml:"storage_class,omitempty"`
	Priority       string         `yaml:"priority,omitempty"`
	BootstrapRole  BootstrapRole  `yaml:"bootstrap_role,omitempty"`
	Recoverability Recoverability `yaml:"recoverability,omitempty"`

	// Placement (M2). Labels are hand-applied; copies is "keep in N places";
	// pin names specific targets. All three compose with a target's `where`
	// rules — see spec.md §5.
	Labels []string `yaml:"labels,omitempty"`
	Copies int      `yaml:"copies,omitempty"`
	Pin    []string `yaml:"pin,omitempty"`

	// Spread names the medium fields the copies must DIFFER on.
	//
	// copies: 3 alone means three targets and nothing more, which is what
	// somebody who writes "3" means. It is also satisfied by three USB sticks
	// out of one bag, which die of the same batch, the same fire and the same
	// format going obsolete. `spread: [medium_kind]` says no two of the three
	// may be the same kind of thing.
	//
	// Count and spread are two ideas and this is why they are two fields:
	// collapsing them would force everybody into one reading of "3", and it is
	// the wrong one for the photograph you cannot take again.
	//
	// Legal values are target.SpreadFields — medium_kind and location.
	Spread []string `yaml:"spread,omitempty"`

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

	// Mistakes is what was set aside when the item was read. See mistake.go.
	Mistakes []Mistake `yaml:"-"`

	// Legacy carries the pre-rename spellings so the tool can read the maintainer's
	// curated inventory.yaml without rewriting it. See legacy.go.
	Legacy LegacyFields `yaml:",inline"`
}

// Normalise fills in what can be safely derived and returns the item. It never
// overrides a value the human set: an explicit field always wins, because a
// human may have a reason the tool cannot see.
func (it *Item) Normalise() []Drift {
	it.SetAsideMistakes()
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
	it.explainMistakes()
	return drift
}

// Validate reports every mistake in the item as one error.
func (it *Item) Validate() error {
	var errs []error
	for _, m := range it.AllMistakes() {
		errs = append(errs, m)
	}
	return errors.Join(errs...)
}

// SpreadFields are the medium fields an item may ask its copies to differ on.
//
// Declared here rather than in internal/target so the model does not depend on
// it; target.SpreadFields is asserted equal to this by a test, which keeps one
// list in two places honest without an import that points the wrong way.
var SpreadFields = []string{"medium_kind", "location"}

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
