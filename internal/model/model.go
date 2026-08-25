// Package model holds code-pantry's domain types: what an item is, what a
// target is, and the classifications that make the pantry more than a file
// list. See spec.md §2 and §4.
package model

import "fmt"

// Recoverability answers: could you make this again with what you have offline?
//
// These five values are a PUBLIC INTERFACE, not an internal enum. The
// app-install skill's helpers/record-app.sh validates against them by name
// today, and stages artifacts into this pantry accordingly. Renaming one breaks
// a tool already in the field. See AGENTS.md principle 9.
type Recoverability string

const (
	// FullyRecoverable: rebuildable from what is already cached. Safe to
	// discard first under pressure.
	FullyRecoverable Recoverability = "fully_recoverable_offline"
	// RecoverableWithToolchain: rebuildable if the compiler/deps cache is
	// also present.
	RecoverableWithToolchain Recoverability = "recoverable_with_cached_toolchain"
	// SourceNotVerified: source is here; building it is unproven.
	SourceNotVerified Recoverability = "source_available_but_not_verified"
	// NotRecoverable: no rebuild path. If upstream vanishes it is gone.
	NotRecoverable Recoverability = "not_recoverable_offline"
	// RecoverabilityUnknown: investigate before relying on it.
	RecoverabilityUnknown Recoverability = "unknown"
)

// Recoverabilities is the full set, in order from most to least disposable.
// The ordering is load-bearing: pressure-plan ranks by it.
var Recoverabilities = []Recoverability{
	FullyRecoverable,
	RecoverableWithToolchain,
	SourceNotVerified,
	NotRecoverable,
	RecoverabilityUnknown,
}

// Disposability ranks how readily an item may be deleted under space pressure.
// Lower goes first. Unknown deliberately does NOT rank as disposable: the spec's
// rule is "investigate before relying on it", so it sorts alongside protected
// items and pressure-plan surfaces it as INVESTIGATE FIRST rather than as
// something safe to remove.
func (r Recoverability) Disposability() int {
	switch r {
	case FullyRecoverable:
		return 0
	case RecoverableWithToolchain:
		return 1
	case SourceNotVerified:
		return 2
	case NotRecoverable:
		return 4
	default:
		return 3
	}
}

// Protected reports whether an item must survive a space squeeze.
func (r Recoverability) Protected() bool { return r == NotRecoverable }

func (r Recoverability) Valid() error {
	for _, v := range Recoverabilities {
		if r == v {
			return nil
		}
	}
	return fmt.Errorf("recoverability %q is not one of code-pantry's five classes", r)
}

// BootstrapRole answers: how badly do you need this to get a machine running at
// all? Deliberately independent of Recoverability — something can be perfectly
// rebuildable and still essential, because rebuilding it needs a working machine
// you do not have yet. Go is the worked example.
type BootstrapRole string

const (
	Essential BootstrapRole = "essential"
	Useful    BootstrapRole = "useful"
	Optional  BootstrapRole = "optional"
)

var BootstrapRoles = []BootstrapRole{Essential, Useful, Optional}

func (b BootstrapRole) Valid() error {
	for _, v := range BootstrapRoles {
		if b == v {
			return nil
		}
	}
	return fmt.Errorf("bootstrap_role %q is not essential, useful or optional", b)
}

// Kind describes what a thing IS. Half of the two-axis model in ADR-0005; the
// other half is Driver. Keeping them separate is what lets Go modules
// (package-set/go) and the Go compiler (runtime/raw) both be expressible.
type Kind string

const (
	KindSource        Kind = "source"
	KindPackageSet    Kind = "package-set"
	KindRuntime       Kind = "runtime"
	KindImageSet      Kind = "image-set"
	KindRelease       Kind = "release"
	KindISO           Kind = "iso"
	KindModel         Kind = "model"
	KindDataset       Kind = "dataset"
	KindDocumentation Kind = "documentation"
	KindArchive       Kind = "archive"
	KindFile          Kind = "file"
)

