// Package unasked stops the terminal library from asking the terminal what
// colour its background is.
//
// Bubble Tea v1 asks as the program starts, whatever the program was started
// for, and waits up to five seconds for an answer. A terminal that never answers
// made even `code-pantry version` slow. Nothing here uses the answer: the
// interactive view has fixed colours (internal/tui/style.go).
//
// There is no setting for it. The library doesn't ask a terminal whose TERM is
// "dumb", so that is what TERM says while the libraries start, and Done puts it
// back. It works because Go starts packages in a specified order: of those whose
// imports are ready, the first by import path. This one needs only os, and sorts
// before github.com/muesli/termenv, which does the asking. So it must import
// nothing else, and keep a path that sorts before that.
//
// Bubble Tea v2 doesn't ask at start-up. This package goes when that is adopted.
package unasked

import "os"

var term, had = os.LookupEnv("TERM")

func init() { os.Setenv("TERM", "dumb") }

// Done puts TERM back. Whatever imports Bubble Tea calls it from its own init,
// which is after Bubble Tea's.
func Done() {
	if had {
		os.Setenv("TERM", term)
	} else {
		os.Unsetenv("TERM")
	}
}
