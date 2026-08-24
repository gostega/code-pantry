# 0007 — The ITApp seam partitions field ownership instead of syncing

## Status
Accepted — 2026-08-25 (The maintainer, grilling Q12; the two-way design is the agent's call)

## Context
The maintainer wants to mark a software CI in ITApp — "Docker", "VSCode" — and have it
arrive in code-pantry as something to hold. He explicitly rejected the pack
approach:

> loading packs is one way - a user might wish to stop using code-pantry but
> continue using ITApp

He also wants a migration export for someone adopting ITApp after running
code-pantry standalone, and it must be **medium + asset, itemised** — "not just 'a
medium which holds 41 assets'". On two-way sync he was undecided: *"If you can
design to handle that without making things really complicated, do so. Otherwise,
we can just have it simple."*

Two-way sync normally means conflict resolution: last-writer-wins, vector clocks,
or a merge UI. All of that is "really complicated", and all of it can corrupt data
in ways neither app can explain afterwards.

## Decision
**Partition field ownership so no conflict can arise.**

| ITApp owns | code-pantry owns |
|---|---|
| location, owner, lifecycle, CI relationships | bytes, checksum, size, recoverability, placement, presence |

The two sides never write the same field. Two-way exchange becomes two independent
one-way projections, with no merge rule to design and no last-writer-wins to get
wrong.

`cid` (ADR-0008) is the correlation key. Primary direction is **ITApp →
code-pantry**. The export direction is **medium + asset, itemised**.

Per house conventions §4 the link is optional and config-driven in both
directions. **Neither app is ever a hard dependency of the other**; dropping
code-pantry leaves ITApp holding CIs that simply stop updating.

Physical media are explicitly **not** the integration — a USB drive is an ordinary
ITApp/ubervent asset with a QR code.

## Consequences
- No sync engine, no conflict UI, no clock skew. The complexity the maintainer was worried
  about does not get built.
- The partition must be documented on both sides or it silently erodes. A note is
  filed in `itapp/docs/inbox/` per the Cross-App Inbox Convention, asking ITApp for
  its preferred format.
- If ITApp ever needs to write a code-pantry-owned field, that is a spec change
  requiring a new ADR — not a patch.
- Nothing here ships in v1. It is recorded now because the `cid` decision depends
  on it and `cid` must be right from the first row written.