var Kinds = []Kind{
	KindSource, KindPackageSet, KindRuntime, KindImageSet, KindRelease,
	KindISO, KindModel, KindDataset, KindDocumentation, KindArchive, KindFile,
}

func (k Kind) Valid() error {
	for _, v := range Kinds {
		if k == v {
			return nil
		}
	}
	return fmt.Errorf("kind %q is not a known item kind", k)
}

// Driver describes how a thing is OBTAINED.
//
// ADR-0005: every driver below is a legal schema value, but only those in
// implementedDrivers exist in this build. An inventory naming a deferred driver
// loads and reports "not implemented in this build" — NOT "unknown driver".
// The distinction matters: the first is a roadmap, the second is a typo.
type Driver string

const (
	DriverGit   Driver = "git"
	DriverRaw   Driver = "raw"
	DriverAPT   Driver = "apt"
	DriverPip   Driver = "pip"
	DriverNPM   Driver = "npm"
	DriverPNPM  Driver = "pnpm"
	DriverGo    Driver = "go"
	DriverCargo Driver = "cargo"
	DriverOCI   Driver = "oci"
)

var Drivers = []Driver{
	DriverGit, DriverRaw, DriverAPT, DriverPip, DriverNPM,
	DriverPNPM, DriverGo, DriverCargo, DriverOCI,
}

// implementedDrivers is what this build can actually run. M1 ships git and raw.
var implementedDrivers = map[Driver]bool{DriverGit: true, DriverRaw: true}

func (d Driver) Valid() error {
	for _, v := range Drivers {
		if d == v {
			return nil
		}
	}
	return fmt.Errorf("driver %q is not a known driver", d)
}

// Implemented reports whether this build can act on the driver.
func (d Driver) Implemented() bool { return implementedDrivers[d] }

// StorageClass is where an item belongs, by cost of loss rather than by size.
type StorageClass string

const (
	ClassSource   StorageClass = "source"
	ClassAssets   StorageClass = "assets"
	ClassCritical StorageClass = "critical_assets"
)

var StorageClasses = []StorageClass{ClassSource, ClassAssets, ClassCritical}

// Dir is the on-disk directory name for the class. Note critical_assets maps to
// "critical-assets": the YAML value keeps the underscore because app-install
// already writes it that way, while the directory uses a hyphen to match the
// rest of the tree. Diverging here rather than breaking either.
func (s StorageClass) Dir() string {
	if s == ClassCritical {
		return "critical-assets"
	}
	return string(s)
}

func (s StorageClass) Valid() error {
	for _, v := range StorageClasses {
		if s == v {
			return nil
		}
	}
	return fmt.Errorf("storage_class %q is not source, assets or critical_assets", s)
}

// Classification is the third state from ADR-0003. `ignored` exists so the tool
// does not nag forever about things deliberately not cared about — an ignored
// file stays known and sized, it is just unflagged.
type Classification string

const (
	Managed    Classification = "managed"
	Unreviewed Classification = "unreviewed"
	Ignored    Classification = "ignored"
)

func (c Classification) Valid() error {
	switch c {
	case Managed, Unreviewed, Ignored:
		return nil
	}
	return fmt.Errorf("classification %q is not managed, unreviewed or ignored", c)
}

// DeriveStorageClass returns the class implied by a recoverability value.
//
// This mirrors app-install's record-app.sh, which does exactly this and for the
// stated reason: "an asset with no local rebuild path IS a critical asset, and
// deriving it means the two can never disagree in the manifest". Used only to
// fill a blank — an explicit storage_class always wins, because a human may have
// a reason the tool cannot see.
func DeriveStorageClass(r Recoverability, k Kind) StorageClass {
	if r == NotRecoverable {
		return ClassCritical
	}
	if k == KindSource {
		return ClassSource
	}
	return ClassAssets
}
