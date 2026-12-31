package model

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Mistake is something in the inventory that cannot be meant as it is written,
// most often a misspelt value.
//
// It is set aside and reported, and the run carries on: refusing the file would
// stop `place` over a typing mistake on the day it is needed. What is set aside
// counts as not given, which for a recoverability is unknown: investigate, and
// not "keep if possible".
type Mistake struct {
	Item  string // empty for a mistake that belongs to no item
	Field string
	Value string
	// Allowed is the values there are, when the field has a fixed set. Wrong says
	// what is the matter when it has not.
	Allowed []string
	Wrong   string
	// Meanwhile is what the program does about it until it is fixed.
	Meanwhile string
	// Unsettles is whether it could change what belongs on a drive, or where.
	// Nothing may be removed as "not called for" while one of these stands.
	Unsettles bool
}

func (m Mistake) Error() string {
	var b strings.Builder
	if m.Item != "" {
		fmt.Fprintf(&b, "item %q: ", m.Item)
	}
	b.WriteString(m.Field)
	if m.Value != "" {
		fmt.Fprintf(&b, " %q", m.Value)
	}
	b.WriteString(" ")
	if len(m.Allowed) > 0 {
		b.WriteString("is not one of " + strings.Join(m.Allowed, ", "))
	} else {
		b.WriteString(m.Wrong)
	}
	return b.String()
}

// Short is which mistake it is, without what would have been right.
func (m Mistake) Short() string {
	at := strings.TrimSpace(m.Field + " " + m.Value)
	if m.Item != "" {
		at = m.Item + ": " + at
	}
	return at
}

func names[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}

// setAside takes one value out of an item when it is none of those there are.
// Superseded spellings are translated later (legacy.go), so they pass here.
func setAside[T ~string, L any](it *Item, field string, value *T, there []T, superseded map[string]L) {
	if *value == "" || slices.Contains(there, *value) {
		return
	}
	if _, ok := superseded[string(*value)]; ok {
		return
	}
	it.Mistakes = append(it.Mistakes, Mistake{Item: it.Name, Field: field, Value: string(*value),
		Allowed: names(there), Unsettles: field != "classification"})
	*value = ""
}

// SetAsideMistakes blanks every value that is not one there is, and notes it in
// Mistakes. It comes before anything is worked out from those values.
func (it *Item) SetAsideMistakes() {
	var none map[string]bool
	setAside(it, "recoverability", &it.Recoverability, Recoverabilities, legacyRecoverability)
	setAside(it, "bootstrap_role", &it.BootstrapRole, BootstrapRoles, none)
	setAside(it, "kind", &it.Kind, Kinds, legacyKind)
	setAside(it, "driver", &it.Driver, Drivers, none)
	setAside(it, "storage_class", &it.StorageClass, StorageClasses, none)
	setAside(it, "classification", &it.Classification, Classifications, none)
	setAside(it, "destination", &it.Legacy.Destination, names(StorageClasses), none)
	if it.Kind == "" || it.Kind == "asset" { // otherwise kind has the say, and class none
		setAside(it, "class", &it.Legacy.Class, slices.Sorted(maps.Keys(legacyClass)), legacyClass)
	}
	// A spread naming a field nothing can answer never binds, and leaves somebody
	// believing they asked for something they did not.
	it.Spread = slices.DeleteFunc(slices.Clone(it.Spread), func(f string) bool {
		if slices.Contains(SpreadFields, f) {
			return false
		}
		it.Mistakes = append(it.Mistakes, Mistake{Item: it.Name, Field: "spread", Value: f,
			Allowed: SpreadFields, Meanwhile: "it is ignored"})
		return true
	})
}

// explainMistakes says what each mistake came to, once the item is worked out.
func (it *Item) explainMistakes() {
	for i := range it.Mistakes {
		m := &it.Mistakes[i]
		if m.Meanwhile != "" {
			continue
		}
		counts := ""
		switch m.Field {
		case "recoverability":
			counts = string(it.Recoverability)
		case "kind", "class":
			counts = string(it.Kind)
		case "storage_class", "destination":
			counts = string(it.StorageClass)
		case "classification":
			counts = string(it.Classification)
		case "driver":
			m.Meanwhile = "it is not fetched"
			continue
		}
		if counts == "" {
			counts = "not given"
		}
		m.Meanwhile = "it counts as " + counts
	}
}

// Mistaken reports whether a field's value was set aside.
func (it Item) Mistaken(field string) (value string, yes bool) {
	for _, m := range it.Mistakes {
		if m.Field == field {
			return m.Value, true
		}
	}
	return "", false
}

// AllMistakes is every mistake in the item, so that a person fixing an inventory
// sees the whole list in one pass.
func (it Item) AllMistakes() []Mistake {
	it.Mistakes = slices.Clone(it.Mistakes)
	it.SetAsideMistakes()
	out := it.Mistakes
	add := func(field, value, wrong, meanwhile string) {
		out = append(out, Mistake{Item: it.Name, Field: field, Value: value, Wrong: wrong, Meanwhile: meanwhile,
			Unsettles: field == "name" || field == "cid"})
	}
	if it.Name == "" {
		add("name", "", "is required", "the item is left out")
	}
	if it.CID != "" && ValidCID(it.CID) != nil {
		// Kept: a cid is forever, and the ledger may already know the item by it.
		add("cid", it.CID, "is not a cid: that is 26 letters and digits", "it is used as it is")
	}
	if it.Copies < 0 {
		add("copies", fmt.Sprint(it.Copies), "cannot be negative", "it is ignored")
	}
	if len(it.Spread) > 0 && it.Copies < 2 {
		add("spread", strings.Join(it.Spread, ", "),
			"needs copies: 2 or more — there is nothing to spread one copy across", "it is ignored")
	}
	return out
}
