package model

import (
	"slices"
	"testing"
)

func TestAMisspeltValueIsSetAsideAndNamed(t *testing.T) {
	sound := Item{Name: "x", Kind: KindFile, Driver: DriverRaw, StorageClass: ClassCritical,
		Recoverability: NotRecoverable, BootstrapRole: Essential, Copies: 2, Spread: []string{"location"}}
	for _, c := range []struct {
		field     string
		spoil     func(*Item)
		meanwhile string
		settled   bool // cannot change what belongs on a drive
	}{
		{"recoverability", func(i *Item) { i.Recoverability = "not_recoverable_ofline" }, "it counts as unknown", false},
		{"bootstrap_role", func(i *Item) { i.BootstrapRole = "esential" }, "it counts as not given", false},
		{"kind", func(i *Item) { i.Kind = "isoo" }, "it counts as file", false},
		{"driver", func(i *Item) { i.Driver = "gti" }, "it is not fetched", false},
		{"storage_class", func(i *Item) { i.StorageClass = "critcal_assets" }, "it counts as critical_assets", false},
		{"destination", func(i *Item) { i.StorageClass, i.Legacy.Destination = "", "asets" }, "it counts as critical_assets", false},
		{"class", func(i *Item) { i.Kind, i.Legacy.Class = "asset", "isoo" }, "it counts as file", false},
		{"cid", func(i *Item) { i.CID = "01JQ8" }, "it is used as it is", false},
		{"classification", func(i *Item) { i.Classification = "ignord" }, "it counts as managed", true},
		{"spread", func(i *Item) { i.Spread = []string{"location", "colour"} }, "it is ignored", true},
		{"copies", func(i *Item) { i.Copies, i.Spread = -1, nil }, "it is ignored", true},
	} {
		it := sound
		c.spoil(&it)
		it.Normalise()
		it.Normalise() // reading it twice must not report it twice
		got := it.AllMistakes()
		if len(got) != 1 {
			t.Errorf("%s: want one mistake, got %v", c.field, got)
			continue
		}
		m := got[0]
		if m.Item != "x" || m.Field != c.field || m.Value == "" || m.Meanwhile != c.meanwhile || m.Unsettles == c.settled {
			t.Errorf("%s: %+v", c.field, m)
		}
		if len(m.Allowed) == 0 && m.Wrong == "" {
			t.Errorf("%s: says neither what is allowed nor what is wrong", c.field)
		}
	}
	sound.Normalise()
	if got := sound.AllMistakes(); len(got) != 0 || !slices.Equal(sound.Spread, []string{"location"}) {
		t.Errorf("nothing is wrong with this one: %v", got)
	}
}

func TestSupersededSpellingsAreNotMistakes(t *testing.T) {
	for _, it := range []Item{
		{Name: "a", Recoverability: "cannot_build_locally", Legacy: LegacyFields{Destination: "critical_assets"}},
		{Name: "b", Kind: "source_repo"},
		{Name: "c", Kind: "asset", Legacy: LegacyFields{Class: "docker_image"}},
	} {
		it.Normalise()
		if got := it.AllMistakes(); len(got) != 0 {
			t.Errorf("%s: %v", it.Name, got)
		}
	}
}
