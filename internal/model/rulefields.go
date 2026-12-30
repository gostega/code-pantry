package model

import "github.com/gostega/code-pantry/internal/rule"

// Field exposes an item's fields to a target's `where` rule.
//
// The set is deliberately closed and small (spec.md §5, Q10). A rule exists so
// that "everything not_recoverable_offline under 5G" does not require
// hand-labelling four hundred things; anything more specific than that is what
// labels are for.
//
// SizeBytes is not a field of Item — it is ledger fact, not curated intent — so
// a rule mentioning `size` is evaluated through Sized, which carries the size
// the ledger knows alongside the item.
func (it Item) Field(name string) (rule.Value, bool) {
	switch name {
	case "recoverability":
		return rule.Ranked(string(it.Recoverability), it.Recoverability.Disposability()), true
	case "bootstrap_role":
		return rule.Ranked(string(it.BootstrapRole), it.BootstrapRole.Rank()), true
	case "kind":
		return rule.String(string(it.Kind)), true
	case "class", "storage_class":
		return rule.String(string(it.StorageClass)), true
	case "name":
		return rule.String(it.Name), true
	case "group":
		return rule.String(it.Group), true
	case "priority":
		return rule.String(it.Priority), true
	case "labels":
		return rule.Set(it.Labels), true
	case "size":
		// An item with no known size is not "size 0" — nothing is known about
		// it. Reporting 0 would make `size < 5G` quietly true for every item
		// the ledger has never seen, which is most of them on a new pantry.
		return rule.Value{}, false
	}
	return rule.Value{}, false
}

// Sized pairs an item with the size the ledger actually found, so that a rule
// mentioning `size` has a fact to work with rather than an intention.
type Sized struct {
	Item
	SizeBytes int64
}

func (s Sized) Field(name string) (rule.Value, bool) {
	if name == "size" {
		return rule.Number(s.SizeBytes), true
	}
	return s.Item.Field(name)
}

// Rank orders roles by how badly a machine needs the item to start at all.
func (b BootstrapRole) Rank() int {
	switch b {
	case Optional:
		return 0
	case Useful:
		return 1
	case Essential:
		return 2
	}
	return 0
}
