// Package config loads code-pantry's hand-maintained files.
//
// ADR-0003 draws a hard line through this package: it LOADS inventory.yaml and
// it never writes it. There is deliberately no marshaller for the curated
// inventory anywhere in the codebase — the file is a strategic decision record
// with prose reasons in it, and a tool that rewrites it will eventually lose the
// comment explaining why something matters. `review` emits a fragment to paste
// instead. See AGENTS.md principle 1.
package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/gostega/code-pantry/internal/model"
	"gopkg.in/yaml.v3"
)

// Roots are the three storage-class directories plus the manifest directory.
// They are separate fields rather than a map so that repointing critical assets
// at a portable drive is a config change, not a data-model change (Q3).
type Roots struct {
	Source         string `yaml:"source"`
	Assets         string `yaml:"assets"`
	CriticalAssets string `yaml:"critical_assets"`
	Manifests      string `yaml:"manifests"`
}

// Storage is the `storage:` block of inventory.yaml.
type Storage struct {
	Roots Roots `yaml:"roots"`
}

// Inventory is the curated decision record: what the maintainer decided is important,
// and why. Loaded, never written.
type Inventory struct {
	Storage Storage      `yaml:"storage"`
	Repos   []model.Item `yaml:"repos"`
	Assets  []model.Item `yaml:"assets"`
	Ignore  []IgnoreRule `yaml:"ignore"`
}

// IgnoreRule suppresses nagging about something deliberately not cared about.
// ADR-0003 requires a Reason on every rule: an ignore with no reason becomes
// indistinguishable from an oversight the moment you have forgotten writing it.
type IgnoreRule struct {
	Path      string `yaml:"path,omitempty"`
	SHA256    string `yaml:"sha256,omitempty"`
	Recursive bool   `yaml:"recursive,omitempty"`
	Reason    string `yaml:"reason"`
}

func (r IgnoreRule) Validate() error {
	if r.Path == "" && r.SHA256 == "" {
		return errors.New("needs a path or a sha256")
	}
	if r.Reason == "" {
		return errors.New("needs a reason")
	}
	return nil
}

// Items returns every curated item, repos and assets together, normalised.
// The two YAML keys are a readability convenience for the human maintaining the
// file; nothing downstream distinguishes them — an item's Kind and Driver carry
// that information properly (ADR-0005).
func (inv *Inventory) Items() []model.Item {
	items, _ := inv.itemsWithDrift()
	return items
}

// ItemsWithDrift returns the curated items alongside every use of superseded
// vocabulary found while reading them. The drift is reported, never repaired in
// the file: ADR-0003 forbids the tool from writing inventory.yaml, and the
// curated inventory is the maintainer's to edit.
func (inv *Inventory) ItemsWithDrift() ([]model.Item, []model.Drift) {
	return inv.itemsWithDrift()
}

// sharedCIDs is every cid that more than one item gives, which is what copying an
// entry to start a new one leaves behind.
func (inv *Inventory) sharedCIDs() map[string]bool {
	seen, shared := map[string]bool{}, map[string]bool{}
	for _, group := range [][]model.Item{inv.Repos, inv.Assets} {
		for _, it := range group {
			if it.Name == "" || it.CID == "" {
				continue // an item with no name is left out altogether
			}
			shared[it.CID] = shared[it.CID] || seen[it.CID]
			seen[it.CID] = true
		}
	}
	maps.DeleteFunc(shared, func(_ string, more bool) bool { return !more })
	return shared
}

func (inv *Inventory) itemsWithDrift() ([]model.Item, []model.Drift) {
	shared := inv.sharedCIDs()
	out := make([]model.Item, 0, len(inv.Repos)+len(inv.Assets))
	var drift []model.Drift
	for groupIdx, group := range [][]model.Item{inv.Repos, inv.Assets} {
		for _, it := range group {
			if it.Name == "" {
				// Its path would be the whole folder it belongs in. Mistakes
				// reports it.
				continue
			}
			it.SetAsideMistakes()
			if shared[it.CID] {
				// Believed, it would make two items one: the ledger would rename
				// the first to the second, and so would every drive that has it.
				// By name, the ledger still knows whose it was.
				it.CID = ""
			}
			// Being under `repos:` is a stronger signal than any URL heuristic.
			// Most repository URLs have no .git suffix — github.com/ollama/ollama
			// is the ordinary form — so inferring from the URL alone silently
			// files half the inventory under the raw driver.
			if groupIdx == 0 {
				if it.Driver == "" {
					it.Driver = model.DriverGit
				}
				if it.Kind == "" && it.Legacy.Class == "" {
					it.Kind = model.KindSource
				}
			}
			// Whether the file spelled out a cid can only be known here, before
			// Normalise mints one for an item that did not. Downstream it is the
			// difference between an identity that survives a rename and a
			// placeholder that does not.
			declared := it.CID != ""
			drift = append(drift, it.Normalise()...)
			it.CIDDeclared = declared
			out = append(out, it)
		}
	}
	return out, drift
}

