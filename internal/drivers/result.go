// Package drivers holds what every driver has in common.
//
// Only the result type lives here, deliberately. There is no Driver interface:
// the two implemented drivers take different inputs (a URL and a destination
// versus a resolution request), and inventing an interface to unify them would
// be shaping the code around a fifth driver nobody has written. ADR-0005 makes
// adding one additive; it does not ask for the abstraction up front.
package drivers

import "time"

// Result is what one item's sync did.
//
// Action is a short word for the terminal: "cloned", "updated", "unchanged",
// "downloaded", "present", "failed", "skipped".
type Result struct {
	Name     string
	Path     string
	Action   string
	Err      error
	Duration time.Duration

	// SizeBytes and SHA256 are what the driver knows about the bytes it just
	// placed. They are recorded in the ledger directly rather than left for the
	// next scan to work out: scan skips hashing anything over its hash limit, so
	// waiting for it would leave the largest and most irreplaceable items — the
	// ISOs and the model weights — with no checksum in the ledger at all.
	SizeBytes int64
	SHA256    string

	// Version is what the bytes are called upstream, when the driver knows: a
	// release's tag, or a mirror's latest tag and commit date.
	Version string

	// Note carries a sentence for the operator when the action alone does not
	// explain itself — "misplaced" being the case that prompted it, where what
	// matters is which two paths disagree.
	Note string
}

// OK reports whether the item is usable after this run.
//
// A failed update against something already on disk is NOT fatal to the item:
// the old copy is still there and still good, which is the whole point of the
// pessimistic failure model (AGENTS.md principle 7).
func (r Result) OK() bool { return r.Err == nil || r.Action == "failed" && r.Path != "" }
