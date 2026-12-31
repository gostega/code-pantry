package app

import (
	"testing"
)

// Another run may read the ledger while this one looks for the drives. The ones
// that are here must not be marked as away for that moment.
func TestLookingForDrivesDoesNotMarkThemAllAwayFirst(t *testing.T) {
	p, _ := placePantry(t)
	if _, err := p.Targets(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() {
		var err error
		for i := 0; i < 200 && err == nil; i++ {
			_, err = p.Targets()
		}
		done <- err
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
		known, err := p.Store.Targets()
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range known {
			if k.ID == p.LocalTargetID && !k.Online {
				t.Fatal("the pantry itself was marked as away")
			}
		}
	}
}
