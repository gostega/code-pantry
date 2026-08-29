# 0011 — The ledger replicates to media as a read-only snapshot, never as a database

## Status
Accepted — 2026-08-30 (The maintainer: *"agreed"*, SimpleMeeting `code-pantry` #1,
agenda 4 — closing AIID06, AIID07 and AIID08)

## Context

ADR-0002 put the ledger in SQLite with a text mirror beside it, so that someone
holding the disk can read what is on it without the binary. Principle 8 in
`AGENTS.md` goes further: the static HTML export *is the survival surface*, and
must work on someone else's machine with nothing installed.

Both of those arguments apply with more force to a medium that is **not** the
pantry. A 128 GB stick in a drawer, or a disk carried to another house, is
exactly the artefact someone will be holding on the day this tool matters — and
today it carries bytes and nothing that says what they are, what else exists, or
what is missing. `spec.md` §5's "absent ≠ missing" is only useful to a person who
can see the whole picture; a medium with no ledger beside it cannot show one.

So the ledger should travel. The question is in what form, and there is a trap.

**Replicating a writable ledger to N media builds a distributed database.** Two
media get plugged into two machines, both get written, and now there are two
disagreeing truths and a merge problem. That is precisely what ADR-0007 avoided
at the ITApp seam by splitting ownership by field rather than syncing rows, and
it is a far worse problem here, because the media are offline for months and the
conflicts would surface at the moment of maximum stress.

The subtler half: **copying `ledger.db` is itself the invitation.** A session
that finds a database on a stick will run against it. It does not need to be
documented as authoritative to be treated as authoritative; it only needs to be
openable.

There is also a mechanical collision. `mirror_policy: hard` deletes anything on
the medium that policy does not call for. Manifests written by replication are,
by definition, not items policy called for — so a hard mirror would delete the
manifests it had just written, on every run, forever.

## Decision

**The ledger replicates to media as a read-only snapshot. No `ledger.db` is ever
written to a medium that is not the pantry.**

Each replicated medium receives a `manifests/` directory containing:

- `ledger.yaml` — the text snapshot, human-readable, the same shape ADR-0002
  already writes beside the database;
- `index.html` — the self-contained static export (principle 8);
- `README.txt` — what this is and how to read it with no binary.

**Targets gain a role.** `role: pantry` is the authoritative medium and is the
only place `ledger.db` exists. `role: replica` carries bytes plus a snapshot.
A target's role lives in its own `.code-pantry-target` marker, alongside `mode`
and `fill`, so the medium keeps describing itself (ADR-0004).

**Every snapshot is headed with its provenance** — source machine, timestamp,
generation counter — and marked, in the file, in plain words:
`SNAPSHOT — NOT AUTHORITATIVE`. The header is written for the human who finds it,
not for the tool.

**`manifest_scope` defaults to `global`.** A replica's snapshot describes the
*whole* pantry, not only the items on that medium. The value of carrying a ledger
is knowing what you do **not** have with you; a snapshot scoped to the medium in
your hand can only tell you what you can already see. `local` remains available
for media where the global picture is unwanted.

**`manifests/` is exempt from mirror pruning at every `mirror_policy`,
unconditionally.** It is not policy-matched content and it is never a candidate
for deletion.

**Replication is on by default.** It costs a few megabytes against media measured
in tens of gigabytes, and a medium that arrives without a ledger is the failure
this decision exists to prevent.

## Consequences

- **There is exactly one writable ledger, and it is on the pantry.** No merge
  path, no conflict resolution, no vector clocks — the second-simplest thing that
  could work, and the simplest thing that is actually true.
- **A medium found in a drawer explains itself.** `README.txt` says what it is,
  `index.html` shows the whole shelf, `ledger.yaml` is greppable. That is the
  survival property extended from the pantry to every medium, which is where it
  was always more needed.
- **Snapshots go stale, visibly.** A stick last written in March carries a March
  picture, and its header says so. Staleness is now something a human can see and
  reason about rather than something they have to remember. This is a feature: an
  undated snapshot would be worse than none.
- **`manifests/` is a permanently reserved name on every medium.** An item that
  wanted to land at that path cannot. Cheap, and it must be enforced in the
  pruning code rather than assumed, because the failure mode — a hard mirror
  eating its own manifests — is silent and self-inflicted.
- **The generation counter is a small piece of state to keep honest.** It exists
  so two snapshots of the same pantry can be ordered when their clocks disagree,
  which is the situation where timestamps are least trustworthy.
- **`role` is a new field in a marker file that is untrusted input** (ADR-0004,
  `TASK-5`). An unrecognised role must be refused rather than defaulted; defaulting
  an unknown role to `pantry` would be a way for a hostile or corrupt marker to
  claim authority.
- **This forecloses a genuinely useful thing**: writing to the ledger from a
  machine that only has a replica in front of it. That is a real workflow — noting
  something while away from the pantry — and it is now impossible by design. The
  cost is accepted; if it is ever wanted, it needs its own ADR and an explicit
  merge story, not a quiet relaxation of this one.

## Alternatives rejected

- **Copy `ledger.db` and mark it read-only.** A file permission is a suggestion,
  and the invitation is the file's existence, not its mode bits. Rejected on the
  ADR-0007 grounds: do not create the second copy of the truth.
- **No replication — bytes only.** The status quo. It makes every medium mute,
  which contradicts principle 8 in the place it matters most.
- **`manifest_scope: local` as the default.** Cheaper and smaller, and it answers
  the wrong question. What you have with you is visible by looking; what you do
  not have with you is the thing you need told.
- **Replication as an opt-in flag.** The media most likely to be found by someone
  in trouble are the ones configured longest ago and thought about least. A
  default that has to be remembered is a default that will be missing exactly
  where it was needed.
- **A sync protocol with conflict resolution.** The correct answer if code-pantry
  were a sync tool. `spec.md` §12 says it is not one, and this is one of the
  places that non-goal earns its keep.

## References

- `docs/adr/0002` — SQLite plus a text mirror, so the disk is readable alone
- `docs/adr/0004` — self-describing media; the marker as untrusted input
- `docs/adr/0007` — the ITApp seam: ownership by field, never row sync
- `AGENTS.md` principle 8 — the static export is the survival surface
- `spec.md` §5 "Absent ≠ missing", §12 non-goals
- `TASK-24` — the implementation, carrying AIID06, AIID07 and AIID08
