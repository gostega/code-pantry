package app

import (
	"testing"
	"time"

	"github.com/gostega/code-pantry/internal/ledger"
)

func spaceOf(t *testing.T, p *Pantry, id string) DeviceSpace {
	t.Helper()
	spaces, err := p.Spaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range spaces {
		if s.TargetID == id {
			return s
		}
	}
	t.Fatalf("no space for %s", id)
	return DeviceSpace{}
}

// #13. "Not verified in over 6 months" said of a copy recorded this morning is
// untrue. Never-verified and overdue are counted apart.
func TestNeverVerifiedIsNotOverdue(t *testing.T) {
	p, _, _, _ := pantryWithMedium(t)
	if _, err := p.Sweep(); err != nil {
		t.Fatal(err)
	}
	cid := cidOf(t, p, "proxmox-iso")

	d := spaceOf(t, p, "flashusb-a")
	if d.NeverVerified != 1 || d.OverdueVerify != 0 {
		t.Fatalf("fresh copy: want never=1 overdue=0, got never=%d overdue=%d", d.NeverVerified, d.OverdueVerify)
	}

	if err := p.Store.RecordVerification(cid, "flashusb-a", ledger.VerifyOK, time.Now().Add(-200*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	d = spaceOf(t, p, "flashusb-a")
	if d.NeverVerified != 0 || d.OverdueVerify != 1 {
		t.Fatalf("verified 200 days ago: want never=0 overdue=1, got never=%d overdue=%d", d.NeverVerified, d.OverdueVerify)
	}

	if err := p.Store.RecordVerification(cid, "flashusb-a", ledger.VerifyOK, time.Now()); err != nil {
		t.Fatal(err)
	}
	d = spaceOf(t, p, "flashusb-a")
	if d.NeverVerified != 0 || d.OverdueVerify != 0 {
		t.Fatalf("verified today: want 0/0, got never=%d overdue=%d", d.NeverVerified, d.OverdueVerify)
	}
}
