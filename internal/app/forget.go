package app

import (
	"fmt"

	"github.com/gostega/code-pantry/internal/ledger"
)

// Forgetting is what `forget` would remove, shown before it does.
type Forgetting struct {
	CID    string
	Name   string
	Copies []ledger.Presence
}

// ForgetPlan finds the ledger row `forget <name>` would remove, and refuses
// the ones it must not.
//
// An item still in inventory.yaml is refused: the inventory is intent
// (AGENTS.md principle 2), and the next command would only put the row back.
// Take it out of the inventory first; that is the decision, and this is
// tidying up after it.
func (p *Pantry) ForgetPlan(name string) (Forgetting, error) {
	var f Forgetting
	if name == "" {
		return f, fmt.Errorf("forget needs an item name: code-pantry forget <name> (`code-pantry list` shows them)")
	}
	for _, it := range p.Inventory.Items() {
		if it.Name == name {
			return f, fmt.Errorf("%q is still in the inventory — remove its entry from inventory.yaml first; "+
				"forget only clears ledger rows the inventory no longer asks for", name)
		}
	}
	cid, ok := p.Store.FindByName(name)
	if !ok {
		return f, fmt.Errorf("no item called %q in the ledger — `code-pantry list` shows what is there", name)
	}
	rows, err := p.Store.Rows()
	if err != nil {
		return f, err
	}
	f = Forgetting{CID: cid, Name: name}
	for _, r := range rows {
		if r.CID == cid {
			f.Copies = r.Copies
		}
	}
	return f, nil
}

// Forget removes one ledger row and everything recorded about it. No bytes
// are touched, on the pantry or on any medium. If the bytes are still under
// a storage root, the next scan finds them again as a discovery, which is
// correct: they are there, and nothing claims them.
func (p *Pantry) Forget(name string) (Forgetting, error) {
	f, err := p.ForgetPlan(name)
	if err != nil {
		return f, err
	}
	return f, p.Store.ForgetItem(f.CID)
}
