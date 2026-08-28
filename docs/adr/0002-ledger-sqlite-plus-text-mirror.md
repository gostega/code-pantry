# 0002 — The ledger is SQLite *and* a plain-text mirror

## Status
Accepted — 2026-08-25

## Context
Two requirements pull in opposite directions.

**Indexing needs a database.** The ledger tracks every file across a 1.8 TB disk
plus an unknown number of removable media, with checksums, sizes, per-target
presence and last-seen dates. Queries like "every `not_recoverable_offline` item
under 5 GB not present on any online target" are joins. Re-parsing a YAML file to
answer them does not scale, and concurrent scans need transactions.

**Reading it needs text.** The whole point of the pantry is to be legible when
things are broken. A ledger you can only read by running the binary that may not
run is a ledger that fails in exactly the scenario it was built for. The maintainer's Q2
answer — CLI *and* static HTML *and* web UI — is the same instinct: the artifact
has to survive the tool.

The maintainer's own notes on unknown assets — [private notes] History/thoughts/unknown-assets-thoughts.md` — wrote
it as `ledger.db / ledger.yaml`, leaving the choice open.

## Decision
Both, with a clear authority relationship.

- **`manifests/ledger.db`** — SQLite, the working store. Authoritative. All reads
  and writes by the program go here.
- **`manifests/ledger.yaml`** — a plain-text mirror, **regenerated after every
  mutating command**. Never read back by the program. Never hand-edited.
- **`README.txt`** at the pantry root explains, in plain prose, what these files
  are and how to read the pantry with no binary at all.

The mirror is deterministically ordered (by `cid`) so it diffs cleanly and can be
committed or rsynced without churn.

## Consequences
- Writes cost an extra serialisation pass. Bounded by ledger size, not disk size;
  negligible next to hashing.
- The mirror can go stale if the process is killed mid-command. `status` compares
  a generation counter and says so rather than trusting it.
- The mirror is never an input. There is no import path, no ambiguity about which
  file wins, and no temptation to hand-edit it into the truth.
- A copy of the pantry made with plain `rsync` carries a readable ledger with it.
