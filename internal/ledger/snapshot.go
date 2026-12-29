package ledger

import (
	"fmt"
	"io"
	"strings"
	"time"
)

// SnapshotMeta is the provenance stamped on a replicated ledger.
//
// It is written for the HUMAN who finds the drive, not for the tool: nothing
// reads a snapshot back. Source machine, time and generation are what let
// someone holding two drives work out which picture is older, at a moment when
// the clocks are exactly what they cannot trust.
type SnapshotMeta struct {
	SourceMachine string
	TargetID      string
	Generation    int
	Scope         string // "global" or "local"
	PantryPath    string

	// Label is the medium's human name, and Filled when place last left nothing
	// missing on it. Files names what each item's copy here consists of, by cid.
	Label  string
	Filled time.Time
	Files  map[string][]string
}

// WriteSnapshot writes a read-only ledger snapshot, for a replica medium.
//
// ADR-0011. There is no ledger.db beside it and there never will be: copying
// the database is what invites someone to run against it, and a second
// writable copy of the truth is a merge problem waiting for the worst possible
// week. So this is text, it says what it is in its first line, and it is the
// only ledger a replica carries.
func WriteSnapshot(w io.Writer, rows []Row, meta SnapshotMeta) error {
	var b strings.Builder

	fmt.Fprintf(&b, "# SNAPSHOT — NOT AUTHORITATIVE\n")
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# This is a COPY of a code-pantry ledger, taken at the time below. The real\n")
	fmt.Fprintf(&b, "# ledger lives on the pantry, not on this disk. Nothing here is written back,\n")
	fmt.Fprintf(&b, "# and editing this file changes nothing anywhere.\n")
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# It is here so that this disk can tell you what the whole pantry holds —\n")
	fmt.Fprintf(&b, "# including what is NOT on this disk. That is usually the more useful half.\n")
	fmt.Fprintf(&b, "#\n")
	fmt.Fprintf(&b, "# If this date is old, treat it as old. A snapshot cannot know what happened\n")
	fmt.Fprintf(&b, "# after it was taken.\n")
	fmt.Fprintf(&b, "\n")
	fmt.Fprintf(&b, "snapshot: true\n")
	fmt.Fprintf(&b, "authoritative: false\n")
	fmt.Fprintf(&b, "source_machine: %s\n", meta.SourceMachine)
	fmt.Fprintf(&b, "source_pantry: %s\n", meta.PantryPath)
	fmt.Fprintf(&b, "this_medium: %s\n", meta.TargetID)
	if meta.Label != "" {
		fmt.Fprintf(&b, "this_medium_label: %q\n", meta.Label)
	}
	if meta.Filled.IsZero() {
		fmt.Fprintf(&b, "brought_up_to_date: never          # by `code-pantry place`\n")
	} else {
		fmt.Fprintf(&b, "brought_up_to_date: %s\n", meta.Filled.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(&b, "taken: %s\n", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "generation: %d\n", meta.Generation)
	fmt.Fprintf(&b, "scope: %s\n", meta.Scope)
	fmt.Fprintf(&b, "items: %d\n\n", len(rows))
	fmt.Fprintf(&b, "ledger:\n")

	for _, r := range rows {
		fmt.Fprintf(&b, "  - cid: %s\n", r.CID)
		fmt.Fprintf(&b, "    name: %s\n", r.Name)
		fmt.Fprintf(&b, "    kind: %s\n", r.Kind)
		fmt.Fprintf(&b, "    storage_class: %s\n", r.StorageClass)
		fmt.Fprintf(&b, "    recoverability: %s\n", r.Recoverability)
		if r.BootstrapRole != "" {
			fmt.Fprintf(&b, "    bootstrap_role: %s\n", r.BootstrapRole)
		}
		if len(r.Copies) == 0 {
			fmt.Fprintf(&b, "    copies: []          # no copy known anywhere\n")
			continue
		}
		fmt.Fprintf(&b, "    copies:\n")
		for _, c := range r.Copies {
			// "here" and "elsewhere" rather than online/offline. Whoever reads
			// this is holding one disk, and what they need to know is whether
			// the thing is in their hand.
			where := "elsewhere"
			if c.TargetID == meta.TargetID {
				where = "ON THIS DISK"
			}
			fmt.Fprintf(&b, "      - target: %s\n", c.TargetID)
			fmt.Fprintf(&b, "        where: %s\n", where)
			fmt.Fprintf(&b, "        path: %s\n", c.Path)
			if c.Version != "" {
				fmt.Fprintf(&b, "        version: %q\n", c.Version)
			}
			if files := meta.Files[r.CID]; c.TargetID == meta.TargetID && len(files) > 0 {
				fmt.Fprintf(&b, "        files:\n")
				for _, f := range files {
					fmt.Fprintf(&b, "          - %q\n", f)
				}
			}
			fmt.Fprintf(&b, "        size_bytes: %d\n", c.SizeBytes)
			if c.SHA256 != "" {
				fmt.Fprintf(&b, "        sha256: %s\n", c.SHA256)
			}
			fmt.Fprintf(&b, "        last_seen: %s\n", c.LastSeen.Format(time.RFC3339))
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

// ReplicaReadme is the plain-prose note left on a replica medium.
//
// The pantry's own README describes a shelf. This one describes a carrier, and
// its most important sentence is the one saying this disk is not the whole
// pantry — because someone finding it in five years will otherwise assume it is.
const ReplicaReadme = `WHAT THIS DISK IS
=================

This disk is part of a code-pantry: a deliberate offline store of software, kept
so that it is available during an extended internet outage.

This is NOT the whole pantry. It is one medium out of several, holding the part
that was meant to be here. The catalogue in manifests/ lists everything the
pantry holds, including the things that are somewhere else.

You do not need any special software to use this disk. Everything here is
ordinary files in ordinary directories. Copy what you need.


THE CATALOGUE
-------------

  manifests/ledger.yaml   Every item, where its copies are, and how replaceable
                          each one is. Plain text — read it with anything.
                          Entries marked ON THIS DISK are here; the rest are not.

  manifests/index.html    The same thing as a page. Open it in a browser. It
                          needs no internet connection and no server.

Both are SNAPSHOTS, taken on the date written at the top of them. They cannot
know about anything that happened afterwards. The authoritative ledger lives on
the pantry, not here — and there is deliberately no database on this disk,
because two copies of the truth is worse than one.


WHAT TO SAVE FIRST
------------------

If you are deciding what to rescue and have no time to read: anything the
catalogue marks not_recoverable_offline. Those are the things that cannot be
made again from what is available offline.


THE MARKER FILE
---------------

There is a hidden file, .code-pantry-target, at the top of this disk. It carries
this disk's permanent identity and says what may be written to it. Deleting it
does not harm the files here, but code-pantry will then refuse to write to this
disk at all — which is deliberate.
`
