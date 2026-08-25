package model

import (
	"testing"
	"time"
)

func TestNewCIDIsWellFormed(t *testing.T) {
	for i := 0; i < 200; i++ {
		c := NewCID()
		if err := ValidCID(c); err != nil {
			t.Fatalf("NewCID produced %q which does not validate: %v", c, err)
		}
	}
}

func TestCIDsAreUnique(t *testing.T) {
	// Same millisecond, so uniqueness rests entirely on the random half.
	seen := make(map[string]bool, 10000)
	for i := 0; i < 10000; i++ {
		c := NewCID()
		if seen[c] {
			t.Fatalf("duplicate cid %q after %d draws", c, i)
		}
		seen[c] = true
	}
}

func TestCIDsSortByCreationTime(t *testing.T) {
	// The property ADR-0002 leans on: ordering the ledger by cid orders it by
	// when things entered the pantry.
	early := newCIDAt(time.UnixMilli(1_000_000_000_000))
	late := newCIDAt(time.UnixMilli(1_700_000_000_000))
	if !(early < late) {
		t.Fatalf("cid ordering does not follow time: %q should sort before %q", early, late)
	}
}

func TestValidCIDRejectsMalformed(t *testing.T) {
	cases := map[string]string{
		"too short":            "01JQ8ZK3M7NPQR4STVWXYZ012",
		"too long":             "01JQ8ZK3M7NPQR4STVWXYZ01234",
		"empty":                "",
		"excluded letter I":    "01JQ8ZK3M7NPQR4STVWXYZI123"[:26],
		"lowercase":            "01jq8zk3m7npqr4stvwxyz0123",
		"non-alphanumeric":     "01JQ8ZK3M7NPQR4STVWXYZ-123",
	}
	for name, in := range cases {
		if err := ValidCID(in); err == nil {
			t.Errorf("%s: ValidCID(%q) accepted a malformed cid", name, in)
		}
	}
}

func TestValidCIDAcceptsMinted(t *testing.T) {
	if err := ValidCID(NewCID()); err != nil {
		t.Fatalf("a freshly minted cid must validate: %v", err)
	}
}