// Mistakes is every mistake in the file at once, so someone fixing an inventory
// sees the whole list in one pass rather than one error per run. The run carries
// on with what each one says it does meanwhile.
func (inv *Inventory) Mistakes() []model.Mistake {
	var out []model.Mistake
	for _, group := range [][]model.Item{inv.Repos, inv.Assets} {
		for _, it := range group {
			if it.Name == "" {
				out = append(out, it.AllMistakes()...)
			}
		}
	}
	shared := inv.sharedCIDs()
	for _, group := range [][]model.Item{inv.Repos, inv.Assets} {
		for _, it := range group {
			if it.Name != "" && shared[it.CID] {
				out = append(out, model.Mistake{Item: it.Name, Field: "cid", Value: it.CID, Unsettles: true,
					Wrong:     "is given to more than one item. Keep it in the one that had it first, and take the line out of the other",
					Meanwhile: "it is not used, and the item is known by its name"})
			}
		}
	}
	seen := map[string]bool{}
	for _, it := range inv.Items() {
		out = append(out, it.AllMistakes()...)
		if seen[it.Name] {
			out = append(out, model.Mistake{Item: it.Name, Field: "name", Value: it.Name, Unsettles: true,
				Wrong: "is used by more than one item", Meanwhile: "the ledger keeps one record for all of them"})
		}
		seen[it.Name] = true
	}
	for _, r := range inv.Ignore {
		if err := r.Validate(); err != nil {
			out = append(out, model.Mistake{Field: "ignore", Value: r.Path + r.SHA256, Wrong: err.Error(),
				Meanwhile: "the rule still applies"})
		}
	}
	return out
}

// LoadInventory reads the curated inventory. Unknown fields are an error: a
// typo'd key in the file that decides what survives a disk squeeze must not be
// silently discarded. What could be read comes back with that error, for the one
// command that reports everything at once (`lint`); nothing else may use it.
func LoadInventory(path string) (*Inventory, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	var inv Inventory
	if err := dec.Decode(&inv); err != nil {
		if unread := new(yaml.TypeError); errors.As(err, &unread) {
			return &inv, fmt.Errorf("%s: %w", path, err)
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &inv, nil
}

// ManifestsDir is where the ledger lives, and it is not configurable.
//
// The three content roots are relocatable on purpose — repointing critical
// assets at a portable drive is a config change, not a data-model change (Q3).
// The ledger is not. ADR-0002 put it beside the content so that whoever is
// holding the disk can read what is on it with no binary and no other machine;
// a ledger moved somewhere else makes the disk mute, and mute on the day of an
// outage is the whole failure this tool exists to avoid.
//
// So a `manifests:` root pinned in inventory.yaml is REPORTED and not obeyed —
// see Roots.Resolve and the RootNote it produces.
func ManifestsDir(base string) string { return filepath.Join(base, "manifests") }

// Resolve turns the configured roots into absolute paths beneath a pantry base
// directory, filling any that were left blank. Blank roots are the normal case
// on a single-disk setup (Q14) — the three classes stay logically separate so
// that repointing one at a portable drive later is a one-line change.
//
// Manifests is the exception and always lands at <base>/manifests, whatever the
// file says. See ManifestsDir.
func (r Roots) Resolve(base string) Roots {
	pick := func(configured, def string) string {
		if configured == "" {
			return filepath.Join(base, def)
		}
		return configured
	}
	return Roots{
		Source:         pick(r.Source, "source"),
		Assets:         pick(r.Assets, "assets"),
		CriticalAssets: pick(r.CriticalAssets, "critical-assets"),
		Manifests:      ManifestsDir(base),
	}
}

// For returns the root directory for a storage class.
func (r Roots) For(c model.StorageClass) string {
	switch c {
	case model.ClassSource:
		return r.Source
	case model.ClassCritical:
		return r.CriticalAssets
	default:
		return r.Assets
	}
}

// All returns every root, including manifests.
func (r Roots) All() []string {
	return []string{r.Source, r.Assets, r.CriticalAssets, r.Manifests}
}

// Content returns the roots that hold items — manifests excluded, since the
// ledger scanning itself would be a lovely infinite regress.
func (r Roots) Content() []string {
	return []string{r.Source, r.Assets, r.CriticalAssets}
}
