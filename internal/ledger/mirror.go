package ledger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// WriteMirror regenerates the plain-text ledger beside the database.
//
// ADR-0002: this file is NEVER read back by the program. It exists so that
// someone holding the drive with no code-pantry binary — a rescue environment, a
// different machine, five years from now — can still read the pantry. There is
// deliberately no parser for it, so there is no ambiguity about which file wins
// and no temptation to hand-edit it into the truth.
//
// Rows are ordered by cid, which is time-ordered, so the file diffs cleanly and
// can be committed or rsynced without churn.
func WriteMirror(path string, rows []Row, generation int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# code-pantry ledger — resolved fact, regenerated automatically.\n")
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# This file is written by code-pantry and never read back. It exists so the\n")
	fmt.Fprintf(&b, "# pantry stays readable with no code-pantry binary present. Editing it\n")
	fmt.Fprintf(&b, "# changes nothing; the authority is ledger.db beside it.\n")
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# recoverability tells you what is safe to lose:\n")
	fmt.Fprintf(&b, "#   not_recoverable_offline   protect this — you cannot make it again\n")
	fmt.Fprintf(&b, "#   fully_recoverable_offline safe to discard first under pressure\n")
	fmt.Fprintf(&b, "#   unknown                   investigate before relying on it\n")
	fmt.Fprintf(&b, "\n")
	fmt.Fprintf(&b, "generated: %s\n", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "generation: %d\n", generation)
	fmt.Fprintf(&b, "items: %d\n\n", len(rows))
	fmt.Fprintf(&b, "ledger:\n")

	for _, r := range rows {
		fmt.Fprintf(&b, "  - cid: %s\n", r.CID)
		fmt.Fprintf(&b, "    name: %s\n", r.Name)
		fmt.Fprintf(&b, "    kind: %s\n", r.Kind)
		fmt.Fprintf(&b, "    driver: %s\n", r.Driver)
		fmt.Fprintf(&b, "    storage_class: %s\n", r.StorageClass)
		fmt.Fprintf(&b, "    recoverability: %s\n", r.Recoverability)
		fmt.Fprintf(&b, "    classification: %s\n", r.Classification)
		if r.BootstrapRole != "" {
			fmt.Fprintf(&b, "    bootstrap_role: %s\n", r.BootstrapRole)
		}
		if len(r.Copies) == 0 {
			fmt.Fprintf(&b, "    copies: []          # no copy known anywhere\n")
			continue
		}
		fmt.Fprintf(&b, "    copies:\n")
		for _, c := range r.Copies {
			state := "PRESENT-ELSEWHERE"
			if c.TargetOnline {
				state = "present"
			}
			fmt.Fprintf(&b, "      - target: %s\n", c.TargetID)
			fmt.Fprintf(&b, "        state: %s\n", state)
			fmt.Fprintf(&b, "        path: %s\n", c.Path)
			if c.Version != "" {
				fmt.Fprintf(&b, "        version: %q\n", c.Version)
			}
			fmt.Fprintf(&b, "        size_bytes: %d\n", c.SizeBytes)
			if c.SHA256 != "" {
				fmt.Fprintf(&b, "        sha256: %s\n", c.SHA256)
			}
			fmt.Fprintf(&b, "        last_seen: %s\n", c.LastSeen.Format(time.RFC3339))
		}
	}
	// Written via a temp file and rename so a kill mid-write leaves the old
	// mirror intact rather than a truncated one.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// PantryReadme is the plain-prose note left at the pantry root.
//
// Q14 asked for an identifiable root folder. This is the part that makes it
// identifiable to a human rather than to the tool: someone who finds this disk
// with no context should be able to work out what they are holding.
const PantryReadme = `WHAT THIS DISK IS
=================

This is a code-pantry: a deliberate offline store of software, kept so that it
is available during an extended internet outage.

You do not need any special software to use it. Everything here is ordinary
files in ordinary directories. Copy what you need.


THE DIRECTORIES
---------------

  source/           Git repositories, stored as bare mirrors. To get a working
                    copy of one:  git clone source/path/to/thing.git
                    These are small and were kept in bulk.

  assets/           Large files that could, in principle, be rebuilt or
                    re-downloaded: release binaries, container image archives,
                    package caches.

  critical-assets/  Large files that CANNOT realistically be recreated: install
                    ISOs, model weights, firmware, knowledge archives.
                    If you are deciding what to save, save these first.

  manifests/        The catalogue. See below.

There is also a hidden file, .code-pantry-target, at the top of this disk. It
is what makes this disk part of a pantry: it carries the disk's permanent
identity and says what may be written to it. Deleting it does not harm the
files here, but the tool will then refuse to write to this disk at all — which
is deliberate. It is a plain text file; you can read it.


THE CATALOGUE
-------------

  manifests/ledger.yaml   A readable list of everything, what it is, where its
                          copies are, and how replaceable it is. Open it in any
                          text editor.

  manifests/index.html    The same thing as a web page. Open it in any browser.
                          It needs no internet connection and no server.

  manifests/ledger.db     The database the tool itself uses. Ignore it unless
                          you are running code-pantry.


IF YOU HAVE TO DELETE THINGS TO FREE SPACE
------------------------------------------

Each entry in the catalogue has a "recoverability" line. In order:

  fully_recoverable_offline           delete these first
  recoverable_with_cached_toolchain   delete these next
  source_available_but_not_verified   then these
  unknown                             DO NOT delete before looking at it
  not_recoverable_offline             delete these last, if ever

"unknown" means nobody has decided yet. It is not a synonym for unimportant.
`
