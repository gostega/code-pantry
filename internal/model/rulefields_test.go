package model

import (
	"slices"
	"testing"

	"github.com/gostega/code-pantry/internal/rule"
)

// The rule package has its own lists of the fixed values, because it sits below
// this one. A value missing there would make a sound rule unreadable, and with it
// the drive that has it.
func TestRulesKnowEveryValueThereIs(t *testing.T) {
	for field, values := range map[string][]string{
		"kind": names(Kinds), "class": names(StorageClasses), "storage_class": names(StorageClasses),
		"recoverability": names(Recoverabilities), "bootstrap_role": names(BootstrapRoles),
	} {
		if there := rule.Values(field); len(there) != len(values) {
			t.Errorf("%s: a rule may use %q, and an item can be %q", field, there, values)
		}
		for _, v := range values {
			if !slices.Contains(rule.Values(field), v) {
				t.Errorf("a rule can't ask for %s %s", field, v)
			}
		}
	}
}

func TestANameThatIsANumberIsAName(t *testing.T) {
	for src, want := range map[string]bool{
		"group == 2024": true, "group == 2023": false, "group != 2024": false, "priority == 0": false, "priority == 1": true,
	} {
		r, err := rule.Parse(src)
		if err != nil {
			if want {
				t.Errorf("%s: %v", src, err)
			}
			continue
		}
		if got := r.Match(Item{Group: "2024", Priority: "1"}); got != want {
			t.Errorf("%s: %v", src, got)
		}
	}
}
