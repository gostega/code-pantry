package app

import "testing"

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

// A drive that another run has found at a new place while this one looked at the
// old one is not away.
func TestADriveFoundElsewhereMeanwhileIsNotAway(t *testing.T) {
	p, _ := placePantry(t)
	here := func(root string) {
		t.Helper()
		if err := p.Store.UpsertTarget("01JQ8ZM4P8QRSTVWXYZ0123456", "desk", "", root, true); err != nil {
			t.Fatal(err)
		}
	}
	for looked, online := range map[string]bool{"/media/old": true, "/media/new": false} {
		here("/media/new")
		if err := p.Store.SetTargetOffline("desk", looked); err != nil {
			t.Fatal(err)
		}
		if d, _, err := p.Store.TargetByID("desk"); err != nil || d.Online != online {
			t.Errorf("looked for at %s: online %v, %v", looked, d.Online, err)
		}
	}
}
